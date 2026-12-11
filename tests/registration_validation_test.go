package tests

import (
	"strings"
	"testing"

	"github.com/pmrg/code-for-society/backend/internal/services"
)

func intPtr(v int) *int       { return &v }
func floatPtr(v float64) *float64 { return &v }

func TestRegistrationTeamValidationRules(t *testing.T) {
	svc := &services.RegistrationService{}

	validLeader := services.ParticipantInput{
		FullName:            "Aarav Sharma",
		Email:               "aarav@example.com",
		Phone:               "+919876543210",
		ParticipantCategory: "college_student",
		CollegeName:         "IIT Delhi",
		Degree:              "B.Tech",
		Branch:              "CSE",
		CurrentYearOfStudy:  "3rd Year",
		GraduationYear:      intPtr(2027),
		CollegeCity:         "New Delhi",
		CollegeState:        "Delhi",
		City:                "New Delhi",
		State:               "Delhi",
		Country:             "India",
		IsTeamLeader:        true,
	}

	validMember2 := services.ParticipantInput{
		FullName:            "Priya Nair",
		Email:               "priya@example.com",
		Phone:               "+919812345678",
		ParticipantCategory: "working_professional",
		Organisation:        "TechCorp India",
		Designation:         "Software Engineer",
		ExperienceYears:     floatPtr(3.5),
		IndustryDomain:      "FinTech",
		City:                "Bengaluru",
		State:               "Karnataka",
		Country:             "India",
		IsTeamLeader:        false,
	}

	t.Run("mixed student and working professional team_2 succeeds", func(t *testing.T) {
		in := &services.SubmitRegistrationInput{
			RegistrationType: "team_2",
			ChallengeSlug:    "medicine",
			TeamInfo: services.TeamInfoInput{
				TeamName:           "CivicPulse",
				PrimaryLanguages:   []string{"Go", "TypeScript"},
				TechnicalSkills:    []string{"REST APIs", "PostgreSQL"},
				TechnicalInterests: "Offline-first primary clinic triage platform with local inference and sync.",
			},
			Participants:     []services.ParticipantInput{validLeader, validMember2},
			ConsentAccurate:  true,
			ConsentRules:     true,
			ConsentTerms:     true,
			ConsentPrivacy:   true,
		}
		errs := svc.ValidateRegistrationInput(in, "aarav@example.com")
		if len(errs) != 0 {
			t.Fatalf("expected 0 validation errors, got %+v", errs)
		}
	})

	t.Run("duplicate email inside team is rejected", func(t *testing.T) {
		dupMember := validMember2
		dupMember.Email = "AARAV@example.com"
		in := &services.SubmitRegistrationInput{
			RegistrationType: "team_2",
			ChallengeSlug:    "water",
			TeamInfo:         services.TeamInfoInput{TeamName: "HydroGrid"},
			Participants:     []services.ParticipantInput{validLeader, dupMember},
			ConsentAccurate:  true,
			ConsentRules:     true,
			ConsentTerms:     true,
			ConsentPrivacy:   true,
		}
		errs := svc.ValidateRegistrationInput(in, "aarav@example.com")
		if _, ok := errs["participants[1].email"]; !ok {
			t.Fatalf("expected duplicate email error, got %+v", errs)
		}
	})

	t.Run("team size mismatch rejected", func(t *testing.T) {
		in := &services.SubmitRegistrationInput{
			RegistrationType: "team_4",
			ChallengeSlug:    "reading",
			TeamInfo:         services.TeamInfoInput{TeamName: "BhashaRead"},
			Participants:     []services.ParticipantInput{validLeader, validMember2},
			ConsentAccurate:  true,
			ConsentRules:     true,
			ConsentTerms:     true,
			ConsentPrivacy:   true,
		}
		errs := svc.ValidateRegistrationInput(in, "aarav@example.com")
		if _, ok := errs["participants"]; !ok {
			t.Fatalf("expected team size error, got %+v", errs)
		}
	})

	t.Run("missing consent is rejected", func(t *testing.T) {
		in := &services.SubmitRegistrationInput{
			RegistrationType: "solo",
			ChallengeSlug:    "fraud",
			Participants:     []services.ParticipantInput{validLeader},
			ConsentAccurate:  true,
			ConsentRules:     false,
			ConsentTerms:     true,
			ConsentPrivacy:   true,
		}
		errs := svc.ValidateRegistrationInput(in, "aarav@example.com")
		if _, ok := errs["consent"]; !ok {
			t.Fatalf("expected consent error, got %+v", errs)
		}
	})

	t.Run("solution approach under 40 or over 2000 characters is rejected", func(t *testing.T) {
		tooShort := &services.SubmitRegistrationInput{
			RegistrationType: "solo",
			ChallengeSlug:    "medicine",
			TeamInfo:         services.TeamInfoInput{TechnicalInterests: "Too short"},
			Participants:     []services.ParticipantInput{validLeader},
			ConsentAccurate:  true,
			ConsentRules:     true,
			ConsentTerms:     true,
			ConsentPrivacy:   true,
		}
		errsShort := svc.ValidateRegistrationInput(tooShort, "aarav@example.com")
		if _, ok := errsShort["team_info.technical_interests"]; !ok {
			t.Fatalf("expected min length error for technical_interests, got %+v", errsShort)
		}

		tooLong := &services.SubmitRegistrationInput{
			RegistrationType: "solo",
			ChallengeSlug:    "medicine",
			TeamInfo:         services.TeamInfoInput{TechnicalInterests: strings.Repeat("a", 2001)},
			Participants:     []services.ParticipantInput{validLeader},
			ConsentAccurate:  true,
			ConsentRules:     true,
			ConsentTerms:     true,
			ConsentPrivacy:   true,
		}
		errsLong := svc.ValidateRegistrationInput(tooLong, "aarav@example.com")
		if _, ok := errsLong["team_info.technical_interests"]; !ok {
			t.Fatalf("expected max length error for technical_interests, got %+v", errsLong)
		}
	})

	t.Run("missing languages/skills and oversized participant fields are rejected", func(t *testing.T) {
		badLeader := validLeader
		badLeader.CurrentYearOfStudy = strings.Repeat("3", 41)
		in := &services.SubmitRegistrationInput{
			RegistrationType: "solo",
			ChallengeSlug:    "medicine",
			TeamInfo: services.TeamInfoInput{
				TechnicalInterests: "Offline-first primary clinic triage platform with local inference and sync.",
			},
			Participants:    []services.ParticipantInput{badLeader},
			ConsentAccurate: true,
			ConsentRules:    true,
			ConsentTerms:    true,
			ConsentPrivacy:  true,
		}
		errs := svc.ValidateRegistrationInput(in, "aarav@example.com")
		if _, ok := errs["team_info.primary_languages"]; !ok {
			t.Fatalf("expected primary_languages error, got %+v", errs)
		}
		if _, ok := errs["team_info.technical_skills"]; !ok {
			t.Fatalf("expected technical_skills error, got %+v", errs)
		}
		if _, ok := errs["participants[0].current_year_of_study"]; !ok {
			t.Fatalf("expected current_year_of_study max length error, got %+v", errs)
		}
	})
}
