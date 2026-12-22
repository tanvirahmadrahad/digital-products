package services

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

var tempMailClient = &http.Client{Timeout: 5 * time.Second}

var (
	otpRegexPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:code|otp|verification|pin|passcode|confirmation|login|security)\s*(?:is|code|number)?\s*[:#-]?\s*([0-9]{4,8})\b`),
		regexp.MustCompile(`(?i)\b([0-9]{4,8})\s*(?:is your|is the|to verify|as your|verification code)\b`),
		regexp.MustCompile(`(?i)\bis\s*[:#-]?\s*([0-9]{4,8})\b`),
	}
	numberRegex = regexp.MustCompile(`\b([0-9]{4,8})\b`)
)

type TempMailItem struct {
	MailID  int    `json:"mail_id"`
	From    string `json:"from"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	Date    string `json:"date"`
	IsRead  bool   `json:"is_read"`
	Text    string `json:"text,omitempty"`
	OTP     string `json:"otp,omitempty"`
}

type TempMailResponse struct {
	Success   bool           `json:"success"`
	Email     string         `json:"email"`
	Count     int            `json:"count"`
	MailList  []TempMailItem `json:"mail_list"`
	LatestOTP string         `json:"latest_otp,omitempty"`
	Error     string         `json:"error,omitempty"`
}

// GenerateRandomTempMail returns a random @mailto.plus email
func GenerateRandomTempMail() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	hexStr := fmt.Sprintf("%x", b)
	return fmt.Sprintf("vault_%s_%d@mailto.plus", hexStr, time.Now().Unix()%1000)
}

// ExtractOTP finds a 4-8 digit OTP code in email subject or body text
func ExtractOTP(subject, body string) string {
	combined := subject + "\n" + body
	for _, p := range otpRegexPatterns {
		matches := p.FindStringSubmatch(combined)
		if len(matches) > 1 {
			return matches[1]
		}
	}

	// Standalone search
	subMatches := numberRegex.FindAllString(subject, -1)
	for _, m := range subMatches {
		if !(len(m) == 4 && (strings.HasPrefix(m, "202") || strings.HasPrefix(m, "199") || strings.HasPrefix(m, "201"))) {
			return m
		}
	}

	bodyMatches := numberRegex.FindAllString(body, -1)
	for _, m := range bodyMatches {
		if !(len(m) == 4 && (strings.HasPrefix(m, "202") || strings.HasPrefix(m, "199") || strings.HasPrefix(m, "201"))) {
			return m
		}
	}
	return ""
}

// FetchTempMailInbox calls tempmail.plus API
func FetchTempMailInbox(email string, limit int) TempMailResponse {
	email = strings.TrimSpace(strings.ToLower(email))
	if !strings.Contains(email, "@") {
		email = email + "@mailto.plus"
	}
	if limit <= 0 || limit > 25 {
		limit = 10
	}

	apiURL := fmt.Sprintf("https://tempmail.plus/api/mails?email=%s&limit=%d", url.QueryEscape(email), limit)
	req, err := http.NewRequest("GET", apiURL, nil)
	if err != nil {
		return TempMailResponse{Success: false, Email: email, Error: err.Error()}
	}

	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Accept", "application/json, text/javascript, */*; q=0.01")

	resp, err := tempMailClient.Do(req)
	if err != nil {
		return TempMailResponse{Success: false, Email: email, Error: err.Error()}
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return TempMailResponse{Success: false, Email: email, Error: err.Error()}
	}

	var rawData struct {
		Result   bool           `json:"result"`
		Count    int            `json:"count"`
		MailList []TempMailItem `json:"mail_list"`
	}

	if err := json.Unmarshal(bodyBytes, &rawData); err != nil {
		return TempMailResponse{Success: false, Email: email, Error: "Invalid response from mail server"}
	}

	// Fetch detail text concurrently so inbox with 10+ emails loads in <1s instead of 8s
	var wg sync.WaitGroup
	for i := range rawData.MailList {
		item := &rawData.MailList[i]
		item.OTP = ExtractOTP(item.Subject, "")
		if item.MailID > 0 {
			wg.Add(1)
			go func(it *TempMailItem) {
				defer wg.Done()
				detailURL := fmt.Sprintf("https://tempmail.plus/api/mails/%d?email=%s", it.MailID, url.QueryEscape(email))
				if dReq, dErr := http.NewRequest("GET", detailURL, nil); dErr == nil {
					dReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)")
					dReq.Header.Set("X-Requested-With", "XMLHttpRequest")
					if dResp, dRespErr := tempMailClient.Do(dReq); dRespErr == nil {
						var detailData struct {
							Text string `json:"text"`
						}
						_ = json.NewDecoder(io.LimitReader(dResp.Body, 1<<20)).Decode(&detailData)
						_ = dResp.Body.Close()
						it.Text = detailData.Text
						if it.OTP == "" {
							it.OTP = ExtractOTP(it.Subject, detailData.Text)
						}
					}
				}
			}(item)
		}
	}
	wg.Wait()

	var latestOTP string
	for i := range rawData.MailList {
		if rawData.MailList[i].OTP != "" {
			latestOTP = rawData.MailList[i].OTP
			break
		}
	}

	return TempMailResponse{
		Success:   true,
		Email:     email,
		Count:     len(rawData.MailList),
		MailList:  rawData.MailList,
		LatestOTP: latestOTP,
	}
}
