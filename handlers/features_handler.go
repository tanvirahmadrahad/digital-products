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

// AdminSMSLogsPage displays incoming SMS gateway logs and lets admin 1-click match unmatched entries
func AdminSMSLogsPage(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	var logs []models.SMSWebhookLog
	database.DB.Order("id desc").Limit(150).Find(&logs)

	var matchedCount, unmatchedCount int
	for _, l := range logs {
		if l.Matched {
			matchedCount++
		} else {
			unmatchedCount++
		}
	}

	var pendingDeposits []models.WalletTransaction
	database.DB.Where("type = ? AND status = ?", "deposit", "pending").Order("id desc").Limit(50).Find(&pendingDeposits)

	var pendingOrders []models.Order
	database.DB.Where("payment_status = ?", "pending").Order("id desc").Limit(50).Find(&pendingOrders)

	return c.Render("admin/sms_logs", fiber.Map{
		"Title":           "SMS Gateway Logs — Elevate Admin",
		"Admin":           admin,
		"Logs":            logs,
		"TotalCount":      len(logs),
		"MatchedCount":    matchedCount,
		"UnmatchedCount":  unmatchedCount,
		"PendingDeposits": pendingDeposits,
		"PendingOrders":   pendingOrders,
		"Success":         c.Query("success"),
		"Error":           c.Query("error"),
	}, "layouts/admin")
}

// AdminMatchSMSLog manually matches an unmatched SMS log against a pending wallet deposit or pending order
func AdminMatchSMSLog(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	smsID := strings.TrimSpace(c.FormValue("sms_id"))
	target := strings.TrimSpace(c.FormValue("target"))
	parts := strings.SplitN(target, ":", 2)
	if smsID == "" || len(parts) != 2 {
		return c.Redirect("/admin/sms-logs?error=" + url.QueryEscape("সঠিক ডিপোজিট বা অর্ডার সিলেক্ট করুন"))
	}

	var sms models.SMSWebhookLog
	if err := database.DB.First(&sms, smsID).Error; err != nil {
		return c.Redirect("/admin/sms-logs?error=" + url.QueryEscape("SMS লগ পাওয়া যায়নি"))
	}

	kind, targetID := parts[0], parts[1]
	switch kind {
	case "wallet":
		tx := database.DB.Begin()
		var wTx models.WalletTransaction
		if err := withRowLock(tx).Where("id = ? AND status = ?", targetID, "pending").First(&wTx).Error; err != nil {
			tx.Rollback()
			return c.Redirect("/admin/sms-logs?error=" + url.QueryEscape("পেন্ডিং ওয়ালেট ডিপোজিট পাওয়া যায়নি"))
		}
		upd := tx.Model(&models.WalletTransaction{}).Where("id = ? AND status = ?", wTx.ID, "pending").Updates(map[string]interface{}{
			"status": "approved",
			"note":   fmt.Sprintf("%s (Manual SMS Match #%d)", wTx.Note, sms.ID),
		})
		if upd.Error != nil || upd.RowsAffected != 1 {
			tx.Rollback()
			return c.Redirect("/admin/sms-logs?error=" + url.QueryEscape("অ্যাপ্রুভ করতে সমস্যা হয়েছে"))
		}
		tx.Model(&models.User{}).Where("id = ?", wTx.UserID).Update("wallet_balance", gorm.Expr("wallet_balance + ?", wTx.Amount))
		tx.Model(&models.SMSWebhookLog{}).Where("id = ?", sms.ID).Updates(map[string]interface{}{
			"matched":    true,
			"match_note": fmt.Sprintf("Admin matched Wallet #%d (৳%.2f)", wTx.ID, wTx.Amount),
		})
		tx.Commit()
		InvalidateUserCache(wTx.UserID)

		var u models.User
		if database.DB.First(&u, wTx.UserID).Error == nil && u.Email != "" {
			services.DispatchEmail(u.Email, "ওয়ালেট ব্যালেন্স যুক্ত হয়েছে — Elevate Vault", fmt.Sprintf(`
				<h2 style="color:#009b4d;margin-top:0;">ডিপোজিট অ্যাপ্রুভড হয়েছে!</h2>
				<p>হ্যালো %s, আপনার <strong>৳%.2f</strong> টাকার ডিপোজিট যাচাই করে ওয়ালেটে যোগ করা হয়েছে।</p>
			`, esc(u.Name), wTx.Amount))
		}
		return c.Redirect("/admin/sms-logs?success=" + url.QueryEscape("ওয়ালেট ডিপোজিট ম্যাচ ও অ্যাপ্রুভ হয়েছে"))

	case "order":
		tx := database.DB.Begin()
		var order models.Order
		if err := withRowLock(tx).Preload("ProductPlan.Product").Where("id = ? AND payment_status = ?", targetID, "pending").First(&order).Error; err != nil {
			tx.Rollback()
			return c.Redirect("/admin/sms-logs?error=" + url.QueryEscape("পেন্ডিং অর্ডার পাওয়া যায়নি"))
		}
		order.PaymentStatus = "paid"
		if order.ProductPlan.Product.DeliveryType == "auto" && order.DeliveredPayload == "" {
			reqQty := order.Quantity
			if reqQty <= 0 {
				reqQty = 1
			}
			var stocks []models.Stock
			withStockLock(tx).Where("product_plan_id = ? AND is_sold = ?", order.ProductPlanID, false).Order("id asc").Limit(reqQty).Find(&stocks)
			if len(stocks) >= reqQty {
				now := time.Now()
				var payloads []string
				stockIDs := make([]uint, 0, len(stocks))
				for i := range stocks {
					stockIDs = append(stockIDs, stocks[i].ID)
					if reqQty > 1 {
						payloads = append(payloads, fmt.Sprintf("আইটেম #%d:\n%s", i+1, stocks[i].ItemContent))
					} else {
						payloads = append(payloads, stocks[i].ItemContent)
					}
				}
				tx.Model(&models.Stock{}).Where("id IN ?", stockIDs).Updates(map[string]interface{}{
					"is_sold":      true,
					"sold_at":      &now,
					"order_number": order.OrderNumber,
				})
				order.DeliveredPayload = strings.Join(payloads, "\n\n-------------------------\n\n")
				order.OrderStatus = "completed"
			}
		} else if order.OrderStatus == "pending" {
			order.OrderStatus = "processing"
		}
		tx.Save(&order)
		tx.Model(&models.SMSWebhookLog{}).Where("id = ?", sms.ID).Updates(map[string]interface{}{
			"matched":    true,
			"match_note": fmt.Sprintf("Admin matched Order #%s", order.OrderNumber),
		})
		tx.Commit()
		InvalidateStoreCache()
		sendOrderEmailIfPossible(order)
		return c.Redirect("/admin/sms-logs?success=" + url.QueryEscape("অর্ডার ম্যাচ ও অ্যাপ্রুভ হয়েছে"))
	}

	return c.Redirect("/admin/sms-logs?error=" + url.QueryEscape("অবৈধ টার্গেট"))
}

func parsePlanDays(duration, category string) int {
	d := strings.ToLower(duration + " " + category)
	switch {
	case strings.Contains(d, "365") || strings.Contains(d, "year") || strings.Contains(d, "12 month"):
		return 365
	case strings.Contains(d, "180") || strings.Contains(d, "6 month"):
		return 180
	case strings.Contains(d, "90") || strings.Contains(d, "3 month"):
		return 90
	case strings.Contains(d, "30") || strings.Contains(d, "month") || strings.Contains(d, "1m"):
		return 30
	case strings.Contains(d, "14") || strings.Contains(d, "2 week"):
		return 14
	case strings.Contains(d, "7") || strings.Contains(d, "week"):
		return 7
	case strings.Contains(d, "3"):
		return 3
	}
	return 0
}

// runRenewalReminderPass checks completed orders expiring within ~24h and sends email reminders once.
func runRenewalReminderPass() int {
	now := time.Now()
	var orders []models.Order
	database.DB.Preload("ProductPlan.Product").
		Where("order_status = ? AND payment_status = ? AND expiry_reminder_sent = ? AND customer_email != ''", "completed", "paid", false).
		Order("id desc").Limit(200).Find(&orders)

	sent := 0
	for _, o := range orders {
		days := parsePlanDays(o.ProductPlan.Duration, o.ProductPlan.DurationCategory)
		if days < 3 {
			continue
		}
		expiresAt := o.CreatedAt.Add(time.Duration(days) * 24 * time.Hour)
		remaining := expiresAt.Sub(now)
		if remaining > 0 && remaining <= 24*time.Hour {
			slug := o.ProductPlan.Product.Slug
			renewURL := "https://vpnstore.top/"
			if slug != "" {
				renewURL = "https://vpnstore.top/product/" + slug
			}
			res := database.DB.Model(&models.Order{}).
				Where("id = ? AND expiry_reminder_sent = ?", o.ID, false).
				Update("expiry_reminder_sent", true)
			if res.Error == nil && res.RowsAffected == 1 {
				services.DispatchEmail(o.CustomerEmail, fmt.Sprintf("রিনিউ রিমাইন্ডার: %s — Elevate Digital Vault", o.ProductName), fmt.Sprintf(`
					<h2 style="color:#009b4d;margin-top:0;">আপনার সাবস্ক্রিপশনের মেয়াদ শেষ হতে যাচ্ছে!</h2>
					<p>হ্যালো <strong>%s</strong>,</p>
					<p>আপনার অর্ডার <strong>#%s</strong> (<strong>%s — %s</strong>) আগামী ২৪ ঘণ্টার মধ্যে মেয়াদোত্তীর্ণ হবে।</p>
					<p style="margin:20px 0;"><a href="%s" style="display:inline-block;background:#009b4d;color:#fff;padding:12px 24px;border-radius:10px;text-decoration:none;font-weight:bold;">১ ক্লিকে রিনিউ করুন →</a></p>
					<p style="font-size:12px;color:#64748b;">নতুন করে অর্ডার করলে ১ সেকেন্ডেই নতুন অ্যাক্সেস ডেলিভারি পাবেন।</p>
				`, esc(o.CustomerName), esc(o.OrderNumber), esc(o.ProductName), esc(o.PlanName), esc(renewURL)))
				sent++
			}
		}
	}
	return sent
}

// StartRenewalReminderScheduler runs hourly to notify customers 24h before plan expiry.
func StartRenewalReminderScheduler() {
	time.Sleep(30 * time.Second)
	runRenewalReminderPass()
	ticker := time.NewTicker(1 * time.Hour)
	for range ticker.C {
		runRenewalReminderPass()
	}
}

// AdminDepositsPage lists all wallet deposit requests for manual Approve / Reject
func AdminDepositsPage(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	var deposits []models.WalletTransaction
	database.DB.Preload("User").Where("type = ?", "deposit").Order("id desc").Limit(150).Find(&deposits)

	var pendingCount, approvedCount, rejectedCount int
	for _, d := range deposits {
		switch d.Status {
		case "pending":
			pendingCount++
		case "approved":
			approvedCount++
		case "rejected":
			rejectedCount++
		}
	}

	return c.Render("admin/deposits", fiber.Map{
		"Title":         "Wallet Deposits — Elevate Admin",
		"Admin":         admin,
		"Deposits":      deposits,
		"TotalCount":    len(deposits),
		"PendingCount":  pendingCount,
		"ApprovedCount": approvedCount,
		"RejectedCount": rejectedCount,
		"Success":       c.Query("success"),
		"Error":         c.Query("error"),
	}, "layouts/admin")
}

// AdminApproveDeposit atomically approves a pending deposit and credits user wallet_balance
func AdminApproveDeposit(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}
	id := c.Params("id")

	tx := database.DB.Begin()
	var wTx models.WalletTransaction
	if err := withRowLock(tx).Where("id = ? AND type = ? AND status = ?", id, "deposit", "pending").First(&wTx).Error; err != nil {
		tx.Rollback()
		return c.Redirect("/admin/deposits?error=" + url.QueryEscape("পেন্ডিং ডিপোজিট পাওয়া যায়নি বা ইতিমধ্যে প্রসেস হয়েছে"))
	}

	upd := tx.Model(&models.WalletTransaction{}).
		Where("id = ? AND status = ?", wTx.ID, "pending").
		Updates(map[string]interface{}{
			"status": "approved",
			"note":   fmt.Sprintf("%s (Approved by Admin)", wTx.Note),
		})
	if upd.Error != nil || upd.RowsAffected != 1 {
		tx.Rollback()
		return c.Redirect("/admin/deposits?error=" + url.QueryEscape("অ্যাপ্রুভ করতে সমস্যা হয়েছে"))
	}

	tx.Model(&models.User{}).Where("id = ?", wTx.UserID).Update("wallet_balance", gorm.Expr("wallet_balance + ?", wTx.Amount))
	tx.Commit()
	InvalidateUserCache(wTx.UserID)

	var u models.User
	if database.DB.First(&u, wTx.UserID).Error == nil && u.Email != "" {
		services.DispatchEmail(u.Email, "ওয়ালেট ব্যালেন্স যুক্ত হয়েছে — Elevate Vault", fmt.Sprintf(`
			<h2 style="color:#009b4d;margin-top:0;">ডিপোজিট অ্যাপ্রুভড হয়েছে!</h2>
			<p>হ্যালো <strong>%s</strong>, আপনার <strong>৳%.2f</strong> টাকার ডিপোজিট (TrxID: <strong>%s</strong>) অ্যাপ্রুভ হয়ে ওয়ালেটে যুক্ত হয়েছে।</p>
		`, esc(u.Name), wTx.Amount, esc(wTx.TrxID)))
	}
	return c.Redirect("/admin/deposits?success=" + url.QueryEscape(fmt.Sprintf("ডিপোজিট #%d (৳%.2f) অ্যাপ্রুভ ও ব্যালেন্স ক্রেডিট হয়েছে", wTx.ID, wTx.Amount)))
}

// AdminRejectDeposit rejects a pending wallet deposit
func AdminRejectDeposit(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}
	id := c.Params("id")

	var wTx models.WalletTransaction
	if err := database.DB.Where("id = ? AND type = ? AND status = ?", id, "deposit", "pending").First(&wTx).Error; err != nil {
		return c.Redirect("/admin/deposits?error=" + url.QueryEscape("পেন্ডিং ডিপোজিট পাওয়া যায়নি"))
	}

	upd := database.DB.Model(&models.WalletTransaction{}).
		Where("id = ? AND status = ?", wTx.ID, "pending").
		Updates(map[string]interface{}{
			"status": "rejected",
			"note":   fmt.Sprintf("%s (Rejected by Admin)", wTx.Note),
		})
	if upd.Error != nil || upd.RowsAffected != 1 {
		return c.Redirect("/admin/deposits?error=" + url.QueryEscape("রিজেক্ট করতে সমস্যা হয়েছে"))
	}

	var u models.User
	if database.DB.First(&u, wTx.UserID).Error == nil && u.Email != "" {
		services.DispatchEmail(u.Email, "ওয়ালেট ডিপোজিট বাতিল হয়েছে — Elevate Vault", fmt.Sprintf(`
			<h2 style="color:#dc2626;margin-top:0;">ডিপোজিট অনুরোধ বাতিল হয়েছে</h2>
			<p>হ্যালো <strong>%s</strong>, আপনার <strong>৳%.2f</strong> টাকার ডিপোজিট (TrxID: <strong>%s</strong>) যাচাইয়ে ম্যাচ না হওয়ায় বাতিল করা হয়েছে।</p>
			<p>সঠিক তথ্য থাকলে অনুগ্রহ করে সাপোর্ট টিকিটে যোগাযোগ করুন।</p>
		`, esc(u.Name), wTx.Amount, esc(wTx.TrxID)))
	}
	return c.Redirect("/admin/deposits?success=" + url.QueryEscape(fmt.Sprintf("ডিপোজিট #%d রিজেক্ট করা হয়েছে", wTx.ID)))
}
