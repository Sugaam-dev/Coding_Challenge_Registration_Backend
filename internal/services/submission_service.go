package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pmrg/code-for-society/backend/internal/database"
	"github.com/pmrg/code-for-society/backend/internal/models"
	"github.com/pmrg/code-for-society/backend/internal/notifications"
	"github.com/pmrg/code-for-society/backend/internal/realtime"
)

var (
	ErrSubmissionNotFound  = errors.New("submission not found")
	ErrSubmissionLocked    = errors.New("submission is not unlocked for this registration stage")
	ErrSubmissionForbidden = errors.New("you do not have access to submit for this registration")
)

type SubmissionInput struct {
	RoundNumber  int    `json:"round_number"`
	Title        string `json:"title"`
	Summary      string `json:"summary"`
	PitchURL     string `json:"pitch_url"`
	RepoURL      string `json:"repo_url"`
	DemoVideoURL string `json:"demo_video_url"`
	LiveURL      string `json:"live_url"`
	SetupNotes   string `json:"setup_notes"`
	TestResults  string `json:"test_results"`
}

type SubmissionService struct {
	pool   *pgxpool.Pool
	regSvc *RegistrationService
	notif  *notifications.Service
	audit  *AuditService
	cache  database.CacheStore
}

func (s *SubmissionService) SetCache(c database.CacheStore) {
	s.cache = c
}

func NewSubmissionService(pool *pgxpool.Pool, regSvc *RegistrationService, notif *notifications.Service, audit *AuditService) *SubmissionService {
	return &SubmissionService{pool: pool, regSvc: regSvc, notif: notif, audit: audit}
}

func (s *SubmissionService) UpsertParticipantSubmission(ctx context.Context, regID uuid.UUID, callerEmail string, in SubmissionInput) (*models.Submission, error) {
	if in.RoundNumber != 1 && in.RoundNumber != 2 {
		return nil, errors.New("round_number must be 1 or 2")
	}
	title := strings.TrimSpace(in.Title)
	summary := strings.TrimSpace(in.Summary)
	setupNotes := strings.TrimSpace(in.SetupNotes)
	testResults := strings.TrimSpace(in.TestResults)
	titleLen := utf8.RuneCountInString(title)
	summaryLen := utf8.RuneCountInString(summary)
	if titleLen < 3 || titleLen > 200 {
		return nil, errors.New("submission title (3-200 chars) is required")
	}
	if summaryLen < 20 || summaryLen > 5000 {
		return nil, errors.New("submission summary (20-5000 chars) is required")
	}
	if utf8.RuneCountInString(setupNotes) > 5000 {
		return nil, errors.New("setup notes must be 5,000 characters or fewer")
	}
	if utf8.RuneCountInString(testResults) > 5000 {
		return nil, errors.New("test results must be 5,000 characters or fewer")
	}
	if !IsValidHTTPURL(in.PitchURL) || !IsValidHTTPURL(in.RepoURL) || !IsValidHTTPURL(in.DemoVideoURL) || !IsValidHTTPURL(in.LiveURL) {
		return nil, errors.New("all submission URLs must be valid http:// or https:// links")
	}
	if in.RoundNumber == 1 && strings.TrimSpace(in.PitchURL) == "" {
		return nil, errors.New("pitch_url is required for Round 1 submission")
	}
	if in.RoundNumber == 2 && (strings.TrimSpace(in.RepoURL) == "" || strings.TrimSpace(in.DemoVideoURL) == "") {
		return nil, errors.New("repo_url and demo_video_url are required for Round 2 submission")
	}

	isLeader, isMember, err := s.regSvc.IsEmailInRegistration(ctx, regID, callerEmail)
	if err != nil || (!isLeader && !isMember) {
		return nil, ErrSubmissionForbidden
	}

	var regStatus, selStatus, leaderEmail, leaderName, regType, regCode string
	var initFee, selFee, initPaid, selPaid int
	var eventID uuid.UUID
	err = s.pool.QueryRow(ctx, `
		SELECT r.event_id, r.registration_status, r.selection_status, r.team_leader_email,
		       COALESCE((SELECT p.full_name FROM participants p WHERE p.registration_id = r.id AND p.is_team_leader = TRUE LIMIT 1), ''),
		       r.registration_type, r.registration_code,
		       r.initial_fee_inr, r.selection_fee_inr, r.initial_paid_amount, r.selection_paid_amount
		FROM registrations r WHERE r.id = $1
	`, regID).Scan(&eventID, &regStatus, &selStatus, &leaderEmail, &leaderName, &regType, &regCode, &initFee, &selFee, &initPaid, &selPaid)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRegistrationNotFound
		}
		return nil, err
	}

	// Enforce optional Round 1 / Round 2 cutoff if configured in normalized event_timeline_stages.
	tlRows, tlErr := s.pool.Query(ctx, `
		SELECT stage, title, deadline_at
		FROM event_timeline_stages
		WHERE event_id = $1 AND deadline_at <> ''
	`, eventID)
	if tlErr == nil {
		targetKey := fmt.Sprintf("round %d", in.RoundNumber)
		targetAlt := fmt.Sprintf("round_%d", in.RoundNumber)
		var deadlineErr error
		for tlRows.Next() {
			var stStage, stTitle, stDeadline string
			if tlRows.Scan(&stStage, &stTitle, &stDeadline) != nil {
				continue
			}
			combined := strings.ToLower(stStage + " " + stTitle)
			if strings.Contains(combined, targetKey) || strings.Contains(combined, targetAlt) {
				if dl, pErr := time.Parse(time.RFC3339, strings.TrimSpace(stDeadline)); pErr == nil {
					if time.Now().UTC().After(dl) {
						deadlineErr = fmt.Errorf("Round %d submission deadline (%s) has passed", in.RoundNumber, dl.Format("02 Jan 2006 15:04 UTC"))
						break
					}
				}
			}
		}
		tlRows.Close()
		if deadlineErr != nil {
			return nil, deadlineErr
		}
	}

	if in.RoundNumber == 1 {
		if regStatus != "CONFIRMED" && initPaid < initFee {
			return nil, ErrSubmissionLocked
		}
		if selStatus != "" && selStatus != "NONE" {
			return nil, fmt.Errorf("%w: Round 1 submission is locked after Round 1 evaluation", ErrSubmissionLocked)
		}
		var hasR2 bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM submissions WHERE registration_id = $1 AND round_number = 2)`, regID).Scan(&hasR2); err == nil && hasR2 {
			return nil, fmt.Errorf("%w: Round 1 submission is locked after Round 2 begins", ErrSubmissionLocked)
		}
	} else {
		if selStatus == "FINALIST" || selStatus == "WINNER" || selStatus == "NOT_SELECTED" || selStatus == "WAITLISTED" {
			return nil, fmt.Errorf("%w: Round 2 submission is locked after evaluation", ErrSubmissionLocked)
		}
		if selStatus != "SHORTLISTED" {
			return nil, errors.New("Round 2 unlocks only after Round 1 shortlisting")
		}
		if selFee > 0 && selPaid < selFee {
			return nil, errors.New("please complete the remaining selection fee payment to unlock Round 2")
		}
	}

	var existingStatus string
	var existingReviewedAt *time.Time
	var existingScore *int
	exErr := s.pool.QueryRow(ctx, `
		SELECT review_status, reviewed_at, score
		FROM submissions
		WHERE registration_id = $1 AND round_number = $2
	`, regID, in.RoundNumber).Scan(&existingStatus, &existingReviewedAt, &existingScore)
	if exErr == nil {
		if !strings.EqualFold(strings.TrimSpace(existingStatus), "SUBMITTED") || existingReviewedAt != nil || existingScore != nil {
			return nil, fmt.Errorf("%w: Round %d submission is locked because it is already under review or evaluated by judges", ErrSubmissionLocked, in.RoundNumber)
		}
	} else if !errors.Is(exErr, pgx.ErrNoRows) {
		return nil, exErr
	}

	var sub models.Submission
	err = s.pool.QueryRow(ctx, `
		INSERT INTO submissions (
			registration_id, round_number, title, summary, pitch_url, repo_url, demo_video_url, live_url, setup_notes, test_results
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (registration_id, round_number) DO UPDATE SET
			title = EXCLUDED.title,
			summary = EXCLUDED.summary,
			pitch_url = EXCLUDED.pitch_url,
			repo_url = EXCLUDED.repo_url,
			demo_video_url = EXCLUDED.demo_video_url,
			live_url = EXCLUDED.live_url,
			setup_notes = EXCLUDED.setup_notes,
			test_results = EXCLUDED.test_results,
			updated_at = NOW()
		RETURNING id, registration_id, round_number, title, summary, pitch_url, repo_url, demo_video_url, live_url,
		          setup_notes, test_results, review_status, score, reviewer_notes, reviewed_by, reviewed_at, submitted_at, updated_at
	`, regID, in.RoundNumber, title, summary,
		strings.TrimSpace(in.PitchURL), strings.TrimSpace(in.RepoURL),
		strings.TrimSpace(in.DemoVideoURL), strings.TrimSpace(in.LiveURL),
		strings.TrimSpace(in.SetupNotes), strings.TrimSpace(in.TestResults),
	).Scan(
		&sub.ID, &sub.RegistrationID, &sub.RoundNumber, &sub.Title, &sub.Summary,
		&sub.PitchURL, &sub.RepoURL, &sub.DemoVideoURL, &sub.LiveURL,
		&sub.SetupNotes, &sub.TestResults, &sub.ReviewStatus, &sub.Score,
		&sub.ReviewerNotes, &sub.ReviewedBy, &sub.ReviewedAt, &sub.SubmittedAt, &sub.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	type squadRecip struct {
		email string
		name  string
	}
	var squad []squadRecip
	if pRows, pErr := s.pool.Query(ctx, `
		SELECT email, full_name FROM participants WHERE registration_id = $1 ORDER BY is_team_leader DESC, created_at ASC
	`, regID); pErr == nil {
		defer pRows.Close()
		for pRows.Next() {
			var r squadRecip
			if pRows.Scan(&r.email, &r.name) == nil && strings.TrimSpace(r.email) != "" {
				squad = append(squad, r)
			}
		}
	}
	if len(squad) == 0 && leaderEmail != "" {
		squad = append(squad, squadRecip{email: leaderEmail, name: leaderName})
	}
	if s.notif != nil {
		// Email only the actor who submitted (+ Team Leader if different) so repeated R1/R2 saves never spam all 4 teammates.
		submitRecips := make([]squadRecip, 0, 2)
		normCaller := strings.ToLower(strings.TrimSpace(callerEmail))
		normLeader := strings.ToLower(strings.TrimSpace(leaderEmail))
		findName := func(targetEmail, fallback string) string {
			for _, rec := range squad {
				if strings.EqualFold(strings.TrimSpace(rec.email), targetEmail) && strings.TrimSpace(rec.name) != "" {
					return strings.TrimSpace(rec.name)
				}
			}
			if strings.TrimSpace(fallback) != "" {
				return strings.TrimSpace(fallback)
			}
			return "Participant"
		}
		if normCaller != "" {
			submitRecips = append(submitRecips, squadRecip{
				email: normCaller,
				name:  findName(normCaller, leaderName),
			})
		}
		if normLeader != "" && normLeader != normCaller {
			submitRecips = append(submitRecips, squadRecip{
				email: normLeader,
				name:  findName(normLeader, leaderName),
			})
		}
		for _, rec := range submitRecips {
			_ = s.notif.SendTemplate(ctx, rec.email, rec.name, notifications.TplSubmissionReceived, map[string]string{
				"round_number":      fmt.Sprintf("%d", in.RoundNumber),
				"title":             title,
				"registration_code": regCode,
				"registration_type": regType,
			})
		}
		adminPrimaryName := strings.TrimSpace(leaderName)
		if adminPrimaryName == "" {
			adminPrimaryName = "Participant"
		}
		var fallbackAdmins []string
		if s.regSvc != nil && s.regSvc.cfg != nil && s.regSvc.cfg.BootstrapAdminEmail != "" {
			fallbackAdmins = []string{s.regSvc.cfg.BootstrapAdminEmail}
		}
		s.notif.NotifyAdminsByRoles(
			ctx,
			[]string{string(models.RoleSuperAdmin), string(models.RoleEventManager)},
			fallbackAdmins,
			false,
			notifications.TplAdminSubmissionAlert,
			map[string]string{
				"round_number":      fmt.Sprintf("%d", in.RoundNumber),
				"title":             title,
				"registration_code": regCode,
				"leader_name":       adminPrimaryName,
				"leader_email":      leaderEmail,
			},
		)
	}
	realtime.Publish(ctx, s.cache, realtime.ChannelAdmin, "submissions_updated", map[string]interface{}{"registration_id": regID.String(), "round_number": in.RoundNumber})
	for _, rec := range squad {
		realtime.Publish(ctx, s.cache, realtime.UserChannel(rec.email), "submission_updated", map[string]interface{}{"registration_id": regID.String(), "round_number": in.RoundNumber})
	}
	return &sub, nil
}

func (s *SubmissionService) ListByRegistration(ctx context.Context, regID uuid.UUID) ([]models.Submission, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, registration_id, round_number, title, summary, pitch_url, repo_url, demo_video_url, live_url,
		       setup_notes, test_results, review_status, score, reviewer_notes, reviewed_by, reviewed_at, submitted_at, updated_at
		FROM submissions
		WHERE registration_id = $1
		ORDER BY round_number ASC
	`, regID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.Submission
	for rows.Next() {
		var sub models.Submission
		if err := rows.Scan(
			&sub.ID, &sub.RegistrationID, &sub.RoundNumber, &sub.Title, &sub.Summary,
			&sub.PitchURL, &sub.RepoURL, &sub.DemoVideoURL, &sub.LiveURL,
			&sub.SetupNotes, &sub.TestResults, &sub.ReviewStatus, &sub.Score,
			&sub.ReviewerNotes, &sub.ReviewedBy, &sub.ReviewedAt, &sub.SubmittedAt, &sub.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, nil
}

func (s *SubmissionService) ListAdmin(ctx context.Context, roundNumber int, reviewStatus string, page, limit int) ([]models.Submission, int, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 25
	}

	var args []interface{}
	var where []string
	idx := 1
	if roundNumber == 1 || roundNumber == 2 {
		where = append(where, fmt.Sprintf("s.round_number = $%d", idx))
		args = append(args, roundNumber)
		idx++
	}
	if st := strings.ToUpper(strings.TrimSpace(reviewStatus)); st != "" {
		where = append(where, fmt.Sprintf("s.review_status = $%d", idx))
		args = append(args, st)
		idx++
	}
	whereClause := ""
	if len(where) > 0 {
		whereClause = "WHERE " + strings.Join(where, " AND ")
	}

	var total int
	if err := s.pool.QueryRow(ctx, "SELECT COUNT(*) FROM submissions s "+whereClause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * limit
	args = append(args, limit, offset)
	query := fmt.Sprintf(`
		SELECT s.id, s.registration_id, r.registration_code, COALESCE(r.team_name, ''), r.team_leader_email,
		       c.title, c.sector,
		       s.round_number, s.title, s.summary, s.pitch_url, s.repo_url, s.demo_video_url, s.live_url,
		       s.setup_notes, s.test_results, s.review_status, s.score, s.reviewer_notes,
		       s.reviewed_by, s.reviewed_at, s.submitted_at, s.updated_at
		FROM submissions s
		JOIN registrations r ON r.id = s.registration_id
		JOIN challenges c ON c.id = r.challenge_id
		%s
		ORDER BY s.submitted_at DESC
		LIMIT $%d OFFSET $%d
	`, whereClause, idx, idx+1)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var out []models.Submission
	for rows.Next() {
		var sub models.Submission
		if err := rows.Scan(
			&sub.ID, &sub.RegistrationID, &sub.RegistrationCode, &sub.TeamName, &sub.TeamLeaderEmail,
			&sub.ChallengeTitle, &sub.ChallengeSector,
			&sub.RoundNumber, &sub.Title, &sub.Summary, &sub.PitchURL, &sub.RepoURL, &sub.DemoVideoURL, &sub.LiveURL,
			&sub.SetupNotes, &sub.TestResults, &sub.ReviewStatus, &sub.Score, &sub.ReviewerNotes,
			&sub.ReviewedBy, &sub.ReviewedAt, &sub.SubmittedAt, &sub.UpdatedAt,
		); err != nil {
			return nil, 0, err
		}
		out = append(out, sub)
	}
	return out, total, nil
}

func (s *SubmissionService) ReviewAdmin(ctx context.Context, subID, adminID uuid.UUID, adminEmail, reviewStatus string, score *int, notes, ip, ua string) (*models.Submission, error) {
	norm := strings.ToUpper(strings.TrimSpace(reviewStatus))
	allowed := map[string]bool{
		"SUBMITTED": true, "UNDER_REVIEW": true, "SHORTLISTED": true,
		"WAITLISTED": true, "NOT_SELECTED": true, "FINALIST": true, "WINNER": true,
	}
	if !allowed[norm] {
		return nil, errors.New("invalid review_status")
	}
	if score != nil && (*score < 0 || *score > 100) {
		return nil, errors.New("score must be between 0 and 100")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var sub models.Submission
	err = tx.QueryRow(ctx, `
		UPDATE submissions SET
			review_status = $2,
			score = COALESCE($3, score),
			reviewer_notes = $4,
			reviewed_by = $5,
			reviewed_at = NOW(),
			updated_at = NOW()
		WHERE id = $1
		RETURNING id, registration_id, round_number, title, summary, pitch_url, repo_url, demo_video_url, live_url,
		          setup_notes, test_results, review_status, score, reviewer_notes, reviewed_by, reviewed_at, submitted_at, updated_at
	`, subID, norm, score, strings.TrimSpace(notes), adminID).Scan(
		&sub.ID, &sub.RegistrationID, &sub.RoundNumber, &sub.Title, &sub.Summary,
		&sub.PitchURL, &sub.RepoURL, &sub.DemoVideoURL, &sub.LiveURL,
		&sub.SetupNotes, &sub.TestResults, &sub.ReviewStatus, &sub.Score,
		&sub.ReviewerNotes, &sub.ReviewedBy, &sub.ReviewedAt, &sub.SubmittedAt, &sub.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSubmissionNotFound
		}
		return nil, err
	}

	if norm == "SHORTLISTED" || norm == "WAITLISTED" || norm == "NOT_SELECTED" || norm == "FINALIST" || norm == "WINNER" {
		if _, err := tx.Exec(ctx, `
			UPDATE registrations SET selection_status = $2, updated_at = NOW() WHERE id = $1
		`, sub.RegistrationID, norm); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	var leaderEmail, leaderName, regType, regCode, challengeTitle string
	var selFee int
	_ = s.pool.QueryRow(ctx, `
		SELECT r.team_leader_email,
		       COALESCE((SELECT p.full_name FROM participants p WHERE p.registration_id = r.id AND p.is_team_leader = TRUE LIMIT 1), ''),
		       r.registration_type, r.registration_code, c.title, r.selection_fee_inr
		FROM registrations r
		JOIN challenges c ON c.id = r.challenge_id
		WHERE r.id = $1
	`, sub.RegistrationID).Scan(&leaderEmail, &leaderName, &regType, &regCode, &challengeTitle, &selFee)

	type squadRecipient struct {
		email string
		name  string
	}
	var recipients []squadRecipient
	seenEmails := make(map[string]bool)
	if pRows, pErr := s.pool.Query(ctx, `SELECT email, full_name FROM participants WHERE registration_id = $1 ORDER BY is_team_leader DESC`, sub.RegistrationID); pErr == nil {
		for pRows.Next() {
			var em, fn string
			if pRows.Scan(&em, &fn) == nil {
				clean := strings.ToLower(strings.TrimSpace(em))
				if clean != "" && !seenEmails[clean] {
					seenEmails[clean] = true
					recipients = append(recipients, squadRecipient{email: clean, name: fn})
				}
			}
		}
		pRows.Close()
	}
	if len(recipients) == 0 && leaderEmail != "" {
		recipients = append(recipients, squadRecipient{email: leaderEmail, name: leaderName})
	}

	scoreStr := ""
	if sub.Score != nil {
		scoreStr = fmt.Sprintf("%d", *sub.Score)
	}
	feedbackStr := strings.TrimSpace(sub.ReviewerNotes)

	sendToSquad := func(key notifications.TemplateKey, vars map[string]string) {
		if s.notif == nil {
			return
		}
		if vars == nil {
			vars = map[string]string{}
		}
		vars["registration_type"] = regType
		for _, rec := range recipients {
			_ = s.notif.SendTemplate(ctx, rec.email, rec.name, key, vars)
		}
	}

	switch norm {
	case "SHORTLISTED":
		msg := "Congratulations! Your Round 1 solution has been shortlisted."
		if selFee > 0 {
			msg += fmt.Sprintf(" Please sign in to your dashboard to pay the remaining fee (INR %d) and unlock Round 2.", selFee)
		}
		sendToSquad(notifications.TplShortlistingAnnouncement, map[string]string{"message": msg})
	case "FINALIST":
		finalistMsg := "Congratulations! Your team has been selected for the Grand Finale (Round 3 Live Demo)."
		if strings.EqualFold(regType, "solo") {
			finalistMsg = "Congratulations! Your individual solution has been selected for the Grand Finale (Round 3 Live Demo)."
		}
		sendToSquad(notifications.TplFinaleInvitation, map[string]string{
			"message": finalistMsg,
		})
	case "WINNER":
		sendToSquad(notifications.TplWinnerAnnouncement, map[string]string{
			"registration_code": regCode,
			"challenge_title":   challengeTitle,
			"score":             scoreStr,
			"feedback":          feedbackStr,
		})
	case "WAITLISTED":
		sendToSquad(notifications.TplRoundResultWaitlisted, map[string]string{
			"round_number":      fmt.Sprintf("%d", sub.RoundNumber),
			"registration_code": regCode,
			"feedback":          feedbackStr,
		})
	case "NOT_SELECTED":
		sendToSquad(notifications.TplRoundResultNotSelected, map[string]string{
			"round_number":      fmt.Sprintf("%d", sub.RoundNumber),
			"registration_code": regCode,
			"title":             sub.Title,
			"score":             scoreStr,
			"feedback":          feedbackStr,
		})
	}

	if s.audit != nil {
		s.audit.Log(ctx, "admin", &adminID, adminEmail, "admin_review_submission", "submission", subID.String(), map[string]interface{}{
			"review_status": norm,
			"score":         score,
		}, ip, ua)
	}

	realtime.Publish(ctx, s.cache, realtime.ChannelAdmin, "submissions_updated", map[string]interface{}{"submission_id": subID.String()})
	for _, r := range recipients {
		realtime.Publish(ctx, s.cache, realtime.UserChannel(r.email), "submission_updated", map[string]interface{}{"submission_id": subID.String()})
	}
	return &sub, nil
}
