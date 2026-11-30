package handlers

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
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

	return c.Render("store/dashboard", fiber.Map{
		"Title":           "আমার ড্যাশবোর্ড — Elevate Vault",
		"User":            user,
		"Orders":          orders,
		"TotalOrders":     len(orders),
		"CompletedCount":  completedCount,
		"ProcessingCount": processingCount,
		"TotalSpent":      totalSpent,
		"SiteName":        database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":     database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone":    database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail":    database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":        database.GetSetting("whatsapp_number", "8801700000000"),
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
		"Success":      c.Query("success"),
		"Error":        c.Query("error"),
	}, "layouts/main")
}

func WalletDepositSubmit(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}

	amountStr := strings.TrimSpace(c.FormValue("amount"))
	method := strings.TrimSpace(c.FormValue("payment_method"))
	trxID := strings.TrimSpace(c.FormValue("transaction_id"))
	senderPhone := strings.TrimSpace(c.FormValue("sender_phone"))

	amount, err := strconv.ParseFloat(amountStr, 64)
	if err != nil || amount < 50 {
		return c.Redirect("/wallet?error=সর্বনিম্ন+ডিপোজিট+৫০+টাকা")
	}

	if trxID == "" || senderPhone == "" {
		return c.Redirect("/wallet?error=ট্রানজেকশন+আইডি+ও+প্রেরকের+নম্বর+দিন")
	}

	tx := models.WalletTransaction{
		UserID: user.ID,
		Type:   "deposit",
		Amount: amount,
		Status: "pending",
		TrxID:  trxID,
		Note:   fmt.Sprintf("%s ডিপোজিট (প্রেরক: %s)", strings.ToUpper(method), senderPhone),
	}
	database.DB.Create(&tx)

	return c.Redirect("/wallet?success=ডিপোজিট+অনুরোধ+জমা+হয়েছে!+কিছুক্ষণের+মধ্যে+ব্যালেন্স+যুক্ত+হবে।")
}

func ReferralPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}

	refCode := fmt.Sprintf("VAULT-%d", user.ID+1000)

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

	// Transaction to safely credit balance and mark code as used
	now := time.Now()
	tx := database.DB.Begin()

	redeem.IsUsed = true
	redeem.UsedByID = &user.ID
	redeem.UsedAt = &now
	if err := tx.Save(&redeem).Error; err != nil {
		tx.Rollback()
		return c.Redirect("/wallet?error=ভাউচার+ক্লেম+করতে+সমস্যা+হয়েছে।")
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

	return c.Redirect(fmt.Sprintf("/wallet?success=অভিনন্দন!+৳%.0f+টাকার+গিফট+ভাউচার+সফলভাবে+ক্লেম+করা+হয়েছে।", redeem.Amount))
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

	redeem.IsUsed = true
	redeem.UsedByID = &user.ID
	redeem.UsedAt = &now
	if err := tx.Save(&redeem).Error; err != nil {
		tx.Rollback()
		return c.JSON(fiber.Map{
			"success": false,
			"message": "ভাউচার ক্লেম করতে সমস্যা হয়েছে।",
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

	var updatedUser models.User
	database.DB.First(&updatedUser, user.ID)

	return c.JSON(fiber.Map{
		"success":     true,
		"amount":      redeem.Amount,
		"new_balance": updatedUser.WalletBalance,
		"message":     fmt.Sprintf("অভিনন্দন! ৳%.0f টাকার গিফট ভাউচার সফলভাবে ক্লেম হয়েছে।", redeem.Amount),
	})
}
