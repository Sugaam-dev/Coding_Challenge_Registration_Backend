package tests

import (
	"bytes"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/models"
	"github.com/pmrg/code-for-society/backend/internal/services"
)

func TestIndianCurrencyAndAmountInWordsHelpers(t *testing.T) {
	if got := services.FormatIndianINR(1499); got != "INR 1,499.00" {
		t.Fatalf("FormatIndianINR(1499) = %q", got)
	}
	if got := services.FormatIndianINR(123456); got != "INR 1,23,456.00" {
		t.Fatalf("FormatIndianINR(123456) = %q", got)
	}
	if got := services.AmountInWordsINR(1499); got != "Rupees One Thousand Four Hundred Ninety Nine Only" {
		t.Fatalf("AmountInWordsINR(1499) = %q", got)
	}
	if got := services.AmountInWordsINR(105000); got != "Rupees One Lakh Five Thousand Only" {
		t.Fatalf("AmountInWordsINR(105000) = %q", got)
	}
}

func TestGenerateRegistrationPDFBrandingTaxAndRoster(t *testing.T) {
	confirmedAt := time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC)
	contactEmail := "support@pmrgsolution.com"
	contactPhone := "+91 77220 17100"
	refundPolicy := "Registration fees are refundable only if an event track is cancelled by PMRG Solutions."

	ev := &models.Event{
		ID:           uuid.New(),
		Slug:         "all-india-innovation-code-challenge-2026",
		Name:         "All-India Innovation Code Challenge",
		Organiser:    "PMRG Solution LLP",
		ContactEmail: &contactEmail,
		ContactPhone: &contactPhone,
		RefundPolicy: &refundPolicy,
	}

	reg := &models.Registration{
		ID:                  uuid.New(),
		RegistrationCode:    "PMRG-CFS-2026-0042",
		ChallengeSector:     "FinTech & Digital Inclusion",
		ChallengeTitle:      "UPI Rural Credit Copilot",
		RegistrationType:    "team_4",
		TeamSize:            4,
		TeamName:            "Team Bharat",
		TeamLeaderEmail:     "leader@example.test",
		GSTRatePercent:      18,
		InitialBaseFeeINR:   847,
		InitialGSTINR:       152,
		InitialFeeINR:       999,
		InitialPaidAmount:   999,
		SelectionBaseFeeINR: 424,
		SelectionGSTINR:     76,
		SelectionFeeINR:     500,
		SelectionPaidAmount: 500,
		TotalAmount:         1499,
		Currency:            "INR",
		RegistrationStatus:  "CONFIRMED",
		PaymentStatus:       "SUCCESS",
		ConfirmedAt:         &confirmedAt,
		CreatedAt:           confirmedAt,
		Participants: []models.Participant{
			{FullName: "Aarav Sharma", Email: "leader@example.test", Phone: "+919876543210", ParticipantCategory: "college_student", City: "Pune", State: "Maharashtra", Country: "India", IsTeamLeader: true},
			{FullName: "Priya Verma", Email: "priya@example.test", Phone: "+919876543211", ParticipantCategory: "college_student", City: "Pune", State: "Maharashtra", Country: "India"},
			{FullName: "Rohan Das", Email: "rohan@example.test", Phone: "+919876543212", ParticipantCategory: "working_professional", City: "Mumbai", State: "Maharashtra", Country: "India"},
			{FullName: "Neha Kulkarni", Email: "neha@example.test", Phone: "+919876543213", ParticipantCategory: "recent_graduate", City: "Nagpur", State: "Maharashtra", Country: "India"},
		},
		Payments: []models.Payment{
			{OrderID: "ORD-2026-0042A", TransactionID: "CF500111222", Provider: "cashfree", PaymentStage: "INITIAL", PaymentStatus: "SUCCESS", VerifiedAt: &confirmedAt},
			{OrderID: "ORD-2026-0042B", TransactionID: "CF500333444", Provider: "cashfree", PaymentStage: "SELECTION", PaymentStatus: "SUCCESS", VerifiedAt: &confirmedAt},
		},
	}

	cfg := &config.Config{
		InvoiceCompanyName:    "PMRG Solution LLP",
		InvoiceCompanyAddress: "Pune, Maharashtra, India",
		InvoiceCompanyState:   "Maharashtra",
		InvoiceGSTIN:          "27AABCP1234F1Z5",
		InvoiceSACCode:        "998596",
	}

	pdfBytes, err := services.GenerateRegistrationPDF(ev, reg, cfg)
	if err != nil {
		t.Fatalf("GenerateRegistrationPDF failed: %v", err)
	}
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF-")) {
		t.Fatalf("expected valid PDF header, got %q", pdfBytes[:min(16, len(pdfBytes))])
	}
	if !bytes.HasSuffix(bytes.TrimSpace(pdfBytes), []byte("%%EOF")) {
		t.Fatal("expected EOF marker at end of PDF")
	}
	if !bytes.Contains(pdfBytes, []byte("/Subtype /Image")) {
		t.Fatal("expected embedded PMRG PNG logo in invoice PDF")
	}
}
