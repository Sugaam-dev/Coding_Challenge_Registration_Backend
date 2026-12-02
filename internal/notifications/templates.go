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

	var subject, textBody, badge, badgeColor, heading, bodyHTML, ctaLabel, ctaURL string

	switch key {
	case TplOTPVerification:
		otp := get("otp", "******")
		ttl := get("ttl_minutes", "10")
		subject = "Your PMRG Code for Society Verification Code"
		textBody = fmt.Sprintf("Hello %s,\n\nYour one-time verification code is: %s\n\nThis code expires in %s minutes and can only be used once.\n\nIf you did not request this code, please ignore this message.\n\nâ€” PMRG Solutions", name, otp, ttl)
		badge = "SECURITY VERIFICATION"
		badgeColor = "#00D4FF"
		heading = "Verify Your Email Address"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 20px;color:#AAB4C8;font-size:15px;line-height:1.6;">Use the one-time verification code below to sign in to your PMRG Code for Society account:</p>
			<div style="margin:0 0 22px;padding:20px;border-radius:14px;background:#080D1B;border:1px solid rgba(0,212,255,0.35);text-align:center;">
				<span style="font-family:'Courier New',monospace;font-size:34px;font-weight:800;letter-spacing:10px;color:#00D4FF;">%s</span>
			</div>
			<p style="margin:0;color:#8E9BB5;font-size:13px;line-height:1.6;">This code expires in <strong style="color:#FFFFFF;">%s minutes</strong> and can only be used once. If you did not request it, you can safely ignore this email.</p>`,
			esc(name), esc(otp), esc(ttl))

	case TplRegistrationStarted:
		subject = "Draft Saved â€” PMRG Code for Society Challenge"
		textBody = fmt.Sprintf("Hello %s,\n\nYour registration draft for PMRG Code for Society Challenge has been saved. Resume at %s/register\n\nâ€” PMRG Solutions", name, baseURL)
		badge = "DRAFT SAVED"
		badgeColor = "#00D4FF"
		heading = "Your Registration Draft Is Saved"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">We saved your registration progress for the <strong style="color:#FFFFFF;">PMRG Code for Society Challenge</strong>. You can sign back in with your email at any time before draft expiry to complete your entry.</p>`, esc(name))
		ctaLabel = "Resume Registration"
		ctaURL = baseURL + "/register"

	case TplPaymentSuccessful:
		amt := get("amount", "0")
		ord := get("order_id", "-")
		tx := get("transaction_id", "-")
		subject = "Payment Verified â€” PMRG Code for Society Challenge"
		textBody = fmt.Sprintf("Hello %s,\n\nYour payment of â‚¹%s (Order: %s, Ref: %s) has been verified.\n\nâ€” PMRG Solutions", name, amt, ord, tx)
		badge = "PAYMENT VERIFIED"
		badgeColor = "#10B981"
		heading = "Payment Received Successfully"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;">Your registration payment has been verified.</p>
			%s`,
			esc(name),
			renderKVTable([][2]string{
				{"Amount Paid", "â‚¹" + esc(amt)},
				{"Order ID", esc(ord)},
				{"Transaction Ref", esc(tx)},
			}))
		ctaLabel = "Open Participant Dashboard"
		ctaURL = baseURL + "/dashboard"

	case TplRegistrationConfirmed:
		regCode := get("registration_code", "-")
		chTitle := get("challenge_title", "-")
		regType := strings.ToUpper(get("registration_type", "-"))
		amt := get("amount", "0")
		subject = fmt.Sprintf("Registration Confirmed (%s) â€” PMRG Code for Society Challenge", regCode)
		textBody = fmt.Sprintf("Hello %s,\n\nYour registration is confirmed!\n\nRegistration ID: %s\nChallenge: %s\nRegistration Type: %s\nAmount Paid: â‚¹%s\n\nDownload your confirmation PDF at %s/dashboard\n\nâ€” PMRG Solutions",
			name, regCode, chTitle, regType, amt, baseURL)
		badge = "REGISTRATION CONFIRMED"
		badgeColor = "#10B981"
		heading = "You're Officially Registered!"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;">Your entry for the <strong style="color:#FFFFFF;">PMRG Code for Society Challenge</strong> is confirmed. Keep your Registration ID handy for all rounds.</p>
			%s
			<p style="margin:16px 0 0;color:#8E9BB5;font-size:13px;line-height:1.6;">Sign in to your Participant Dashboard to download your official confirmation PDF and track upcoming milestones.</p>`,
			esc(name),
			renderKVTable([][2]string{
				{"Registration ID", esc(regCode)},
				{"Selected Track", esc(chTitle)},
				{"Participation Tier", esc(regType)},
				{"Amount Paid", "â‚¹" + esc(amt)},
			}))
		ctaLabel = "View Dashboard & Download PDF"
		ctaURL = baseURL + "/dashboard"

	case TplPaymentFailed:
		ord := get("order_id", "-")
		subject = "Payment Failed â€” PMRG Code for Society Challenge"
		textBody = fmt.Sprintf("Hello %s,\n\nYour payment attempt (Order: %s) did not succeed. Your registration draft is preserved and you can retry at %s/dashboard\n\nâ€” PMRG Solutions", name, ord, baseURL)
		badge = "PAYMENT FAILED"
		badgeColor = "#EF4444"
		heading = "Payment Attempt Unsuccessful"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;">Your payment attempt for order <strong style="color:#FFFFFF;">%s</strong> did not complete. Your registration details are safely preservedâ€”you can retry payment anytime.</p>`,
			esc(name), esc(ord))
		ctaLabel = "Retry Payment"
		ctaURL = baseURL + "/dashboard"

	case TplPaymentPending:
		ord := get("order_id", "-")
		subject = "Payment Pending Confirmation â€” PMRG Code for Society Challenge"
		textBody = fmt.Sprintf("Hello %s,\n\nYour payment (Order: %s) is currently pending confirmation. Check status at %s/dashboard\n\nâ€” PMRG Solutions", name, ord, baseURL)
		badge = "PAYMENT PENDING"
		badgeColor = "#F59E0B"
		heading = "Payment Awaiting Confirmation"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;">Your payment for order <strong style="color:#FFFFFF;">%s</strong> is currently awaiting confirmation from the bank/gateway. Please check your dashboard before initiating another attempt.</p>`,
			esc(name), esc(ord))
		ctaLabel = "Check Payment Status"
		ctaURL = baseURL + "/dashboard"

	case TplPaymentRetry:
		ord := get("order_id", "-")
		subject = "Payment Retry Initiated â€” PMRG Code for Society Challenge"
		textBody = fmt.Sprintf("Hello %s,\n\nA new payment attempt (Order: %s) has been initiated for your registration.\n\nâ€” PMRG Solutions", name, ord)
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
		subject = "Complete Your PMRG Code for Society Challenge Registration"
		textBody = fmt.Sprintf("Hello %s,\n\nYou have an incomplete registration draft. Resume at %s/register before it expires.\n\nâ€” PMRG Solutions", name, baseURL)
		badge = "ACTION REMINDER"
		badgeColor = "#F59E0B"
		heading = "Complete Your Registration"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;">You have an incomplete registration draft for the <strong style="color:#FFFFFF;">PMRG Code for Society Challenge</strong>. Resume where you left off to lock in your spot.</p>`, esc(name))
		ctaLabel = "Finish Registration"
		ctaURL = baseURL + "/register"

	case TplRound1Reminder:
		msg := get("message", "This is a reminder regarding your Round 1 one-page problem pitch deliverable.")
		subject = "Round 1 Proposal Reminder â€” PMRG Code for Society Challenge"
		textBody = fmt.Sprintf("Hello %s,\n\n%s\n\nâ€” PMRG Solutions", name, msg)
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
		subject = "Shortlisting Update â€” PMRG Code for Society Challenge"
		textBody = fmt.Sprintf("Hello %s,\n\n%s\n\nâ€” PMRG Solutions", name, msg)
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
		subject = "Finale & Awards Invitation â€” PMRG Code for Society Challenge"
		textBody = fmt.Sprintf("Hello %s,\n\n%s\n\nâ€” PMRG Solutions", name, msg)
		badge = "GRAND FINALE INVITATION"
		badgeColor = "#10B981"
		heading = "Congratulations â€” You're Invited to the Finale!"
		bodyHTML = fmt.Sprintf(`
			<p style="margin:0 0 16px;color:#AAB4C8;font-size:15px;line-height:1.6;">Hello <strong style="color:#FFFFFF;">%s</strong>,</p>
			<p style="margin:0 0 18px;color:#AAB4C8;font-size:15px;line-height:1.6;white-space:pre-line;">%s</p>`, esc(name), esc(msg))
		ctaLabel = "View Finale Details"
		ctaURL = baseURL + "/dashboard"

	default:
		// Covers TplEventAnnouncement and any future custom announcements
		title := get("title", "PMRG Code for Society Challenge")
		msg := get("message", "")
		subject = fmt.Sprintf("Event Announcement: %s", title)
		textBody = fmt.Sprintf("Hello %s,\n\n%s\n\nâ€” PMRG Solutions", name, msg)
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
              <p style="margin:0;font-size:11px;font-weight:700;letter-spacing:2px;color:#00D4FF;text-transform:uppercase;">PMRG SOLUTIONS â€¢ ALL-INDIA INNOVATION CHALLENGE</p>
              <p style="margin:6px 0 0;font-size:20px;font-weight:800;color:#FFFFFF;">PMRG Code for Society</p>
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
              PMRG Code for Society Challenge â€¢ Organised by PMRG Solutions<br>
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
