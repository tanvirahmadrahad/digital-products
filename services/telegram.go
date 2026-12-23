package services

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"time"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
)

var (
	telegramHTTPClient = &http.Client{Timeout: 4 * time.Second}
	telegramLongClient = &http.Client{Timeout: 15 * time.Second}
)

type telegramPayload struct {
	ChatID    string `json:"chat_id"`
	Text      string `json:"text"`
	ParseMode string `json:"parse_mode"`
}

// SendTelegramAlert sends an HTML-formatted message to the configured Telegram bot, admin chat, and optional channel/group
func SendTelegramAlert(text string) {
	sendFn := func() {
		botToken := database.GetSetting("telegram_bot_token", "")
		if botToken == "" {
			botToken = os.Getenv("TELEGRAM_BOT_TOKEN")
		}
		chatID := database.GetSetting("telegram_chat_id", "")
		channelID := database.GetSetting("telegram_channel_id", "")
		enabled := database.GetSetting("telegram_alerts_enabled", "true")

		if enabled != "true" || botToken == "" || (chatID == "" && channelID == "") {
			return
		}

		apiURL := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", botToken)
		targets := []string{}
		if chatID != "" {
			targets = append(targets, chatID)
		}
		if channelID != "" && channelID != chatID {
			targets = append(targets, channelID)
		}

		for _, targetID := range targets {
			payload := telegramPayload{
				ChatID:    targetID,
				Text:      text,
				ParseMode: "HTML",
			}
			bodyBytes, err := json.Marshal(payload)
			if err != nil {
				log.Printf("[Telegram Error] marshal failed: %v", err)
				continue
			}
			resp, err := telegramHTTPClient.Post(apiURL, "application/json", bytes.NewBuffer(bodyBytes))
			if err != nil {
				log.Printf("[Telegram Error] request failed (%s): %v", targetID, err)
				continue
			}
			resp.Body.Close()
		}
	}

	if os.Getenv("VERCEL") == "1" {
		sendFn()
	} else {
		go sendFn()
	}
}

// TestTelegramConnection tests bot credentials and sends a test ping to chatID and optional channelID
func TestTelegramConnection(botToken, chatID, channelID string) (bool, string) {
	if botToken == "" {
		botToken = os.Getenv("TELEGRAM_BOT_TOKEN")
	}
	if botToken == "" || (chatID == "" && channelID == "") {
		return false, "বট টোকেন এবং অন্তত একটি চ্যাট/চ্যানেল আইডি প্রয়োজন"
	}

	apiURL := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", botToken)
	testMsg := "🚀 <b>Elevate Vault — টেলিগ্রাম নোটিফিকেশন সফলভাবে কানেক্ট হয়েছে!</b>\n\nএখন থেকে যেকোনো নতুন অর্ডার বা লো-স্টক অ্যালার্ট সরাসরি এখানে চলে আসবে।"

	targets := []string{}
	if chatID != "" {
		targets = append(targets, chatID)
	}
	if channelID != "" && channelID != chatID {
		targets = append(targets, channelID)
	}

	for _, targetID := range targets {
		payload := telegramPayload{
			ChatID:    targetID,
			Text:      testMsg,
			ParseMode: "HTML",
		}
		bodyBytes, _ := json.Marshal(payload)
		resp, err := telegramLongClient.Post(apiURL, "application/json", bytes.NewBuffer(bodyBytes))
		if err != nil {
			return false, fmt.Sprintf("কানেকশন ব্যর্থ (%s): %v", targetID, err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return false, fmt.Sprintf("টেলিগ্রাম এপিআই রিজেক্ট করেছে (%s, Status: %d)", targetID, resp.StatusCode)
		}
	}

	return true, "সফলভাবে টেস্ট মেসেজ পাঠানো হয়েছে!"
}

// NotifyNewOrder sends an instant alert on order creation
func NotifyNewOrder(order models.Order) {
	timeStr := order.CreatedAt.Format("02 Jan 2006, 03:04 PM")
	header := "🔔 <b>নতুন সেল / অর্ডার এসেছে! (New Sale)</b>"
	if order.IsPreorder || order.OrderStatus == "preorder" {
		header = "⏳ <b>নতুন প্রি-অর্ডার এসেছে! (New Pre-Order)</b>"
	}
	emailStr := order.CustomerEmail
	if emailStr == "" {
		emailStr = "N/A"
	}
	text := fmt.Sprintf(`%s
━━━━━━━━━━━━━━━━━━━━
📦 <b>অর্ডার নম্বর:</b> <code>%s</code>
🏷️ <b>প্রোডাক্ট:</b> %s
⏱️ <b>প্ল্যান:</b> %s
🔢 <b>পরিমাণ:</b> %d টি
💰 <b>মূল্য:</b> ৳%.2f
💳 <b>পেমেন্ট মেথড:</b> %s
📱 <b>গ্রাহক:</b> %s (%s)
📧 <b>ইমেইল:</b> %s
⚡ <b>ডেলিভারি স্ট্যাটাস:</b> %s
📅 <b>অর্ডার সময়:</b> %s`,
		header,
		html.EscapeString(order.OrderNumber),
		html.EscapeString(order.ProductName),
		html.EscapeString(order.PlanName),
		order.Quantity,
		order.TotalAmount,
		html.EscapeString(order.PaymentMethod),
		html.EscapeString(order.CustomerName),
		html.EscapeString(order.CustomerPhone),
		html.EscapeString(emailStr),
		html.EscapeString(order.OrderStatus),
		timeStr,
	)

	SendTelegramAlert(text)
}

// SendTelegramDocument uploads a file (e.g. JSON DB backup) to the configured Telegram chat
func NotifyLowStock(productName, planName string, remainingCount int64) {
	text := fmt.Sprintf(`⚠️ <b>স্টক অ্যালার্ট! (Low Stock Warning)</b>
━━━━━━━━━━━━━━━━━━━━
🏷️ <b>প্রোডাক্ট:</b> %s
⏱️ <b>প্ল্যান:</b> %s
🚨 <b>অবশিষ্ট স্টক:</b> <b>%d টি</b> মাত্র!

দয়া করে দ্রুত ডিজিটাল স্টক ভল্টে নতুন ক্রেডেনশিয়াল যুক্ত করুন।`,
		html.EscapeString(productName),
		html.EscapeString(planName),
		remainingCount,
	)

	SendTelegramAlert(text)
}

// SendTelegramDocument uploads a file (e.g. JSON DB backup) to the configured Telegram chat
func NotifyWarrantyClaim(claim models.WarrantyClaim) {
	text := fmt.Sprintf(`🛡️ <b>নতুন ওয়ারেন্টি / রিপ্লেসমেন্ট ক্লেইম!</b>
━━━━━━━━━━━━━━━━━━━━
📦 <b>অর্ডার নম্বর:</b> <code>%s</code>
🏷️ <b>প্রোডাক্ট:</b> %s (%s)
👤 <b>গ্রাহক:</b> %s (%s)
⚠️ <b>সমস্যা:</b> %s
📝 <b>বিবরণ:</b> %s

দয়া করে এডমিন প্যানেল থেকে ক্লেইমটি চেক করে নতুন অ্যাকাউন্ট সরবরাহ করুন।`,
		html.EscapeString(claim.OrderNumber),
		html.EscapeString(claim.ProductName),
		html.EscapeString(claim.PlanName),
		html.EscapeString(claim.CustomerName),
		html.EscapeString(claim.CustomerPhone),
		html.EscapeString(claim.IssueType),
		html.EscapeString(claim.Description),
	)

	SendTelegramAlert(text)
}

// SendTelegramDocument uploads a file (e.g. JSON DB backup) to the configured Telegram chat
func SendTelegramDocument(filename string, data []byte, caption string) error {
	botToken := database.GetSetting("telegram_bot_token", "")
	chatID := database.GetSetting("telegram_chat_id", "")
	if botToken == "" || chatID == "" {
		return fmt.Errorf("telegram bot token or chat id missing")
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("chat_id", chatID)
	if caption != "" {
		_ = writer.WriteField("caption", caption)
	}
	part, err := writer.CreateFormFile("document", filename)
	if err != nil {
		return err
	}
	if _, err := part.Write(data); err != nil {
		return err
	}
	_ = writer.Close()

	apiURL := fmt.Sprintf("https://api.telegram.org/bot%s/sendDocument", botToken)
	req, err := http.NewRequest("POST", apiURL, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := telegramLongClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("telegram sendDocument failed with status %d", resp.StatusCode)
	}
	return nil
}
