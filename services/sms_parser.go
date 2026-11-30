package services

import (
	"regexp"
	"strconv"
	"strings"
)

type ParsedSMS struct {
	Provider string  `json:"provider"` // bkash, nagad, rocket
	TrxID    string  `json:"trx_id"`
	Amount   float64 `json:"amount"`
	Sender   string  `json:"sender"`
	RawSMS   string  `json:"raw_sms"`
	IsValid  bool    `json:"is_valid"`
}

var (
	// TrxID regexes
	bkashTrxRegex  = regexp.MustCompile(`(?i)TrxID\s+([A-Z0-9]+)`)
	nagadTrxRegex  = regexp.MustCompile(`(?i)(?:TxnID|TrxID|TxID)[:\s]+([A-Z0-9]+)`)
	rocketTrxRegex = regexp.MustCompile(`(?i)(?:TxnId|TrxID|TxID)[:\s]+([A-Z0-9]+)`)
	genericTrxRegex = regexp.MustCompile(`(?i)\b(?:TrxID|TxnID|TxID)[:\s]*([A-Z0-9]{6,20})\b`)

	// Amount regexes
	amountRegex1 = regexp.MustCompile(`(?i)(?:Tk|BDT)\s*([0-9]+(?:\.[0-9]+)?)`)
	amountRegex2 = regexp.MustCompile(`(?i)Amount[:\s]+(?:Tk|BDT)?\s*([0-9]+(?:\.[0-9]+)?)`)
)

func ParseIncomingSMS(sender, body string) ParsedSMS {
	result := ParsedSMS{
		Sender: sender,
		RawSMS: body,
	}

	bodyUpper := strings.ToUpper(body)
	senderLower := strings.ToLower(sender)

	// Detect provider
	if strings.Contains(senderLower, "bkash") || strings.Contains(bodyUpper, "BKASH") {
		result.Provider = "bkash"
	} else if strings.Contains(senderLower, "nagad") || strings.Contains(bodyUpper, "NAGAD") {
		result.Provider = "nagad"
	} else if strings.Contains(senderLower, "rocket") || strings.Contains(senderLower, "16216") || strings.Contains(bodyUpper, "ROCKET") {
		result.Provider = "rocket"
	} else {
		result.Provider = "unknown"
	}

	// Extract TrxID
	if match := genericTrxRegex.FindStringSubmatch(body); len(match) > 1 {
		result.TrxID = strings.TrimSpace(match[1])
	} else if match := bkashTrxRegex.FindStringSubmatch(body); len(match) > 1 {
		result.TrxID = strings.TrimSpace(match[1])
	} else if match := nagadTrxRegex.FindStringSubmatch(body); len(match) > 1 {
		result.TrxID = strings.TrimSpace(match[1])
	} else if match := rocketTrxRegex.FindStringSubmatch(body); len(match) > 1 {
		result.TrxID = strings.TrimSpace(match[1])
	}

	// Extract Amount
	if match := amountRegex2.FindStringSubmatch(body); len(match) > 1 {
		if amt, err := strconv.ParseFloat(match[1], 64); err == nil {
			result.Amount = amt
		}
	} else if match := amountRegex1.FindStringSubmatch(body); len(match) > 1 {
		if amt, err := strconv.ParseFloat(match[1], 64); err == nil {
			result.Amount = amt
		}
	}

	if result.TrxID != "" && result.Amount > 0 {
		result.IsValid = true
	}

	return result
}
