package services

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pmrg/code-for-society/backend/internal/auth"
	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/database"
	"github.com/pmrg/code-for-society/backend/internal/models"
	"github.com/pmrg/code-for-society/backend/internal/notifications"
	"github.com/pmrg/code-for-society/backend/internal/realtime"
)

var (
	ErrValidation            = errors.New("validation failed")
	ErrRegistrationClosed    = errors.New("registration is currently closed")
	ErrCapacityReached       = errors.New("registration capacity has been reached")
	ErrDuplicateRegistration = errors.New("an active or confirmed registration already exists for this email")
	ErrRegistrationNotFound  = errors.New("registration not found")
	ErrRegistrationLocked    = errors.New("confirmed registrations cannot be modified without admin review")
	ErrDraftNotFound         = errors.New("registration draft not found or expired")
	ErrPendingPaymentExists  = errors.New("a pending payment exists; please reconcile status before retrying")
)

var phoneRegex = regexp.MustCompile(`^\+?[0-9\s\-]{8,18}$`)

// isValidPhone ensures only phone characters (+, digits, spaces, hyphens) AND 8-15 actual digits.
func isValidPhone(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if !phoneRegex.MatchString(trimmed) {
		return false
	}
	digits := 0
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] >= '0' && trimmed[i] <= '9' {
			digits++
		}
	}
	return digits >= 8 && digits <= 15
}

// IsValidHTTPURL validates optional URLs, allowing only http:// or https:// schemes with a host.
func IsValidHTTPURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return true
	}
	if len(trimmed) > 500 {
		return false
	}
	parsed, err := url.ParseRequestURI(trimmed)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	return (scheme == "http" || scheme == "https") && parsed.Host != ""
}

type ParticipantInput struct {
	FullName            string   `json:"full_name"`
	Email               string   `json:"email"`
	Phone               string   `json:"phone"`
	ParticipantCategory string   `json:"participant_category"`
	CollegeName         string   `json:"college_name,omitempty"`
	Degree              string   `json:"degree,omitempty"`
	Branch              string   `json:"branch,omitempty"`
	CurrentYearOfStudy  string   `json:"current_year_of_study,omitempty"`
	GraduationYear      *int     `json:"graduation_year,omitempty"`
	CollegeCity         string   `json:"college_city,omitempty"`
	CollegeState        string   `json:"college_state,omitempty"`
	Organisation        string   `json:"organisation,omitempty"`
	Designation         string   `json:"designation,omitempty"`
	ExperienceYears     *float64 `json:"experience_years,omitempty"`
	IndustryDomain      string   `json:"industry_domain,omitempty"`
	CurrentOccupation   string   `json:"current_occupation,omitempty"`
	PrimarySkills       []string `json:"primary_skills,omitempty"`
	TechnicalBackground string   `json:"technical_background,omitempty"`
	PortfolioURL        string   `json:"portfolio_url,omitempty"`
	GitHubURL           string   `json:"github_url,omitempty"`
	LinkedInURL         string   `json:"linkedin_url,omitempty"`
	City                string   `json:"city"`
	State               string   `json:"state"`
	Country             string   `json:"country"`
	IsTeamLeader        bool     `json:"is_team_leader"`
}

type TeamInfoInput struct {
	TeamName           string   `json:"team_name"`
	PrimaryLanguages   []string `json:"primary_languages"`
	TechnicalSkills    []string `json:"technical_skills"`
	TechStack          []string `json:"tech_stack"`
	GitHubURL          string   `json:"github_url,omitempty"`
	LinkedInURL        string   `json:"linkedin_url,omitempty"`
	TechnicalInterests string   `json:"technical_interests,omitempty"`
}

type SubmitRegistrationInput struct {
	RegistrationType      string             `json:"registration_type"` // solo, team_2, team_4
	ChallengeSlug         string             `json:"challenge_slug"`
	TeamInfo              TeamInfoInput      `json:"team_info"`
	Participants          []ParticipantInput `json:"participants"`
	PaymentReadiness      string             `json:"payment_readiness,omitempty"` // SELF_OR_TEAM, REIMBURSEMENT, NEED_WAIVER
	FeeCommitmentAccepted bool               `json:"fee_commitment_accepted"`
	ConsentAccurate       bool               `json:"consent_accurate"`
	ConsentRules          bool               `json:"consent_rules"`
	ConsentTerms          bool               `json:"consent_terms"`
	ConsentPrivacy        bool               `json:"consent_privacy"`
	DraftID               *uuid.UUID         `json:"draft_id,omitempty"`
}

type SaveDraftInput struct {
	CurrentStep      int             `json:"current_step"`
	RegistrationType *string         `json:"registration_type"`
	ChallengeSlug    *string         `json:"challenge_slug"`
	Payload          json.RawMessage `json:"payload"`
}

type ValidationError struct {
	Fields map[string]string
}

func (v *ValidationError) Error() string {
	return "registration validation failed"
}

type ParticipantConflict struct {
	Email              string `json:"email"`
	ChallengeTitle     string `json:"challenge_title,omitempty"`
	ConflictReason     string `json:"conflict_reason,omitempty"`
	RegistrationCode   string `json:"registration_code,omitempty"`
	RegistrationType   string `json:"registration_type,omitempty"`
	RegistrationStatus string `json:"registration_status,omitempty"`
	IsCaller           bool   `json:"is_caller"`
	Message            string `json:"message"`
}

func humanRegTypeLabel(regType string) string {
	switch strings.ToLower(strings.TrimSpace(regType)) {
	case "solo":
		return "Solo"
	case "team_2":
		return "Team of Two"
	case "team_4":
		return "Team of Four"
	default:
		if regType == "" {
			return "challenge"
		}
		return strings.ReplaceAll(regType, "_", " ")
	}
}

type dbQuerier interface {
	Query(ctx context.Context, sql string, args ...interface{}) (pgx.Rows, error)
}

type RegistrationService struct {
	pool            *pgxpool.Pool
	cfg             *config.Config
	eventSvc        *EventService
	notif           *notifications.Service
	audit           *AuditService
	logger          *slog.Logger
	cache           database.CacheStore
	lastExpirySweep atomic.Int64
}

func (s *RegistrationService) SetCache(c database.CacheStore) {
	s.cache = c
}

func NewRegistrationService(pool *pgxpool.Pool, cfg *config.Config, eventSvc *EventService, notif *notifications.Service, audit *AuditService, logger *slog.Logger) *RegistrationService {
	return &RegistrationService{
		pool:     pool,
		cfg:      cfg,
		eventSvc: eventSvc,
		notif:    notif,
		audit:    audit,
		logger:   logger,
	}
}

func (s *RegistrationService) Config() *config.Config {
	return s.cfg
}

func runeLen(s string) int {
	return utf8.RuneCountInString(strings.TrimSpace(s))
}

func checkRequiredLen(errs map[string]string, key, label, val string, minLen, maxLen int) {
	n := runeLen(val)
	if n < minLen {
		if minLen <= 1 {
			errs[key] = fmt.Sprintf("%s is required.", label)
		} else {
			errs[key] = fmt.Sprintf("%s must be at least %d characters.", label, minLen)
		}
		return
	}
	if n > maxLen {
		errs[key] = fmt.Sprintf("%s must be %d characters or fewer.", label, maxLen)
	}
}

func checkMaxLen(errs map[string]string, key, label, val string, maxLen int) {
	if runeLen(val) > maxLen {
		errs[key] = fmt.Sprintf("%s must be %d characters or fewer.", label, maxLen)
	}
}

func validateTagList(errs map[string]string, key, label string, items []string, required bool, maxItems, maxItemLen int) {
	cleanCount := 0
	for _, raw := range items {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		cleanCount++
		if utf8.RuneCountInString(trimmed) > maxItemLen {
			errs[key] = fmt.Sprintf("Each %s item must be %d characters or fewer.", label, maxItemLen)
			return
		}
	}
	if required && cleanCount == 0 {
		errs[key] = fmt.Sprintf("At least one %s is required.", label)
		return
	}
	if cleanCount > maxItems {
		errs[key] = fmt.Sprintf("Maximum %d %s items allowed.", maxItems, label)
	}
}

func expectedTeamSize(regType string) (int, bool) {
	switch regType {
	case "solo":
		return 1, true
	case "team_2":
		return 2, true
	case "team_4":
		return 4, true
	default:
		return 0, false
	}
}

func (s *RegistrationService) ValidateRegistrationInput(in *SubmitRegistrationInput, leaderEmail string) map[string]string {
	return s.ValidateRegistrationInputWithEvent(in, leaderEmail, nil)
}

func (s *RegistrationService) ValidateRegistrationInputWithEvent(in *SubmitRegistrationInput, leaderEmail string, ev *models.Event) map[string]string {
	errs := make(map[string]string)

	var expectedSize int
	var ok bool
	if ev != nil {
		expectedSize, _, ok = ResolveRegistrationTier(ev, in.RegistrationType)
	} else {
		expectedSize, ok = expectedTeamSize(in.RegistrationType)
	}
	if !ok {
		errs["registration_type"] = "Selected registration tier is invalid or inactive."
		return errs
	}
	if strings.TrimSpace(in.ChallengeSlug) == "" {
		errs["challenge_slug"] = "Please select one challenge."
	}

	if expectedSize > 1 {
		checkRequiredLen(errs, "team_info.team_name", "Team name", in.TeamInfo.TeamName, 2, 150)
	} else {
		checkMaxLen(errs, "team_info.team_name", "Team name", in.TeamInfo.TeamName, 150)
	}
	validateTagList(errs, "team_info.primary_languages", "primary programming language", in.TeamInfo.PrimaryLanguages, true, 30, 60)
	validateTagList(errs, "team_info.technical_skills", "technical skill", in.TeamInfo.TechnicalSkills, true, 30, 60)
	validateTagList(errs, "team_info.tech_stack", "technology stack", in.TeamInfo.TechStack, false, 30, 60)
	if !IsValidHTTPURL(in.TeamInfo.GitHubURL) {
		errs["team_info.github_url"] = "Team GitHub URL must be a valid http(s) URL."
	}
	if !IsValidHTTPURL(in.TeamInfo.LinkedInURL) {
		errs["team_info.linkedin_url"] = "Team LinkedIn URL must be a valid http(s) URL."
	}
	techApproachLen := runeLen(in.TeamInfo.TechnicalInterests)
	if techApproachLen < 40 {
		errs["team_info.technical_interests"] = "Initial Solution Approach / Technical Interests must be at least 40 characters."
	} else if techApproachLen > 2000 {
		errs["team_info.technical_interests"] = "Initial Solution Approach / Technical Interests must be 2,000 characters or fewer."
	}

	if len(in.Participants) != expectedSize {
		errs["participants"] = fmt.Sprintf("Expected exactly %d participant(s) for %s registration, got %d.", expectedSize, in.RegistrationType, len(in.Participants))
		return errs
	}

	seenEmails := make(map[string]struct{}, len(in.Participants))
	leaderCount := 0
	leaderMatched := false

	for i, p := range in.Participants {
		prefix := fmt.Sprintf("participants[%d]", i)
		checkRequiredLen(errs, prefix+".full_name", "Full name", p.FullName, 2, 150)
		normEmail, err := NormalizeEmail(p.Email)
		if err != nil || len(normEmail) > 255 {
			errs[prefix+".email"] = "Valid email address (255 chars or fewer) is required."
		} else {
			if _, dup := seenEmails[normEmail]; dup {
				errs[prefix+".email"] = "Duplicate email addresses are not allowed within a team."
			}
			seenEmails[normEmail] = struct{}{}
			if p.IsTeamLeader {
				leaderCount++
				if strings.EqualFold(normEmail, leaderEmail) {
					leaderMatched = true
				}
			}
		}

		if !isValidPhone(p.Phone) {
			errs[prefix+".phone"] = "Valid mobile number with 8–15 digits is required."
		}
		checkRequiredLen(errs, prefix+".city", "City", p.City, 1, 100)
		checkRequiredLen(errs, prefix+".state", "State", p.State, 1, 100)
		if !IsValidHTTPURL(p.PortfolioURL) {
			errs[prefix+".portfolio_url"] = "Portfolio URL must be a valid http(s) URL."
		}
		if !IsValidHTTPURL(p.GitHubURL) {
			errs[prefix+".github_url"] = "GitHub URL must be a valid http(s) URL."
		}
		if !IsValidHTTPURL(p.LinkedInURL) {
			errs[prefix+".linkedin_url"] = "LinkedIn URL must be a valid http(s) URL."
		}
		if strings.TrimSpace(p.Country) == "" {
			in.Participants[i].Country = "India"
		} else {
			checkMaxLen(errs, prefix+".country", "Country", p.Country, 100)
		}

		switch p.ParticipantCategory {
		case "college_student":
			checkRequiredLen(errs, prefix+".college_name", "College/University name", p.CollegeName, 1, 200)
			checkRequiredLen(errs, prefix+".degree", "Degree/Course", p.Degree, 1, 120)
			checkRequiredLen(errs, prefix+".branch", "Branch/Department", p.Branch, 1, 120)
			checkRequiredLen(errs, prefix+".current_year_of_study", "Current year of study", p.CurrentYearOfStudy, 1, 40)
			if p.GraduationYear == nil || *p.GraduationYear < 2020 || *p.GraduationYear > 2035 {
				errs[prefix+".graduation_year"] = "Valid expected graduation year is required."
			}
			checkRequiredLen(errs, prefix+".college_city", "College city", p.CollegeCity, 1, 100)
			checkRequiredLen(errs, prefix+".college_state", "College state", p.CollegeState, 1, 100)
		case "recent_graduate":
			checkRequiredLen(errs, prefix+".college_name", "College/University", p.CollegeName, 1, 200)
			checkRequiredLen(errs, prefix+".degree", "Degree", p.Degree, 1, 120)
			checkRequiredLen(errs, prefix+".branch", "Branch", p.Branch, 1, 120)
			if p.GraduationYear == nil || *p.GraduationYear < 2015 || *p.GraduationYear > 2030 {
				errs[prefix+".graduation_year"] = "Valid graduation year is required."
			}
			checkRequiredLen(errs, prefix+".current_occupation", "Current occupation", p.CurrentOccupation, 1, 150)
		case "working_professional":
			checkRequiredLen(errs, prefix+".organisation", "Current organisation", p.Organisation, 1, 200)
			checkRequiredLen(errs, prefix+".designation", "Job designation", p.Designation, 1, 120)
			if p.ExperienceYears == nil || *p.ExperienceYears < 0 || *p.ExperienceYears > 60 {
				errs[prefix+".experience_years"] = "Years of experience must be between 0 and 60."
			}
			checkRequiredLen(errs, prefix+".industry_domain", "Industry/Domain", p.IndustryDomain, 1, 120)
		case "freelancer":
			checkRequiredLen(errs, prefix+".current_occupation", "Current occupation", p.CurrentOccupation, 1, 150)
			validateTagList(errs, prefix+".primary_skills", "primary technical skill", p.PrimarySkills, true, 30, 60)
		case "other":
			checkRequiredLen(errs, prefix+".current_occupation", "Current occupation", p.CurrentOccupation, 1, 150)
			checkRequiredLen(errs, prefix+".technical_background", "Technical background", p.TechnicalBackground, 1, 2000)
		default:
			errs[prefix+".participant_category"] = "Invalid participant category."
		}
	}

	if leaderCount != 1 {
		errs["team_leader"] = "Exactly one participant must be designated as Team Leader."
	} else if !leaderMatched {
		errs["team_leader"] = "Team Leader email must match the authenticated participant email."
	}

	if !in.ConsentAccurate || !in.ConsentRules || !in.ConsentTerms || !in.ConsentPrivacy {
		errs["consent"] = "All mandatory declarations and policy agreements must be accepted."
	}
	readiness := strings.ToUpper(strings.TrimSpace(in.PaymentReadiness))
	if readiness != "" && readiness != "SELF_OR_TEAM" && readiness != "REIMBURSEMENT" && readiness != "NEED_WAIVER" {
		errs["payment_readiness"] = "Invalid payment readiness option."
	}
	if ev != nil {
		if _, initFee, selFee, ok := ResolveRegistrationTierFees(ev, in.RegistrationType); ok && (initFee > 0 || selFee > 0) && !in.FeeCommitmentAccepted {
			errs["fee_commitment"] = "Please acknowledge the participation fee schedule."
		}
	}

	return errs
}

func generateRegistrationCode() (string, error) {
	const charset = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 6)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(charset))))
		if err != nil {
			return "", err
		}
		b[i] = charset[n.Int64()]
	}
	return fmt.Sprintf("PMRG-CFS-%s", string(b)), nil
}

// SaveDraft stores or updates an authenticated user's registration draft safely.
func (s *RegistrationService) SaveDraft(ctx context.Context, userID uuid.UUID, email string, in SaveDraftInput) (*models.RegistrationDraft, error) {
	ev, err := s.eventSvc.GetPrimaryEvent(ctx)
	if err != nil {
		return nil, err
	}

	var challengeID *uuid.UUID
	if in.ChallengeSlug != nil && strings.TrimSpace(*in.ChallengeSlug) != "" {
		ch, err := s.eventSvc.GetChallengeBySlug(ctx, strings.TrimSpace(*in.ChallengeSlug))
		if err == nil {
			challengeID = &ch.ID
		}
	}

	if len(in.Payload) == 0 {
		in.Payload = []byte("{}")
	}
	if in.CurrentStep < 1 || in.CurrentStep > 8 {
		in.CurrentStep = 1
	}

	expiresAt := time.Now().UTC().Add(time.Duration(s.cfg.DraftExpiryHours) * time.Hour)
	token, err := auth.GenerateSecureToken(24)
	if err != nil {
		return nil, err
	}

	normEmail := strings.ToLower(strings.TrimSpace(email))
	var draft models.RegistrationDraft
	err = s.pool.QueryRow(ctx, `
		INSERT INTO registration_drafts (
			draft_token, user_id, email, event_id, current_step, registration_type, challenge_id, payload_json, status, expires_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'ACTIVE', $9)
		ON CONFLICT (event_id, COALESCE(challenge_id, '00000000-0000-0000-0000-000000000000'::uuid), LOWER(email)) WHERE status = 'ACTIVE'
		DO UPDATE SET
			user_id = EXCLUDED.user_id,
			current_step = EXCLUDED.current_step,
			registration_type = COALESCE(EXCLUDED.registration_type, registration_drafts.registration_type),
			payload_json = EXCLUDED.payload_json,
			expires_at = EXCLUDED.expires_at,
			updated_at = NOW()
		RETURNING id, draft_token, user_id, email, event_id, current_step, registration_type, challenge_id, payload_json, linked_registration_id, status, expires_at, created_at, updated_at
	`, token, userID, normEmail, ev.ID, in.CurrentStep, in.RegistrationType, challengeID, in.Payload, expiresAt).Scan(
		&draft.ID, &draft.DraftToken, &draft.UserID, &draft.Email, &draft.EventID,
		&draft.CurrentStep, &draft.RegistrationType, &draft.ChallengeID, &draft.Payload,
		&draft.LinkedRegistrationID, &draft.Status, &draft.ExpiresAt, &draft.CreatedAt, &draft.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &draft, nil
}

func (s *RegistrationService) GetActiveDraft(ctx context.Context, email string, challengeSlugOpt ...string) (*models.RegistrationDraft, error) {
	ev, err := s.eventSvc.GetPrimaryEvent(ctx)
	if err != nil {
		return nil, err
	}

	// Expire stale drafts lazily as well.
	_, _ = s.pool.Exec(ctx, `UPDATE registration_drafts SET status = 'EXPIRED', updated_at = NOW() WHERE status = 'ACTIVE' AND expires_at <= NOW()`)

	var filterChallengeID *uuid.UUID
	if len(challengeSlugOpt) > 0 && strings.TrimSpace(challengeSlugOpt[0]) != "" {
		if ch, chErr := s.eventSvc.GetChallengeBySlug(ctx, strings.TrimSpace(challengeSlugOpt[0])); chErr == nil {
			filterChallengeID = &ch.ID
		}
	}

	var draft models.RegistrationDraft
	if filterChallengeID != nil {
		err = s.pool.QueryRow(ctx, `
			SELECT id, draft_token, user_id, email, event_id, current_step, registration_type, challenge_id, payload_json, linked_registration_id, status, expires_at, created_at, updated_at
			FROM registration_drafts
			WHERE event_id = $1 AND LOWER(email) = LOWER($2) AND challenge_id = $3 AND status = 'ACTIVE' AND expires_at > NOW()
			ORDER BY updated_at DESC
			LIMIT 1
		`, ev.ID, email, *filterChallengeID).Scan(
			&draft.ID, &draft.DraftToken, &draft.UserID, &draft.Email, &draft.EventID,
			&draft.CurrentStep, &draft.RegistrationType, &draft.ChallengeID, &draft.Payload,
			&draft.LinkedRegistrationID, &draft.Status, &draft.ExpiresAt, &draft.CreatedAt, &draft.UpdatedAt,
		)
	} else {
		err = s.pool.QueryRow(ctx, `
			SELECT id, draft_token, user_id, email, event_id, current_step, registration_type, challenge_id, payload_json, linked_registration_id, status, expires_at, created_at, updated_at
			FROM registration_drafts
			WHERE event_id = $1 AND LOWER(email) = LOWER($2) AND status = 'ACTIVE' AND expires_at > NOW()
			ORDER BY updated_at DESC
			LIMIT 1
		`, ev.ID, email).Scan(
			&draft.ID, &draft.DraftToken, &draft.UserID, &draft.Email, &draft.EventID,
			&draft.CurrentStep, &draft.RegistrationType, &draft.ChallengeID, &draft.Payload,
			&draft.LinkedRegistrationID, &draft.Status, &draft.ExpiresAt, &draft.CreatedAt, &draft.UpdatedAt,
		)
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrDraftNotFound
		}
		return nil, err
	}
	return &draft, nil
}

type activeRegHit struct {
	challengeID    uuid.UUID
	challengeTitle string
	code           string
	regType        string
	status         string
}

func findActiveParticipantConflicts(
	ctx context.Context,
	q dbQuerier,
	eventID uuid.UUID,
	targetChallengeID uuid.UUID,
	targetChallengeTitle string,
	maxChallengesPerParticipant int,
	excludeRegID *uuid.UUID,
	callerEmail string,
	emails []string,
) (map[string]ParticipantConflict, error) {
	if maxChallengesPerParticipant < 1 {
		maxChallengesPerParticipant = 1
	}
	seen := make(map[string]struct{}, len(emails))
	normEmails := make([]string, 0, len(emails))
	for _, raw := range emails {
		norm, err := NormalizeEmail(raw)
		if err != nil {
			continue
		}
		if _, ok := seen[norm]; !ok {
			seen[norm] = struct{}{}
			normEmails = append(normEmails, norm)
		}
	}
	conflicts := make(map[string]ParticipantConflict)
	if len(normEmails) == 0 {
		return conflicts, nil
	}

	var exID uuid.UUID
	hasExclude := excludeRegID != nil && *excludeRegID != uuid.Nil
	if hasExclude {
		exID = *excludeRegID
	}

	rows, err := q.Query(ctx, `
		SELECT LOWER(p.email), r.challenge_id, COALESCE(c.title, ''), r.registration_code, r.registration_type, r.registration_status
		FROM participants p
		JOIN registrations r ON r.id = p.registration_id
		JOIN challenges c ON c.id = r.challenge_id
		WHERE r.event_id = $1
		  AND r.registration_status IN ('DRAFT', 'UNDER_REVIEW', 'PAYMENT_ELIGIBLE', 'PENDING_PAYMENT', 'PAYMENT_PROCESSING', 'WAITLISTED', 'CONFIRMED')
		  AND ($2::boolean = FALSE OR r.id <> $3)
		  AND LOWER(p.email) = ANY($4::text[])
		ORDER BY r.created_at DESC
	`, eventID, hasExclude, exID, normEmails)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	hitsByEmail := make(map[string][]activeRegHit, len(normEmails))
	for rows.Next() {
		var email, chTitle, code, regType, status string
		var chID uuid.UUID
		if err := rows.Scan(&email, &chID, &chTitle, &code, &regType, &status); err != nil {
			return nil, err
		}
		hitsByEmail[email] = append(hitsByEmail[email], activeRegHit{
			challengeID:    chID,
			challengeTitle: chTitle,
			code:           code,
			regType:        regType,
			status:         status,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	normCaller, _ := NormalizeEmail(callerEmail)
	for email, hits := range hitsByEmail {
		isCaller := normCaller != "" && email == normCaller

		// 1. Strict uniqueness: never allow a participant twice inside the same challenge track.
		if targetChallengeID != uuid.Nil {
			var sameHit *activeRegHit
			for i := range hits {
				if hits[i].challengeID == targetChallengeID {
					sameHit = &hits[i]
					break
				}
			}
			if sameHit != nil {
				chLabel := strings.TrimSpace(targetChallengeTitle)
				if chLabel == "" {
					chLabel = sameHit.challengeTitle
				}
				c := ParticipantConflict{
					Email:          email,
					ChallengeTitle: chLabel,
					ConflictReason: "same_challenge",
					IsCaller:       isCaller,
				}
				if isCaller {
					c.RegistrationCode = sameHit.code
					c.RegistrationType = sameHit.regType
					c.RegistrationStatus = sameHit.status
					c.Message = fmt.Sprintf(
						"Your email (%s) is already registered in an active %s entry for \"%s\" (Ref: %s, status: %s). Each participant can hold only one active registration per challenge.",
						email, humanRegTypeLabel(sameHit.regType), chLabel, sameHit.code, strings.ReplaceAll(sameHit.status, "_", " "),
					)
				} else {
					c.Message = fmt.Sprintf(
						"%s is already registered in another active %s entry for \"%s\". Each participant can only join one entry per challenge.",
						email, humanRegTypeLabel(sameHit.regType), chLabel,
					)
				}
				conflicts[email] = c
				continue
			}
		}

		// 2. Event-wide multi-challenge quota guard: enforce max_challenges_per_participant.
		distinctCh := make(map[uuid.UUID]struct{}, len(hits))
		titles := make([]string, 0, len(hits))
		for _, h := range hits {
			if _, seenCh := distinctCh[h.challengeID]; !seenCh {
				distinctCh[h.challengeID] = struct{}{}
				if h.challengeTitle != "" {
					titles = append(titles, h.challengeTitle)
				}
			}
		}
		if len(distinctCh) >= maxChallengesPerParticipant {
			first := hits[0]
			c := ParticipantConflict{
				Email:          email,
				ChallengeTitle: first.challengeTitle,
				ConflictReason: "max_challenges_reached",
				IsCaller:       isCaller,
			}
			if maxChallengesPerParticipant == 1 {
				if isCaller {
					c.RegistrationCode = first.code
					c.RegistrationType = first.regType
					c.RegistrationStatus = first.status
					c.Message = fmt.Sprintf(
						"Your email (%s) is already registered in an active %s entry for \"%s\" (Ref: %s, status: %s). Each participant can hold only one active registration per event.",
						email, humanRegTypeLabel(first.regType), first.challengeTitle, first.code, strings.ReplaceAll(first.status, "_", " "),
					)
				} else {
					c.Message = fmt.Sprintf(
						"%s is already registered in another active %s entry (%s). Each participant can only join one active registration per event.",
						email, humanRegTypeLabel(first.regType), first.challengeTitle,
					)
				}
			} else {
				joinedTitles := strings.Join(titles, ", ")
				if isCaller {
					c.RegistrationCode = first.code
					c.RegistrationType = first.regType
					c.RegistrationStatus = first.status
					c.Message = fmt.Sprintf(
						"Your email (%s) has already reached the maximum of %d active challenge entries (%s). Manage your entries in the Dashboard.",
						email, maxChallengesPerParticipant, joinedTitles,
					)
				} else {
					c.Message = fmt.Sprintf(
						"%s is already participating in %d active challenge tracks (%s), which is the maximum allowed per participant.",
						email, maxChallengesPerParticipant, joinedTitles,
					)
				}
			}
			conflicts[email] = c
		}
	}
	return conflicts, nil
}

// CheckParticipantConflicts checks whether any of the provided emails conflict with the selected challenge or event multi-challenge quota.
func (s *RegistrationService) CheckParticipantConflicts(ctx context.Context, callerEmail, challengeSlug string, emails []string) ([]ParticipantConflict, error) {
	ev, err := s.eventSvc.GetPrimaryEvent(ctx)
	if err != nil {
		return nil, err
	}
	var targetChallengeID uuid.UUID
	var targetChallengeTitle string
	if strings.TrimSpace(challengeSlug) != "" {
		ch, chErr := s.eventSvc.GetChallengeBySlug(ctx, strings.TrimSpace(challengeSlug))
		if chErr != nil {
			return nil, chErr
		}
		targetChallengeID = ch.ID
		targetChallengeTitle = ch.Title
	}
	normCaller, _ := NormalizeEmail(callerEmail)

	// Exclude the caller's own editable unpaid DRAFT / PENDING_PAYMENT registration for this challenge (which SubmitRegistration updates in-place).
	var excludeID uuid.UUID
	if normCaller != "" && targetChallengeID != uuid.Nil {
		var st string
		qErr := s.pool.QueryRow(ctx, `
			SELECT id, registration_status
			FROM registrations
			WHERE event_id = $1 AND challenge_id = $2 AND LOWER(team_leader_email) = $3
			  AND registration_status IN ('DRAFT', 'PENDING_PAYMENT')
			ORDER BY created_at DESC
			LIMIT 1
		`, ev.ID, targetChallengeID, normCaller).Scan(&excludeID, &st)
		if qErr != nil {
			excludeID = uuid.Nil
		}
	}

	var exPtr *uuid.UUID
	if excludeID != uuid.Nil {
		exPtr = &excludeID
	}
	found, err := findActiveParticipantConflicts(
		ctx, s.pool, ev.ID, targetChallengeID, targetChallengeTitle,
		ev.MaxChallengesPerParticipant, exPtr, normCaller, emails,
	)
	if err != nil {
		return nil, err
	}

	out := make([]ParticipantConflict, 0, len(found))
	seen := make(map[string]struct{}, len(found))
	for _, raw := range emails {
		norm, nErr := NormalizeEmail(raw)
		if nErr != nil {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		if c, ok := found[norm]; ok {
			seen[norm] = struct{}{}
			out = append(out, c)
		}
	}
	return out, nil
}

// CreateOrUpdatePendingRegistration validates all data, computes payable fee on backend, and creates/updates a PENDING_PAYMENT registration.
func (s *RegistrationService) CreateOrUpdatePendingRegistration(ctx context.Context, leaderUserID uuid.UUID, leaderEmail string, in SubmitRegistrationInput, ip, ua string) (*models.Registration, error) {
	normLeaderEmail, err := NormalizeEmail(leaderEmail)
	if err != nil {
		return nil, err
	}
	ev, err := s.eventSvc.GetPrimaryEvent(ctx)
	if err != nil {
		return nil, err
	}
	if !ev.IsRegistrationOpen {
		return nil, ErrRegistrationClosed
	}
	if ev.RegistrationDeadline != nil && time.Now().UTC().After(*ev.RegistrationDeadline) {
		return nil, ErrRegistrationClosed
	}

	if fieldErrs := s.ValidateRegistrationInputWithEvent(&in, normLeaderEmail, ev); len(fieldErrs) > 0 {
		return nil, &ValidationError{Fields: fieldErrs}
	}

	ch, err := s.eventSvc.GetChallengeBySlug(ctx, strings.TrimSpace(in.ChallengeSlug))
	if err != nil {
		return nil, err
	}

	// Backend determines payable fee + GST from active DB tier; never trust any amount from frontend.
	teamSize, initBase, initGST, initialFee, selBase, selGST, selectionFee, gstRate, ok := ResolveRegistrationTierBreakdown(ev, in.RegistrationType)
	if !ok {
		return nil, &ValidationError{Fields: map[string]string{"registration_type": "Selected registration tier is invalid or inactive."}}
	}
	totalAmount := initialFee

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialize concurrent registration submissions per leader user to prevent multi-challenge cap races.
	_, _ = tx.Exec(ctx, `SELECT id FROM users WHERE id = $1 FOR UPDATE`, leaderUserID)

	// Capacity check on confirmed registrations
	if ev.RegistrationCapacity != nil {
		var confirmedCount int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*) FROM registrations WHERE event_id = $1 AND registration_status = 'CONFIRMED'
		`, ev.ID).Scan(&confirmedCount); err != nil {
			return nil, err
		}
		if confirmedCount >= *ev.RegistrationCapacity {
			return nil, ErrCapacityReached
		}
	}

	// Check if leader already has an active registration for THIS challenge in this event
	var existingID uuid.UUID
	var existingCode, existingType, existingStatus string
	var existingTeamID *uuid.UUID
	err = tx.QueryRow(ctx, `
		SELECT id, registration_code, registration_type, registration_status, team_id
		FROM registrations
		WHERE event_id = $1 AND challenge_id = $2 AND LOWER(team_leader_email) = $3
		  AND registration_status IN ('DRAFT', 'UNDER_REVIEW', 'PAYMENT_ELIGIBLE', 'PENDING_PAYMENT', 'PAYMENT_PROCESSING', 'WAITLISTED', 'CONFIRMED')
		ORDER BY created_at DESC
		LIMIT 1
		FOR UPDATE
	`, ev.ID, ch.ID, normLeaderEmail).Scan(&existingID, &existingCode, &existingType, &existingStatus, &existingTeamID)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	if err == nil {
		if existingStatus == "CONFIRMED" || existingStatus == "UNDER_REVIEW" || existingStatus == "PAYMENT_ELIGIBLE" || existingStatus == "WAITLISTED" {
			return nil, fmt.Errorf(
				"%w: you already have an active %s registration for \"%s\" (Ref: %s, status: %s). Each participant can hold only one active registration per challenge",
				ErrDuplicateRegistration, humanRegTypeLabel(existingType), ch.Title, existingCode, strings.ReplaceAll(existingStatus, "_", " "),
			)
		}
		if existingStatus == "PAYMENT_PROCESSING" {
			return nil, ErrPendingPaymentExists
		}
		// Check if any PENDING payment exists for this registration before modifying
		var hasPending bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM payments WHERE registration_id = $1 AND payment_status = 'PENDING')
		`, existingID).Scan(&hasPending); err != nil {
			return nil, err
		}
		if hasPending {
			return nil, ErrPendingPaymentExists
		}
	}

	// Enforce per-challenge uniqueness AND event max_challenges_per_participant quota across ALL team roles.
	var exPtr *uuid.UUID
	if existingID != uuid.Nil {
		exPtr = &existingID
	}
	checkEmails := make([]string, 0, len(in.Participants))
	for _, p := range in.Participants {
		checkEmails = append(checkEmails, p.Email)
	}
	conflicts, cErr := findActiveParticipantConflicts(
		ctx, tx, ev.ID, ch.ID, ch.Title, ev.MaxChallengesPerParticipant, exPtr, normLeaderEmail, checkEmails,
	)
	if cErr != nil {
		return nil, cErr
	}
	if len(conflicts) > 0 {
		if callerConflict, hasCaller := conflicts[normLeaderEmail]; hasCaller && callerConflict.ConflictReason == "max_challenges_reached" {
			return nil, fmt.Errorf("%w: %s", ErrDuplicateRegistration, callerConflict.Message)
		}
		conflictFields := make(map[string]string, len(conflicts))
		for idx, p := range in.Participants {
			normP, nErr := NormalizeEmail(p.Email)
			if nErr != nil {
				continue
			}
			if c, ok := conflicts[normP]; ok {
				conflictFields[fmt.Sprintf("participants.%d.email", idx)] = c.Message
			}
		}
		if len(conflictFields) > 0 {
			return nil, &ValidationError{Fields: conflictFields}
		}
	}

	langsJSON, _ := json.Marshal(in.TeamInfo.PrimaryLanguages)
	skillsJSON, _ := json.Marshal(in.TeamInfo.TechnicalSkills)
	stackJSON, _ := json.Marshal(in.TeamInfo.TechStack)
	teamName := strings.TrimSpace(in.TeamInfo.TeamName)
	teamRecordName := teamName
	if strings.EqualFold(in.RegistrationType, "solo") {
		teamName = ""
		if teamRecordName == "" {
			teamRecordName = strings.TrimSpace(in.Participants[0].FullName) + " (Solo)"
		}
	}

	var teamID uuid.UUID
	if existingTeamID != nil {
		teamID = *existingTeamID
		_, err = tx.Exec(ctx, `
			UPDATE teams SET
				name = $2, primary_languages = $3, technical_skills = $4, tech_stack = $5,
				github_url = $6, linkedin_url = $7, updated_at = NOW()
			WHERE id = $1
		`, teamID, teamRecordName, string(langsJSON), string(skillsJSON), string(stackJSON),
			strings.TrimSpace(in.TeamInfo.GitHubURL), strings.TrimSpace(in.TeamInfo.LinkedInURL))
		if err != nil {
			return nil, err
		}
	} else {
		err = tx.QueryRow(ctx, `
			INSERT INTO teams (event_id, name, primary_languages, technical_skills, tech_stack, github_url, linkedin_url)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			RETURNING id
		`, ev.ID, teamRecordName, string(langsJSON), string(skillsJSON), string(stackJSON),
			strings.TrimSpace(in.TeamInfo.GitHubURL), strings.TrimSpace(in.TeamInfo.LinkedInURL)).Scan(&teamID)
		if err != nil {
			return nil, err
		}
	}

	now := time.Now().UTC()
	var regID uuid.UUID
	var regCode string
	readiness := strings.ToUpper(strings.TrimSpace(in.PaymentReadiness))
	if readiness == "" {
		readiness = "SELF_OR_TEAM"
	}
	intentScore := computeIntentScore(&in, readiness)

	initRegStatus := "PENDING_PAYMENT"
	initPayStatus := "CREATED"
	paymentUnlocked := true
	willingToPay := "PENDING"
	var confirmedAt *time.Time
	if ev.PaymentApprovalRequired {
		initRegStatus = "UNDER_REVIEW"
		initPayStatus = "CREATED"
		paymentUnlocked = false
	} else if initialFee == 0 {
		initRegStatus = "CONFIRMED"
		initPayStatus = "SUCCESS"
		paymentUnlocked = true
		willingToPay = "YES"
		confirmedAt = &now
	}

	if existingID != uuid.Nil {
		regID = existingID
		err = tx.QueryRow(ctx, `
			UPDATE registrations SET
				challenge_id = $2, registration_type = $3, team_size = $4, team_id = $5, team_name = $6,
				total_amount = $7, gst_rate_percent = $13,
				initial_base_fee_inr = $14, initial_gst_inr = $15, initial_fee_inr = $8,
				selection_base_fee_inr = $16, selection_gst_inr = $17, selection_fee_inr = $9,
				registration_status = $10, payment_status = $11, confirmed_at = COALESCE($12, confirmed_at),
				updated_at = NOW()
			WHERE id = $1
			RETURNING registration_code
		`, regID, ch.ID, in.RegistrationType, teamSize, teamID, teamName, totalAmount, initialFee, selectionFee,
			initRegStatus, initPayStatus, confirmedAt, gstRate, initBase, initGST, selBase, selGST).Scan(&regCode)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM participants WHERE registration_id = $1", regID); err != nil {
			return nil, err
		}
	} else {
		regCode, err = generateRegistrationCode()
		if err != nil {
			return nil, err
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO registrations (
				registration_code, event_id, challenge_id, registration_type, team_size,
				team_id, team_name, team_leader_user_id, team_leader_email,
				total_amount, gst_rate_percent,
				initial_base_fee_inr, initial_gst_inr, initial_fee_inr,
				selection_base_fee_inr, selection_gst_inr, selection_fee_inr,
				currency, registration_status, payment_status, confirmed_at
			) VALUES (
				$1, $2, $3, $4, $5, $6, $7, $8, $9,
				$10, $16, $17, $18, $11, $19, $20, $12,
				'INR', $13, $14, $15
			)
			RETURNING id
		`, regCode, ev.ID, ch.ID, in.RegistrationType, teamSize,
			teamID, teamName, leaderUserID, normLeaderEmail, totalAmount, initialFee, selectionFee,
			initRegStatus, initPayStatus, confirmedAt, gstRate, initBase, initGST, selBase, selGST).Scan(&regID)
		if err != nil {
			return nil, err
		}
	}

	// Upsert normalized review/willingness, consent, and proposal records (1:1).
	if _, err = tx.Exec(ctx, `
		INSERT INTO registration_reviews (
			registration_id, payment_readiness, fee_commitment_accepted, intent_score, payment_unlocked, willing_to_pay
		) VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (registration_id) DO UPDATE SET
			payment_readiness = EXCLUDED.payment_readiness,
			fee_commitment_accepted = EXCLUDED.fee_commitment_accepted,
			intent_score = EXCLUDED.intent_score,
			payment_unlocked = EXCLUDED.payment_unlocked,
			willing_to_pay = EXCLUDED.willing_to_pay,
			updated_at = NOW()
	`, regID, readiness, in.FeeCommitmentAccepted, intentScore, paymentUnlocked, willingToPay); err != nil {
		return nil, err
	}

	if _, err = tx.Exec(ctx, `
		INSERT INTO registration_consents (
			registration_id, consent_accurate, consent_rules, consent_terms, consent_privacy, consent_version, consent_accepted_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (registration_id) DO UPDATE SET
			consent_accurate = EXCLUDED.consent_accurate,
			consent_rules = EXCLUDED.consent_rules,
			consent_terms = EXCLUDED.consent_terms,
			consent_privacy = EXCLUDED.consent_privacy,
			consent_version = EXCLUDED.consent_version,
			consent_accepted_at = EXCLUDED.consent_accepted_at,
			updated_at = NOW()
	`, regID, in.ConsentAccurate, in.ConsentRules, in.ConsentTerms, in.ConsentPrivacy, ev.TermsVersion, now); err != nil {
		return nil, err
	}

	if _, err = tx.Exec(ctx, `
		INSERT INTO registration_proposals (registration_id, solution_approach)
		VALUES ($1, $2)
		ON CONFLICT (registration_id) DO UPDATE SET
			solution_approach = EXCLUDED.solution_approach,
			updated_at = NOW()
	`, regID, strings.TrimSpace(in.TeamInfo.TechnicalInterests)); err != nil {
		return nil, err
	}

	for _, p := range in.Participants {
		normEmail, _ := NormalizeEmail(p.Email)
		skills, _ := json.Marshal(p.PrimarySkills)
		if len(skills) == 0 {
			skills = []byte("[]")
		}
		var uid *uuid.UUID
		if p.IsTeamLeader {
			uid = &leaderUserID
			// Backfill user account profile if they originally signed in via passwordless Email OTP.
			_, _ = tx.Exec(ctx, `
				UPDATE users
				SET full_name = COALESCE(NULLIF(full_name, ''), NULLIF($2, '')),
				    phone = COALESCE(NULLIF(phone, ''), NULLIF($3, '')),
				    updated_at = NOW()
				WHERE id = $1
			`, leaderUserID, strings.TrimSpace(p.FullName), strings.TrimSpace(p.Phone))
		}
		var partID uuid.UUID
		err = tx.QueryRow(ctx, `
			INSERT INTO participants (
				registration_id, user_id, full_name, email, phone, participant_category,
				primary_skills, technical_background, portfolio_url, github_url, linkedin_url,
				city, state, country, is_team_leader
			) VALUES (
				$1, $2, $3, $4, $5, $6,
				$7, $8, $9, $10, $11,
				$12, $13, $14, $15
			)
			RETURNING id
		`, regID, uid, strings.TrimSpace(p.FullName), normEmail, strings.TrimSpace(p.Phone), p.ParticipantCategory,
			string(skills), strings.TrimSpace(p.TechnicalBackground),
			strings.TrimSpace(p.PortfolioURL), strings.TrimSpace(p.GitHubURL), strings.TrimSpace(p.LinkedInURL),
			strings.TrimSpace(p.City), strings.TrimSpace(p.State), strings.TrimSpace(p.Country), p.IsTeamLeader).Scan(&partID)
		if err != nil {
			return nil, err
		}

		if strings.TrimSpace(p.CollegeName) != "" || strings.TrimSpace(p.Degree) != "" || strings.TrimSpace(p.Branch) != "" ||
			strings.TrimSpace(p.CurrentYearOfStudy) != "" || p.GraduationYear != nil ||
			strings.TrimSpace(p.CollegeCity) != "" || strings.TrimSpace(p.CollegeState) != "" {
			if _, err = tx.Exec(ctx, `
				INSERT INTO participant_academic_profiles (
					participant_id, college_name, degree, branch, current_year_of_study, graduation_year, college_city, college_state
				) VALUES ($1, NULLIF($2, ''), NULLIF($3, ''), NULLIF($4, ''), NULLIF($5, ''), $6, NULLIF($7, ''), NULLIF($8, ''))
			`, partID, strings.TrimSpace(p.CollegeName), strings.TrimSpace(p.Degree), strings.TrimSpace(p.Branch),
				strings.TrimSpace(p.CurrentYearOfStudy), p.GraduationYear, strings.TrimSpace(p.CollegeCity), strings.TrimSpace(p.CollegeState)); err != nil {
				return nil, err
			}
		}

		if strings.TrimSpace(p.Organisation) != "" || strings.TrimSpace(p.Designation) != "" || p.ExperienceYears != nil ||
			strings.TrimSpace(p.IndustryDomain) != "" || strings.TrimSpace(p.CurrentOccupation) != "" {
			if _, err = tx.Exec(ctx, `
				INSERT INTO participant_professional_profiles (
					participant_id, organisation, designation, experience_years, industry_domain, current_occupation
				) VALUES ($1, NULLIF($2, ''), NULLIF($3, ''), $4, NULLIF($5, ''), NULLIF($6, ''))
			`, partID, strings.TrimSpace(p.Organisation), strings.TrimSpace(p.Designation), p.ExperienceYears,
				strings.TrimSpace(p.IndustryDomain), strings.TrimSpace(p.CurrentOccupation)); err != nil {
				return nil, err
			}
		}
	}

	histReason := "Registration submitted for payment"
	if initRegStatus == "UNDER_REVIEW" {
		histReason = "Application submitted for organiser review (payment gated)"
	} else if initRegStatus == "CONFIRMED" {
		histReason = "Free tier registration confirmed"
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO registration_status_history (registration_id, from_status, to_status, changed_by_type, changed_by_id, reason)
		VALUES ($1, NULLIF($2, ''), $3, 'user', $4, $5)
	`, regID, existingStatus, initRegStatus, leaderUserID, histReason)
	if err != nil {
		return nil, err
	}

	// Link active draft matching this challenge if present
	_, _ = tx.Exec(ctx, `
		UPDATE registration_drafts
		SET linked_registration_id = $1, updated_at = NOW()
		WHERE event_id = $2 AND challenge_id = $3 AND LOWER(email) = $4 AND status = 'ACTIVE'
	`, regID, ev.ID, ch.ID, normLeaderEmail)

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	// Persist manually entered ("Other") or submitted institutions outside the core registration TX.
	for _, p := range in.Participants {
		trimmedCollege := strings.TrimSpace(p.CollegeName)
		if len(trimmedCollege) >= 3 && len(trimmedCollege) <= 200 {
			_, _ = s.pool.Exec(ctx, `
				INSERT INTO custom_institutions (name, normalized_name, city, state, usage_count)
				VALUES ($1, $2, $3, $4, 1)
				ON CONFLICT (normalized_name) DO UPDATE SET
					city = COALESCE(NULLIF(EXCLUDED.city, ''), custom_institutions.city),
					state = COALESCE(NULLIF(EXCLUDED.state, ''), custom_institutions.state),
					usage_count = custom_institutions.usage_count + 1,
					updated_at = NOW()
			`, trimmedCollege, strings.ToLower(trimmedCollege), strings.TrimSpace(p.CollegeCity), strings.TrimSpace(p.CollegeState))
		}
	}

	if initRegStatus == "UNDER_REVIEW" && s.notif != nil {
		for _, p := range in.Participants {
			_ = s.notif.SendTemplate(ctx, p.Email, p.FullName, notifications.TplApplicationSubmitted, map[string]string{
				"registration_code": regCode,
				"registration_type": in.RegistrationType,
				"challenge":         ch.Title,
				"initial_fee":       fmt.Sprintf("%d", initialFee),
			})
		}
		var fallbackAdmins []string
		if s.cfg != nil && s.cfg.BootstrapAdminEmail != "" {
			fallbackAdmins = []string{s.cfg.BootstrapAdminEmail}
		}
		leaderName := "Applicant"
		if len(in.Participants) > 0 && strings.TrimSpace(in.Participants[0].FullName) != "" {
			leaderName = strings.TrimSpace(in.Participants[0].FullName)
		}
		s.notif.NotifyAdminsByRoles(
			ctx,
			[]string{string(models.RoleSuperAdmin), string(models.RoleEventManager)},
			fallbackAdmins,
			false,
			notifications.TplAdminApplicationAlert,
			map[string]string{
				"registration_code": regCode,
				"challenge_title":   ch.Title,
				"registration_type": in.RegistrationType,
				"leader_name":       leaderName,
				"leader_email":      normLeaderEmail,
			},
		)
	}

	s.audit.Log(ctx, "user", &leaderUserID, normLeaderEmail, "registration_submitted", "registration", regID.String(), map[string]interface{}{
		"registration_code": regCode,
		"type":              in.RegistrationType,
		"status":            initRegStatus,
		"intent_score":      intentScore,
		"amount":            totalAmount,
	}, ip, ua)

	realtime.Publish(ctx, s.cache, realtime.ChannelAdmin, "registrations_updated", map[string]interface{}{"registration_id": regID.String()})
	for _, p := range in.Participants {
		realtime.Publish(ctx, s.cache, realtime.UserChannel(p.Email), "registration_updated", map[string]interface{}{"registration_id": regID.String()})
	}

	return s.GetRegistrationByID(ctx, regID)
}

func computeIntentScore(in *SubmitRegistrationInput, readiness string) int {
	score := 0
	if in.FeeCommitmentAccepted && readiness != "NEED_WAIVER" {
		score += 30
	}
	if len(strings.TrimSpace(in.TeamInfo.TechnicalInterests)) >= 40 {
		score += 25
	}
	hasLink := strings.TrimSpace(in.TeamInfo.GitHubURL) != "" || strings.TrimSpace(in.TeamInfo.LinkedInURL) != ""
	for _, p := range in.Participants {
		if strings.TrimSpace(p.GitHubURL) != "" || strings.TrimSpace(p.LinkedInURL) != "" || strings.TrimSpace(p.PortfolioURL) != "" {
			hasLink = true
			break
		}
	}
	if hasLink {
		score += 20
	}
	if len(in.Participants) > 0 && len(in.TeamInfo.TechnicalSkills) > 0 && len(in.TeamInfo.PrimaryLanguages) > 0 {
		score += 15
	}
	// Participant email is already OTP-verified prior to registration submission.
	score += 10
	if score > 100 {
		score = 100
	}
	return score
}

func (s *RegistrationService) GetRegistrationByID(ctx context.Context, regID uuid.UUID) (*models.Registration, error) {
	_, _ = s.ExpireOverduePaymentWindows(ctx)
	var r models.Registration
	var proposalText string
	err := s.pool.QueryRow(ctx, `
		SELECT r.id, r.registration_code, r.event_id, r.challenge_id, c.slug, c.title, c.sector,
		       r.registration_type, r.team_size, r.team_id, COALESCE(r.team_name, ''),
		       r.team_leader_user_id, r.team_leader_email, r.total_amount,
		       r.gst_rate_percent, r.initial_base_fee_inr, r.initial_gst_inr, r.initial_fee_inr,
		       r.selection_base_fee_inr, r.selection_gst_inr, r.selection_fee_inr,
		       r.initial_paid_amount, r.selection_paid_amount, r.selection_status,
		       r.currency, r.registration_status, r.payment_status,
		       COALESCE(rr.payment_readiness, 'SELF_OR_TEAM'), COALESCE(rr.fee_commitment_accepted, FALSE), COALESCE(rr.intent_score, 0),
		       COALESCE(rr.willing_to_pay, 'PENDING'), COALESCE(rr.willingness_note, ''), rr.willingness_requested_at, rr.willingness_responded_at,
		       COALESCE(rr.payment_unlocked, FALSE), rr.payment_unlocked_at, rr.payment_due_at, COALESCE(rr.admin_decision_note, ''),
		       COALESCE(rc.consent_accurate, FALSE), COALESCE(rc.consent_rules, FALSE), COALESCE(rc.consent_terms, FALSE), COALESCE(rc.consent_privacy, FALSE),
		       COALESCE(rc.consent_version, ''), rc.consent_accepted_at, r.confirmed_at, r.created_at, r.updated_at,
		       COALESCE(rp.solution_approach, '')
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
		LEFT JOIN registration_reviews rr ON rr.registration_id = r.id
		LEFT JOIN registration_consents rc ON rc.registration_id = r.id
		LEFT JOIN registration_proposals rp ON rp.registration_id = r.id
		WHERE r.id = $1
	`, regID).Scan(
		&r.ID, &r.RegistrationCode, &r.EventID, &r.ChallengeID, &r.ChallengeSlug, &r.ChallengeTitle, &r.ChallengeSector,
		&r.RegistrationType, &r.TeamSize, &r.TeamID, &r.TeamName,
		&r.TeamLeaderUserID, &r.TeamLeaderEmail, &r.TotalAmount,
		&r.GSTRatePercent, &r.InitialBaseFeeINR, &r.InitialGSTINR, &r.InitialFeeINR,
		&r.SelectionBaseFeeINR, &r.SelectionGSTINR, &r.SelectionFeeINR,
		&r.InitialPaidAmount, &r.SelectionPaidAmount, &r.SelectionStatus,
		&r.Currency, &r.RegistrationStatus, &r.PaymentStatus,
		&r.PaymentReadiness, &r.FeeCommitmentAccepted, &r.IntentScore,
		&r.WillingToPay, &r.WillingnessNote, &r.WillingnessRequestedAt, &r.WillingnessRespondedAt,
		&r.PaymentUnlocked, &r.PaymentUnlockedAt, &r.PaymentDueAt, &r.AdminDecisionNote,
		&r.ConsentAccurate, &r.ConsentRules, &r.ConsentTerms, &r.ConsentPrivacy,
		&r.ConsentVersion, &r.ConsentAcceptedAt, &r.ConfirmedAt, &r.CreatedAt, &r.UpdatedAt,
		&proposalText,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRegistrationNotFound
		}
		return nil, err
	}

	// Load Team
	if r.TeamID != nil {
		var t models.Team
		err := s.pool.QueryRow(ctx, `
			SELECT id, event_id, name, primary_languages, technical_skills, tech_stack,
			       COALESCE(github_url, ''), COALESCE(linkedin_url, ''), created_at
			FROM teams WHERE id = $1
		`, *r.TeamID).Scan(&t.ID, &t.EventID, &t.Name, &t.PrimaryLanguages, &t.TechnicalSkills, &t.TechStack,
			&t.GitHubURL, &t.LinkedInURL, &t.CreatedAt)
		if err == nil {
			t.TechnicalInterests = proposalText
			r.Team = &t
		}
	}

	// Load Participants (joined with normalized academic & professional profiles)
	rows, err := s.pool.Query(ctx, `
		SELECT p.id, p.registration_id, p.user_id, p.full_name, p.email, p.phone, p.participant_category,
		       COALESCE(pa.college_name, ''), COALESCE(pa.degree, ''), COALESCE(pa.branch, ''), COALESCE(pa.current_year_of_study, ''), pa.graduation_year,
		       COALESCE(pa.college_city, ''), COALESCE(pa.college_state, ''),
		       COALESCE(pp.organisation, ''), COALESCE(pp.designation, ''), pp.experience_years, COALESCE(pp.industry_domain, ''),
		       COALESCE(pp.current_occupation, ''), p.primary_skills, COALESCE(p.technical_background, ''),
		       COALESCE(p.portfolio_url, ''), COALESCE(p.github_url, ''), COALESCE(p.linkedin_url, ''),
		       p.city, p.state, p.country, p.is_team_leader, p.created_at
		FROM participants p
		LEFT JOIN participant_academic_profiles pa ON pa.participant_id = p.id
		LEFT JOIN participant_professional_profiles pp ON pp.participant_id = p.id
		WHERE p.registration_id = $1
		ORDER BY p.is_team_leader DESC, p.created_at ASC
	`, regID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var p models.Participant
		var skillsRaw []byte
		if err := rows.Scan(
			&p.ID, &p.RegistrationID, &p.UserID, &p.FullName, &p.Email, &p.Phone, &p.ParticipantCategory,
			&p.CollegeName, &p.Degree, &p.Branch, &p.CurrentYearOfStudy, &p.GraduationYear,
			&p.CollegeCity, &p.CollegeState,
			&p.Organisation, &p.Designation, &p.ExperienceYears, &p.IndustryDomain,
			&p.CurrentOccupation, &skillsRaw, &p.TechnicalBackground,
			&p.PortfolioURL, &p.GitHubURL, &p.LinkedInURL,
			&p.City, &p.State, &p.Country, &p.IsTeamLeader, &p.CreatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(skillsRaw, &p.PrimarySkills)
		r.Participants = append(r.Participants, p)
	}

	// Load Payments + latest/all normalized payment_refunds
	pRows, err := s.pool.Query(ctx, `
		SELECT p.id, p.registration_id, p.order_id, COALESCE(p.transaction_id, ''), p.amount, p.currency,
		       p.provider, COALESCE(p.payment_stage, 'INITIAL'), p.payment_status, COALESCE(p.provider_reference, ''), COALESCE(p.provider_session_id, ''),
		       COALESCE(p.failure_reason, ''),
		       COALESCE((SELECT pr.refund_id FROM payment_refunds pr WHERE pr.payment_id = p.id ORDER BY pr.created_at DESC LIMIT 1), ''),
		       COALESCE((SELECT SUM(pr.amount) FROM payment_refunds pr WHERE pr.payment_id = p.id AND pr.refund_status IN ('PENDING', 'SUCCESS')), 0),
		       (SELECT MAX(pr.refunded_at) FROM payment_refunds pr WHERE pr.payment_id = p.id AND pr.refund_status = 'SUCCESS'),
		       p.verified_at, p.created_at, p.updated_at
		FROM payments p
		WHERE p.registration_id = $1
		ORDER BY p.created_at DESC
	`, regID)
	if err == nil {
		defer pRows.Close()
		for pRows.Next() {
			var pay models.Payment
			if err := pRows.Scan(
				&pay.ID, &pay.RegistrationID, &pay.OrderID, &pay.TransactionID, &pay.Amount, &pay.Currency,
				&pay.Provider, &pay.PaymentStage, &pay.PaymentStatus, &pay.ProviderReference, &pay.ProviderSessionID,
				&pay.FailureReason, &pay.RefundID, &pay.RefundAmount, &pay.RefundedAt, &pay.VerifiedAt, &pay.CreatedAt, &pay.UpdatedAt,
			); err == nil {
				r.Payments = append(r.Payments, pay)
			}
		}
	}

	return &r, nil
}

// GetParticipantRegistrations returns all registrations where the authenticated email is the leader or a team member,
// batch-loading teams, participants, and payments in O(1) queries to prevent N+1 round-trips.
func (s *RegistrationService) GetParticipantRegistrations(ctx context.Context, email string) ([]models.Registration, error) {
	_, _ = s.ExpireOverduePaymentWindowsThrottled(ctx)
	rows, err := s.pool.Query(ctx, `
		SELECT r.id, r.registration_code, r.event_id, r.challenge_id,
		       c.slug, c.title, c.sector,
		       r.registration_type, r.team_size, r.team_id, COALESCE(r.team_name, ''),
		       r.team_leader_user_id, r.team_leader_email,
		       r.total_amount, r.gst_rate_percent, r.initial_base_fee_inr, r.initial_gst_inr, r.initial_fee_inr,
		       r.selection_base_fee_inr, r.selection_gst_inr, r.selection_fee_inr,
		       r.initial_paid_amount, r.selection_paid_amount, r.selection_status,
		       r.currency, r.registration_status, r.payment_status,
		       COALESCE(rr.payment_readiness, 'SELF_OR_TEAM'), COALESCE(rr.fee_commitment_accepted, FALSE), COALESCE(rr.intent_score, 0),
		       COALESCE(rr.willing_to_pay, 'PENDING'), COALESCE(rr.willingness_note, ''), rr.willingness_requested_at, rr.willingness_responded_at,
		       COALESCE(rr.payment_unlocked, FALSE), rr.payment_unlocked_at, rr.payment_due_at, COALESCE(rr.admin_decision_note, ''),
		       COALESCE(rc.consent_accurate, FALSE), COALESCE(rc.consent_rules, FALSE), COALESCE(rc.consent_terms, FALSE), COALESCE(rc.consent_privacy, FALSE),
		       COALESCE(rc.consent_version, ''), rc.consent_accepted_at, r.confirmed_at, r.created_at, r.updated_at,
		       COALESCE(rp.solution_approach, '')
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
		LEFT JOIN registration_reviews rr ON rr.registration_id = r.id
		LEFT JOIN registration_consents rc ON rc.registration_id = r.id
		LEFT JOIN registration_proposals rp ON rp.registration_id = r.id
		WHERE LOWER(r.team_leader_email) = LOWER($1)
		   OR EXISTS (SELECT 1 FROM participants p WHERE p.registration_id = r.id AND LOWER(p.email) = LOWER($1))
		ORDER BY r.created_at DESC
	`, email)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	regs := make([]models.Registration, 0)
	regIndex := make(map[uuid.UUID]int)
	regIDs := make([]uuid.UUID, 0)
	teamIDs := make([]uuid.UUID, 0)
	teamToRegIdx := make(map[uuid.UUID][]int)
	regProposals := make(map[uuid.UUID]string)

	for rows.Next() {
		var r models.Registration
		var proposalText string
		if err := rows.Scan(
			&r.ID, &r.RegistrationCode, &r.EventID, &r.ChallengeID,
			&r.ChallengeSlug, &r.ChallengeTitle, &r.ChallengeSector,
			&r.RegistrationType, &r.TeamSize, &r.TeamID, &r.TeamName,
			&r.TeamLeaderUserID, &r.TeamLeaderEmail,
			&r.TotalAmount, &r.GSTRatePercent, &r.InitialBaseFeeINR, &r.InitialGSTINR, &r.InitialFeeINR,
			&r.SelectionBaseFeeINR, &r.SelectionGSTINR, &r.SelectionFeeINR,
			&r.InitialPaidAmount, &r.SelectionPaidAmount, &r.SelectionStatus,
			&r.Currency, &r.RegistrationStatus, &r.PaymentStatus,
			&r.PaymentReadiness, &r.FeeCommitmentAccepted, &r.IntentScore,
			&r.WillingToPay, &r.WillingnessNote, &r.WillingnessRequestedAt, &r.WillingnessRespondedAt,
			&r.PaymentUnlocked, &r.PaymentUnlockedAt, &r.PaymentDueAt, &r.AdminDecisionNote,
			&r.ConsentAccurate, &r.ConsentRules, &r.ConsentTerms, &r.ConsentPrivacy,
			&r.ConsentVersion, &r.ConsentAcceptedAt, &r.ConfirmedAt, &r.CreatedAt, &r.UpdatedAt,
			&proposalText,
		); err != nil {
			return nil, err
		}
		idx := len(regs)
		regs = append(regs, r)
		regIndex[r.ID] = idx
		regIDs = append(regIDs, r.ID)
		regProposals[r.ID] = proposalText
		if r.TeamID != nil {
			if _, seen := teamToRegIdx[*r.TeamID]; !seen {
				teamIDs = append(teamIDs, *r.TeamID)
			}
			teamToRegIdx[*r.TeamID] = append(teamToRegIdx[*r.TeamID], idx)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(regs) == 0 {
		return regs, nil
	}

	if len(teamIDs) > 0 {
		tRows, err := s.pool.Query(ctx, `
			SELECT id, event_id, name, primary_languages, technical_skills, tech_stack,
			       COALESCE(github_url, ''), COALESCE(linkedin_url, ''), created_at
			FROM teams WHERE id = ANY($1::uuid[])
		`, teamIDs)
		if err == nil {
			defer tRows.Close()
			for tRows.Next() {
				var t models.Team
				if err := tRows.Scan(&t.ID, &t.EventID, &t.Name, &t.PrimaryLanguages, &t.TechnicalSkills, &t.TechStack,
					&t.GitHubURL, &t.LinkedInURL, &t.CreatedAt); err == nil {
					for _, idx := range teamToRegIdx[t.ID] {
						tCopy := t
						tCopy.TechnicalInterests = regProposals[regs[idx].ID]
						regs[idx].Team = &tCopy
					}
				}
			}
		}
	}

	pRows, err := s.pool.Query(ctx, `
		SELECT p.id, p.registration_id, p.user_id, p.full_name, p.email, p.phone, p.participant_category,
		       COALESCE(pa.college_name, ''), COALESCE(pa.degree, ''), COALESCE(pa.branch, ''), COALESCE(pa.current_year_of_study, ''), pa.graduation_year,
		       COALESCE(pa.college_city, ''), COALESCE(pa.college_state, ''),
		       COALESCE(pp.organisation, ''), COALESCE(pp.designation, ''), pp.experience_years, COALESCE(pp.industry_domain, ''),
		       COALESCE(pp.current_occupation, ''), p.primary_skills, COALESCE(p.technical_background, ''),
		       COALESCE(p.portfolio_url, ''), COALESCE(p.github_url, ''), COALESCE(p.linkedin_url, ''),
		       p.city, p.state, p.country, p.is_team_leader, p.created_at
		FROM participants p
		LEFT JOIN participant_academic_profiles pa ON pa.participant_id = p.id
		LEFT JOIN participant_professional_profiles pp ON pp.participant_id = p.id
		WHERE p.registration_id = ANY($1::uuid[])
		ORDER BY p.is_team_leader DESC, p.created_at ASC
	`, regIDs)
	if err == nil {
		defer pRows.Close()
		for pRows.Next() {
			var p models.Participant
			var skillsRaw []byte
			if err := pRows.Scan(
				&p.ID, &p.RegistrationID, &p.UserID, &p.FullName, &p.Email, &p.Phone, &p.ParticipantCategory,
				&p.CollegeName, &p.Degree, &p.Branch, &p.CurrentYearOfStudy, &p.GraduationYear,
				&p.CollegeCity, &p.CollegeState,
				&p.Organisation, &p.Designation, &p.ExperienceYears, &p.IndustryDomain,
				&p.CurrentOccupation, &skillsRaw, &p.TechnicalBackground,
				&p.PortfolioURL, &p.GitHubURL, &p.LinkedInURL,
				&p.City, &p.State, &p.Country, &p.IsTeamLeader, &p.CreatedAt,
			); err == nil {
				_ = json.Unmarshal(skillsRaw, &p.PrimarySkills)
				if idx, ok := regIndex[p.RegistrationID]; ok {
					regs[idx].Participants = append(regs[idx].Participants, p)
				}
			}
		}
	}

	payRows, err := s.pool.Query(ctx, `
		SELECT p.id, p.registration_id, p.order_id, COALESCE(p.transaction_id, ''), p.amount, p.currency,
		       p.provider, COALESCE(p.payment_stage, 'INITIAL'), p.payment_status, COALESCE(p.provider_reference, ''), COALESCE(p.provider_session_id, ''),
		       COALESCE(p.failure_reason, ''),
		       COALESCE((SELECT pr.refund_id FROM payment_refunds pr WHERE pr.payment_id = p.id ORDER BY pr.created_at DESC LIMIT 1), ''),
		       COALESCE((SELECT SUM(pr.amount) FROM payment_refunds pr WHERE pr.payment_id = p.id AND pr.refund_status IN ('PENDING', 'SUCCESS')), 0),
		       (SELECT MAX(pr.refunded_at) FROM payment_refunds pr WHERE pr.payment_id = p.id AND pr.refund_status = 'SUCCESS'),
		       p.verified_at, p.created_at, p.updated_at
		FROM payments p
		WHERE p.registration_id = ANY($1::uuid[])
		ORDER BY p.created_at DESC
	`, regIDs)
	if err == nil {
		defer payRows.Close()
		for payRows.Next() {
			var pay models.Payment
			if err := payRows.Scan(
				&pay.ID, &pay.RegistrationID, &pay.OrderID, &pay.TransactionID, &pay.Amount, &pay.Currency,
				&pay.Provider, &pay.PaymentStage, &pay.PaymentStatus, &pay.ProviderReference, &pay.ProviderSessionID,
				&pay.FailureReason, &pay.RefundID, &pay.RefundAmount, &pay.RefundedAt, &pay.VerifiedAt, &pay.CreatedAt, &pay.UpdatedAt,
			); err == nil {
				if idx, ok := regIndex[pay.RegistrationID]; ok {
					regs[idx].Payments = append(regs[idx].Payments, pay)
				}
			}
		}
	}

	return regs, nil
}

func (s *RegistrationService) IsEmailInRegistration(ctx context.Context, regID uuid.UUID, email string) (bool, bool, error) {
	var isLeader, isMember bool
	err := s.pool.QueryRow(ctx, `
		SELECT
			EXISTS(SELECT 1 FROM registrations WHERE id = $1 AND LOWER(team_leader_email) = LOWER($2)),
			EXISTS(SELECT 1 FROM participants WHERE registration_id = $1 AND LOWER(email) = LOWER($2))
	`, regID, email).Scan(&isLeader, &isMember)
	return isLeader, isMember, err
}

// RespondWillingness lets the team leader confirm whether they are willing to pay the tier fee once unlocked.
func (s *RegistrationService) RespondWillingness(ctx context.Context, regID uuid.UUID, callerEmail, willing, note, ip, ua string) (*models.Registration, error) {
	normWilling := strings.ToUpper(strings.TrimSpace(willing))
	if normWilling != "YES" && normWilling != "NO" {
		return nil, &ValidationError{Fields: map[string]string{"willing_to_pay": "Must be YES or NO."}}
	}
	trimmedNote := strings.TrimSpace(note)
	if len(trimmedNote) > 500 {
		return nil, &ValidationError{Fields: map[string]string{"note": "Note must be 500 characters or fewer."}}
	}

	var leaderEmail, status string
	err := s.pool.QueryRow(ctx, `
		SELECT team_leader_email, registration_status FROM registrations WHERE id = $1
	`, regID).Scan(&leaderEmail, &status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRegistrationNotFound
		}
		return nil, err
	}
	if !strings.EqualFold(leaderEmail, callerEmail) {
		return nil, ErrPaymentForbidden
	}
	if status == "CONFIRMED" || status == "REJECTED" {
		return nil, errors.New("cannot update willingness after confirmation or rejection")
	}

	_, err = s.pool.Exec(ctx, `
		INSERT INTO registration_reviews (
			registration_id, willing_to_pay, willingness_note, willingness_responded_at
		) VALUES ($1, $2, NULLIF($3, ''), NOW())
		ON CONFLICT (registration_id) DO UPDATE SET
			willing_to_pay = EXCLUDED.willing_to_pay,
			willingness_note = EXCLUDED.willingness_note,
			willingness_responded_at = NOW(),
			updated_at = NOW()
	`, regID, normWilling, trimmedNote)
	if err != nil {
		return nil, err
	}

	s.audit.Log(ctx, "user", nil, callerEmail, "participant_willingness_updated", "registration", regID.String(), map[string]string{
		"willing_to_pay": normWilling,
		"note":           trimmedNote,
	}, ip, ua)
	reg, gErr := s.GetRegistrationByID(ctx, regID)
	realtime.Publish(ctx, s.cache, realtime.ChannelAdmin, "registrations_updated", map[string]interface{}{"registration_id": regID.String()})
	if reg != nil {
		for _, p := range reg.Participants {
			realtime.Publish(ctx, s.cache, realtime.UserChannel(p.Email), "registration_updated", map[string]interface{}{"registration_id": regID.String()})
		}
	} else {
		realtime.Publish(ctx, s.cache, realtime.UserChannel(callerEmail), "registration_updated", map[string]interface{}{"registration_id": regID.String()})
	}
	return reg, gErr
}

// ExpireOverduePaymentWindowsThrottled avoids running a write sweep on every 15s-30s dashboard poll.
func (s *RegistrationService) ExpireOverduePaymentWindowsThrottled(ctx context.Context) (int, error) {
	now := time.Now().Unix()
	prev := s.lastExpirySweep.Load()
	if now-prev < 60 {
		return 0, nil
	}
	if !s.lastExpirySweep.CompareAndSwap(prev, now) {
		return 0, nil
	}
	return s.ExpireOverduePaymentWindows(ctx)
}

// ExpireOverduePaymentWindows transitions overdue PAYMENT_ELIGIBLE registrations to PAYMENT_EXPIRED.
func (s *RegistrationService) ExpireOverduePaymentWindows(ctx context.Context) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		UPDATE registrations r SET
			registration_status = 'PAYMENT_EXPIRED',
			updated_at = NOW()
		FROM registration_reviews rr
		WHERE rr.registration_id = r.id
		  AND r.registration_status = 'PAYMENT_ELIGIBLE'
		  AND rr.payment_due_at IS NOT NULL
		  AND rr.payment_due_at < NOW()
		  AND r.payment_status <> 'SUCCESS'
		RETURNING r.id, r.team_leader_email,
		          COALESCE((SELECT p.full_name FROM participants p WHERE p.registration_id = r.id AND p.is_team_leader = TRUE LIMIT 1), r.team_leader_email),
		          r.registration_type, r.registration_code
	`)
	if err != nil {
		return 0, err
	}

	type expiredItem struct {
		id                                 uuid.UUID
		email, fullName, regType, code     string
	}
	var expired []expiredItem
	for rows.Next() {
		var it expiredItem
		if scanErr := rows.Scan(&it.id, &it.email, &it.fullName, &it.regType, &it.code); scanErr == nil {
			expired = append(expired, it)
		}
	}
	rows.Close()

	for _, it := range expired {
		_, _ = tx.Exec(ctx, `
			UPDATE registration_reviews SET payment_unlocked = FALSE, updated_at = NOW() WHERE registration_id = $1
		`, it.id)
		_, _ = tx.Exec(ctx, `
			INSERT INTO registration_status_history (registration_id, from_status, to_status, changed_by_type, reason)
			VALUES ($1, 'PAYMENT_ELIGIBLE', 'PAYMENT_EXPIRED', 'system', 'Payment window deadline expired')
		`, it.id)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}

	for _, it := range expired {
		if s.notif != nil {
			_ = s.notif.SendTemplate(ctx, it.email, it.fullName, notifications.TplPaymentExpired, map[string]string{
				"registration_code": it.code,
				"registration_type": it.regType,
				"reason":            "Your payment window deadline passed before payment was completed.",
			})
		}
		s.audit.Log(ctx, "system", nil, "system", "registration_payment_expired", "registration", it.id.String(), map[string]string{"code": it.code}, "", "")
	}
	return len(expired), nil
}
