package services

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"elevate-digital-vault/database"
)

type UddoktaPayRequest struct {
	FullName    string            `json:"full_name"`
	Email       string            `json:"email"`
	Amount      string            `json:"amount"`
	Metadata    map[string]string `json:"metadata"`
	RedirectURL string            `json:"redirect_url"`
	CancelURL   string            `json:"cancel_url"`
	WebhookURL  string            `json:"webhook_url"`
	ReturnType  string            `json:"return_type"`
}

type UddoktaPayResponse struct {
	Status      bool   `json:"status"`
	Message     string `json:"message"`
	PaymentURL  string `json:"payment_url"`
}

type UddoktaPayWebhookPayload struct {
	Status        string            `json:"status"`
	InvoiceID     string            `json:"invoice_id"`
	Amount        string            `json:"amount"`
	Fee           string            `json:"fee"`
	ChargedAmount string            `json:"charged_amount"`
	PaymentMethod string            `json:"payment_method"`
	SenderNumber  string            `json:"sender_number"`
	TransactionID string            `json:"transaction_id"`
	Date          string            `json:"date"`
	Metadata      map[string]string `json:"metadata"`
}

var paymentHTTPClient = &http.Client{Timeout: 10 * time.Second}

// CreatePaymentGatewayURL creates an automated checkout session
func CreatePaymentGatewayURL(orderNumber, customerName, customerEmail string, amount float64, returnBaseURL string) (string, error) {
	apiURL := database.GetSetting("gateway_api_url", "")
	apiKey := database.GetSetting("gateway_api_key", "")
	enabled := database.GetSetting("gateway_enabled", "false")

	if enabled != "true" || apiURL == "" || apiKey == "" {
		return "", errors.New("অটোমেটেড পেমেন্ট গেটওয়ে বর্তমানে সক্রিয় নেই")
	}

	endpoint := fmt.Sprintf("%s/api/checkout-v2", apiURL)
	redirectURL := fmt.Sprintf("%s/order/track-order?q=%s", returnBaseURL, orderNumber)
	cancelURL := fmt.Sprintf("%s/product", returnBaseURL)
	webhookURL := fmt.Sprintf("%s/api/payment/webhook", returnBaseURL)

	reqBody := UddoktaPayRequest{
		FullName:    customerName,
		Email:       customerEmail,
		Amount:      fmt.Sprintf("%.2f", amount),
		Metadata:    map[string]string{"order_number": orderNumber, "type": "order"},
		RedirectURL: redirectURL,
		CancelURL:   cancelURL,
		WebhookURL:  webhookURL,
		ReturnType:  "GET",
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequest("POST", endpoint, bytes.NewBuffer(bodyBytes))
	if err != nil {
		return "", err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("RT-UDDOKTAPAY-API-KEY", apiKey)

	resp, err := paymentHTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var gatewayResp UddoktaPayResponse
	if err := json.NewDecoder(resp.Body).Decode(&gatewayResp); err != nil {
		return "", err
	}

	if !gatewayResp.Status || gatewayResp.PaymentURL == "" {
		return "", fmt.Errorf("গেটওয়ে ত্রুটি: %s", gatewayResp.Message)
	}

	return gatewayResp.PaymentURL, nil
}
