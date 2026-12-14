package services

import (
	"bytes"
	_ "embed"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/pmrg/code-for-society/backend/internal/config"
	"github.com/pmrg/code-for-society/backend/internal/models"
	"github.com/signintech/gopdf"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

//go:embed assets/pmrglogo1.png
var pmrgLogoPNG []byte

var pdfISTZone = time.FixedZone("IST", 5*3600+30*60)

// GenerateRegistrationPDF builds an executive branded GST Tax Invoice & Registration Confirmation PDF using gopdf.
func GenerateRegistrationPDF(ev *models.Event, reg *models.Registration, cfgOpt ...*config.Config) ([]byte, error) {
	if ev == nil || reg == nil {
		return nil, fmt.Errorf("event and registration are required for PDF generation")
	}
	var cfg *config.Config
	if len(cfgOpt) > 0 {
		cfg = cfgOpt[0]
	}

	companyName := strings.TrimSpace(ev.Organiser)
	if companyName == "" {
		companyName = "PMRG Solutions"
	}
	companyAddr := "All-India Innovation Code Challenge Desk, India"
	supplierState := ""
	gstin := ""
	sacCode := "998596"
	if cfg != nil {
		if v := strings.TrimSpace(cfg.InvoiceCompanyName); v != "" {
			companyName = v
		}
		if v := strings.TrimSpace(cfg.InvoiceCompanyAddress); v != "" {
			companyAddr = v
		}
		supplierState = strings.TrimSpace(cfg.InvoiceCompanyState)
		gstin = strings.TrimSpace(cfg.InvoiceGSTIN)
		if v := strings.TrimSpace(cfg.InvoiceSACCode); v != "" {
			sacCode = v
		}
	}

	invTime := reg.CreatedAt.In(pdfISTZone)
	if reg.ConfirmedAt != nil && !reg.ConfirmedAt.IsZero() {
		invTime = reg.ConfirmedAt.In(pdfISTZone)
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

	sumBase := initBase
	sumGST := initGST
	sumTotal := initTotal
	var selBase, selGST, selTotal int
	if reg.SelectionPaidAmount > 0 {
		selTotal = reg.SelectionPaidAmount
		selBase = reg.SelectionBaseFeeINR
		selGST = reg.SelectionGSTINR
		if selBase == 0 {
			selBase, selGST = SplitInclusiveGST(selTotal, reg.GSTRatePercent)
		}
		sumBase += selBase
		sumGST += selGST
		sumTotal += selTotal
	}

	hasTax := reg.GSTRatePercent > 0 && sumGST > 0
	docTitle := "PAYMENT RECEIPT"
	docSubtitle := "Official Registration Confirmation Receipt"
	if hasTax {
		docTitle = "TAX INVOICE"
		docSubtitle = "Official GST Tax Invoice & Seat Confirmation"
	}

	var pdf gopdf.GoPdf
	pdf.Start(gopdf.Config{PageSize: *gopdf.PageSizeA4})
	pdf.SetMargins(0, 0, 0, 0)
	pdf.AddPage()

	if err := pdf.AddTTFFontData("GoRegular", goregular.TTF); err != nil {
		return nil, err
	}
	if err := pdf.AddTTFFontData("GoBold", gobold.TTF); err != nil {
		return nil, err
	}
	if err := pdf.AddTTFFontData("GoMono", gomono.TTF); err != nil {
		return nil, err
	}

	const (
		pageW  = 595.28
		leftX  = 40.0
		rightX = pageW - 40.0
		fullW  = rightX - leftX
	)

	// Top dual brand ribbon
	pdfFillRect(&pdf, 0, 0, pageW, 7.5, 10, 19, 42)
	pdfFillRect(&pdf, 0, 7.5, pageW, 2.5, 0, 119, 230)

	// Company Logo (left)
	if len(pmrgLogoPNG) > 0 {
		holder, err := gopdf.ImageHolderByBytes(pmrgLogoPNG)
		if err != nil {
			return nil, err
		}
		if err := pdf.ImageByHolder(holder, leftX, 18, &gopdf.Rect{W: 132, H: 48}); err != nil {
			return nil, err
		}
	}

	// Title + status badge (right)
	if err := pdfDrawAligned(&pdf, "GoBold", 18, 10, 19, 42, 305, 18, 250, 22, docTitle, gopdf.Right); err != nil {
		return nil, err
	}
	if err := pdfDrawAligned(&pdf, "GoRegular", 9.0, 71, 85, 105, 305, 38, 250, 14, docSubtitle, gopdf.Right); err != nil {
		return nil, err
	}

	pillText := "PAID & VERIFIED"
	pillFill := [3]uint8{236, 253, 245}
	pillStroke := [3]uint8{5, 150, 105}
	pillTextRGB := [3]uint8{4, 120, 87}
	if strings.EqualFold(reg.PaymentStatus, "REFUNDED") {
		pillText = "REFUNDED"
		pillFill = [3]uint8{255, 241, 242}
		pillStroke = [3]uint8{225, 29, 72}
		pillTextRGB = [3]uint8{190, 18, 60}
	}
	pdfBoxRect(&pdf, 435, 55, 120, 18, pillFill[0], pillFill[1], pillFill[2], pillStroke[0], pillStroke[1], pillStroke[2], 0.9)
	if err := pdfDrawAligned(&pdf, "GoBold", 8.2, pillTextRGB[0], pillTextRGB[1], pillTextRGB[2], 435, 57, 120, 14, pillText, gopdf.Center); err != nil {
		return nil, err
	}

	// Contact & tax strip
	pdfStrokeLine(&pdf, leftX, 82, rightX, 82, 226, 232, 240, 0.8)
	var stripParts []string
	stripParts = append(stripParts, companyName)
	if ev.ContactEmail != nil && strings.TrimSpace(*ev.ContactEmail) != "" {
		stripParts = append(stripParts, strings.TrimSpace(*ev.ContactEmail))
	}
	if ev.ContactPhone != nil && strings.TrimSpace(*ev.ContactPhone) != "" {
		stripParts = append(stripParts, strings.TrimSpace(*ev.ContactPhone))
	}
	if gstin != "" {
		stripParts = append(stripParts, "GSTIN: "+gstin)
	}
	stripParts = append(stripParts, "SAC: "+sacCode)
	if err := pdfDrawTextAt(&pdf, "GoRegular", 7.6, 71, 85, 105, leftX, 94.5, strings.Join(stripParts, "  |  "), fullW); err != nil {
		return nil, err
	}
	pdfStrokeLine(&pdf, leftX, 103, rightX, 103, 226, 232, 240, 0.8)

	// Summary Highlight Strip
	const stripY = 112.0
	pdfBoxRect(&pdf, leftX, stripY, fullW, 50, 248, 250, 252, 203, 213, 225, 0.9)
	pdfStrokeLine(&pdf, 225, stripY+8, 225, stripY+42, 203, 213, 225, 0.7)
	pdfStrokeLine(&pdf, 386, stripY+8, 386, stripY+42, 203, 213, 225, 0.7)

	if err := pdfDrawTextAt(&pdf, "GoBold", 7.2, 100, 116, 139, leftX+12, stripY+14, "INVOICE NUMBER", 0); err != nil {
		return nil, err
	}
	if err := pdfDrawTextAt(&pdf, "GoBold", 10.5, 10, 19, 42, leftX+12, stripY+28, invNo, 165); err != nil {
		return nil, err
	}
	if err := pdfDrawTextAt(&pdf, "GoMono", 7.2, 71, 85, 105, leftX+12, stripY+41, "Reg: "+reg.RegistrationCode, 165); err != nil {
		return nil, err
	}

	if err := pdfDrawTextAt(&pdf, "GoBold", 7.2, 100, 116, 139, 237, stripY+14, "INVOICE DATE", 0); err != nil {
		return nil, err
	}
	if err := pdfDrawTextAt(&pdf, "GoBold", 10.2, 10, 19, 42, 237, stripY+28, invTime.Format("02 Jan 2006"), 0); err != nil {
		return nil, err
	}
	if err := pdfDrawTextAt(&pdf, "GoRegular", 8.0, 71, 85, 105, 237, stripY+41, invTime.Format("03:04 PM IST"), 0); err != nil {
		return nil, err
	}

	formattedGrandTotal := FormatIndianINR(sumTotal)
	if err := pdfDrawTextAt(&pdf, "GoBold", 7.2, 100, 116, 139, 398, stripY+14, "AMOUNT PAID", 0); err != nil {
		return nil, err
	}
	if err := pdfDrawTextAt(&pdf, "GoBold", 13.0, 0, 82, 204, 398, stripY+29, formattedGrandTotal, 0); err != nil {
		return nil, err
	}
	settleNote := "Verified Full Settlement"
	if reg.GSTRatePercent > 0 {
		settleNote = fmt.Sprintf("Inclusive of %d%% GST", reg.GSTRatePercent)
	}
	if err := pdfDrawTextAt(&pdf, "GoBold", 7.6, 4, 120, 87, 398, stripY+41, settleNote, 0); err != nil {
		return nil, err
	}

	// Two-Column Supplier & Billed To Cards
	const cardY = 172.0
	const cardH = 118.0
	const colW = 250.0
	const rightColX = leftX + colW + 15.28

	pdfDrawCard(&pdf, leftX, cardY, colW, cardH, "ISSUED BY (SUPPLIER)")
	supEmail := "-"
	if ev.ContactEmail != nil && strings.TrimSpace(*ev.ContactEmail) != "" {
		supEmail = strings.TrimSpace(*ev.ContactEmail)
	}
	supOrigin := pdfFallbackDash(supplierState)
	if supOrigin == "-" {
		supOrigin = "India"
	}
	supTaxID := fmt.Sprintf("SAC %s (%d%% GST)", sacCode, reg.GSTRatePercent)
	if gstin != "" {
		supTaxID = fmt.Sprintf("GSTIN %s | SAC %s", gstin, sacCode)
	}
	leftRows := []pdfKVRow{
		{label: "Organiser", value: companyName},
		{label: "Address", value: companyAddr},
		{label: "Support", value: supEmail},
		{label: "Origin", value: supOrigin},
		{label: "Tax Code", value: supTaxID, mono: true},
	}
	if err := pdfDrawKVList(&pdf, leftX+12, cardY+34, 62, colW-74, 17.0, leftRows); err != nil {
		return nil, err
	}

	isSolo := strings.EqualFold(reg.RegistrationType, "solo") || reg.TeamSize == 1
	billedCardTitle := "BILLED TO (TEAM & LEADER)"
	if isSolo {
		billedCardTitle = "BILLED TO (INDIVIDUAL)"
	}
	pdfDrawCard(&pdf, rightColX, cardY, colW, cardH, billedCardTitle)
	billedTitle := leaderName
	if !isSolo && reg.TeamName != "" && !strings.EqualFold(reg.TeamName, leaderName) {
		billedTitle = fmt.Sprintf("%s (%s)", leaderName, reg.TeamName)
	}
	locStr := pdfJoinNonEmpty(", ", leaderCity, leaderState, leaderCountry)
	rightRows := []pdfKVRow{
		{label: "Participant", value: billedTitle},
		{label: "Email", value: reg.TeamLeaderEmail},
		{label: "Phone", value: pdfFallbackDash(leaderPhone)},
		{label: "Supply Place", value: pdfFallbackDash(locStr)},
		{label: "Status", value: fmt.Sprintf("%s | %s", reg.PaymentStatus, reg.RegistrationStatus)},
	}
	if err := pdfDrawKVList(&pdf, rightColX+12, cardY+34, 68, colW-80, 17.0, rightRows); err != nil {
		return nil, err
	}

	// Invoice Line Items & Tax Table
	const tblY = 302.0
	pdfFillRect(&pdf, leftX, tblY, fullW, 22, 10, 19, 42)
	if err := pdfDrawTextAt(&pdf, "GoBold", 8.0, 255, 255, 255, leftX+10, tblY+14, "DESCRIPTION", 0); err != nil {
		return nil, err
	}
	if err := pdfDrawTextAt(&pdf, "GoBold", 8.0, 255, 255, 255, leftX+244, tblY+14, "SAC", 0); err != nil {
		return nil, err
	}
	if err := pdfDrawAligned(&pdf, "GoBold", 8.0, 255, 255, 255, leftX+286, tblY+5, 72, 13, "BASE (INR)", gopdf.Right); err != nil {
		return nil, err
	}
	if err := pdfDrawAligned(&pdf, "GoBold", 8.0, 255, 255, 255, leftX+362, tblY+5, 68, 13, "GST (INR)", gopdf.Right); err != nil {
		return nil, err
	}
	if err := pdfDrawAligned(&pdf, "GoBold", 8.0, 255, 255, 255, leftX+434, tblY+5, 72, 13, "TOTAL (INR)", gopdf.Right); err != nil {
		return nil, err
	}

	curY := tblY + 22
	memberWord := "members"
	if reg.TeamSize == 1 {
		memberWord = "member"
	}
	tierLabel := strings.ToUpper(strings.ReplaceAll(reg.RegistrationType, "_", " "))
	item1Title := fmt.Sprintf("Round 1 Participation (%s, %d %s)", tierLabel, reg.TeamSize, memberWord)
	item1Sub := fmt.Sprintf("[%s] %s - %s", reg.ChallengeSector, reg.ChallengeTitle, ev.Name)

	const r1H = 34.0
	pdfBoxRect(&pdf, leftX, curY, fullW, r1H, 255, 255, 255, 203, 213, 225, 0.8)
	if err := pdfDrawTextAt(&pdf, "GoBold", 8.3, 15, 23, 42, leftX+10, curY+13.5, item1Title, 226); err != nil {
		return nil, err
	}
	if err := pdfDrawTextAt(&pdf, "GoRegular", 7.4, 71, 85, 105, leftX+10, curY+26.0, item1Sub, 226); err != nil {
		return nil, err
	}
	if err := pdfDrawTextAt(&pdf, "GoMono", 7.8, 51, 65, 85, leftX+244, curY+20.0, sacCode, 42); err != nil {
		return nil, err
	}
	if err := pdfDrawAligned(&pdf, "GoRegular", 8.4, 15, 23, 42, leftX+286, curY+10, 72, 14, pdfFormatIndianGroup(initBase)+".00", gopdf.Right); err != nil {
		return nil, err
	}
	if err := pdfDrawAligned(&pdf, "GoRegular", 8.4, 15, 23, 42, leftX+362, curY+10, 68, 14, pdfFormatIndianGroup(initGST)+".00", gopdf.Right); err != nil {
		return nil, err
	}
	if err := pdfDrawAligned(&pdf, "GoBold", 8.6, 15, 23, 42, leftX+434, curY+10, 72, 14, pdfFormatIndianGroup(initTotal)+".00", gopdf.Right); err != nil {
		return nil, err
	}
	curY += r1H

	if selTotal > 0 {
		const r2H = 32.0
		pdfBoxRect(&pdf, leftX, curY, fullW, r2H, 255, 255, 255, 203, 213, 225, 0.8)
		if err := pdfDrawTextAt(&pdf, "GoBold", 8.3, 15, 23, 42, leftX+10, curY+12.5, "Round 2 Shortlist & Prototype Review Fee", 226); err != nil {
			return nil, err
		}
		if err := pdfDrawTextAt(&pdf, "GoRegular", 7.4, 71, 85, 105, leftX+10, curY+24.5, "Stage 2 Selection Qualification Fee", 226); err != nil {
			return nil, err
		}
		if err := pdfDrawTextAt(&pdf, "GoMono", 7.8, 51, 65, 85, leftX+244, curY+19.0, sacCode, 42); err != nil {
			return nil, err
		}
		if err := pdfDrawAligned(&pdf, "GoRegular", 8.4, 15, 23, 42, leftX+286, curY+9, 72, 14, pdfFormatIndianGroup(selBase)+".00", gopdf.Right); err != nil {
			return nil, err
		}
		if err := pdfDrawAligned(&pdf, "GoRegular", 8.4, 15, 23, 42, leftX+362, curY+9, 68, 14, pdfFormatIndianGroup(selGST)+".00", gopdf.Right); err != nil {
			return nil, err
		}
		if err := pdfDrawAligned(&pdf, "GoBold", 8.6, 15, 23, 42, leftX+434, curY+9, 72, 14, pdfFormatIndianGroup(selTotal)+".00", gopdf.Right); err != nil {
			return nil, err
		}
		curY += r2H
	}

	// Tax Subtotals Strip (Taxable + CGST/SGST or IGST)
	var taxLines []string
	taxLines = append(taxLines, fmt.Sprintf("Taxable Subtotal: %s", FormatIndianINR(sumBase)))
	if sumGST > 0 && reg.GSTRatePercent > 0 {
		if supplierState != "" && leaderState != "" && strings.EqualFold(supplierState, leaderState) {
			halfRate := float64(reg.GSTRatePercent) / 2.0
			cgst := sumGST / 2
			sgst := sumGST - cgst
			taxLines = append(taxLines,
				fmt.Sprintf("CGST (%.1f%%): %s", halfRate, FormatIndianINR(cgst)),
				fmt.Sprintf("SGST (%.1f%%): %s", halfRate, FormatIndianINR(sgst)),
			)
		} else if supplierState != "" {
			taxLines = append(taxLines, fmt.Sprintf("IGST (%d%%): %s", reg.GSTRatePercent, FormatIndianINR(sumGST)))
		} else {
			taxLines = append(taxLines, fmt.Sprintf("GST (%d%%): %s", reg.GSTRatePercent, FormatIndianINR(sumGST)))
		}
	} else {
		taxLines = append(taxLines, fmt.Sprintf("GST (%d%%): INR 0.00", reg.GSTRatePercent))
	}
	const taxRowH = 22.0
	pdfBoxRect(&pdf, leftX, curY, fullW, taxRowH, 248, 250, 252, 203, 213, 225, 0.8)
	if err := pdfDrawTextAt(&pdf, "GoRegular", 8.0, 51, 65, 85, leftX+10, curY+14, strings.Join(taxLines, "   |   "), fullW-20); err != nil {
		return nil, err
	}
	curY += taxRowH

	// Amount in Words & Highlighted Total Band
	const totH = 40.0
	pdfBoxRect(&pdf, leftX, curY, fullW, totH, 239, 246, 255, 191, 219, 254, 0.8)
	if err := pdfDrawTextAt(&pdf, "GoBold", 7.3, 71, 85, 105, leftX+10, curY+14, "AMOUNT IN WORDS", 0); err != nil {
		return nil, err
	}
	words := AmountInWordsINR(sumTotal)
	if err := pdfDrawTextAt(&pdf, "GoRegular", 8.2, 15, 23, 42, leftX+10, curY+28, words, 325); err != nil {
		return nil, err
	}
	totalHeading := "TOTAL AMOUNT PAID"
	if hasTax {
		totalHeading = "TOTAL PAID (INCL. GST)"
	}
	if err := pdfDrawAligned(&pdf, "GoBold", 7.6, 71, 85, 105, leftX+350, curY+7, 155, 11, totalHeading, gopdf.Right); err != nil {
		return nil, err
	}
	if err := pdfDrawAligned(&pdf, "GoBold", 12.2, 10, 19, 42, leftX+350, curY+20, 155, 15, formattedGrandTotal, gopdf.Right); err != nil {
		return nil, err
	}
	curY += totH + 10

	// Payment Settlement & Gateway Verification Card
	var orderIDs, txRefs []string
	var providerLabel string
	var verifiedAtStr = invTime.Format("02 Jan 2006, 03:04 PM IST")
	for _, p := range reg.Payments {
		if p.PaymentStatus == "SUCCESS" || p.PaymentStatus == "REFUNDED" {
			if p.OrderID != "" {
				orderIDs = append(orderIDs, p.OrderID)
			}
			if p.TransactionID != "" {
				txRefs = append(txRefs, p.TransactionID)
			}
			providerLabel = pdfFormatProvider(p.Provider)
			if p.VerifiedAt != nil && !p.VerifiedAt.IsZero() {
				verifiedAtStr = p.VerifiedAt.In(pdfISTZone).Format("02 Jan 2006, 03:04 PM IST")
			}
		}
	}
	const settleH = 62.0
	pdfDrawCard(&pdf, leftX, curY, fullW, settleH, "PAYMENT SETTLEMENT & GATEWAY VERIFICATION")
	settleLeft := []pdfKVRow{
		{label: "Order ID(s)", value: pdfFallbackDash(strings.Join(orderIDs, ", ")), mono: true},
		{label: "Transaction(s)", value: pdfFallbackDash(strings.Join(txRefs, ", ")), mono: true},
	}
	if err := pdfDrawKVList(&pdf, leftX+12, curY+35, 72, 175, 16, settleLeft); err != nil {
		return nil, err
	}
	settleRight := []pdfKVRow{
		{label: "Gateway", value: pdfFallbackDash(providerLabel)},
		{label: "Verified At", value: verifiedAtStr},
	}
	if err := pdfDrawKVList(&pdf, leftX+262, curY+35, 62, 180, 16, settleRight); err != nil {
		return nil, err
	}
	curY += settleH + 10

	// Registered Squad Roster
	if curY+38+float64(len(reg.Participants))*18 > 755 {
		pdf.AddPage()
		curY = 36
	}
	pdfFillRect(&pdf, leftX, curY, fullW, 20, 10, 19, 42)
	rosterTitle := "REGISTERED TEAM ROSTER"
	if isSolo {
		rosterTitle = "REGISTERED PARTICIPANT DETAILS"
	}
	if err := pdfDrawTextAt(&pdf, "GoBold", 7.8, 255, 255, 255, leftX+10, curY+13, rosterTitle, 0); err != nil {
		return nil, err
	}
	if err := pdfDrawTextAt(&pdf, "GoBold", 7.8, 255, 255, 255, leftX+220, curY+13, "EMAIL", 0); err != nil {
		return nil, err
	}
	if err := pdfDrawTextAt(&pdf, "GoBold", 7.8, 255, 255, 255, leftX+390, curY+13, "LOCATION", 0); err != nil {
		return nil, err
	}
	if err := pdfDrawAligned(&pdf, "GoBold", 7.8, 255, 255, 255, leftX+460, curY+4, 46, 12, "ROLE", gopdf.Center); err != nil {
		return nil, err
	}
	curY += 20

	for idx, p := range reg.Participants {
		if curY+20 > 760 {
			pdf.AddPage()
			curY = 36
		}
		bg := uint8(255)
		if idx%2 == 1 {
			bg = 248
		}
		pdfBoxRect(&pdf, leftX, curY, fullW, 18, bg, bg, 252, 226, 232, 240, 0.7)
		role := "Member"
		if isSolo {
			role = "Individual"
		} else if p.IsTeamLeader {
			role = "Leader"
		}
		loc := pdfJoinNonEmpty(", ", p.City, p.State)
		if err := pdfDrawTextAt(&pdf, "GoBold", 7.7, 15, 23, 42, leftX+10, curY+12, fmt.Sprintf("%s (%s)", p.FullName, p.ParticipantCategory), 204); err != nil {
			return nil, err
		}
		if err := pdfDrawTextAt(&pdf, "GoRegular", 7.5, 51, 65, 85, leftX+220, curY+12, p.Email, 164); err != nil {
			return nil, err
		}
		if err := pdfDrawTextAt(&pdf, "GoRegular", 7.5, 71, 85, 105, leftX+390, curY+12, pdfFallbackDash(loc), 68); err != nil {
			return nil, err
		}
		if err := pdfDrawAligned(&pdf, "GoBold", 7.5, 0, 82, 204, leftX+460, curY+2.5, 46, 13, role, gopdf.Center); err != nil {
			return nil, err
		}
		curY += 18
	}

	// Footer / Refund Policy Note
	noteY := 762.0
	if curY > 740 {
		noteY = curY + 12
		if noteY > 785 {
			pdf.AddPage()
			noteY = 48
		}
	}
	pdfStrokeLine(&pdf, leftX, noteY, rightX, noteY, 203, 213, 225, 0.8)
	policyLine := "Retain Invoice " + invNo + " for Round 1, Round 2, and Grand Finale verification."
	if ev.RefundPolicy != nil && strings.TrimSpace(*ev.RefundPolicy) != "" {
		policyLine = "Policy: " + strings.TrimSpace(*ev.RefundPolicy)
	}
	if err := pdfDrawAligned(&pdf, "GoRegular", 7.4, 71, 85, 105, leftX, noteY+7, fullW, 12, policyLine, gopdf.Center); err != nil {
		return nil, err
	}
	if err := pdfDrawAligned(&pdf, "GoBold", 7.4, 100, 116, 139, leftX, noteY+21, fullW, 12,
		fmt.Sprintf("Computer-generated Tax Invoice / Receipt issued by %s for %s. No physical signature required.", companyName, ev.Name),
		gopdf.Center); err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	if _, err := pdf.WriteTo(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// FormatIndianINR formats whole-rupee INR with Indian lakh/crore comma grouping (e.g. "INR 1,23,456.00").
func FormatIndianINR(amount int) string {
	neg := amount < 0
	if neg {
		amount = -amount
	}
	prefix := "INR "
	if neg {
		prefix = "-INR "
	}
	return fmt.Sprintf("%s%s.00", prefix, pdfFormatIndianGroup(amount))
}

func pdfFormatIndianGroup(n int) string {
	if n < 0 {
		n = -n
	}
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	lastThree := s[len(s)-3:]
	rest := s[:len(s)-3]
	var groups []string
	for len(rest) > 2 {
		groups = append([]string{rest[len(rest)-2:]}, groups...)
		rest = rest[:len(rest)-2]
	}
	if rest != "" {
		groups = append([]string{rest}, groups...)
	}
	return strings.Join(groups, ",") + "," + lastThree
}

// AmountInWordsINR converts a whole-INR amount into Indian English words (Lakh/Crore).
func AmountInWordsINR(amount int) string {
	if amount < 0 {
		amount = -amount
	}
	return "Rupees " + pdfNumberToWordsIndian(amount) + " Only"
}

func pdfNumberToWordsIndian(n int) string {
	if n == 0 {
		return "Zero"
	}
	ones := []string{
		"", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten",
		"Eleven", "Twelve", "Thirteen", "Fourteen", "Fifteen", "Sixteen", "Seventeen", "Eighteen", "Nineteen",
	}
	tens := []string{"", "", "Twenty", "Thirty", "Forty", "Fifty", "Sixty", "Seventy", "Eighty", "Ninety"}
	twoDigits := func(v int) string {
		if v < 20 {
			return ones[v]
		}
		if v%10 == 0 {
			return tens[v/10]
		}
		return tens[v/10] + " " + ones[v%10]
	}
	var parts []string
	if crore := n / 10000000; crore > 0 {
		parts = append(parts, pdfNumberToWordsIndian(crore)+" Crore")
		n %= 10000000
	}
	if lakh := n / 100000; lakh > 0 {
		parts = append(parts, twoDigits(lakh)+" Lakh")
		n %= 100000
	}
	if thousand := n / 1000; thousand > 0 {
		parts = append(parts, twoDigits(thousand)+" Thousand")
		n %= 1000
	}
	if hundred := n / 100; hundred > 0 {
		parts = append(parts, ones[hundred]+" Hundred")
		n %= 100
	}
	if n > 0 {
		parts = append(parts, twoDigits(n))
	}
	return strings.Join(parts, " ")
}

type pdfKVRow struct {
	label string
	value string
	mono  bool
}

func pdfFillRect(pdf *gopdf.GoPdf, x, y, w, h float64, r, g, b uint8) {
	pdf.SetFillColor(r, g, b)
	pdf.RectFromUpperLeftWithStyle(x, y, w, h, "F")
}

func pdfBoxRect(pdf *gopdf.GoPdf, x, y, w, h float64, fr, fg, fb, sr, sg, sb uint8, lw float64) {
	pdf.SetFillColor(fr, fg, fb)
	pdf.SetStrokeColor(sr, sg, sb)
	pdf.SetLineWidth(lw)
	pdf.RectFromUpperLeftWithStyle(x, y, w, h, "FD")
}

func pdfStrokeLine(pdf *gopdf.GoPdf, x1, y1, x2, y2 float64, r, g, b uint8, lw float64) {
	pdf.SetStrokeColor(r, g, b)
	pdf.SetLineWidth(lw)
	pdf.Line(x1, y1, x2, y2)
}

func pdfDrawCard(pdf *gopdf.GoPdf, x, y, w, h float64, title string) {
	pdfBoxRect(pdf, x, y, w, h, 255, 255, 255, 203, 213, 225, 0.8)
	pdfFillRect(pdf, x+0.5, y+0.5, w-1, 21, 241, 245, 249)
	pdfStrokeLine(pdf, x, y+21.5, x+w, y+21.5, 203, 213, 225, 0.7)
	_ = pdfDrawTextAt(pdf, "GoBold", 7.8, 10, 19, 42, x+12, y+14, title, 0)
}

func pdfDrawTextAt(pdf *gopdf.GoPdf, font string, size float64, r, g, b uint8, x, y float64, text string, maxW float64) error {
	if err := pdf.SetFont(font, "", size); err != nil {
		return err
	}
	if maxW > 0 {
		text = pdfTruncateToFit(pdf, text, maxW)
	} else {
		text = pdfCleanText(text)
	}
	pdf.SetTextColor(r, g, b)
	pdf.SetXY(x, y)
	return pdf.Text(text)
}

func pdfDrawAligned(pdf *gopdf.GoPdf, font string, size float64, r, g, b uint8, x, y, w, h float64, text string, align int) error {
	if err := pdf.SetFont(font, "", size); err != nil {
		return err
	}
	text = pdfTruncateToFit(pdf, text, w)
	pdf.SetTextColor(r, g, b)
	pdf.SetXY(x, y)
	return pdf.CellWithOption(&gopdf.Rect{W: w, H: h}, text, gopdf.CellOption{Align: align | gopdf.Middle})
}

func pdfDrawKVList(pdf *gopdf.GoPdf, x, startY, labelW, valW, rowStep float64, rows []pdfKVRow) error {
	y := startY
	for _, row := range rows {
		if err := pdfDrawTextAt(pdf, "GoRegular", 7.6, 100, 116, 139, x, y, row.label, labelW-4); err != nil {
			return err
		}
		fontName, fontSize := "GoBold", 7.8
		if row.mono {
			fontName, fontSize = "GoMono", 6.8
		}
		if err := pdfDrawTextAt(pdf, fontName, fontSize, 15, 23, 42, x+labelW, y, row.value, valW); err != nil {
			return err
		}
		y += rowStep
	}
	return nil
}

func pdfCleanText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
}

func pdfTruncateToFit(pdf *gopdf.GoPdf, s string, maxW float64) string {
	s = pdfCleanText(s)
	if maxW <= 0 || s == "" {
		return s
	}
	w, err := pdf.MeasureTextWidth(s)
	if err != nil || w <= maxW {
		return s
	}
	runes := []rune(s)
	for len(runes) > 3 {
		runes = runes[:len(runes)-1]
		cand := string(runes) + "..."
		w, err := pdf.MeasureTextWidth(cand)
		if err == nil && w <= maxW {
			return cand
		}
	}
	return s
}

func pdfFallbackDash(s string) string {
	s = pdfCleanText(s)
	if s == "" {
		return "-"
	}
	return s
}

func pdfJoinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if c := pdfCleanText(p); c != "" {
			out = append(out, c)
		}
	}
	return strings.Join(out, sep)
}

func pdfFormatProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "cashfree":
		return "Cashfree Payments (INR)"
	case "dummy":
		return "Development Test Gateway"
	default:
		if strings.TrimSpace(provider) == "" {
			return "Verified Gateway"
		}
		return strings.ToUpper(provider)
	}
}
