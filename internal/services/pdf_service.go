package services

import (
	"bytes"
	_ "embed"
	"fmt"
	"strings"
	"time"

	"github.com/jung-kurt/gofpdf"
	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/models"
)

//go:embed assets/pmrglogo1.png
var pmrgLogoPNG []byte

func pdfSafeASCII(s string) string {
	r := strings.NewReplacer(
		"₹", "INR ",
		"—", "-",
		"–", "-",
		"•", "|",
		"’", "'",
		"‘", "'",
		"“", `"`,
		"”", `"`,
	)
	out := r.Replace(s)
	var b strings.Builder
	for _, ch := range out {
		if ch >= 32 && ch <= 126 {
			b.WriteRune(ch)
		} else if ch == '\n' || ch == '\r' || ch == '\t' {
			b.WriteRune(ch)
		}
	}
	return b.String()
}

// GenerateRegistrationPDF builds an official branded GST Tax Invoice & Registration Confirmation PDF.
func GenerateRegistrationPDF(ev *models.Event, reg *models.Registration, cfgOpt ...*config.Config) ([]byte, error) {
	var cfg *config.Config
	if len(cfgOpt) > 0 {
		cfg = cfgOpt[0]
	}

	companyName := ev.Organiser
	if companyName == "" {
		companyName = "PMRG Solutions"
	}
	companyAddr := "All-India Innovation Code Challenge Desk, India"
	supplierState := ""
	gstin := ""
	sacCode := "998596"
	if cfg != nil {
		if strings.TrimSpace(cfg.InvoiceCompanyName) != "" {
			companyName = cfg.InvoiceCompanyName
		}
		if strings.TrimSpace(cfg.InvoiceCompanyAddress) != "" {
			companyAddr = cfg.InvoiceCompanyAddress
		}
		supplierState = strings.TrimSpace(cfg.InvoiceCompanyState)
		gstin = strings.TrimSpace(cfg.InvoiceGSTIN)
		if strings.TrimSpace(cfg.InvoiceSACCode) != "" {
			sacCode = cfg.InvoiceSACCode
		}
	}

	ist := time.FixedZone("IST", 5*3600+30*60)
	invTime := reg.CreatedAt.In(ist)
	if reg.ConfirmedAt != nil {
		invTime = reg.ConfirmedAt.In(ist)
	}
	invNo := "INV-" + reg.RegistrationCode

	var leaderName, leaderPhone, leaderCity, leaderState, leaderCountry string
	for _, p := range reg.Participants {
		if p.IsTeamLeader {
			leaderName = p.FullName
			leaderPhone = p.Phone
			leaderCity = p.City
			leaderState = p.State
			leaderCountry = p.Country
			break
		}
	}
	if leaderName == "" && len(reg.Participants) > 0 {
		p := reg.Participants[0]
		leaderName = p.FullName
		leaderPhone = p.Phone
		leaderCity = p.City
		leaderState = p.State
		leaderCountry = p.Country
	}
	if leaderName == "" {
		leaderName = reg.TeamLeaderEmail
	}
	if leaderCountry == "" {
		leaderCountry = "India"
	}

	pdf := gofpdf.New("P", "mm", "A4", "")
	pdf.SetMargins(14, 14, 14)
	pdf.SetAutoPageBreak(true, 18)
	pdf.AddPage()

	// Top brand accent strip
	pdf.SetFillColor(0, 102, 204)
	pdf.Rect(0, 0, 210, 4, "F")
	pdf.SetFillColor(0, 184, 217)
	pdf.Rect(120, 0, 90, 4, "F")

	// Company Logo (left)
	if len(pmrgLogoPNG) > 0 {
		opt := gofpdf.ImageOptions{ImageType: "PNG", ReadDpi: true}
		pdf.RegisterImageOptionsReader("pmrglogo", opt, bytes.NewReader(pmrgLogoPNG))
		pdf.ImageOptions("pmrglogo", 14, 9, 44, 0, false, opt, 0, "")
	}

	hasTax := reg.GSTRatePercent > 0 && (reg.InitialGSTINR > 0 || reg.SelectionGSTINR > 0)
	docTitle := "OFFICIAL PAYMENT RECEIPT"
	if hasTax {
		docTitle = "TAX INVOICE"
	}

	// Invoice Header Meta (right)
	pdf.SetXY(110, 9)
	pdf.SetFont("Arial", "B", 17)
	pdf.SetTextColor(8, 13, 27)
	pdf.CellFormat(86, 8, docTitle, "", 1, "R", false, 0, "")

	pdf.SetFont("Arial", "B", 9)
	pdf.SetTextColor(0, 102, 204)
	pdf.SetX(110)
	pdf.CellFormat(86, 5, fmt.Sprintf("Invoice No: %s", pdfSafeASCII(invNo)), "", 1, "R", false, 0, "")

	pdf.SetFont("Arial", "", 8.5)
	pdf.SetTextColor(70, 80, 100)
	pdf.SetX(110)
	pdf.CellFormat(86, 4.5, fmt.Sprintf("Registration ID: %s", pdfSafeASCII(reg.RegistrationCode)), "", 1, "R", false, 0, "")
	pdf.SetX(110)
	pdf.CellFormat(86, 4.5, fmt.Sprintf("Invoice Date: %s", invTime.Format("02 Jan 2006, 03:04 PM IST")), "", 1, "R", false, 0, "")

	pdf.SetDrawColor(210, 220, 235)
	pdf.Line(14, 33, 196, 33)

	// Two-column Supplier & Billed To blocks
	topY := 37.0
	pdf.SetFillColor(248, 250, 254)
	pdf.SetDrawColor(220, 228, 240)
	pdf.Rect(14, topY, 88, 36, "DF")
	pdf.Rect(106, topY, 90, 36, "DF")

	// Left: Supplier
	pdf.SetXY(17, topY+3)
	pdf.SetFont("Arial", "B", 8)
	pdf.SetTextColor(0, 102, 204)
	pdf.Cell(82, 4, "ISSUED BY (SUPPLIER)")

	pdf.SetXY(17, topY+8)
	pdf.SetFont("Arial", "B", 10)
	pdf.SetTextColor(8, 13, 27)
	pdf.Cell(82, 5, pdfSafeASCII(companyName))

	pdf.SetXY(17, topY+13.5)
	pdf.SetFont("Arial", "", 8)
	pdf.SetTextColor(65, 75, 95)
	pdf.MultiCell(82, 3.8, pdfSafeASCII(companyAddr), "", "L", false)

	contactLine := ""
	if ev.ContactEmail != nil && *ev.ContactEmail != "" {
		contactLine = "Email: " + *ev.ContactEmail
	}
	if ev.ContactPhone != nil && *ev.ContactPhone != "" {
		if contactLine != "" {
			contactLine += " | "
		}
		contactLine += *ev.ContactPhone
	}
	if contactLine != "" {
		pdf.SetXY(17, topY+23)
		pdf.Cell(82, 4, pdfSafeASCII(contactLine))
	}
	pdf.SetXY(17, topY+28)
	pdf.SetFont("Arial", "B", 8)
	if gstin != "" {
		pdf.Cell(82, 4, pdfSafeASCII(fmt.Sprintf("GSTIN: %s | SAC: %s", gstin, sacCode)))
	} else if supplierState != "" {
		pdf.Cell(82, 4, pdfSafeASCII(fmt.Sprintf("Origin State: %s | SAC: %s", supplierState, sacCode)))
	} else {
		pdf.Cell(82, 4, pdfSafeASCII(fmt.Sprintf("SAC Code: %s | GST: %d%%", sacCode, reg.GSTRatePercent)))
	}

	// Right: Billed To
	pdf.SetXY(109, topY+3)
	pdf.SetFont("Arial", "B", 8)
	pdf.SetTextColor(0, 102, 204)
	pdf.Cell(84, 4, "BILLED TO (PARTICIPANT / TEAM)")

	billedTitle := leaderName
	if reg.TeamName != "" && !strings.EqualFold(reg.TeamName, leaderName) {
		billedTitle = fmt.Sprintf("%s (Team: %s)", leaderName, reg.TeamName)
	}
	pdf.SetXY(109, topY+8)
	pdf.SetFont("Arial", "B", 9.5)
	pdf.SetTextColor(8, 13, 27)
	pdf.Cell(84, 5, pdfSafeASCII(billedTitle))

	pdf.SetXY(109, topY+13.5)
	pdf.SetFont("Arial", "", 8)
	pdf.SetTextColor(65, 75, 95)
	pdf.Cell(84, 4, pdfSafeASCII(fmt.Sprintf("%s | %s", reg.TeamLeaderEmail, leaderPhone)))

	locStr := strings.Trim(strings.Join([]string{leaderCity, leaderState, leaderCountry}, ", "), ", ")
	pdf.SetXY(109, topY+18)
	pdf.Cell(84, 4, pdfSafeASCII("Place of Supply: "+locStr))

	pdf.SetXY(109, topY+23)
	pdf.Cell(84, 4, pdfSafeASCII(fmt.Sprintf("Event: %s", ev.Name)))

	pdf.SetXY(109, topY+28)
	pdf.SetFont("Arial", "B", 8)
	pdf.SetTextColor(16, 120, 75)
	pdf.Cell(84, 4, pdfSafeASCII(fmt.Sprintf("Payment Status: %s | Reg Status: %s", reg.PaymentStatus, reg.RegistrationStatus)))

	// Line Items & Tax Breakdown Table
	pdf.SetY(topY + 42)
	pdf.SetFont("Arial", "B", 10.5)
	pdf.SetTextColor(8, 13, 27)
	pdf.Cell(0, 6, "Invoice Line Items & Fee Breakdown")
	pdf.Ln(7)

	pdf.SetFillColor(8, 13, 27)
	pdf.SetTextColor(255, 255, 255)
	pdf.SetFont("Arial", "B", 8.5)
	pdf.CellFormat(10, 7.5, "#", "1", 0, "C", true, 0, "")
	pdf.CellFormat(86, 7.5, "Description", "1", 0, "L", true, 0, "")
	pdf.CellFormat(18, 7.5, "SAC", "1", 0, "C", true, 0, "")
	pdf.CellFormat(24, 7.5, "Base (INR)", "1", 0, "R", true, 0, "")
	pdf.CellFormat(22, 7.5, "GST (INR)", "1", 0, "R", true, 0, "")
	pdf.CellFormat(22, 7.5, "Total (INR)", "1", 1, "R", true, 0, "")

	pdf.SetTextColor(25, 35, 55)
	pdf.SetFont("Arial", "", 8.5)

	initTotal := reg.InitialPaidAmount
	if initTotal <= 0 {
		initTotal = reg.InitialFeeINR
	}
	if initTotal <= 0 {
		initTotal = reg.TotalAmount
	}
	initBase := reg.InitialBaseFeeINR
	initGST := reg.InitialGSTINR
	if initBase == 0 && initTotal > 0 {
		initBase, initGST = SplitInclusiveGST(initTotal, reg.GSTRatePercent)
	}

	item1Desc := fmt.Sprintf("Round 1 Participation (%s, %d member) - [%s] %s",
		strings.ToUpper(strings.ReplaceAll(reg.RegistrationType, "_", " ")),
		reg.TeamSize, reg.ChallengeSector, reg.ChallengeTitle)
	if len(item1Desc) > 58 {
		item1Desc = item1Desc[:55] + "..."
	}
	pdf.CellFormat(10, 7.5, "1", "1", 0, "C", false, 0, "")
	pdf.CellFormat(86, 7.5, pdfSafeASCII(item1Desc), "1", 0, "L", false, 0, "")
	pdf.CellFormat(18, 7.5, pdfSafeASCII(sacCode), "1", 0, "C", false, 0, "")
	pdf.CellFormat(24, 7.5, fmt.Sprintf("%d.00", initBase), "1", 0, "R", false, 0, "")
	pdf.CellFormat(22, 7.5, fmt.Sprintf("%d.00", initGST), "1", 0, "R", false, 0, "")
	pdf.CellFormat(22, 7.5, fmt.Sprintf("%d.00", initTotal), "1", 1, "R", false, 0, "")

	sumBase := initBase
	sumGST := initGST
	sumTotal := initTotal
	if reg.SelectionPaidAmount > 0 {
		selTotal := reg.SelectionPaidAmount
		selBase := reg.SelectionBaseFeeINR
		selGST := reg.SelectionGSTINR
		if selBase == 0 {
			selBase, selGST = SplitInclusiveGST(selTotal, reg.GSTRatePercent)
		}
		sumBase += selBase
		sumGST += selGST
		sumTotal += selTotal
		pdf.CellFormat(10, 7.5, "2", "1", 0, "C", false, 0, "")
		pdf.CellFormat(86, 7.5, "Round 2 Shortlist Qualification & Prototype Review Fee", "1", 0, "L", false, 0, "")
		pdf.CellFormat(18, 7.5, pdfSafeASCII(sacCode), "1", 0, "C", false, 0, "")
		pdf.CellFormat(24, 7.5, fmt.Sprintf("%d.00", selBase), "1", 0, "R", false, 0, "")
		pdf.CellFormat(22, 7.5, fmt.Sprintf("%d.00", selGST), "1", 0, "R", false, 0, "")
		pdf.CellFormat(22, 7.5, fmt.Sprintf("%d.00", selTotal), "1", 1, "R", false, 0, "")
	}

	// Summary Totals Box (Right aligned) + Settlement Info (Left)
	summaryY := pdf.GetY() + 3

	var txRefs, orderIDs []string
	var provider string
	for _, p := range reg.Payments {
		if p.PaymentStatus == "SUCCESS" {
			if p.OrderID != "" {
				orderIDs = append(orderIDs, p.OrderID)
			}
			if p.TransactionID != "" {
				txRefs = append(txRefs, p.TransactionID)
			}
			provider = strings.ToUpper(p.Provider)
		}
	}

	pdf.SetXY(14, summaryY)
	pdf.SetFont("Arial", "B", 8.5)
	pdf.SetTextColor(65, 75, 95)
	pdf.Cell(102, 5, "Payment Settlement Details")
	pdf.SetXY(14, summaryY+5)
	pdf.SetFont("Arial", "", 8)
	if len(orderIDs) > 0 {
		pdf.Cell(102, 4.5, pdfSafeASCII("Order ID: "+strings.Join(orderIDs, ", ")))
		pdf.Ln(4.5)
	}
	if len(txRefs) > 0 {
		pdf.SetX(14)
		pdf.Cell(102, 4.5, pdfSafeASCII("Transaction Ref: "+strings.Join(txRefs, ", ")))
		pdf.Ln(4.5)
	}
	if provider != "" {
		pdf.SetX(14)
		pdf.Cell(102, 4.5, pdfSafeASCII("Payment Provider: "+provider+" (INR)"))
	}

	drawTotalRow := func(y float64, label, val string, bold bool, shaded bool) {
		pdf.SetXY(120, y)
		if shaded {
			pdf.SetFillColor(236, 244, 255)
			pdf.SetDrawColor(66, 99, 255)
		} else {
			pdf.SetFillColor(255, 255, 255)
			pdf.SetDrawColor(225, 232, 242)
		}
		if bold {
			pdf.SetFont("Arial", "B", 9.5)
			pdf.SetTextColor(8, 13, 27)
		} else {
			pdf.SetFont("Arial", "", 8.5)
			pdf.SetTextColor(65, 75, 95)
		}
		pdf.CellFormat(48, 6, label, "LTB", 0, "L", shaded, 0, "")
		pdf.CellFormat(28, 6, val, "RTB", 1, "R", shaded, 0, "")
	}

	curY := summaryY
	drawTotalRow(curY, "Taxable Subtotal", fmt.Sprintf("INR %d.00", sumBase), false, false)
	curY += 6
	if sumGST > 0 && reg.GSTRatePercent > 0 {
		if supplierState != "" && leaderState != "" && strings.EqualFold(supplierState, leaderState) {
			halfRate := float64(reg.GSTRatePercent) / 2.0
			cgst := sumGST / 2
			sgst := sumGST - cgst
			drawTotalRow(curY, fmt.Sprintf("CGST (%.1f%%)", halfRate), fmt.Sprintf("INR %d.00", cgst), false, false)
			curY += 6
			drawTotalRow(curY, fmt.Sprintf("SGST (%.1f%%)", halfRate), fmt.Sprintf("INR %d.00", sgst), false, false)
			curY += 6
		} else if supplierState != "" {
			drawTotalRow(curY, fmt.Sprintf("IGST (%d%%)", reg.GSTRatePercent), fmt.Sprintf("INR %d.00", sumGST), false, false)
			curY += 6
		} else {
			drawTotalRow(curY, fmt.Sprintf("GST (%d%%)", reg.GSTRatePercent), fmt.Sprintf("INR %d.00", sumGST), false, false)
			curY += 6
		}
	} else {
		drawTotalRow(curY, fmt.Sprintf("GST (%d%%)", reg.GSTRatePercent), "INR 0.00", false, false)
		curY += 6
	}
	drawTotalRow(curY, "Total Paid", fmt.Sprintf("INR %d.00", sumTotal), true, true)
	curY += 10

	// Registered Participants Table
	pdf.SetY(curY)
	pdf.SetFont("Arial", "B", 10.5)
	pdf.SetTextColor(8, 13, 27)
	pdf.Cell(0, 6, "Registered Participants")
	pdf.Ln(7)

	pdf.SetFillColor(235, 240, 250)
	pdf.SetTextColor(20, 30, 50)
	pdf.SetFont("Arial", "B", 8.5)
	pdf.CellFormat(44, 7, "Name", "1", 0, "L", true, 0, "")
	pdf.CellFormat(56, 7, "Email", "1", 0, "L", true, 0, "")
	pdf.CellFormat(34, 7, "Category", "1", 0, "L", true, 0, "")
	pdf.CellFormat(32, 7, "Location", "1", 0, "L", true, 0, "")
	pdf.CellFormat(16, 7, "Role", "1", 1, "C", true, 0, "")

	pdf.SetFont("Arial", "", 8.5)
	for _, p := range reg.Participants {
		role := "Member"
		if p.IsTeamLeader {
			role = "Leader"
		}
		loc := p.City
		if p.State != "" {
			loc = p.City + ", " + p.State
		}
		if len(loc) > 20 {
			loc = loc[:17] + "..."
		}
		email := p.Email
		if len(email) > 32 {
			email = email[:29] + "..."
		}
		name := p.FullName
		if len(name) > 25 {
			name = name[:22] + "..."
		}
		pdf.CellFormat(44, 6.5, pdfSafeASCII(name), "1", 0, "L", false, 0, "")
		pdf.CellFormat(56, 6.5, pdfSafeASCII(email), "1", 0, "L", false, 0, "")
		pdf.CellFormat(34, 6.5, pdfSafeASCII(p.ParticipantCategory), "1", 0, "L", false, 0, "")
		pdf.CellFormat(32, 6.5, pdfSafeASCII(loc), "1", 0, "L", false, 0, "")
		pdf.CellFormat(16, 6.5, role, "1", 1, "C", false, 0, "")
	}

	pdf.Ln(7)
	pdf.SetDrawColor(215, 225, 238)
	pdf.Line(14, pdf.GetY(), 196, pdf.GetY())
	pdf.Ln(3)
	pdf.SetFont("Arial", "I", 8)
	pdf.SetTextColor(90, 100, 115)
	if ev.RefundPolicy != nil && strings.TrimSpace(*ev.RefundPolicy) != "" {
		pdf.MultiCell(0, 4, pdfSafeASCII("Refund Policy: "+*ev.RefundPolicy), "", "L", false)
	}
	pdf.MultiCell(0, 4, pdfSafeASCII(fmt.Sprintf(
		"Authorized computer-generated invoice issued by %s for %s. No physical signature is required. Retain Invoice %s for Round 1, Round 2, and Finale verification.",
		companyName, ev.Name, invNo,
	)), "", "L", false)

	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
