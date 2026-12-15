package models

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

type User struct {
	ID            uuid.UUID `json:"id"`
	Email         string    `json:"email"`
	FullName      string    `json:"full_name,omitempty"`
	Phone         string    `json:"phone,omitempty"`
	EmailVerified bool      `json:"email_verified"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type SessionInfo struct {
	ID           uuid.UUID  `json:"id"`
	UserAgent    string     `json:"user_agent"`
	IPAddress    string     `json:"ip_address"`
	CreatedAt    time.Time  `json:"created_at"`
	LastActivity time.Time  `json:"last_activity"`
	ExpiresAt    time.Time  `json:"expires_at"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
	IsCurrent    bool       `json:"is_current,omitempty"`
}

type AdminRole string

const (
	RoleSuperAdmin      AdminRole = "super_admin"
	RoleEventManager    AdminRole = "event_manager"
	RoleFinanceManager  AdminRole = "finance_manager"
	RoleReadOnlyAnalyst AdminRole = "read_only_analyst"
)

type AdminUser struct {
	ID           uuid.UUID  `json:"id"`
	Email        string     `json:"email"`
	FullName     string     `json:"full_name"`
	PasswordHash string     `json:"-"`
	Role         AdminRole  `json:"role"`
	IsActive     bool       `json:"is_active"`
	MFAEnabled   bool       `json:"mfa_enabled"`
	LastLoginAt  *time.Time `json:"last_login_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type Event struct {
	ID                   uuid.UUID       `json:"id"`
	Slug                 string          `json:"slug"`
	Name                 string          `json:"name"`
	Organiser            string          `json:"organiser"`
	Tagline              string          `json:"tagline"`
	Description          string          `json:"description"`
	IsRegistrationOpen          bool            `json:"is_registration_open"`
	PaymentApprovalRequired     bool            `json:"payment_approval_required"`
	MaxChallengesPerParticipant int             `json:"max_challenges_per_participant"`
	RegistrationCapacity        *int            `json:"registration_capacity,omitempty"`
	RegistrationDeadline *time.Time      `json:"registration_deadline,omitempty"`
	EventStartDate       *time.Time      `json:"event_start_date,omitempty"`
	FinaleDate           *time.Time      `json:"finale_date,omitempty"`
	FinaleVenue          *string         `json:"finale_venue,omitempty"`
	SoloFeeINR           int             `json:"solo_fee_inr"`
	Team2FeeINR             int             `json:"team2_fee_inr"`
	Team4FeeINR             int             `json:"team4_fee_inr"`
	GSTRatePercent          int             `json:"gst_rate_percent"`
	RegistrationTiers       json.RawMessage `json:"registration_tiers"`
	Timeline             json.RawMessage `json:"timeline"`
	PrizePoolTotalINR    int             `json:"prize_pool_total_inr"`
	PrizePoolConfirmed   bool            `json:"prize_pool_confirmed"`
	Prizes               json.RawMessage `json:"prizes"`
	FAQs                 json.RawMessage `json:"faqs"`
	ContactEmail         *string         `json:"contact_email,omitempty"`
	ContactPhone         *string         `json:"contact_phone,omitempty"`
	SocialLinks          json.RawMessage `json:"social_links"`
	AnnouncementBanner   *string         `json:"announcement_banner,omitempty"`
	RefundPolicy         *string         `json:"refund_policy,omitempty"`
	TermsVersion         string          `json:"terms_version"`
	PrivacyVersion       string          `json:"privacy_version"`
	UpdatedAt            time.Time       `json:"updated_at"`
}

type RegistrationTier struct {
	Code                string `json:"code"`
	Label               string `json:"label"`
	TeamSize            int    `json:"team_size"`
	BaseFeeINR          int    `json:"base_fee_inr"`
	GSTAmountINR        int    `json:"gst_amount_inr"`
	FeeINR              int    `json:"fee_inr"`
	InitialBaseFeeINR   int    `json:"initial_base_fee_inr"`
	InitialGSTINR       int    `json:"initial_gst_inr"`
	InitialFeeINR       int    `json:"initial_fee_inr"`
	SelectionBaseFeeINR int    `json:"selection_base_fee_inr"`
	SelectionGSTINR     int    `json:"selection_gst_inr"`
	SelectionFeeINR     int    `json:"selection_fee_inr"`
	Description         string `json:"description"`
	IsActive            bool   `json:"is_active"`
	SortOrder           int    `json:"sort_order"`
}

type EventPrize struct {
	Rank      int    `json:"rank"`
	Title     string `json:"title"`
	AmountINR int    `json:"amount_inr"`
	Status    string `json:"status"`
}

type TimelineStage struct {
	Stage       string `json:"stage"`
	Title       string `json:"title"`
	Window      string `json:"window"`
	Description string `json:"description"`
	DeadlineAt  string `json:"deadline_at,omitempty"`
}

type EventFAQItem struct {
	ID        uuid.UUID `json:"id"`
	EventID   uuid.UUID `json:"event_id"`
	Question  string    `json:"q"`
	Answer    string    `json:"a"`
	SortOrder int       `json:"sort_order"`
}

type EventTimelineItem struct {
	ID          uuid.UUID `json:"id"`
	EventID     uuid.UUID `json:"event_id"`
	Stage       string    `json:"stage"`
	Title       string    `json:"title"`
	Window      string    `json:"window"`
	Description string    `json:"description"`
	DeadlineAt  string    `json:"deadline_at,omitempty"`
	SortOrder   int       `json:"sort_order"`
}

type EventPrizeItem struct {
	ID        uuid.UUID `json:"id"`
	EventID   uuid.UUID `json:"event_id"`
	Rank      int       `json:"rank"`
	Title     string    `json:"title"`
	AmountINR int       `json:"amount_inr"`
	Status    string    `json:"status"`
	SortOrder int       `json:"sort_order"`
}

type EventTierItem struct {
	ID                  uuid.UUID `json:"id"`
	EventID             uuid.UUID `json:"event_id"`
	Code                string    `json:"code"`
	Label               string    `json:"label"`
	TeamSize            int       `json:"team_size"`
	InitialBaseFeeINR   int       `json:"initial_base_fee_inr"`
	SelectionBaseFeeINR int       `json:"selection_base_fee_inr"`
	InitialGSTINR       int       `json:"initial_gst_inr"`
	InitialFeeINR       int       `json:"initial_fee_inr"`
	SelectionGSTINR     int       `json:"selection_gst_inr"`
	SelectionFeeINR     int       `json:"selection_fee_inr"`
	FeeINR              int       `json:"fee_inr"`
	Description         string    `json:"description"`
	IsActive            bool      `json:"is_active"`
	SortOrder           int       `json:"sort_order"`
}

type ChallengeCategory struct {
	ID          uuid.UUID `json:"id"`
	EventID     uuid.UUID `json:"event_id"`
	Slug        string    `json:"slug"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	AccentColor string    `json:"accent_color"`
	SortOrder   int       `json:"sort_order"`
	IsActive    bool      `json:"is_active"`
}

type ContactInquiry struct {
	ID         uuid.UUID `json:"id"`
	Name       string    `json:"name"`
	Email      string    `json:"email"`
	Subject    string    `json:"subject"`
	Message    string    `json:"message"`
	Status     string    `json:"status"`
	AdminNotes string    `json:"admin_notes,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type NotificationRecord struct {
	ID             uuid.UUID  `json:"id"`
	RecipientEmail string     `json:"recipient_email"`
	RecipientName  string     `json:"recipient_name"`
	TemplateKey    string     `json:"template_key"`
	Subject        string     `json:"subject"`
	Provider       string     `json:"provider"`
	DeliveryStatus string     `json:"delivery_status"`
	ErrorMessage   string     `json:"error_message,omitempty"`
	Attempts       int        `json:"attempts"`
	MaxAttempts    int        `json:"max_attempts"`
	NextAttemptAt  *time.Time `json:"next_attempt_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	SentAt         *time.Time `json:"sent_at,omitempty"`
}

type ChallengePointItem struct {
	ID          uuid.UUID `json:"id"`
	ChallengeID uuid.UUID `json:"challenge_id"`
	Content     string    `json:"content"`
	SortOrder   int       `json:"sort_order"`
}

type ChallengeRubricItem struct {
	ID            uuid.UUID `json:"id"`
	ChallengeID   uuid.UUID `json:"challenge_id"`
	Criterion     string    `json:"criterion"`
	WeightPercent int       `json:"weight_percent"`
	Description   string    `json:"description"`
	SortOrder     int       `json:"sort_order"`
}

type ChallengeSampleInputItem struct {
	ID          uuid.UUID `json:"id"`
	ChallengeID uuid.UUID `json:"challenge_id"`
	Label       string    `json:"label"`
	Example     string    `json:"example"`
	SortOrder   int       `json:"sort_order"`
}

type ChallengeChecklistItem struct {
	ID          uuid.UUID `json:"id"`
	ChallengeID uuid.UUID `json:"challenge_id"`
	RoundNumber int       `json:"round_number"`
	Content     string    `json:"content"`
	SortOrder   int       `json:"sort_order"`
}

type Challenge struct {
	ID                   uuid.UUID       `json:"id"`
	EventID              uuid.UUID       `json:"event_id"`
	CategoryID           *uuid.UUID      `json:"category_id,omitempty"`
	CategorySlug         string          `json:"category_slug,omitempty"`
	CategoryName         string          `json:"category_name,omitempty"`
	Slug                 string          `json:"slug"`
	Code                 string          `json:"code"`
	Sector               string          `json:"sector"`
	Title                string          `json:"title"`
	ShortSummary         string          `json:"short_summary"`
	ProblemStatement     string          `json:"problem_statement"`
	WhatToBuild          json.RawMessage `json:"what_to_build"`
	ExpectedFeatures     json.RawMessage `json:"expected_features"`
	LiveDemoScenario     json.RawMessage `json:"live_demo_scenario"`
	ExpectedSocialImpact string          `json:"expected_social_impact"`
	ImportantNotes       *string         `json:"important_notes,omitempty"`
	Deliverables         json.RawMessage `json:"deliverables"`
	JudgingRubric        json.RawMessage `json:"judging_rubric"`
	SampleTestInputs     json.RawMessage `json:"sample_test_inputs"`
	SubmissionGuide      json.RawMessage `json:"submission_guide"`
	AccentColor          string          `json:"accent_color"`
	SortOrder            int             `json:"sort_order"`
	IsActive             bool            `json:"is_active"`
}

type Team struct {
	ID                 uuid.UUID       `json:"id"`
	EventID            uuid.UUID       `json:"event_id"`
	Name               string          `json:"name"`
	PrimaryLanguages   json.RawMessage `json:"primary_languages"`
	TechnicalSkills    json.RawMessage `json:"technical_skills"`
	TechStack          json.RawMessage `json:"tech_stack"`
	GitHubURL          string          `json:"github_url,omitempty"`
	LinkedInURL        string          `json:"linkedin_url,omitempty"`
	TechnicalInterests string          `json:"technical_interests,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
}

type Participant struct {
	ID                  uuid.UUID  `json:"id"`
	RegistrationID      uuid.UUID  `json:"registration_id"`
	UserID              *uuid.UUID `json:"user_id,omitempty"`
	FullName            string     `json:"full_name"`
	Email               string     `json:"email"`
	Phone               string     `json:"phone"`
	ParticipantCategory string     `json:"participant_category"`
	CollegeName         string     `json:"college_name,omitempty"`
	Degree              string     `json:"degree,omitempty"`
	Branch              string     `json:"branch,omitempty"`
	CurrentYearOfStudy  string     `json:"current_year_of_study,omitempty"`
	GraduationYear      *int       `json:"graduation_year,omitempty"`
	CollegeCity         string     `json:"college_city,omitempty"`
	CollegeState        string     `json:"college_state,omitempty"`
	Organisation        string     `json:"organisation,omitempty"`
	Designation         string     `json:"designation,omitempty"`
	ExperienceYears     *float64   `json:"experience_years,omitempty"`
	IndustryDomain      string     `json:"industry_domain,omitempty"`
	CurrentOccupation   string     `json:"current_occupation,omitempty"`
	PrimarySkills       []string   `json:"primary_skills,omitempty"`
	TechnicalBackground string     `json:"technical_background,omitempty"`
	PortfolioURL        string     `json:"portfolio_url,omitempty"`
	GitHubURL           string     `json:"github_url,omitempty"`
	LinkedInURL         string     `json:"linkedin_url,omitempty"`
	City                string     `json:"city"`
	State               string     `json:"state"`
	Country             string     `json:"country"`
	IsTeamLeader        bool       `json:"is_team_leader"`
	CreatedAt           time.Time  `json:"created_at"`
}

type Registration struct {
	ID                 uuid.UUID     `json:"id"`
	RegistrationCode   string        `json:"registration_code"`
	EventID            uuid.UUID     `json:"event_id"`
	ChallengeID        uuid.UUID     `json:"challenge_id"`
	ChallengeSlug      string        `json:"challenge_slug,omitempty"`
	ChallengeTitle     string        `json:"challenge_title,omitempty"`
	ChallengeSector    string        `json:"challenge_sector,omitempty"`
	RegistrationType   string        `json:"registration_type"`
	TeamSize           int           `json:"team_size"`
	TeamID             *uuid.UUID    `json:"team_id,omitempty"`
	TeamName           string        `json:"team_name,omitempty"`
	TeamLeaderUserID   uuid.UUID     `json:"team_leader_user_id"`
	TeamLeaderEmail    string        `json:"team_leader_email"`
	TotalAmount            int        `json:"total_amount"`
	GSTRatePercent         int        `json:"gst_rate_percent"`
	InitialBaseFeeINR      int        `json:"initial_base_fee_inr"`
	InitialGSTINR          int        `json:"initial_gst_inr"`
	InitialFeeINR          int        `json:"initial_fee_inr"`
	SelectionBaseFeeINR    int        `json:"selection_base_fee_inr"`
	SelectionGSTINR        int        `json:"selection_gst_inr"`
	SelectionFeeINR        int        `json:"selection_fee_inr"`
	InitialPaidAmount      int        `json:"initial_paid_amount"`
	SelectionPaidAmount    int        `json:"selection_paid_amount"`
	SelectionStatus        string     `json:"selection_status"`
	Currency               string     `json:"currency"`
	RegistrationStatus     string     `json:"registration_status"`
	PaymentStatus          string     `json:"payment_status"`
	PaymentReadiness       string     `json:"payment_readiness"`
	FeeCommitmentAccepted  bool       `json:"fee_commitment_accepted"`
	IntentScore            int        `json:"intent_score"`
	WillingToPay           string     `json:"willing_to_pay"`
	WillingnessNote        string     `json:"willingness_note,omitempty"`
	WillingnessRequestedAt *time.Time `json:"willingness_requested_at,omitempty"`
	WillingnessRespondedAt *time.Time `json:"willingness_responded_at,omitempty"`
	PaymentUnlocked         bool       `json:"payment_unlocked"`
	PaymentUnlockedAt       *time.Time `json:"payment_unlocked_at,omitempty"`
	PaymentDueAt            *time.Time `json:"payment_due_at,omitempty"`
	AdminDecisionNote       string     `json:"admin_decision_note,omitempty"`
	ConsentAccurate         bool       `json:"consent_accurate"`
	ConsentRules       bool          `json:"consent_rules"`
	ConsentTerms       bool          `json:"consent_terms"`
	ConsentPrivacy     bool          `json:"consent_privacy"`
	ConsentVersion     string        `json:"consent_version,omitempty"`
	ConsentAcceptedAt  *time.Time    `json:"consent_accepted_at,omitempty"`
	ConfirmedAt        *time.Time    `json:"confirmed_at,omitempty"`
	CreatedAt          time.Time     `json:"created_at"`
	UpdatedAt          time.Time     `json:"updated_at"`
	Team               *Team         `json:"team,omitempty"`
	Participants       []Participant `json:"participants,omitempty"`
	Payments           []Payment     `json:"payments,omitempty"`
	Submissions        []Submission  `json:"submissions,omitempty"`
}

type RegistrationDraft struct {
	ID                   uuid.UUID       `json:"id"`
	DraftToken           string          `json:"draft_token"`
	UserID               *uuid.UUID      `json:"user_id,omitempty"`
	Email                string          `json:"email"`
	EventID              uuid.UUID       `json:"event_id"`
	CurrentStep          int             `json:"current_step"`
	RegistrationType     *string         `json:"registration_type,omitempty"`
	ChallengeID          *uuid.UUID      `json:"challenge_id,omitempty"`
	Payload              json.RawMessage `json:"payload"`
	LinkedRegistrationID *uuid.UUID      `json:"linked_registration_id,omitempty"`
	Status               string          `json:"status"`
	ExpiresAt            time.Time       `json:"expires_at"`
	CreatedAt            time.Time       `json:"created_at"`
	UpdatedAt            time.Time       `json:"updated_at"`
}

type PaymentRefund struct {
	ID           uuid.UUID  `json:"id"`
	PaymentID    uuid.UUID  `json:"payment_id"`
	RefundID     string     `json:"refund_id"`
	CFRefundID   string     `json:"cf_refund_id,omitempty"`
	Amount       int        `json:"amount"`
	Currency     string     `json:"currency"`
	RefundStatus string     `json:"refund_status"`
	Reason       string     `json:"reason,omitempty"`
	InitiatedBy  *uuid.UUID `json:"initiated_by,omitempty"`
	RefundedAt   *time.Time `json:"refunded_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type Payment struct {
	ID                uuid.UUID       `json:"id"`
	RegistrationID    uuid.UUID       `json:"registration_id"`
	OrderID           string          `json:"order_id"`
	TransactionID     string          `json:"transaction_id,omitempty"`
	Amount            int             `json:"amount"`
	Currency          string          `json:"currency"`
	Provider          string          `json:"provider"`
	ProviderEnv       string          `json:"provider_env,omitempty"`
	PaymentStage      string          `json:"payment_stage"`
	PaymentStatus     string          `json:"payment_status"`
	ProviderReference string          `json:"provider_reference,omitempty"`
	ProviderSessionID string          `json:"provider_session_id,omitempty"`
	FailureReason     string          `json:"failure_reason,omitempty"`
	RefundID          string          `json:"refund_id,omitempty"`
	RefundAmount      int             `json:"refund_amount,omitempty"`
	RefundedAt        *time.Time      `json:"refunded_at,omitempty"`
	Refunds           []PaymentRefund `json:"refunds,omitempty"`
	VerifiedAt        *time.Time      `json:"verified_at,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
}

type PaymentException struct {
	ID             uuid.UUID  `json:"id"`
	PaymentID      *uuid.UUID `json:"payment_id,omitempty"`
	RegistrationID *uuid.UUID `json:"registration_id,omitempty"`
	OrderID        string     `json:"order_id"`
	EvidenceRef    string     `json:"evidence_ref,omitempty"`
	Code           string     `json:"code"`
	Details        string     `json:"details"`
	ResolvedAt     *time.Time `json:"resolved_at,omitempty"`
	ResolvedBy     *uuid.UUID `json:"resolved_by,omitempty"`
	ResolutionNote string     `json:"resolution_note,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

type Submission struct {
	ID               uuid.UUID  `json:"id"`
	RegistrationID   uuid.UUID  `json:"registration_id"`
	RegistrationCode string     `json:"registration_code,omitempty"`
	TeamName         string     `json:"team_name,omitempty"`
	TeamLeaderEmail  string     `json:"team_leader_email,omitempty"`
	ChallengeTitle   string     `json:"challenge_title,omitempty"`
	ChallengeSector  string     `json:"challenge_sector,omitempty"`
	RoundNumber      int        `json:"round_number"`
	Title            string     `json:"title"`
	Summary          string     `json:"summary"`
	PitchURL         string     `json:"pitch_url,omitempty"`
	RepoURL          string     `json:"repo_url,omitempty"`
	DemoVideoURL     string     `json:"demo_video_url,omitempty"`
	LiveURL          string     `json:"live_url,omitempty"`
	SetupNotes       string     `json:"setup_notes,omitempty"`
	TestResults      string     `json:"test_results,omitempty"`
	ReviewStatus     string     `json:"review_status"`
	Score            *int       `json:"score,omitempty"`
	ReviewerNotes    string     `json:"reviewer_notes,omitempty"`
	ReviewedBy       *uuid.UUID `json:"reviewed_by,omitempty"`
	ReviewedAt       *time.Time `json:"reviewed_at,omitempty"`
	SubmittedAt      time.Time  `json:"submitted_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

type AuditLog struct {
	ID           uuid.UUID       `json:"id"`
	ActorType    string          `json:"actor_type"`
	ActorID      *uuid.UUID      `json:"actor_id,omitempty"`
	ActorEmail   string          `json:"actor_email,omitempty"`
	Action       string          `json:"action"`
	ResourceType string          `json:"resource_type"`
	ResourceID   string          `json:"resource_id,omitempty"`
	Details      json.RawMessage `json:"details"`
	IPAddress    string          `json:"ip_address,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
}
