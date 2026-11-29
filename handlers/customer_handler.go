package handlers

import (
	"fmt"
	"strconv"
	"strings"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
	"github.com/gofiber/fiber/v2"
)

func DashboardPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}

	var orders []models.Order
	database.DB.Where("user_id = ?", user.ID).
		Preload("ProductPlan.Product").
		Order("created_at desc").
		Find(&orders)

	return c.Render("store/dashboard", fiber.Map{
		"Title":        "আমার ড্যাশবোর্ড — Elevate Vault",
		"User":         user,
		"Orders":       orders,
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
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
