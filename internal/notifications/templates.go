package notifications

import (
	"fmt"
	"html"
	"strings"
)

func renderTemplate(key TemplateKey, name string, vars map[string]string, frontendURL string) (string, string, string) {
	if name == "" {
		name = "Participant"
	}
	get := func(k, def string) string {
		if v, ok := vars[k]; ok && v != "" {
			return v
		}
		return def
	}
	esc := html.EscapeString
	baseURL := strings.TrimRight(strings.TrimSpace(frontendURL), "/")
	if baseURL == "" {
		baseURL = "https://event.pmrgsolutions.in"
	}
	isSolo := strings.EqualFold(get("registration_type", ""), "solo")
	entryLabel := "team"
	entryNoun := "squad"
	appLabel := "team application"
	if isSolo {
		entryLabel = "individual entry"
		entryNoun = "entry"
		appLabel = "individual application"
	}

	var subject, textBody, badge, badgeColor, heading, bodyHTML, ctaLabel, ctaURL string

	switch key {
	case TplOTPVerification:
		otp := get("otp", "******")
		ttl := get("ttl_minutes", "10")
		subject = "Your All-India Innovation Code Challenge Verification Code"
		textBody = fmt.Sprintf("Hello %s,\n\nYour one-time verification code is: %s\n\nThis code expires in %s minutes and can only be used once.\n\nIf you did not request this code, please ignore this message.\n\n— PMRG Solutions", name, otp, ttl)
		badge = "SECURITY VERIFICATION"
		badgeColor = "#00D4FF"
		heading = "Verify Your Email Address"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 20px;color:#AAB4C8;font-size:15px;line-height:1.6;">Use the one-time verification code below to sign in to your All-India Innovation Code Challenge account:</p>
			<div style="margin:0 0 22px;padding:20px;border-radius:14px;background:#080D1B;border:1px solid rgba(0,212,255,0.35);text-align:center;">
				<span style="font-family:'Courier New',monospace;font-size:34px;font-weight:800;letter-spacing:10px;color:#00D4FF;">%s</span>
			</div>
			<p style="margin:0;color:#8E9BB5;font-size:13px;line-height:1.6;">This code expires in <strong style="color:#FFFFFF;">%s minutes</strong> and can only be used once. If you did not request it, you can safely ignore this email.</p>`,
			esc(name), esc(otp), esc(ttl))

	case TplRegistrationStarted:
		subject = "Draft Saved — All-India Innovation Code Challenge"
		textBody = fmt.Sprintf("Hello %s,\n\nYour registration draft for All-India Innovation Code Challenge has been saved. Resume at %s/register\n\n— PMRG Solutions", name, baseURL)
		badge = "DRAFT SAVED"
		badgeColor = "#00D4FF"
		heading = "Your Registration Draft Is Saved"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">We saved your registration progress for the <strong style="color:#FFFFFF;">All-India Innovation Code Challenge</strong>. You can sign back in with your email at any time before draft expiry to complete your entry.</p>`, esc(name))
		ctaLabel = "Resume Registration"
		ctaURL = baseURL + "/register"

	case TplPaymentSuccessful:
		amt := get("amount", "0")
		ord := get("order_id", "-")
		tx := get("transaction_id", "-")
		regCode := get("registration_code", "-")
		chTitle := get("challenge_title", "Selected Challenge Track")
		stage := get("payment_stage", "Registration Fee")
		subject = fmt.Sprintf("Payment Verified (%s) — All-India Innovation Code Challenge", chTitle)
		textBody = fmt.Sprintf("Hello %s,\n\nYour %s payment of ₹%s for \"%s\" (Ref: %s, Order: %s, Tx: %s) has been verified.\n\n— PMRG Solutions", name, stage, amt, chTitle, regCode, ord, tx)
		badge = "PAYMENT VERIFIED"
		badgeColor = "#10B981"
		heading = "Payment Received Successfully"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;">Your payment for <strong style="color:#FFFFFF;">%s</strong> has been verified.</p>
			%s`,
			esc(name),
			esc(chTitle),
			renderKVTable([][2]string{
				{"Challenge Track", esc(chTitle)},
				{"Registration ID", esc(regCode)},
				{"Payment Stage", esc(stage)},
				{"Amount Paid", "&#8377;" + esc(amt)},
				{"Order ID", esc(ord)},
				{"Transaction Ref", esc(tx)},
			}))
		ctaLabel = "Open Participant Dashboard"
		ctaURL = baseURL + "/dashboard"

	case TplRegistrationConfirmed:
		regCode := get("registration_code", "-")
		chTitle := get("challenge_title", "-")
		rawRegType := strings.ToLower(get("registration_type", "-"))
		regType := strings.ToUpper(strings.ReplaceAll(rawRegType, "_", " "))
		if rawRegType == "solo" {
			regType = "INDIVIDUAL (SOLO)"
		} else if rawRegType == "team_2" {
			regType = "TEAM OF 2"
		} else if rawRegType == "team_4" {
			regType = "TEAM OF 4"
		}
		amt := get("amount", "0")
		stageLabel := get("payment_stage", "")
		stageLine := ""
		stageTextLine := ""
		if stageLabel != "" {
			stageLine = fmt.Sprintf(` (%s)`, esc(stageLabel))
			stageTextLine = fmt.Sprintf(" (%s)", stageLabel)
		}
		subject = fmt.Sprintf("Registration Confirmed%s (%s) — All-India Innovation Code Challenge", stageTextLine, regCode)
		textBody = fmt.Sprintf("Hello %s,\n\nYour registration%s is confirmed!\n\nRegistration ID: %s\nChallenge: %s\nRegistration Type: %s\nAmount Paid: ₹%s\n\nSign in anytime at %s/dashboard using this email via Email OTP (no password needed if you are a team member) to view team status, submit rounds, and download your confirmation PDF.\n\n— PMRG Solutions",
			name, stageTextLine, regCode, chTitle, regType, amt, baseURL)
		badge = "REGISTRATION CONFIRMED"
		badgeColor = "#10B981"
		heading = "You're Officially Registered!"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;">Your entry for the <strong style="color:#FFFFFF;">All-India Innovation Code Challenge</strong>%s is confirmed. Keep your Registration ID handy for all rounds.</p>
			%s
			<p style="margin:16px 0 0;color:#8E9BB5;font-size:13px;line-height:1.6;">Sign in anytime to your Participant Dashboard using this email via <strong style="color:#FFFFFF;">Email OTP</strong> (no password needed for added team members) to download your confirmation PDF, view team status, and submit rounds.</p>`,
			esc(name),
			stageLine,
			renderKVTable([][2]string{
				{"Registration ID", esc(regCode)},
				{"Selected Track", esc(chTitle)},
				{"Participation Tier", esc(regType)},
				{"Amount Paid", "&#8377;" + esc(amt)},
			}))
		ctaLabel = "View Dashboard & Download PDF"
		ctaURL = baseURL + "/dashboard"

	case TplPaymentFailed:
		ord := get("order_id", "-")
		regCode := get("registration_code", "-")
		chTitle := get("challenge_title", "Selected Challenge Track")
		stage := get("payment_stage", "Registration Fee")
		subject = fmt.Sprintf("Payment Failed (%s) — All-India Innovation Code Challenge", chTitle)
		textBody = fmt.Sprintf("Hello %s,\n\nYour %s attempt for \"%s\" (Ref: %s, Order: %s) did not succeed. Your registration draft is preserved and you can retry at %s/dashboard\n\n— PMRG Solutions", name, stage, chTitle, regCode, ord, baseURL)
		badge = "PAYMENT FAILED"
		badgeColor = "#EF4444"
		heading = "Payment Attempt Unsuccessful"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;">Your payment attempt did not complete. Your registration details for <strong style="color:#FFFFFF;">%s</strong> are safely preserved&mdash;you can retry payment anytime.</p>
			%s`,
			esc(name), esc(chTitle),
			renderKVTable([][2]string{
				{"Challenge Track", esc(chTitle)},
				{"Registration ID", esc(regCode)},
				{"Payment Stage", esc(stage)},
				{"Order ID", esc(ord)},
			}))
		ctaLabel = "Retry Payment"
		ctaURL = baseURL + "/dashboard"

	case TplPaymentPending:
		ord := get("order_id", "-")
		regCode := get("registration_code", "-")
		chTitle := get("challenge_title", "Selected Challenge Track")
		stage := get("payment_stage", "Registration Fee")
		subject = fmt.Sprintf("Payment Pending Confirmation (%s) — All-India Innovation Code Challenge", chTitle)
		textBody = fmt.Sprintf("Hello %s,\n\nYour %s payment for \"%s\" (Ref: %s, Order: %s) is currently pending confirmation. Check status at %s/dashboard\n\n— PMRG Solutions", name, stage, chTitle, regCode, ord, baseURL)
		badge = "PAYMENT PENDING"
		badgeColor = "#F59E0B"
		heading = "Payment Awaiting Confirmation"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;">Your payment for <strong style="color:#FFFFFF;">%s</strong> is currently awaiting confirmation from the bank/gateway. Please check your dashboard before initiating another attempt.</p>
			%s`,
			esc(name), esc(chTitle),
			renderKVTable([][2]string{
				{"Challenge Track", esc(chTitle)},
				{"Registration ID", esc(regCode)},
				{"Payment Stage", esc(stage)},
				{"Order ID", esc(ord)},
			}))
		ctaLabel = "Check Payment Status"
		ctaURL = baseURL + "/dashboard"

	case TplPaymentRetry:
		ord := get("order_id", "-")
		subject = "Payment Retry Initiated — All-India Innovation Code Challenge"
		textBody = fmt.Sprintf("Hello %s,\n\nA new payment attempt (Order: %s) has been initiated for your registration.\n\n— PMRG Solutions", name, ord)
		badge = "PAYMENT RETRY"
		badgeColor = "#00D4FF"
		heading = "New Payment Attempt Initiated"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;">A new payment order (<strong style="color:#FFFFFF;">%s</strong>) has been created for your registration.</p>`,
			esc(name), esc(ord))
		ctaLabel = "Complete Checkout"
		ctaURL = baseURL + "/register"

	case TplRegistrationReminder:
		subject = "Complete Your All-India Innovation Code Challenge Registration"
		textBody = fmt.Sprintf("Hello %s,\n\nYou have an incomplete registration draft. Resume at %s/register before it expires.\n\n— PMRG Solutions", name, baseURL)
		badge = "ACTION REMINDER"
		badgeColor = "#F59E0B"
		heading = "Complete Your Registration"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;">You have an incomplete registration draft for the <strong style="color:#FFFFFF;">All-India Innovation Code Challenge</strong>. Resume where you left off to lock in your spot.</p>`, esc(name))
		ctaLabel = "Finish Registration"
		ctaURL = baseURL + "/register"

	case TplRound1Reminder:
		msg := get("message", "This is a reminder regarding your Round 1 one-page problem pitch deliverable.")
		subject = "Round 1 Proposal Reminder — All-India Innovation Code Challenge"
		textBody = fmt.Sprintf("Hello %s,\n\n%s\n\n— PMRG Solutions", name, msg)
		badge = "ROUND 1 REMINDER"
		badgeColor = "#00D4FF"
		heading = "Round 1 Problem Pitch Deliverable"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;white-space:pre-line;">%s</p>`, esc(name), esc(msg))
		ctaLabel = "Open Dashboard"
		ctaURL = baseURL + "/dashboard"

	case TplShortlistingAnnouncement:
		msg := get("message", "Check your Participant Dashboard for Round 2 shortlisting status.")
		subject = "Shortlisting Update — All-India Innovation Code Challenge"
		textBody = fmt.Sprintf("Hello %s,\n\n%s\n\n— PMRG Solutions", name, msg)
		badge = "SHORTLISTING UPDATE"
		badgeColor = "#8B5CF6"
		heading = "Round 2 Shortlisting Update"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;white-space:pre-line;">%s</p>`, esc(name), esc(msg))
		ctaLabel = "View Shortlist Status"
		ctaURL = baseURL + "/dashboard"

	case TplFinaleInvitation:
		msg := get("message", "Congratulations on advancing! Please view your Participant Dashboard for Round 3 Grand Finale details.")
		subject = "Finale & Awards Invitation - All-India Innovation Code Challenge"
		textBody = fmt.Sprintf("Hello %s,\n\n%s\n\n- PMRG Solutions", name, msg)
		badge = "GRAND FINALE INVITATION"
		badgeColor = "#10B981"
		heading = "Congratulations - You're Invited to the Finale!"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;white-space:pre-line;">%s</p>`, esc(name), esc(msg))
		ctaLabel = "View Finale Details"
		ctaURL = baseURL + "/dashboard"

	case TplPasswordChanged:
		subject = "Security Alert: Your Password Was Updated - All-India Innovation Code Challenge"
		textBody = fmt.Sprintf("Hello %s,\n\nYour account password was successfully reset. If you did not perform this action, contact support immediately.\n\n- PMRG Solutions", name)
		badge = "SECURITY ALERT"
		badgeColor = "#F59E0B"
		heading = "Your Account Password Was Updated"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Your All-India Innovation Code Challenge account password was just updated, and older sessions were signed out for your protection.</p>
			<p style="margin:0;color:#8E9BB5;font-size:13px;">If this was not you, please reset your password immediately or reach out via our Contact page.</p>`, esc(name))
		ctaLabel = "Open Dashboard"
		ctaURL = baseURL + "/dashboard"

	case TplApplicationSubmitted:
		code := get("registration_code", "-")
		ch := get("challenge", "Selected Track")
		fee := get("initial_fee", "0")
		subject = fmt.Sprintf("Application Received (%s) - All-India Innovation Code Challenge", code)
		textBody = fmt.Sprintf("Hello %s,\n\nYour %s (%s) for %s has been submitted and is currently under organiser review. Once reviewed, payment confirmation (Rs.%s) will be unlocked in your Dashboard.\n\nTeam members can sign in anytime at %s/dashboard using this email via Email OTP (no password needed) to view team details and live status.\n\n- PMRG Solutions", name, appLabel, code, ch, fee, baseURL)
		badge = "APPLICATION RECEIVED"
		badgeColor = "#00D4FF"
		heading = "Application Submitted for Review"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Your %s for <strong style="color:#FFFFFF;">%s</strong> (<strong style="color:#00D4FF;">%s</strong>) is submitted and under review.</p>
			<p style="margin:0 0 12px;color:#AAB4C8;font-size:14px;">Visit your Dashboard (Fee tier: &#8377;%s) to track approval updates. Added as a team member? You can sign in directly using this email via <strong style="color:#FFFFFF;">Email OTP</strong> (no password required).</p>`, esc(name), esc(appLabel), esc(ch), esc(code), esc(fee))
		ctaLabel = "Track Application in Dashboard"
		ctaURL = baseURL + "/dashboard"

	case TplPaymentWillingnessCheck:
		code := get("registration_code", "-")
		fee := get("initial_fee", "0")
		selFee := get("selection_fee", "0")
		note := get("note", "")
		subject = fmt.Sprintf("Cohort Seat Priority Invitation (%s) - All-India Innovation Code Challenge", code)
		textBody = fmt.Sprintf("Hello %s,\n\nYour %s (%s) passed initial screening for our upcoming Cohort! Please confirm your Seat Priority in your Dashboard for the upcoming payment window (Rs.%s incl. GST%s). Confirmed %s are unlocked ahead of the general waitlist. %s\n\nConfirm at %s/dashboard\n\n- PMRG Solutions",
			name, entryLabel, code, fee,
			func() string {
				if selFee != "0" && selFee != "" {
					return fmt.Sprintf(", plus Rs.%s if shortlisted for Round 2", selFee)
				}
				return ""
			}(),
			func() string {
				if isSolo {
					return "participants"
				}
				return "squads"
			}(), note, baseURL)
		badge = "COHORT SEAT PRIORITY"
		badgeColor = "#00D4FF"
		heading = "Confirm Your Cohort Seat Priority"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 14px;color:#AAB4C8;font-size:15px;line-height:1.6;">Your %s (<strong style="color:#FFFFFF;">%s</strong>) passed initial screening for our upcoming cohort! The Round 1 participation fee is <strong style="color:#00D4FF;">&#8377;%s</strong> (inclusive of GST)%s.</p>
			<p style="margin:0 0 14px;color:#AAB4C8;font-size:14px;">Log into your Dashboard and click <strong>Confirm Seat Priority</strong> so your %s is unlocked in this batch ahead of the waitlist.</p>
			%s`, esc(name), esc(entryLabel), esc(code), esc(fee),
			func() string {
				if selFee != "0" && selFee != "" {
					return fmt.Sprintf(" (+ &#8377;%s only if shortlisted for Round 2)", esc(selFee))
				}
				return ""
			}(),
			esc(entryNoun),
			func() string {
				if note == "" {
					return ""
				}
				return fmt.Sprintf(`<p style="margin:0;color:#8E9BB5;font-size:13px;">Organiser Note: %s</p>`, esc(note))
			}())
		ctaLabel = "Confirm Seat Priority"
		ctaURL = baseURL + "/dashboard"

	case TplPaymentUnlocked:
		code := get("registration_code", "-")
		fee := get("initial_fee", "0")
		due := get("due_at", "the notified deadline")
		note := get("note", "")
		subject = fmt.Sprintf("Approved! Payment Pass Unlocked (%s) - All-India Innovation Code Challenge", code)
		textBody = fmt.Sprintf("Hello %s,\n\nGreat news! Payment has been activated for %s. The Team Leader (or solo participant) should complete Rs.%s before %s in the Dashboard to confirm the seat and unlock Round 1. %s\n\nView or pay at %s/dashboard (sign in via Email OTP with this email).\n\n- PMRG Solutions", name, code, fee, due, note, baseURL)
		badge = "PAYMENT ACTIVATED"
		badgeColor = "#10B981"
		heading = "Your Payment Pass Is Now Active"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 14px;color:#AAB4C8;font-size:15px;line-height:1.6;">Your application <strong style="color:#00D4FF;">%s</strong> has been approved for payment. The Team Leader (or solo participant) must complete <strong style="color:#FFFFFF;">&#8377;%s</strong> before <strong style="color:#FFFFFF;">%s</strong> to confirm your seat and unlock Round 1.</p>
			<p style="margin:0 0 12px;color:#8E9BB5;font-size:13px;">All participants can sign in at the Dashboard using <strong style="color:#FFFFFF;">Email OTP</strong> with this registered email.</p>
			%s`, esc(name), esc(code), esc(fee), esc(due),
			func() string {
				if note == "" {
					return ""
				}
				return fmt.Sprintf(`<p style="margin:0;color:#8E9BB5;font-size:13px;">Organiser Note: %s</p>`, esc(note))
			}())
		ctaLabel = "Complete Payment Now"
		ctaURL = baseURL + "/dashboard"

	case TplPaymentExpired:
		code := get("registration_code", "-")
		chTitle := get("challenge_title", "")
		reason := get("reason", "The payment window expired before payment was completed (or was placed on hold).")
		chPart := ""
		if chTitle != "" {
			chPart = fmt.Sprintf(" (%s)", chTitle)
		}
		subject = fmt.Sprintf("Payment Window Closed (%s) - All-India Innovation Code Challenge", code)
		textBody = fmt.Sprintf("Hello %s,\n\nUpdate regarding registration %s%s: %s\n\nIf you need assistance or a deadline extension, contact us at %s/contact\n\n- PMRG Solutions", name, code, chPart, reason, baseURL)
		badge = "PAYMENT STATUS UPDATE"
		badgeColor = "#F59E0B"
		heading = "Payment Window Closed"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 14px;color:#AAB4C8;font-size:15px;line-height:1.6;">For registration <strong style="color:#FFFFFF;">%s%s</strong>: %s</p>`, esc(name), esc(code), esc(chPart), esc(reason))
		ctaLabel = "Contact Support"
		ctaURL = baseURL + "/contact"

	case TplSubmissionReceived:
		round := get("round_number", "1")
		title := get("title", "Solution")
		code := get("registration_code", "-")
		subject = fmt.Sprintf("Round %s Submission Saved (%s) - All-India Innovation Code Challenge", round, code)
		textBody = fmt.Sprintf("Hello %s,\n\nYour Round %s submission \"%s\" for %s has been saved successfully.\n\nView status at %s/dashboard\n\n- PMRG Solutions", name, round, title, code, baseURL)
		badge = fmt.Sprintf("ROUND %s SUBMISSION SAVED", esc(round))
		badgeColor = "#00D4FF"
		heading = "Your Submission Has Been Recorded"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 14px;color:#AAB4C8;font-size:15px;line-height:1.6;">We received your <strong style="color:#FFFFFF;">Round %s</strong> submission <strong style="color:#00D4FF;">%s</strong> (%s). Our judging panel will review it after the round window.</p>`, esc(name), esc(round), esc(title), esc(code))
		ctaLabel = "View Dashboard"
		ctaURL = baseURL + "/dashboard"

	case TplAdminInquiryAlert:
		senderName := get("sender_name", "Participant")
		sender := get("sender_email", "unknown")
		subj := get("subject", "Inquiry")
		msg := get("message", "")
		subject = fmt.Sprintf("[Admin Alert] New Contact Inquiry: %s", subj)
		textBody = fmt.Sprintf("Hello %s,\n\nNew contact inquiry from %s (%s):\n\nSubject: %s\n\n%s\n\nManage in %s/admin", name, senderName, sender, subj, msg, baseURL)
		badge = "ADMIN INQUIRY ALERT"
		badgeColor = "#4263FF"
		heading = "New Contact Inquiry Received"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 12px;color:#AAB4C8;font-size:14px;"><strong style="color:#FFFFFF;">From:</strong> %s (%s)</p>
			<p style="margin:0 0 12px;color:#AAB4C8;font-size:14px;"><strong style="color:#FFFFFF;">Subject:</strong> %s</p>
			<p style="margin:0;color:#AAB4C8;font-size:14px;white-space:pre-line;">%s</p>`, esc(senderName), esc(sender), esc(subj), esc(msg))
		ctaLabel = "Open Admin Console"
		ctaURL = baseURL + "/admin"

	case TplAdminFinanceAlert:
		ord := get("order_id", "-")
		details := get("details", "Payment anomaly or webhook mismatch detected.")
		subject = fmt.Sprintf("[FINANCE ALERT] Payment Issue on Order %s", ord)
		textBody = fmt.Sprintf("Finance Alert for Order %s:\n\n%s\n\nInspect immediately at %s/admin", ord, details, baseURL)
		badge = "FINANCE ALERT"
		badgeColor = "#EF4444"
		heading = "Payment Anomaly Detected"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 12px;color:#AAB4C8;font-size:14px;"><strong style="color:#FFFFFF;">Order ID:</strong> %s</p>
			<p style="margin:0;color:#FCA5A5;font-size:14px;">%s</p>`, esc(ord), esc(details))
		ctaLabel = "Inspect in Admin Console"
		ctaURL = baseURL + "/admin"

	case TplAdminApplicationAlert:
		code := get("registration_code", "-")
		chTitle := get("challenge_title", "Challenge")
		regType := get("registration_type", "solo")
		leaderName := get("leader_name", "Applicant")
		leaderEmail := get("leader_email", "-")
		subject = fmt.Sprintf("[Admin Review Needed] New Application %s (%s)", code, chTitle)
		textBody = fmt.Sprintf("Hello %s,\n\nA new %s application (%s) for %s was submitted by %s (%s) and is waiting for review/payment unlock.\n\nReview in Admin Console: %s/admin", name, regType, code, chTitle, leaderName, leaderEmail, baseURL)
		badge = "REVIEW REQUIRED"
		badgeColor = "#F59E0B"
		heading = "New Application Pending Review"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 12px;color:#AAB4C8;font-size:14px;"><strong style="color:#FFFFFF;">Registration ID:</strong> <span style="color:#00D4FF;">%s</span></p>
			<p style="margin:0 0 12px;color:#AAB4C8;font-size:14px;"><strong style="color:#FFFFFF;">Challenge:</strong> %s (%s)</p>
			<p style="margin:0;color:#AAB4C8;font-size:14px;"><strong style="color:#FFFFFF;">Applicant:</strong> %s (%s)</p>`, esc(code), esc(chTitle), esc(regType), esc(leaderName), esc(leaderEmail))
		ctaLabel = "Open Admin Review"
		ctaURL = baseURL + "/admin"

	case TplAdminSubmissionAlert:
		code := get("registration_code", "-")
		round := get("round_number", "1")
		title := get("title", "Submission")
		leaderName := get("leader_name", "Participant")
		leaderEmail := get("leader_email", "-")
		subject = fmt.Sprintf("[Admin Alert] Round %s Submission Received (%s)", round, code)
		textBody = fmt.Sprintf("Hello %s,\n\nRound %s submission \"%s\" was submitted for %s by %s (%s).\n\nReview in Admin Console: %s/admin", name, round, title, code, leaderName, leaderEmail, baseURL)
		badge = "SUBMISSION RECEIVED"
		badgeColor = "#00D4FF"
		heading = fmt.Sprintf("Round %s Submission Received", round)
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 12px;color:#AAB4C8;font-size:14px;"><strong style="color:#FFFFFF;">Registration ID:</strong> <span style="color:#00D4FF;">%s</span></p>
			<p style="margin:0 0 12px;color:#AAB4C8;font-size:14px;"><strong style="color:#FFFFFF;">Title:</strong> %s</p>
			<p style="margin:0;color:#AAB4C8;font-size:14px;"><strong style="color:#FFFFFF;">Submitted By:</strong> %s (%s)</p>`, esc(code), esc(title), esc(leaderName), esc(leaderEmail))
		ctaLabel = "Review Submission"
		ctaURL = baseURL + "/admin"

	case TplAdminPaymentAlert:
		ord := get("order_id", "-")
		txID := get("transaction_id", "-")
		amount := get("amount", "0")
		stage := get("payment_stage", "Initial Entry Fee")
		code := get("registration_code", "-")
		chTitle := get("challenge_title", "Challenge")
		leaderName := get("leader_name", "Participant")
		leaderEmail := get("leader_email", "-")
		subject = fmt.Sprintf("[Payment Confirmed] Rs. %s Received (%s)", amount, code)
		textBody = fmt.Sprintf("Hello %s,\n\nPayment of Rs. %s (%s) was verified for %s (%s).\nOrder ID: %s\nTransaction Ref: %s\nPaid By: %s (%s)\n\nView in Admin Console: %s/admin", name, amount, stage, code, chTitle, ord, txID, leaderName, leaderEmail, baseURL)
		badge = "PAYMENT CONFIRMED"
		badgeColor = "#10B981"
		heading = "Registration Payment Received"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 10px;color:#AAB4C8;font-size:14px;"><strong style="color:#FFFFFF;">Amount Paid:</strong> <span style="color:#10B981;">&#8377;%s</span> (%s)</p>
			<p style="margin:0 0 10px;color:#AAB4C8;font-size:14px;"><strong style="color:#FFFFFF;">Registration:</strong> %s &bull; %s</p>
			<p style="margin:0 0 10px;color:#AAB4C8;font-size:14px;"><strong style="color:#FFFFFF;">Order / Ref:</strong> %s / %s</p>
			<p style="margin:0;color:#AAB4C8;font-size:14px;"><strong style="color:#FFFFFF;">Paid By:</strong> %s (%s)</p>`, esc(amount), esc(stage), esc(code), esc(chTitle), esc(ord), esc(txID), esc(leaderName), esc(leaderEmail))
		ctaLabel = "View in Admin Console"
		ctaURL = baseURL + "/admin"

	case TplApplicationWaitlisted:
		code := get("registration_code", "-")
		note := get("note", "")
		subject = fmt.Sprintf("Application Waitlisted (%s) - All-India Innovation Code Challenge", code)
		textBody = fmt.Sprintf("Hello %s,\n\nYour application %s is currently on the priority waitlist for this cohort. No payment is due right now; we will notify you if a slot opens.\n%s\nView status at %s/dashboard\n\n- PMRG Solutions", name, code, note, baseURL)
		badge = "PRIORITY WAITLIST"
		badgeColor = "#F59E0B"
		heading = "Your Application Is on the Waitlist"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 14px;color:#AAB4C8;font-size:15px;line-height:1.6;">Your registration <strong style="color:#00D4FF;">%s</strong> has been placed on our <strong style="color:#FFFFFF;">Priority Waitlist</strong>. No payment is due while waitlisted&mdash;we will notify you promptly if a cohort seat opens.</p>
			%s`, esc(name), esc(code),
			func() string {
				if note == "" {
					return ""
				}
				return fmt.Sprintf(`<p style="margin:0;color:#8E9BB5;font-size:13px;">Organiser Note: %s</p>`, esc(note))
			}())
		ctaLabel = "View Application Status"
		ctaURL = baseURL + "/dashboard"

	case TplApplicationRejected:
		code := get("registration_code", "-")
		note := get("note", "")
		subject = fmt.Sprintf("Application Update (%s) - All-India Innovation Code Challenge", code)
		textBody = fmt.Sprintf("Hello %s,\n\nThank you for applying to the All-India Innovation Code Challenge (%s). After cohort screening, your application was not selected for this batch. No registration fee (Rs. 0) was charged.\n%s\n\n- PMRG Solutions", name, code, note)
		badge = "APPLICATION UPDATE"
		badgeColor = "#94A3B8"
		heading = "Application Not Selected This Cohort"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 14px;color:#AAB4C8;font-size:15px;line-height:1.6;">Thank you for submitting application <strong style="color:#FFFFFF;">%s</strong>. After screening this cohort's initial submissions, your entry was not selected to advance to payment. <strong style="color:#FFFFFF;">&#8377;0 was charged</strong> and no fee is due.</p>
			%s`, esc(name), esc(code),
			func() string {
				if note == "" {
					return ""
				}
				return fmt.Sprintf(`<p style="margin:0;color:#8E9BB5;font-size:13px;">Organiser Note: %s</p>`, esc(note))
			}())
		ctaLabel = "View Dashboard"
		ctaURL = baseURL + "/dashboard"

	case TplRoundResultWaitlisted:
		round := get("round_number", "1")
		code := get("registration_code", "-")
		feedback := get("feedback", "")
		subject = fmt.Sprintf("Round %s Review Update (%s) - Waitlisted", round, code)
		textBody = fmt.Sprintf("Hello %s,\n\nYour Round %s submission (%s) has been placed on the waitlist. We will notify you if additional slots open.\n%s\nView status at %s/dashboard\n\n- PMRG Solutions", name, round, code, feedback, baseURL)
		badge = fmt.Sprintf("ROUND %s WAITLIST", esc(round))
		badgeColor = "#F59E0B"
		heading = "Your Submission Is Waitlisted"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 14px;color:#AAB4C8;font-size:15px;line-height:1.6;">Following Round %s judging for <strong style="color:#00D4FF;">%s</strong>, your %s has been placed on the <strong style="color:#FFFFFF;">Waitlist</strong>. You will be notified immediately if an advancement slot opens.</p>
			%s`, esc(name), esc(round), esc(code), esc(entryNoun),
			func() string {
				if feedback == "" {
					return ""
				}
				return fmt.Sprintf(`<p style="margin:0;color:#8E9BB5;font-size:13px;">Reviewer Feedback: %s</p>`, esc(feedback))
			}())
		ctaLabel = "Open Dashboard"
		ctaURL = baseURL + "/dashboard"

	case TplRoundResultNotSelected:
		round := get("round_number", "1")
		code := get("registration_code", "-")
		title := get("title", "")
		score := get("score", "")
		feedback := get("feedback", "")
		stageLabel := "Round 1 Pitch"
		nextLabel := "Round 2"
		if round == "2" {
			stageLabel = "Round 2 Prototype & Demo"
			nextLabel = "Grand Finale (Round 3)"
		}
		subject = fmt.Sprintf("Round %s Evaluation Update (%s) - All-India Innovation Code Challenge", round, code)
		textBody = fmt.Sprintf("Hello %s,\n\nThank you for submitting \"%s\" for %s (%s). After judging, your %s was not selected to advance to %s.\n%s%s\nYour confirmed participation record and invoice remain available at %s/dashboard\n\n- PMRG Solutions",
			name, title, stageLabel, code, entryNoun, nextLabel,
			func() string { if score != "" { return "Score: " + score + "/100\n" }; return "" }(),
			func() string { if feedback != "" { return "Reviewer Feedback: " + feedback + "\n" }; return "" }(),
			baseURL)
		badge = fmt.Sprintf("ROUND %s EVALUATION", esc(round))
		badgeColor = "#94A3B8"
		heading = fmt.Sprintf("Thank You for Participating in %s", stageLabel)
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 14px;color:#AAB4C8;font-size:15px;line-height:1.6;">Thank you for your effort on <strong style="color:#FFFFFF;">%s</strong> (<span style="color:#00D4FF;">%s</span>) in <strong style="color:#FFFFFF;">%s</strong>. While your %s was not selected to advance to <strong style="color:#FFFFFF;">%s</strong>, your submission record and official confirmation invoice remain saved in your dashboard.</p>
			%s%s`,
			esc(name), esc(title), esc(code), stageLabel, esc(entryNoun), nextLabel,
			func() string {
				if score == "" {
					return ""
				}
				return fmt.Sprintf(`<p style="margin:0 0 8px;color:#D8E2F8;font-size:13px;"><strong>Evaluation Score:</strong> %s / 100</p>`, esc(score))
			}(),
			func() string {
				if feedback == "" {
					return ""
				}
				return fmt.Sprintf(`<p style="margin:0;color:#8E9BB5;font-size:13px;"><strong>Reviewer Feedback:</strong> %s</p>`, esc(feedback))
			}())
		ctaLabel = "View Evaluation Summary"
		ctaURL = baseURL + "/dashboard"

	case TplWinnerAnnouncement:
		code := get("registration_code", "-")
		chTitle := get("challenge_title", "All-India Innovation Code Challenge")
		score := get("score", "")
		feedback := get("feedback", "")
		winnerLabel := "Team " + code
		if isSolo {
			winnerLabel = "Individual entry " + code
		}
		subject = fmt.Sprintf("Congratulations! Winner Announced (%s) - All-India Innovation Code Challenge", code)
		textBody = fmt.Sprintf("Hello %s,\n\nCongratulations! %s has been selected as an Official Winner in %s.\n%s%s\nOur team will coordinate prize verification shortly. Check your status at %s/dashboard\n\n- PMRG Solutions",
			name, winnerLabel, chTitle,
			func() string { if score != "" { return "Score: " + score + "/100\n" }; return "" }(),
			func() string { if feedback != "" { return "Jury Remarks: " + feedback + "\n" }; return "" }(),
			baseURL)
		badge = "OFFICIAL WINNER"
		badgeColor = "#10B981"
		heading = "Congratulations &mdash; Challenge Winner!"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 14px;color:#AAB4C8;font-size:15px;line-height:1.6;">Congratulations! %s <strong style="color:#00D4FF;">%s</strong> has been selected as an <strong style="color:#10B981;">Official Winner</strong> for <strong style="color:#FFFFFF;">%s</strong>.</p>
			%s%s
			<p style="margin:14px 0 0;color:#8E9BB5;font-size:13px;">The PMRG organising committee will reach out shortly with prize distribution and verification steps.</p>`,
			esc(name),
			func() string {
				if isSolo {
					return "Individual entry"
				}
				return "Team"
			}(),
			esc(code), esc(chTitle),
			func() string {
				if score == "" {
					return ""
				}
				return fmt.Sprintf(`<p style="margin:0 0 8px;color:#D8E2F8;font-size:13px;"><strong>Final Score:</strong> %s / 100</p>`, esc(score))
			}(),
			func() string {
				if feedback == "" {
					return ""
				}
				return fmt.Sprintf(`<p style="margin:0;color:#8E9BB5;font-size:13px;"><strong>Jury Remarks:</strong> %s</p>`, esc(feedback))
			}())
		ctaLabel = "Open Winner Portal"
		ctaURL = baseURL + "/dashboard"

	default:
		// Covers TplEventAnnouncement and any future custom announcements
		title := get("title", "All-India Innovation Code Challenge")
		msg := get("message", "")
		subject = fmt.Sprintf("Event Announcement: %s", title)
		textBody = fmt.Sprintf("Hello %s,\n\n%s\n\n— PMRG Solutions", name, msg)
		badge = "OFFICIAL ANNOUNCEMENT"
		badgeColor = "#0070FF"
		heading = esc(title)
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;white-space:pre-line;">%s</p>`, esc(name), esc(msg))
		ctaLabel = "Visit Platform"
		ctaURL = baseURL
	}

	ctaBlock := ""
	if ctaLabel != "" && ctaURL != "" {
		ctaBlock = fmt.Sprintf(`
			<div style="margin:26px 0 6px;">
				<a href="%s" style="display:inline-block;padding:12px 24px;border-radius:10px;background:linear-gradient(90deg,#0070FF 0%%,#00D4FF 100%%);color:#FFFFFF;font-size:14px;font-weight:700;text-decoration:none;">%s</a>
			</div>`, esc(ctaURL), esc(ctaLabel))
	}

	htmlBody := fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1.0"></head>
<body style="margin:0;padding:0;background-color:#080D1B;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;">
  <table role="presentation" width="100%%" cellspacing="0" cellpadding="0" style="background-color:#080D1B;padding:32px 16px;">
    <tr>
      <td align="center">
        <table role="presentation" width="100%%" cellspacing="0" cellpadding="0" style="max-width:600px;background-color:#0E162B;border:1px solid rgba(170,180,200,0.18);border-radius:18px;overflow:hidden;">
          <tr>
            <td style="padding:24px 28px;background:linear-gradient(135deg,rgba(0,112,255,0.22) 0%%,rgba(0,212,255,0.12) 100%%);border-bottom:1px solid rgba(170,180,200,0.14);">
              <p style="margin:0;font-size:11px;font-weight:700;letter-spacing:2px;color:#00D4FF;text-transform:uppercase;">PMRG SOLUTIONS &bull; ALL-INDIA INNOVATION CODE CHALLENGE</p>
              <p style="margin:6px 0 0;font-size:20px;font-weight:800;color:#FFFFFF;">All-India Innovation Code Challenge</p>
            </td>
          </tr>
          <tr>
            <td style="padding:28px;">
              <span style="display:inline-block;margin-bottom:14px;padding:4px 10px;border-radius:999px;background:rgba(255,255,255,0.06);border:1px solid %s;color:%s;font-size:10px;font-weight:700;letter-spacing:1.4px;">%s</span>
              <h1 style="margin:0 0 18px;font-size:22px;font-weight:800;color:#FFFFFF;line-height:1.3;">%s</h1>
              %s
              %s
            </td>
          </tr>
          <tr>
            <td style="padding:18px 28px;background-color:#080D1B;border-top:1px solid rgba(170,180,200,0.12);font-size:12px;color:#7B88A3;line-height:1.5;">
              All-India Innovation Code Challenge &bull; Organised by PMRG Solutions<br>
              30 Days. Real Problems. Meaningful Innovation.
            </td>
          </tr>
        </table>
      </td>
    </tr>
  </table>
</body>
</html>`, badgeColor, badgeColor, esc(badge), heading, bodyHTML, ctaBlock)

	return subject, textBody, htmlBody
}

func renderKVTable(rows [][2]string) string {
	var sb strings.Builder
	sb.WriteString(`<table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="background:#080D1B;border:1px solid rgba(170,180,200,0.15);border-radius:12px;overflow:hidden;">`)
	for i, r := range rows {
		border := ""
		if i > 0 {
			border = "border-top:1px solid rgba(170,180,200,0.1);"
		}
		sb.WriteString(fmt.Sprintf(
			`<tr><td style="padding:10px 14px;%sfont-size:12px;color:#8E9BB5;width:40%%;">%s</td><td style="padding:10px 14px;%sfont-size:13px;font-weight:700;color:#FFFFFF;">%s</td></tr>`,
			border, r[0], border, r[1],
		))
	}
	sb.WriteString(`</table>`)
	return sb.String()
}
