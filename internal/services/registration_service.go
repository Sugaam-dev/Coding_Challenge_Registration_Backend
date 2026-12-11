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
	"github.com/pmrg/code-for-society/backend/internal/models"
	"github.com/pmrg/code-for-society/backend/internal/notifications"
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

type RegistrationService struct {
	pool            *pgxpool.Pool
	cfg             *config.Config
	eventSvc        *EventService
	notif           *notifications.Service
	audit           *AuditService
	logger          *slog.Logger
	lastExpirySweep atomic.Int64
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
		ON CONFLICT (event_id, LOWER(email)) WHERE status = 'ACTIVE'
		DO UPDATE SET
			user_id = EXCLUDED.user_id,
			current_step = EXCLUDED.current_step,
			registration_type = COALESCE(EXCLUDED.registration_type, registration_drafts.registration_type),
			challenge_id = COALESCE(EXCLUDED.challenge_id, registration_drafts.challenge_id),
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

func (s *RegistrationService) GetActiveDraft(ctx context.Context, email string) (*models.RegistrationDraft, error) {
	ev, err := s.eventSvc.GetPrimaryEvent(ctx)
	if err != nil {
		return nil, err
	}

	// Expire stale drafts lazily as well.
	_, _ = s.pool.Exec(ctx, `UPDATE registration_drafts SET status = 'EXPIRED', updated_at = NOW() WHERE status = 'ACTIVE' AND expires_at <= NOW()`)

	var draft models.RegistrationDraft
	err = s.pool.QueryRow(ctx, `
		SELECT id, draft_token, user_id, email, event_id, current_step, registration_type, challenge_id, payload_json, linked_registration_id, status, expires_at, created_at, updated_at
		FROM registration_drafts
		WHERE event_id = $1 AND LOWER(email) = LOWER($2) AND status = 'ACTIVE' AND expires_at > NOW()
		LIMIT 1
	`, ev.ID, email).Scan(
		&draft.ID, &draft.DraftToken, &draft.UserID, &draft.Email, &draft.EventID,
		&draft.CurrentStep, &draft.RegistrationType, &draft.ChallengeID, &draft.Payload,
		&draft.LinkedRegistrationID, &draft.Status, &draft.ExpiresAt, &draft.CreatedAt, &draft.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrDraftNotFound
		}
		return nil, err
	}
	return &draft, nil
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

	// Check if leader already has a registration for this event
	var existingID uuid.UUID
	var existingStatus string
	var existingTeamID *uuid.UUID
	err = tx.QueryRow(ctx, `
		SELECT id, registration_status, team_id
		FROM registrations
		WHERE event_id = $1 AND LOWER(team_leader_email) = $2
		  AND registration_status IN ('DRAFT', 'UNDER_REVIEW', 'PAYMENT_ELIGIBLE', 'PENDING_PAYMENT', 'PAYMENT_PROCESSING', 'CONFIRMED')
		ORDER BY created_at DESC
		LIMIT 1
		FOR UPDATE
	`, ev.ID, normLeaderEmail).Scan(&existingID, &existingStatus, &existingTeamID)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}

	if err == nil {
		if existingStatus == "CONFIRMED" || existingStatus == "UNDER_REVIEW" || existingStatus == "PAYMENT_ELIGIBLE" {
			return nil, ErrDuplicateRegistration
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

	langsJSON, _ := json.Marshal(in.TeamInfo.PrimaryLanguages)
	skillsJSON, _ := json.Marshal(in.TeamInfo.TechnicalSkills)
	stackJSON, _ := json.Marshal(in.TeamInfo.TechStack)
	teamName := strings.TrimSpace(in.TeamInfo.TeamName)
	if teamName == "" && in.RegistrationType == "solo" {
		teamName = strings.TrimSpace(in.Participants[0].FullName)
	}

	var teamID uuid.UUID
	if existingTeamID != nil {
		teamID = *existingTeamID
		_, err = tx.Exec(ctx, `
			UPDATE teams SET
				name = $2, primary_languages = $3, technical_skills = $4, tech_stack = $5,
				github_url = $6, linkedin_url = $7, technical_interests = $8, updated_at = NOW()
			WHERE id = $1
		`, teamID, teamName, string(langsJSON), string(skillsJSON), string(stackJSON),
			strings.TrimSpace(in.TeamInfo.GitHubURL), strings.TrimSpace(in.TeamInfo.LinkedInURL), strings.TrimSpace(in.TeamInfo.TechnicalInterests))
		if err != nil {
			return nil, err
		}
	} else {
		err = tx.QueryRow(ctx, `
			INSERT INTO teams (event_id, name, primary_languages, technical_skills, tech_stack, github_url, linkedin_url, technical_interests)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			RETURNING id
		`, ev.ID, teamName, string(langsJSON), string(skillsJSON), string(stackJSON),
			strings.TrimSpace(in.TeamInfo.GitHubURL), strings.TrimSpace(in.TeamInfo.LinkedInURL), strings.TrimSpace(in.TeamInfo.TechnicalInterests)).Scan(&teamID)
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
				total_amount = $7, gst_rate_percent = $24,
				initial_base_fee_inr = $25, initial_gst_inr = $26, initial_fee_inr = $8,
				selection_base_fee_inr = $27, selection_gst_inr = $28, selection_fee_inr = $9,
				registration_status = $10, payment_status = $11, confirmed_at = COALESCE($12, confirmed_at),
				payment_readiness = $13, fee_commitment_accepted = $14, intent_score = $15,
				payment_unlocked = $16, willing_to_pay = $17,
				consent_accurate = $18, consent_rules = $19, consent_terms = $20, consent_privacy = $21,
				consent_version = $22, consent_accepted_at = $23, updated_at = NOW()
			WHERE id = $1
			RETURNING registration_code
		`, regID, ch.ID, in.RegistrationType, teamSize, teamID, teamName, totalAmount, initialFee, selectionFee,
			initRegStatus, initPayStatus, confirmedAt,
			readiness, in.FeeCommitmentAccepted, intentScore, paymentUnlocked, willingToPay,
			in.ConsentAccurate, in.ConsentRules, in.ConsentTerms, in.ConsentPrivacy,
			ev.TermsVersion, now, gstRate, initBase, initGST, selBase, selGST).Scan(&regCode)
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
				currency, registration_status, payment_status, confirmed_at,
				payment_readiness, fee_commitment_accepted, intent_score, payment_unlocked, willing_to_pay,
				consent_accurate, consent_rules, consent_terms, consent_privacy,
				consent_version, consent_accepted_at
			) VALUES (
				$1, $2, $3, $4, $5, $6, $7, $8, $9,
				$10, $27, $28, $29, $11, $30, $31, $12,
				'INR', $13, $14, $15,
				$16, $17, $18, $19, $20,
				$21, $22, $23, $24, $25, $26
			)
			RETURNING id
		`, regCode, ev.ID, ch.ID, in.RegistrationType, teamSize,
			teamID, teamName, leaderUserID, normLeaderEmail, totalAmount, initialFee, selectionFee,
			initRegStatus, initPayStatus, confirmedAt,
			readiness, in.FeeCommitmentAccepted, intentScore, paymentUnlocked, willingToPay,
			in.ConsentAccurate, in.ConsentRules, in.ConsentTerms, in.ConsentPrivacy,
			ev.TermsVersion, now, gstRate, initBase, initGST, selBase, selGST).Scan(&regID)
		if err != nil {
			return nil, err
		}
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
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO participants (
				registration_id, user_id, full_name, email, phone, participant_category,
				college_name, degree, branch, current_year_of_study, graduation_year, college_city, college_state,
				organisation, designation, experience_years, industry_domain, current_occupation,
				primary_skills, technical_background, portfolio_url, github_url, linkedin_url,
				city, state, country, is_team_leader
			) VALUES (
				$1, $2, $3, $4, $5, $6,
				$7, $8, $9, $10, $11, $12, $13,
				$14, $15, $16, $17, $18,
				$19, $20, $21, $22, $23,
				$24, $25, $26, $27
			)
		`, regID, uid, strings.TrimSpace(p.FullName), normEmail, strings.TrimSpace(p.Phone), p.ParticipantCategory,
			strings.TrimSpace(p.CollegeName), strings.TrimSpace(p.Degree), strings.TrimSpace(p.Branch),
			strings.TrimSpace(p.CurrentYearOfStudy), p.GraduationYear, strings.TrimSpace(p.CollegeCity), strings.TrimSpace(p.CollegeState),
			strings.TrimSpace(p.Organisation), strings.TrimSpace(p.Designation), p.ExperienceYears,
			strings.TrimSpace(p.IndustryDomain), strings.TrimSpace(p.CurrentOccupation),
			string(skills), strings.TrimSpace(p.TechnicalBackground),
			strings.TrimSpace(p.PortfolioURL), strings.TrimSpace(p.GitHubURL), strings.TrimSpace(p.LinkedInURL),
			strings.TrimSpace(p.City), strings.TrimSpace(p.State), strings.TrimSpace(p.Country), p.IsTeamLeader)
		if err != nil {
			return nil, err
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

	// Link active draft if present
	_, _ = tx.Exec(ctx, `
		UPDATE registration_drafts
		SET linked_registration_id = $1, updated_at = NOW()
		WHERE event_id = $2 AND LOWER(email) = $3 AND status = 'ACTIVE'
	`, regID, ev.ID, normLeaderEmail)

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	if initRegStatus == "UNDER_REVIEW" && s.notif != nil {
		for _, p := range in.Participants {
			_ = s.notif.SendTemplate(ctx, p.Email, p.FullName, notifications.TplApplicationSubmitted, map[string]string{
				"registration_code": regCode,
				"challenge":         ch.Title,
				"initial_fee":       fmt.Sprintf("%d", initialFee),
			})
		}
	}

	s.audit.Log(ctx, "user", &leaderUserID, normLeaderEmail, "registration_submitted", "registration", regID.String(), map[string]interface{}{
		"registration_code": regCode,
		"type":              in.RegistrationType,
		"status":            initRegStatus,
		"intent_score":      intentScore,
		"amount":            totalAmount,
	}, ip, ua)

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
	err := s.pool.QueryRow(ctx, `
		SELECT r.id, r.registration_code, r.event_id, r.challenge_id, c.slug, c.title, c.sector,
		       r.registration_type, r.team_size, r.team_id, COALESCE(r.team_name, ''),
		       r.team_leader_user_id, r.team_leader_email, r.total_amount,
		       r.gst_rate_percent, r.initial_base_fee_inr, r.initial_gst_inr, r.initial_fee_inr,
		       r.selection_base_fee_inr, r.selection_gst_inr, r.selection_fee_inr,
		       r.initial_paid_amount, r.selection_paid_amount, r.selection_status,
		       r.currency, r.registration_status, r.payment_status,
		       r.payment_readiness, r.fee_commitment_accepted, r.intent_score,
		       r.willing_to_pay, COALESCE(r.willingness_note, ''), r.willingness_requested_at, r.willingness_responded_at,
		       r.payment_unlocked, r.payment_unlocked_at, r.payment_due_at, COALESCE(r.admin_decision_note, ''),
		       r.consent_accurate, r.consent_rules, r.consent_terms, r.consent_privacy,
		       COALESCE(r.consent_version, ''), r.consent_accepted_at, r.confirmed_at, r.created_at, r.updated_at
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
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
			       COALESCE(github_url, ''), COALESCE(linkedin_url, ''), COALESCE(technical_interests, ''), created_at
			FROM teams WHERE id = $1
		`, *r.TeamID).Scan(&t.ID, &t.EventID, &t.Name, &t.PrimaryLanguages, &t.TechnicalSkills, &t.TechStack,
			&t.GitHubURL, &t.LinkedInURL, &t.TechnicalInterests, &t.CreatedAt)
		if err == nil {
			r.Team = &t
		}
	}

	// Load Participants
	rows, err := s.pool.Query(ctx, `
		SELECT id, registration_id, user_id, full_name, email, phone, participant_category,
		       COALESCE(college_name, ''), COALESCE(degree, ''), COALESCE(branch, ''), COALESCE(current_year_of_study, ''), graduation_year,
		       COALESCE(college_city, ''), COALESCE(college_state, ''),
		       COALESCE(organisation, ''), COALESCE(designation, ''), experience_years, COALESCE(industry_domain, ''),
		       COALESCE(current_occupation, ''), primary_skills, COALESCE(technical_background, ''),
		       COALESCE(portfolio_url, ''), COALESCE(github_url, ''), COALESCE(linkedin_url, ''),
		       city, state, country, is_team_leader, created_at
		FROM participants
		WHERE registration_id = $1
		ORDER BY is_team_leader DESC, created_at ASC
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

	// Load Payments
	pRows, err := s.pool.Query(ctx, `
		SELECT id, registration_id, order_id, COALESCE(transaction_id, ''), amount, currency,
		       provider, COALESCE(payment_stage, 'INITIAL'), payment_status, COALESCE(provider_reference, ''), COALESCE(provider_session_id, ''),
		       COALESCE(failure_reason, ''), verified_at, created_at, updated_at
		FROM payments
		WHERE registration_id = $1
		ORDER BY created_at DESC
	`, regID)
	if err == nil {
		defer pRows.Close()
		for pRows.Next() {
			var pay models.Payment
			if err := pRows.Scan(
				&pay.ID, &pay.RegistrationID, &pay.OrderID, &pay.TransactionID, &pay.Amount, &pay.Currency,
				&pay.Provider, &pay.PaymentStage, &pay.PaymentStatus, &pay.ProviderReference, &pay.ProviderSessionID,
				&pay.FailureReason, &pay.VerifiedAt, &pay.CreatedAt, &pay.UpdatedAt,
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
		       r.payment_readiness, r.fee_commitment_accepted, r.intent_score,
		       r.willing_to_pay, COALESCE(r.willingness_note, ''), r.willingness_requested_at, r.willingness_responded_at,
		       r.payment_unlocked, r.payment_unlocked_at, r.payment_due_at, COALESCE(r.admin_decision_note, ''),
		       r.consent_accurate, r.consent_rules, r.consent_terms, r.consent_privacy,
		       COALESCE(r.consent_version, ''), r.consent_accepted_at, r.confirmed_at, r.created_at, r.updated_at
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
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

	for rows.Next() {
		var r models.Registration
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
		); err != nil {
			return nil, err
		}
		idx := len(regs)
		regs = append(regs, r)
		regIndex[r.ID] = idx
		regIDs = append(regIDs, r.ID)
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
			       COALESCE(github_url, ''), COALESCE(linkedin_url, ''), COALESCE(technical_interests, ''), created_at
			FROM teams WHERE id = ANY($1::uuid[])
		`, teamIDs)
		if err == nil {
			defer tRows.Close()
			for tRows.Next() {
				var t models.Team
				if err := tRows.Scan(&t.ID, &t.EventID, &t.Name, &t.PrimaryLanguages, &t.TechnicalSkills, &t.TechStack,
					&t.GitHubURL, &t.LinkedInURL, &t.TechnicalInterests, &t.CreatedAt); err == nil {
					for _, idx := range teamToRegIdx[t.ID] {
						tCopy := t
						regs[idx].Team = &tCopy
					}
				}
			}
		}
	}

	pRows, err := s.pool.Query(ctx, `
		SELECT id, registration_id, user_id, full_name, email, phone, participant_category,
		       COALESCE(college_name, ''), COALESCE(degree, ''), COALESCE(branch, ''), COALESCE(current_year_of_study, ''), graduation_year,
		       COALESCE(college_city, ''), COALESCE(college_state, ''),
		       COALESCE(organisation, ''), COALESCE(designation, ''), experience_years, COALESCE(industry_domain, ''),
		       COALESCE(current_occupation, ''), primary_skills, COALESCE(technical_background, ''),
		       COALESCE(portfolio_url, ''), COALESCE(github_url, ''), COALESCE(linkedin_url, ''),
		       city, state, country, is_team_leader, created_at
		FROM participants
		WHERE registration_id = ANY($1::uuid[])
		ORDER BY is_team_leader DESC, created_at ASC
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
		SELECT id, registration_id, order_id, COALESCE(transaction_id, ''), amount, currency,
		       provider, COALESCE(payment_stage, 'INITIAL'), payment_status, COALESCE(provider_reference, ''), COALESCE(provider_session_id, ''),
		       COALESCE(failure_reason, ''), verified_at, created_at, updated_at
		FROM payments
		WHERE registration_id = ANY($1::uuid[])
		ORDER BY created_at DESC
	`, regIDs)
	if err == nil {
		defer payRows.Close()
		for payRows.Next() {
			var pay models.Payment
			if err := payRows.Scan(
				&pay.ID, &pay.RegistrationID, &pay.OrderID, &pay.TransactionID, &pay.Amount, &pay.Currency,
				&pay.Provider, &pay.PaymentStage, &pay.PaymentStatus, &pay.ProviderReference, &pay.ProviderSessionID,
				&pay.FailureReason, &pay.VerifiedAt, &pay.CreatedAt, &pay.UpdatedAt,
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
		UPDATE registrations SET
			willing_to_pay = $2,
			willingness_note = NULLIF($3, ''),
			willingness_responded_at = NOW(),
			updated_at = NOW()
		WHERE id = $1
	`, regID, normWilling, trimmedNote)
	if err != nil {
		return nil, err
	}

	s.audit.Log(ctx, "user", nil, callerEmail, "participant_willingness_updated", "registration", regID.String(), map[string]string{
		"willing_to_pay": normWilling,
		"note":           trimmedNote,
	}, ip, ua)
	return s.GetRegistrationByID(ctx, regID)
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
	rows, err := s.pool.Query(ctx, `
		UPDATE registrations SET
			registration_status = 'PAYMENT_EXPIRED',
			payment_unlocked = FALSE,
			updated_at = NOW()
		WHERE registration_status = 'PAYMENT_ELIGIBLE'
		  AND payment_due_at IS NOT NULL
		  AND payment_due_at < NOW()
		  AND payment_status <> 'SUCCESS'
		RETURNING id, team_leader_email, COALESCE(team_name, ''), registration_code
	`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var rid uuid.UUID
		var email, teamName, code string
		if scanErr := rows.Scan(&rid, &email, &teamName, &code); scanErr == nil {
			count++
			_, _ = s.pool.Exec(ctx, `
				INSERT INTO registration_status_history (registration_id, from_status, to_status, changed_by_type, reason)
				VALUES ($1, 'PAYMENT_ELIGIBLE', 'PAYMENT_EXPIRED', 'system', 'Payment window deadline expired')
			`, rid)
			if s.notif != nil {
				_ = s.notif.SendTemplate(ctx, email, teamName, notifications.TplPaymentExpired, map[string]string{
					"registration_code": code,
					"reason":            "Your payment window deadline passed before payment was completed.",
				})
			}
			s.audit.Log(ctx, "system", nil, "system", "registration_payment_expired", "registration", rid.String(), map[string]string{"code": code}, "", "")
		}
	}
	return count, nil
}
