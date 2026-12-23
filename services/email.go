package services

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

var emailHTTPClient = &http.Client{
	Timeout: 6 * time.Second,
	Transport: &http.Transport{
		MaxIdleConns:        50,
		MaxIdleConnsPerHost: 20,
		IdleConnTimeout:     90 * time.Second,
	},
}

var htmlTagRe = regexp.MustCompile(`<[^>]+>`)
var multiSpaceRe = regexp.MustCompile(`\s+`)

func htmlToPlainText(s string) string {
	s = strings.ReplaceAll(s, "<br>", "\n")
	s = strings.ReplaceAll(s, "<br/>", "\n")
	s = strings.ReplaceAll(s, "<br />", "\n")
	s = strings.ReplaceAll(s, "</p>", "\n\n")
	s = strings.ReplaceAll(s, "</div>", "\n")
	s = strings.ReplaceAll(s, "</tr>", "\n")
	s = strings.ReplaceAll(s, "</li>", "\n")
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	lines := strings.Split(s, "\n")
	var out []string
	for _, ln := range lines {
		ln = strings.TrimSpace(multiSpaceRe.ReplaceAllString(ln, " "))
		if ln != "" {
			out = append(out, ln)
		}
	}
	return strings.Join(out, "\n")
}

// wrapEmailHTML wraps a raw HTML snippet inside a modern, table-based, anti-spam transactional template.
func wrapEmailHTML(subject, body string) string {
	lower := strings.ToLower(body)
	if strings.Contains(lower, "<!doctype html") || strings.Contains(lower, "<html") {
		return body
	}
	safeSubj := html.EscapeString(subject)
	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="bn">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>%s</title>
</head>
<body style="margin:0;padding:0;background-color:#f1f5f9;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,'Hind Siliguri',Arial,sans-serif;color:#0f172a;">
  <table role="presentation" width="100%%" cellspacing="0" cellpadding="0" border="0" style="background-color:#f1f5f9;padding:32px 12px;">
    <tr>
      <td align="center">
        <table role="presentation" width="100%%" cellspacing="0" cellpadding="0" border="0" style="max-width:580px;background-color:#ffffff;border-radius:16px;overflow:hidden;border:1px solid #e2e8f0;box-shadow:0 4px 20px rgba(15,23,42,0.06);">
          <tr>
            <td style="background:linear-gradient(135deg,#0f172a 0%%,#064e3b 100%%);padding:24px 28px;text-align:left;">
              <table role="presentation" width="100%%" cellspacing="0" cellpadding="0" border="0">
                <tr>
                  <td>
                    <span style="display:inline-block;background-color:#009b4d;color:#ffffff;font-weight:900;font-size:13px;padding:6px 11px;border-radius:8px;letter-spacing:0.3px;">EV</span>
                    <span style="color:#ffffff;font-size:17px;font-weight:800;margin-left:10px;vertical-align:middle;">Elevate Digital Vault</span>
                  </td>
                  <td align="right" style="color:#6ee7b7;font-size:11px;font-weight:700;">vpnstore.top</td>
                </tr>
              </table>
            </td>
          </tr>
          <tr>
            <td style="padding:28px 28px 24px 28px;font-size:14px;line-height:1.65;color:#1e293b;">
              %s
            </td>
          </tr>
          <tr>
            <td style="background-color:#f8fafc;border-top:1px solid #e2e8f0;padding:18px 28px;font-size:12px;color:#64748b;line-height:1.5;">
              <strong style="color:#334155;">Elevate Digital Vault</strong> &bull; Premium Digital Subscriptions &amp; VPNs<br>
              ওয়েবসাইট: <a href="https://vpnstore.top" style="color:#009b4d;text-decoration:none;font-weight:600;">https://vpnstore.top</a> &bull; এই ইমেইলটি একটি স্বয়ংক্রিয় ট্রানজ্যাকশনাল নোটিফিকেশন।
            </td>
          </tr>
        </table>
      </td>
    </tr>
  </table>
</body>
</html>`, safeSubj, body)
}

// SendResendEmail sends transactional or verification emails via Resend API
func SendResendEmail(toEmail, subject, htmlBody string) error {
	apiKey := os.Getenv("RESEND_API_KEY")
	if apiKey == "" || toEmail == "" {
		return fmt.Errorf("RESEND_API_KEY or recipient missing")
	}

	fromEmail := os.Getenv("RESEND_FROM_EMAIL")
	if fromEmail == "" {
		fromEmail = "Elevate Digital Vault <noreply@vpnstore.top>"
	}
	replyTo := os.Getenv("RESEND_REPLY_TO")
	if replyTo == "" {
		replyTo = "elevatedigitalvault@gmail.com"
	}

	wrappedHTML := wrapEmailHTML(subject, htmlBody)
	plainText := htmlToPlainText(htmlBody)

	payload := map[string]interface{}{
		"from":     fromEmail,
		"to":       []string{toEmail},
		"reply_to": replyTo,
		"subject":  subject,
		"html":     wrappedHTML,
		"text":     plainText,
		"headers": map[string]string{
			"X-Entity-Ref-ID": fmt.Sprintf("edv-%d", time.Now().UnixNano()),
		},
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequest("POST", "https://api.resend.com/emails", bytes.NewBuffer(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := emailHTTPClient.Do(req)
	if err != nil {
		log.Printf("[Resend Error] request to %s failed: %v", toEmail, err)
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		log.Printf("[Resend Error] status=%d body=%s", resp.StatusCode, string(errBody))
		return fmt.Errorf("resend API status %d: %s", resp.StatusCode, string(errBody))
	}
	return nil
}

// DispatchEmail sends synchronously in Vercel serverless so the runtime doesn't freeze before delivery,
// and asynchronously in standalone server mode.
func DispatchEmail(toEmail, subject, htmlBody string) {
	if os.Getenv("VERCEL") == "1" {
		_ = SendResendEmail(toEmail, subject, htmlBody)
		return
	}
	go func() {
		_ = SendResendEmail(toEmail, subject, htmlBody)
	}()
}
