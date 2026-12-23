package handlers

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
	"elevate-digital-vault/services"
	"github.com/gofiber/fiber/v2"
	"gorm.io/gorm"
)

// AdminAddExpense adds a lump-sum business expense / total cost entry
func AdminAddExpense(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}
	title := strings.TrimSpace(c.FormValue("title"))
	amt, err := strconv.ParseFloat(strings.TrimSpace(c.FormValue("amount")), 64)
	note := strings.TrimSpace(c.FormValue("note"))
	if title == "" || err != nil || amt != amt || amt <= 0 || amt > 10000000 {
		return c.Redirect("/admin/dashboard?error=" + url.QueryEscape("সঠিক খরচের নাম ও টাকার পরিমাণ দিন"))
	}
	database.DB.Create(&models.Expense{Title: title, Amount: amt, Note: note, CreatedAt: time.Now()})
	return c.Redirect("/admin/dashboard?success=" + url.QueryEscape("খরচ (Cost) সফলভাবে যুক্ত হয়েছে!"))
}

// AdminDeleteExpense removes an expense entry
func AdminDeleteExpense(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}
	database.DB.Delete(&models.Expense{}, c.Params("id"))
	return c.Redirect("/admin/dashboard?success=" + url.QueryEscape("খরচ ডিলিট করা হয়েছে"))
}

// AdminBroadcastEmail sends an offer/newsletter email to all verified users
func AdminBroadcastEmail(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}
	subject := strings.TrimSpace(c.FormValue("subject"))
	message := strings.TrimSpace(c.FormValue("message"))
	if subject == "" || message == "" {
		return c.Redirect("/admin/dashboard?error=" + url.QueryEscape("ইমেইলের বিষয় ও মেসেজ লিখুন"))
	}

	var emails []string
	database.DB.Model(&models.User{}).Where("is_email_verified = ? AND is_suspended = ? AND email != ''", true, false).Pluck("email", &emails)
	htmlBody := fmt.Sprintf(`
		<div style="font-family:sans-serif;max-width:560px;margin:auto;padding:24px;border:1px solid #e2e8f0;border-radius:16px;">
			<h2 style="color:#009b4d;">%s</h2>
			<div style="color:#334155;font-size:14px;line-height:1.7;white-space:pre-wrap;">%s</div>
			<hr style="border:none;border-top:1px solid #e2e8f0;margin:20px 0;">
			<a href="https://vpnstore.top" style="display:inline-block;background:#009b4d;color:#fff;padding:10px 22px;border-radius:10px;text-decoration:none;font-weight:bold;">ভিজিট করুন: vpnstore.top →</a>
		</div>
	`, esc(subject), esc(message))

	// Pace broadcast sends in a single goroutine to avoid Resend HTTP 429 rate limits
	go func(recipients []string, subj, body string) {
		for _, em := range recipients {
			_ = services.SendResendEmail(em, subj, body)
			time.Sleep(150 * time.Millisecond)
		}
	}(emails, subject, htmlBody)

	return c.Redirect("/admin/dashboard?success=" + url.QueryEscape(fmt.Sprintf("%d জন ভেরিফায়েড কাস্টমারকে ইমেইল ব্রডকাস্ট পাঠানো শুরু হয়েছে!", len(emails))))
}

// WalletCreateGift converts user wallet balance into a shareable gift voucher code
func WalletCreateGift(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "লগইন করুন"})
		}
		return c.Redirect("/login")
	}
	amt, err := strconv.ParseFloat(strings.TrimSpace(c.FormValue("amount")), 64)
	if err != nil || amt != amt || amt < 20 || amt > 100000 {
		msg := "গিফট ভাউচারের পরিমাণ ৳২০ থেকে ৳১,০০,০০০-এর মধ্যে হতে হবে"
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": msg})
		}
		return c.Redirect("/wallet?error=" + url.QueryEscape(msg))
	}
	if user.WalletBalance < amt {
		msg := "আপনার ওয়ালেটে পর্যাপ্ত ব্যালেন্স নেই"
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": msg})
		}
		return c.Redirect("/wallet?error=" + url.QueryEscape(msg))
	}

	code := "GIFT-" + strings.ToUpper(randomToken(4))
	tx := database.DB.Begin()
	res := tx.Model(&models.User{}).Where("id = ? AND wallet_balance >= ?", user.ID, amt).
		Update("wallet_balance", gorm.Expr("wallet_balance - ?", amt))
	if res.Error != nil || res.RowsAffected == 0 {
		tx.Rollback()
		msg := "আপনার ওয়ালেটে পর্যাপ্ত ব্যালেন্স নেই"
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": msg})
		}
		return c.Redirect("/wallet?error=" + url.QueryEscape(msg))
	}
	tx.Create(&models.RedeemCode{Code: code, Amount: amt, IsUsed: false})
	tx.Create(&models.WalletTransaction{
		UserID: user.ID,
		Type:   "deduct",
		Amount: amt,
		Status: "approved",
		TrxID:  code,
		Note:   fmt.Sprintf("গিফট ভাউচার তৈরি: %s", code),
	})
	tx.Commit()
	InvalidateUserCache(user.ID)

	msg := fmt.Sprintf("গিফট ভাউচার তৈরি হয়েছে! কোড: %s (৳%.0f) — যেকোনো বন্ধুকে শেয়ার করুন।", code, amt)
	if isFetchRequest(c) {
		return c.JSON(fiber.Map{
			"ok":          true,
			"code":        code,
			"amount":      amt,
			"new_balance": user.WalletBalance - amt,
			"message":     msg,
		})
	}
	return c.Redirect("/wallet?success=" + url.QueryEscape(msg))
}

// TicketsPage renders customer support tickets
func TicketsPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}
	var tickets []models.SupportTicket
	database.DB.Where("user_id = ?", user.ID).Order("id desc").Find(&tickets)

	var recentOrders []models.Order
	database.DB.Where("user_id = ?", user.ID).Order("id desc").Limit(25).Find(&recentOrders)

	var openCount, repliedCount, closedCount int
	for _, t := range tickets {
		switch t.Status {
		case "open":
			openCount++
		case "replied":
			repliedCount++
		case "closed":
			closedCount++
		}
	}

	return c.Render("store/tickets", fiber.Map{
		"Title":        "সাপোর্ট টিকিট — Elevate Digital Vault",
		"User":         user,
		"Tickets":      tickets,
		"RecentOrders": recentOrders,
		"OpenCount":    openCount,
		"RepliedCount": repliedCount,
		"ClosedCount":  closedCount,
		"TotalCount":   len(tickets),
		"Success":      c.Query("success"),
		"Error":        c.Query("error"),
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

func CreateTicketSubmit(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}
	orderNum := strings.TrimSpace(c.FormValue("order_number"))
	subject := strings.TrimSpace(c.FormValue("subject"))
	msg := strings.TrimSpace(c.FormValue("message"))
	if subject == "" || msg == "" {
		return c.Redirect("/tickets?error=" + url.QueryEscape("বিষয় ও বিস্তারিত সমস্যা লিখুন"))
	}
	database.DB.Create(&models.SupportTicket{
		UserID:      user.ID,
		OrderNumber: orderNum,
		Subject:     subject,
		Message:     msg,
		Status:      "open",
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	})
	services.SendTelegramAlert(fmt.Sprintf("🎫 <b>নতুন সাপোর্ট টিকিট!</b>\n👤 %s (%s)\n📌 <b>%s</b>\n📝 %s", esc(user.Name), esc(user.Email), esc(subject), esc(msg)))
	return c.Redirect("/tickets?success=" + url.QueryEscape("আপনার সাপোর্ট টিকিট জমা হয়েছে!"))
}

func CloseTicketSubmit(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}
	id := c.Params("id")
	database.DB.Model(&models.SupportTicket{}).
		Where("id = ? AND user_id = ?", id, user.ID).
		Updates(map[string]interface{}{"status": "closed", "updated_at": time.Now()})
	return c.Redirect("/tickets?success=" + url.QueryEscape("টিকিটটি সমাধান হিসেবে বন্ধ করা হয়েছে"))
}

func AdminTicketsPage(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}
	var tickets []models.SupportTicket
	database.DB.Preload("User").Order("id desc").Limit(150).Find(&tickets)

	var openCount, repliedCount, closedCount int
	for _, t := range tickets {
		switch t.Status {
		case "open":
			openCount++
		case "replied":
			repliedCount++
		case "closed":
			closedCount++
		}
	}

	return c.Render("admin/tickets", fiber.Map{
		"Title":        "Support Tickets — Elevate Admin",
		"Admin":        admin,
		"Tickets":      tickets,
		"OpenCount":    openCount,
		"RepliedCount": repliedCount,
		"ClosedCount":  closedCount,
		"TotalCount":   len(tickets),
		"Success":      c.Query("success"),
	}, "layouts/admin")
}

func AdminReplyTicket(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		if strings.Contains(c.Get("Accept"), "application/json") || c.Get("X-Requested-With") == "fetch" {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "Unauthorized"})
		}
		return c.Redirect("/admin/login")
	}
	id := c.Params("id")
	reply := strings.TrimSpace(c.FormValue("admin_reply"))
	status := strings.TrimSpace(c.FormValue("status"))
	if status == "" {
		status = "replied"
	}
	var ticket models.SupportTicket
	if err := database.DB.Preload("User").First(&ticket, id).Error; err == nil {
		database.DB.Model(&ticket).Updates(map[string]interface{}{
			"admin_reply": reply,
			"status":      status,
			"updated_at":  time.Now(),
		})
		if ticket.User.Email != "" && reply != "" {
			services.DispatchEmail(ticket.User.Email, fmt.Sprintf("টিকিট আপডেট (#%d): %s — Elevate Vault", ticket.ID, ticket.Subject), fmt.Sprintf(`
				<h2 style="color:#009b4d;margin-top:0;">সাপোর্ট টিকিটের উত্তর এসেছে</h2>
				<p><strong>টিকিট:</strong> #%d &mdash; %s</p>
				<div style="background:#f8fafc;padding:14px;border-radius:10px;border:1px solid #e2e8f0;">%s</div>
			`, ticket.ID, esc(ticket.Subject), esc(reply)))
		}
		if strings.Contains(c.Get("Accept"), "application/json") || c.Get("X-Requested-With") == "fetch" {
			return c.JSON(fiber.Map{"ok": true, "status": status, "admin_reply": reply})
		}
	} else if strings.Contains(c.Get("Accept"), "application/json") || c.Get("X-Requested-With") == "fetch" {
		return c.Status(404).JSON(fiber.Map{"ok": false, "message": "Ticket not found"})
	}
	return c.Redirect("/admin/tickets?success=" + url.QueryEscape("টিকিটের উত্তর পাঠানো হয়েছে"))
}
