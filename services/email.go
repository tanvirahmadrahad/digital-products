package services

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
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

// SendResendEmail sends transactional or verification emails via Resend API
func SendResendEmail(toEmail, subject, htmlBody string) error {
	apiKey := os.Getenv("RESEND_API_KEY")
	if apiKey == "" || toEmail == "" {
		return fmt.Errorf("RESEND_API_KEY or recipient missing")
	}

	fromEmail := os.Getenv("RESEND_FROM_EMAIL")
	if fromEmail == "" {
		fromEmail = "Elevate Vault <noreply@vpnstore.top>"
	}

	payload := map[string]interface{}{
		"from":    fromEmail,
		"to":      []string{toEmail},
		"subject": subject,
		"html":    htmlBody,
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
