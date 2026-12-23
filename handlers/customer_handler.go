package handlers

import (
	"crypto/sha256"
	"encoding/hex"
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

func DashboardPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}

	var orders []models.Order
	database.DB.Where("user_id = ?", user.ID).
		Preload("ProductPlan.Product.Category").
		Order("created_at desc").
		Find(&orders)

	var completedCount int = 0
	var processingCount int = 0
	var totalSpent float64 = 0

	for _, o := range orders {
		if o.OrderStatus == "completed" {
			completedCount++
		} else if o.OrderStatus == "processing" {
			processingCount++
		}
		if o.PaymentStatus == "paid" {
			totalSpent += o.TotalAmount
		}
	}

	var claims []models.WarrantyClaim
	database.DB.Where("user_id = ?", user.ID).
		Order("created_at desc").
		Find(&claims)

	return c.Render("store/dashboard", fiber.Map{
		"Title":           "আমার ড্যাশবোর্ড — Elevate Vault",
		"User":            user,
		"Orders":          orders,
		"Claims":          claims,
		"ClaimsCount":     len(claims),
		"TotalOrders":     len(orders),
		"CompletedCount":  completedCount,
		"ProcessingCount": processingCount,
		"TotalSpent":      totalSpent,
		"SiteName":        database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":     database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone":    database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail":    database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":        database.GetSetting("whatsapp_number", "8801700000000"),
		"Success":         c.Query("success"),
		"Error":           c.Query("error"),
	}, "layouts/main")
}

func WalletPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}

	var transactions []models.WalletTransaction
	database.DB.Where("user_id = ?", user.ID).
		Order("created_at desc").
		Find(&transactions)

	return c.Render("store/wallet", fiber.Map{
		"Title":        "আমার ওয়ালেট — Elevate Vault",
		"User":         user,
		"Transactions": transactions,
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
		"BkashNumber":  database.GetSetting("bkash_number", "01700-000000 (Personal)"),
		"NagadNumber":  database.GetSetting("nagad_number", "01700-000000 (Personal)"),
		"RocketNumber": database.GetSetting("rocket_number", "01700-000000-8 (Personal)"),
		"BanglaQR":     database.GetSetting("bangla_qr_url", ""),
		"Success":      c.Query("success"),
		"Error":        c.Query("error"),
	}, "layouts/main")
}

// WalletCheckoutPage renders the dedicated payment gateway checkout page
func WalletCheckoutPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}

	currency := strings.ToLower(strings.TrimSpace(c.Query("currency", "bdt")))
	if currency != "usdt" {
		currency = "bdt"
	}
	amountStr := strings.TrimSpace(c.Query("amount"))
	amount, err := strconv.ParseFloat(amountStr, 64)
	if err != nil || amount != amount || amount <= 0 || amount > 500000 {
		return c.Redirect("/wallet?error=" + url.QueryEscape("সঠিক রিচার্জ পরিমাণ লিখুন"))
	}
	if currency == "bdt" && amount < 20 {
		return c.Redirect("/wallet?error=" + url.QueryEscape("সর্বনিম্ন ডিপোজিট ২০ টাকা"))
	}
	if currency == "usdt" && amount < 0.1 {
		return c.Redirect("/wallet?error=" + url.QueryEscape("সর্বনিম্ন ডিপোজিট 0.1 USDT"))
	}

	bdtTotal := amount
	if currency == "usdt" {
		bdtTotal = amount * 125.0
	}

	paymentID := strings.TrimSpace(c.Query("payment_id"))
	if paymentID == "" {
		paymentID = fmt.Sprintf("PAY-%s", strings.ToUpper(randomToken(4)))
	}

	return c.Render("store/wallet_checkout", fiber.Map{
		"Title":        fmt.Sprintf("Payment %s — Elevate Digital Vault", paymentID),
		"User":         user,
		"Mode":         "checkout",
		"PaymentID":    paymentID,
		"Currency":     currency,
		"Amount":       amount,
		"BDTTotal":     bdtTotal,
		"Method":       strings.TrimSpace(c.Query("method")),
		"Error":        c.Query("error"),
		"BkashNumber":  database.GetSetting("bkash_number", "01700-000000 (Personal)"),
		"NagadNumber":  database.GetSetting("nagad_number", "01700-000000 (Personal)"),
		"RocketNumber": database.GetSetting("rocket_number", "01700-000000-8 (Personal)"),
		"BanglaQR":     database.GetSetting("bangla_qr_url", ""),
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

// WalletCheckoutResultPage renders the auto-approved or manual-review payment status page
func WalletCheckoutResultPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}
	return c.Render("store/wallet_checkout", fiber.Map{
		"Title":        "Payment Status — Elevate Digital Vault",
		"User":         user,
		"Mode":         "result",
		"Status":       c.Query("status", "manual_review"),
		"PaymentID":    c.Query("payment_id"),
		"TrxID":        c.Query("trx_id"),
		"Method":       c.Query("method"),
		"Amount":       c.Query("amount"),
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

func WalletDepositSubmit(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}

	amountStr := strings.TrimSpace(c.FormValue("amount"))
	currency := strings.ToLower(strings.TrimSpace(c.FormValue("currency")))
	method := strings.TrimSpace(c.FormValue("payment_method"))
	trxID := strings.TrimSpace(c.FormValue("transaction_id"))
	senderPhone := strings.TrimSpace(c.FormValue("sender_phone"))
	paymentRef := strings.TrimSpace(c.FormValue("payment_ref"))
	if paymentRef == "" {
		paymentRef = fmt.Sprintf("PAY-%s", strings.ToUpper(randomToken(4)))
	}

	amount, err := strconv.ParseFloat(amountStr, 64)
	if err != nil || amount != amount || amount > 500000 {
		return c.Redirect("/wallet?error=সঠিক+টাকার+পরিমাণ+দিন+(সর্বোচ্চ+৫,০০,০০০+টাকা)")
	}
	if currency == "usdt" {
		if amount < 0.1 {
			return c.Redirect("/wallet?error=সর্বনিম্ন+ডিপোজিট+0.1+USDT")
		}
		amount = amount * 125.0 // 1 USDT = 125 BDT
	} else {
		if amount < 20 {
			return c.Redirect("/wallet?error=সর্বনিম্ন+ডিপোজিট+২০+টাকা")
		}
	}

	if currency == "usdt" && senderPhone == "" {
		senderPhone = "USDT"
	}
	if trxID == "" || senderPhone == "" {
		return c.Redirect(fmt.Sprintf("/wallet/checkout?payment_id=%s&amount=%s&currency=%s&method=%s&error=%s",
			url.QueryEscape(paymentRef), url.QueryEscape(amountStr), url.QueryEscape(currency), url.QueryEscape(method),
			url.QueryEscape("ট্রানজেকশন আইডি ও প্রেরকের নম্বর দিন")))
	}

	// Anti-Fraud check: ensure TrxID hasn't been approved previously (case-insensitive)
	upperTrx := strings.ToUpper(trxID)
	var dupWalletCount int64
	database.DB.Model(&models.WalletTransaction{}).Where("UPPER(trx_id) = ? AND status = 'approved'", upperTrx).Count(&dupWalletCount)
	if dupWalletCount > 0 {
		database.DB.Create(&models.SecurityAlert{
			IPAddress:  c.IP(),
			UserID:     &user.ID,
			UserEmail:  user.Email,
			TrxID:      trxID,
			ActionType: "duplicate_trx",
			Details:    fmt.Sprintf("Attempted to reuse already approved deposit TrxID %s", trxID),
		})
		return c.Redirect(fmt.Sprintf("/wallet/checkout?payment_id=%s&amount=%s&currency=%s&method=%s&error=%s",
			url.QueryEscape(paymentRef), url.QueryEscape(amountStr), url.QueryEscape(currency), url.QueryEscape(method),
			url.QueryEscape("এই ট্রানজেকশন আইডি (TrxID) ইতিপূর্বে অনুমোদিত হয়েছে!")))
	}

	// Try instant auto-match against unmatched SMSWebhookLog
	autoApproved := false
	txDB := database.DB.Begin()
	var smsLog models.SMSWebhookLog
	if err := withRowLock(txDB).Where("UPPER(parsed_trx) = ? AND matched = ?", upperTrx, false).First(&smsLog).Error; err == nil && amount <= smsLog.ParsedAmt+1.0 {
		updSMS := txDB.Model(&models.SMSWebhookLog{}).
			Where("id = ? AND matched = ?", smsLog.ID, false).
			Updates(map[string]interface{}{
				"matched":    true,
				"match_note": fmt.Sprintf("Auto-matched Wallet %s (%s)", paymentRef, user.Email),
			})
		if updSMS.Error == nil && updSMS.RowsAffected == 1 {
			wTx := models.WalletTransaction{
				UserID: user.ID,
				Type:   "deposit",
				Amount: amount,
				Status: "approved",
				TrxID:  trxID,
				Note:   fmt.Sprintf("[%s] %s ডিপোজিট (প্রেরক: %s) — Auto-approved", paymentRef, strings.ToUpper(method), senderPhone),
			}
			if err := txDB.Create(&wTx).Error; err == nil {
				txDB.Model(&models.User{}).Where("id = ?", user.ID).Update("wallet_balance", gorm.Expr("wallet_balance + ?", amount))
				txDB.Commit()
				autoApproved = true
			} else {
				txDB.Rollback()
			}
		} else {
			txDB.Rollback()
		}
	} else {
		txDB.Rollback()
	}

	if autoApproved {
		InvalidateUserCache(user.ID)
		if user.Email != "" {
			services.DispatchEmail(user.Email, "ওয়ালেট ব্যালেন্স যুক্ত হয়েছে — Elevate Vault", fmt.Sprintf(`
				<h2 style="color:#009b4d;margin-top:0;">ডিপোজিট অটো-অ্যাপ্রুভড হয়েছে!</h2>
				<p><strong>Payment ID:</strong> %s<br><strong>TrxID:</strong> %s<br><strong>পরিমাণ:</strong> ৳%.2f</p>
			`, esc(paymentRef), esc(trxID), amount))
		}
		services.SendTelegramAlert(fmt.Sprintf("✅ <b>অটো-অ্যাপ্রুভড ডিপোজিট!</b>\n🆔 <code>%s</code>\n👤 %s (%s)\n💰 ৳%.2f | TrxID: <code>%s</code>",
			esc(paymentRef), esc(user.Name), esc(user.Email), amount, esc(trxID)))
		return c.Redirect(fmt.Sprintf("/wallet/checkout/result?status=approved&payment_id=%s&trx_id=%s&method=%s&amount=%.2f",
			url.QueryEscape(paymentRef), url.QueryEscape(trxID), url.QueryEscape(method), amount))
	}

	tx := models.WalletTransaction{
		UserID: user.ID,
		Type:   "deposit",
		Amount: amount,
		Status: "pending",
		TrxID:  trxID,
		Note:   fmt.Sprintf("[%s] %s ডিপোজিট (প্রেরক: %s)", paymentRef, strings.ToUpper(method), senderPhone),
	}
	database.DB.Create(&tx)

	services.SendTelegramAlert(fmt.Sprintf(`💳 <b>নতুন ওয়ালেট ডিপোজিট (ম্যানুয়াল রিভিউ)!</b>
━━━━━━━━━━━━━━━━━━━━
🆔 <b>Payment ID:</b> <code>%s</code>
👤 <b>ইউজার:</b> %s (%s)
💰 <b>টাকার পরিমাণ:</b> ৳%.2f
📱 <b>মেথড ও প্রেরক:</b> %s (%s)
🆔 <b>TrxID:</b> <code>%s</code>
দয়া করে এডমিন প্যানেল থেকে ট্রানজেকশন ভেরিফাই করে অনুমোদন করুন।`,
		esc(paymentRef), esc(user.Name), esc(user.Email), amount, esc(strings.ToUpper(method)), esc(senderPhone), esc(trxID)))

	if user.Email != "" {
		services.DispatchEmail(user.Email, "ওয়ালেট ডিপোজিট ম্যানুয়াল রিভিউয়ে আছে — Elevate Vault", fmt.Sprintf(`
			<h2 style="color:#009b4d;margin-top:0;">ওয়ালেট ডিপোজিট ম্যানুয়াল রিভিউয়ে আছে</h2>
			<p>হ্যালো %s, আপনার <strong>৳%.2f</strong> টাকার (%s) ডিপোজিট অনুরোধ জমা হয়েছে।</p>
			<p><strong>Payment ID:</strong> %s<br><strong>TrxID:</strong> %s</p>
			<p>ভেরিফিকেশন সম্পন্ন হলেই আপনার ওয়ালেটে ব্যালেন্স যুক্ত হয়ে যাবে।</p>
		`, esc(user.Name), amount, esc(strings.ToUpper(method)), esc(paymentRef), esc(trxID)))
	}

	return c.Redirect(fmt.Sprintf("/wallet/checkout/result?status=manual_review&payment_id=%s&trx_id=%s&method=%s&amount=%.2f",
		url.QueryEscape(paymentRef), url.QueryEscape(trxID), url.QueryEscape(method), amount))
}

// SubmitWarrantyClaim allows a customer to submit a replacement / warranty claim
func SubmitWarrantyClaim(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}

	orderNumber := strings.TrimSpace(c.FormValue("order_number"))
	issueType := strings.TrimSpace(c.FormValue("issue_type"))
	description := strings.TrimSpace(c.FormValue("description"))

	if orderNumber == "" || description == "" {
		return c.Redirect("/dashboard?error=অর্ডার+নম্বর+ও+সমস্যার+বিবরণ+লিখুন")
	}

	var order models.Order
	if err := database.DB.Where("order_number = ?", orderNumber).First(&order).Error; err != nil {
		return c.Redirect("/dashboard?error=অর্ডারটি+খুঁজে+পাওয়া+যায়নি")
	}

	if order.UserID != nil && *order.UserID != user.ID && order.CustomerEmail != user.Email {
		return c.Redirect("/dashboard?error=এই+অর্ডারটির+এক্সেস+আপনার+নেই")
	}

	claim := models.WarrantyClaim{
		OrderID:       order.ID,
		UserID:        &user.ID,
		OrderNumber:   order.OrderNumber,
		CustomerName:  user.Name,
		CustomerPhone: user.Phone,
		ProductName:   order.ProductName,
		PlanName:      order.PlanName,
		IssueType:     issueType,
		Description:   description,
		Status:        "pending",
	}

	if err := database.DB.Create(&claim).Error; err != nil {
		return c.Redirect("/dashboard?error=ক্লেইম+জমা+দিতে+ব্যর্থ+হয়েছে")
	}

	services.NotifyWarrantyClaim(claim)

	return c.Redirect("/dashboard?success=আপনার+রিপ্লেসমেন্ট+রিকোয়েস্ট+জমা+হয়েছে!+খুব+দ্রুত+অ্যাডমিন+যাচাই+করে+নতুন+ক্রেডেনশিয়াল+প্রদান+করবে।")
}

func ReferralPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf("elevate-ref-v1-%d-%s", user.ID, user.CreatedAt.Format("20060102"))))
	refCode := strings.ToUpper(hex.EncodeToString(sum[:4]))

	var referredUsersCount int64
	database.DB.Model(&models.User{}).Where("referral_code = ?", refCode).Count(&referredUsersCount)

	return c.Render("store/referral", fiber.Map{
		"Title":         "রেফারেল বোনাস প্রোগ্রাম — Elevate Vault",
		"User":          user,
		"ReferralCode":  refCode,
		"ReferralLink":  fmt.Sprintf("%s/register?ref=%s", c.BaseURL(), refCode),
		"ReferredCount": referredUsersCount,
		"SiteName":      database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":   database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone":  database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail":  database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":      database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

// WalletRedeemSubmit claims a voucher/redeem code for the logged-in user
func WalletRedeemSubmit(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}

	code := strings.ToUpper(strings.TrimSpace(c.FormValue("code")))
	if code == "" {
		return c.Redirect("/wallet?error=দয়া+করে+রিডিম+কোড+লিখুন।")
	}

	var redeem models.RedeemCode
	if err := database.DB.Where("code = ? AND is_used = ?", code, false).First(&redeem).Error; err != nil {
		return c.Redirect("/wallet?error=দুঃখিত!+ভাউচার+কোডটি+ভুল+অথবা+ইতিমধ্যে+ব্যবহৃত+হয়েছে।")
	}

	// Atomic transaction to mark code used only if still unused (prevents race double-claim)
	now := time.Now()
	tx := database.DB.Begin()

	claimRes := tx.Model(&models.RedeemCode{}).
		Where("id = ? AND is_used = ?", redeem.ID, false).
		Updates(map[string]interface{}{
			"is_used":    true,
			"used_by_id": &user.ID,
			"used_at":    &now,
		})
	if claimRes.Error != nil || claimRes.RowsAffected == 0 {
		tx.Rollback()
		return c.Redirect("/wallet?error=দুঃখিত!+ভাউচার+কোডটি+ইতিমধ্যে+ব্যবহৃত+হয়েছে।")
	}

	if err := tx.Model(&models.User{}).Where("id = ?", user.ID).
		Update("wallet_balance", gorm.Expr("wallet_balance + ?", redeem.Amount)).Error; err != nil {
		tx.Rollback()
		return c.Redirect("/wallet?error=ব্যালেন্স+যোগ+করতে+সমস্যা+হয়েছে।")
	}

	tx.Create(&models.WalletTransaction{
		UserID: user.ID,
		Type:   "deposit",
		Amount: redeem.Amount,
		Status: "approved",
		TrxID:  redeem.Code,
		Note:   fmt.Sprintf("গিফট ভাউচার ক্লেম: %s", redeem.Code),
	})

	tx.Commit()
	InvalidateUserCache(user.ID)

	return c.Redirect("/wallet?success=অভিনন্দন!+৳" + fmt.Sprintf("%.0f", redeem.Amount) + "+টাকার+গিফট+ভাউচার+সফলভাবে+ক্লেম+করা+হয়েছে।")
}

// RedeemPage renders the dedicated Redeem Code / Gift Voucher page
func RedeemPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}

	return c.Render("store/redeem", fiber.Map{
		"Title":        "রিডিম কোড ক্লেম — Elevate Digital Vault",
		"User":         user,
		"Success":      c.Query("success"),
		"Error":        c.Query("error"),
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

// ClaimRedeemCodeAPI provides a JSON endpoint to claim a redeem code
func ClaimRedeemCodeAPI(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Status(401).JSON(fiber.Map{
			"success": false,
			"message": "রিডিম কোড ক্লেম করতে প্রথমে লগইন করুন।",
		})
	}

	type RedeemReq struct {
		Code string `json:"code" form:"code"`
	}
	var req RedeemReq
	if err := c.BodyParser(&req); err != nil || req.Code == "" {
		req.Code = c.FormValue("code")
	}

	code := strings.ToUpper(strings.TrimSpace(req.Code))
	if code == "" {
		return c.JSON(fiber.Map{
			"success": false,
			"message": "দয়া করে রিডিম কোড লিখুন।",
		})
	}

	var redeem models.RedeemCode
	if err := database.DB.Where("code = ? AND is_used = ?", code, false).First(&redeem).Error; err != nil {
		return c.JSON(fiber.Map{
			"success": false,
			"message": "দুঃখিত! ভাউচার কোডটি ভুল অথবা ইতিমধ্যে ব্যবহৃত হয়েছে।",
		})
	}

	now := time.Now()
	tx := database.DB.Begin()

	claimRes := tx.Model(&models.RedeemCode{}).
		Where("id = ? AND is_used = ?", redeem.ID, false).
		Updates(map[string]interface{}{
			"is_used":    true,
			"used_by_id": &user.ID,
			"used_at":    &now,
		})
	if claimRes.Error != nil || claimRes.RowsAffected == 0 {
		tx.Rollback()
		return c.JSON(fiber.Map{
			"success": false,
			"message": "দুঃখিত! ভাউচার কোডটি ইতিমধ্যে ব্যবহৃত হয়েছে।",
		})
	}

	if err := tx.Model(&models.User{}).Where("id = ?", user.ID).
		Update("wallet_balance", gorm.Expr("wallet_balance + ?", redeem.Amount)).Error; err != nil {
		tx.Rollback()
		return c.JSON(fiber.Map{
			"success": false,
			"message": "ব্যালেন্স যোগ করতে সমস্যা হয়েছে।",
		})
	}

	tx.Create(&models.WalletTransaction{
		UserID: user.ID,
		Type:   "deposit",
		Amount: redeem.Amount,
		Status: "approved",
		TrxID:  redeem.Code,
		Note:   fmt.Sprintf("গিফট ভাউচার ক্লেম: %s", redeem.Code),
	})

	tx.Commit()
	InvalidateUserCache(user.ID)

	var updatedUser models.User
	database.DB.First(&updatedUser, user.ID)

	return c.JSON(fiber.Map{
		"success":     true,
		"amount":      redeem.Amount,
		"new_balance": updatedUser.WalletBalance,
		"message":     fmt.Sprintf("অভিনন্দন! ৳%.0f টাকার গিফট ভাউচার সফলভাবে ক্লেম হয়েছে।", redeem.Amount),
	})
}

// OrderInvoicePage renders a printable, official branded tax invoice / receipt
func OrderInvoicePage(c *fiber.Ctx) error {
	orderNumber := strings.TrimSpace(c.Params("order_number"))
	if orderNumber == "" {
		return c.Redirect("/")
	}

	var order models.Order
	if err := database.DB.Where("order_number = ?", orderNumber).
		Preload("ProductPlan.Product.Category").
		First(&order).Error; err != nil {
		return c.Status(404).SendString("ইনভয়েস পাওয়া যায়নি। অনুগ্রহ করে সঠিক অর্ডার নম্বর দিন।")
	}

	user := GetCurrentUser(c)
	token := strings.TrimSpace(c.Query("token"))
	isOwner := user != nil && (user.Role == "admin" || (order.UserID != nil && *order.UserID == user.ID))
	hasValidToken := token != "" && constantTimeEqual(token, order.SecretToken)
	if !isOwner && !hasValidToken {
		return c.Redirect("/login?error=ইনভয়েস+দেখতে+লগইন+করুন")
	}

	return c.Render("store/invoice", fiber.Map{
		"Title":        "অফিসিয়াল ইনভয়েস #" + order.OrderNumber + " — Elevate Vault",
		"Order":        order,
		"User":         user,
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "Your Ultimate Vault for Premium Digital Subscriptions, VPNs & Growth Tools"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "")
}

// CancelPreorder cancels a pending preorder and refunds the paid amount to the user's wallet
func CancelPreorder(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}

	orderID := c.Params("id")
	tx := database.DB.Begin()
	var order models.Order
	if err := withRowLock(tx).Where("id = ? AND user_id = ? AND order_status = ?", orderID, user.ID, "preorder").First(&order).Error; err != nil {
		tx.Rollback()
		return c.Redirect("/dashboard?error=প্রি-অর্ডারটি+পাওয়া+যায়নি+বা+ইতিমধ্যে+সম্পন্ন+হয়েছে")
	}

	updRes := tx.Model(&models.Order{}).
		Where("id = ? AND user_id = ? AND order_status = ?", order.ID, user.ID, "preorder").
		Updates(map[string]interface{}{
			"order_status":   "cancelled",
			"payment_status": "refunded",
		})
	if updRes.Error != nil || updRes.RowsAffected != 1 {
		tx.Rollback()
		return c.Redirect("/dashboard?error=প্রি-অর্ডারটি+ইতিমধ্যে+বাতিল+বা+সম্পন্ন+হয়েছে")
	}

	if order.TotalAmount > 0 {
		tx.Model(&models.User{}).Where("id = ?", user.ID).Update("wallet_balance", gorm.Expr("wallet_balance + ?", order.TotalAmount))
		tx.Create(&models.WalletTransaction{
			UserID: user.ID,
			Type:   "deposit",
			Amount: order.TotalAmount,
			Status: "approved",
			TrxID:  "REFUND-" + order.OrderNumber,
			Note:   fmt.Sprintf("Pre-order #%s cancelled & refunded", order.OrderNumber),
		})
	}
	tx.Commit()
	InvalidateUserCache(user.ID)

	return c.Redirect("/dashboard?success=প্রি-অর্ডার+ক্যানসেল+করা+হয়েছে+এবং+টাকা+আপনার+ওয়ালেটে+রিফান্ড+করা+হয়েছে।")
}
