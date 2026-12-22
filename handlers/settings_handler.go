package handlers

import (
	"fmt"
	"net/url"
	"strings"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
	"elevate-digital-vault/services"
	"github.com/gofiber/fiber/v2"
)

func SettingsPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Redirect("/login")
	}

	// Ensure user has a TOTP secret ready for QR preview if 2FA is not yet enabled
	if !user.TwoFactorEnabled && user.TwoFactorSecret == "" {
		secret := generateTOTPSecret()
		database.DB.Model(&models.User{}).Where("id = ?", user.ID).Update("two_factor_secret", secret)
		user.TwoFactorSecret = secret
		InvalidateUserCache(user.ID)
	}

	var logs []models.LoginLog
	database.DB.Where("user_id = ?", user.ID).Order("id desc").Limit(15).Find(&logs)

	otpAuthURI := fmt.Sprintf("otpauth://totp/ElevateVault:%s?secret=%s&issuer=ElevateVault", url.QueryEscape(user.Email), user.TwoFactorSecret)
	qrURL := "https://api.qrserver.com/v1/create-qr-code/?size=180x180&data=" + url.QueryEscape(otpAuthURI)

	return c.Render("store/settings", fiber.Map{
		"Title":        "অ্যাকাউন্ট ও সিকিউরিটি সেটিংস — Elevate Vault",
		"User":         user,
		"LoginLogs":    logs,
		"QRCodeURL":    qrURL,
		"Success":      c.Query("success"),
		"Error":        c.Query("error"),
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

func SettingsUpdateProfile(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "লগইন করুন"})
		}
		return c.Redirect("/login")
	}

	name := strings.TrimSpace(c.FormValue("name"))
	phone := strings.TrimSpace(c.FormValue("phone"))
	if name == "" {
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": "নাম খালি রাখা যাবে না"})
		}
		return c.Redirect("/settings?error=" + url.QueryEscape("নাম খালি রাখা যাবে না"))
	}
	if phone != "" && !isValidBDPhone(phone) {
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": "সঠিক ১১ ডিজিটের মোবাইল নম্বর দিন (01 দিয়ে শুরু)"})
		}
		return c.Redirect("/settings?error=" + url.QueryEscape("সঠিক ১১ ডিজিটের মোবাইল নম্বর দিন (01 দিয়ে শুরু)"))
	}

	database.DB.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]interface{}{
		"name":  name,
		"phone": phone,
	})
	InvalidateUserCache(user.ID)
	if isFetchRequest(c) {
		return c.JSON(fiber.Map{"ok": true, "name": name, "phone": phone, "message": "প্রোফাইল তথ্য আপডেট হয়েছে!"})
	}
	return c.Redirect("/settings?success=" + url.QueryEscape("প্রোফাইল তথ্য আপডেট হয়েছে!"))
}

func SettingsUpdatePassword(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "লগইন করুন"})
		}
		return c.Redirect("/login")
	}

	currentPass := strings.TrimSpace(c.FormValue("current_password"))
	newPass := strings.TrimSpace(c.FormValue("new_password"))
	confirmPass := strings.TrimSpace(c.FormValue("confirm_password"))

	if !database.CheckPassword(currentPass, user.Password) {
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": "বর্তমান পাসওয়ার্ড সঠিক নয়"})
		}
		return c.Redirect("/settings?error=" + url.QueryEscape("বর্তমান পাসওয়ার্ড সঠিক নয়"))
	}
	if len(newPass) < 6 {
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": "নতুন পাসওয়ার্ড কমপক্ষে ৬ অক্ষরের হতে হবে"})
		}
		return c.Redirect("/settings?error=" + url.QueryEscape("নতুন পাসওয়ার্ড কমপক্ষে ৬ অক্ষরের হতে হবে"))
	}
	if newPass != confirmPass {
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": "নতুন পাসওয়ার্ড দুটি মিলছে না"})
		}
		return c.Redirect("/settings?error=" + url.QueryEscape("নতুন পাসওয়ার্ড দুটি মিলছে না"))
	}

	database.DB.Model(&models.User{}).Where("id = ?", user.ID).Update("password", database.HashPassword(newPass))
	InvalidateUserCache(user.ID)
	if isFetchRequest(c) {
		return c.JSON(fiber.Map{"ok": true, "message": "পাসওয়ার্ড সফলভাবে পরিবর্তন হয়েছে!"})
	}
	return c.Redirect("/settings?success=" + url.QueryEscape("পাসওয়ার্ড সফলভাবে পরিবর্তন হয়েছে!"))
}

func SettingsRequestEmailChange(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "লগইন করুন"})
		}
		return c.Redirect("/login")
	}

	newEmail := strings.ToLower(strings.TrimSpace(c.FormValue("new_email")))
	if !isValidStrictGmail(newEmail) {
		msg := "শুধুমাত্র সঠিক @gmail.com দিতে হবে (+ বা . ছাড়া)"
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": msg})
		}
		return c.Redirect("/settings?error=" + url.QueryEscape(msg))
	}
	if newEmail == strings.ToLower(user.Email) {
		msg := "নতুন ইমেইলটি আপনার বর্তমান ইমেইলের মতোই"
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": msg})
		}
		return c.Redirect("/settings?error=" + url.QueryEscape(msg))
	}

	var exists models.User
	if database.DB.Where("LOWER(email) = ?", newEmail).First(&exists).Error == nil {
		msg := "এই ইমেইল দিয়ে ইতিমধ্যে অন্য একাউন্ট রয়েছে"
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": msg})
		}
		return c.Redirect("/settings?error=" + url.QueryEscape(msg))
	}

	token := randomToken(16)
	database.DB.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]interface{}{
		"pending_email":      newEmail,
		"email_change_token": token,
	})
	InvalidateUserCache(user.ID)

	verifyURL := fmt.Sprintf("%s/settings/verify-email?token=%s", appBaseURL(c), token)
	services.DispatchEmail(newEmail, "নতুন ইমেইল ভেরিফাই করুন — Elevate Vault", fmt.Sprintf(`
		<div style="font-family:sans-serif;max-width:520px;margin:auto;padding:24px;border:1px solid #e2e8f0;border-radius:16px;">
			<h2 style="color:#009b4d;">ইমেইল পরিবর্তনের ভেরিফিকেশন</h2>
			<p>হ্যালো %s, আপনার একাউন্টের ইমেইল পরিবর্তন করে <strong>%s</strong> সেট করতে নিচের বাটনে ক্লিক করুন:</p>
			<a href="%s" style="display:inline-block;background:#009b4d;color:#fff;padding:12px 24px;border-radius:10px;text-decoration:none;font-weight:bold;margin:16px 0;">নতুন ইমেইল ভেরিফাই করুন</a>
			<p style="font-size:12px;color:#64748b;">ভেরিফাই না করা পর্যন্ত আপনার ইমেইল পরিবর্তন হবে না।</p>
		</div>
	`, esc(user.Name), esc(newEmail), esc(verifyURL)))

	msg := "নতুন ইমেইলে ভেরিফিকেশন লিংক পাঠানো হয়েছে! লিংকে ক্লিক করে ভেরিফাই করলেই ইমেইল পরিবর্তন হবে।"
	if isFetchRequest(c) {
		return c.JSON(fiber.Map{"ok": true, "pending_email": newEmail, "message": msg})
	}
	return c.Redirect("/settings?success=" + url.QueryEscape(msg))
}

func SettingsVerifyEmailChange(c *fiber.Ctx) error {
	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		return c.Redirect("/settings?error=" + url.QueryEscape("ভেরিফিকেশন টোকেন পাওয়া যায়নি"))
	}

	var user models.User
	if err := database.DB.Where("email_change_token = ? AND pending_email != ''", token).First(&user).Error; err != nil {
		return c.Redirect("/settings?error=" + url.QueryEscape("লিংকটি সঠিক নয় বা মেয়াদ শেষ হয়েছে"))
	}
	var taken models.User
	if database.DB.Where("LOWER(email) = ? AND id != ?", strings.ToLower(user.PendingEmail), user.ID).First(&taken).Error == nil {
		return c.Redirect("/settings?error=" + url.QueryEscape("এই ইমেইলটি ইতিমধ্যে অন্য অ্যাকাউন্টে ব্যবহৃত হয়েছে"))
	}

	database.DB.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]interface{}{
		"email":              user.PendingEmail,
		"pending_email":      "",
		"email_change_token": "",
		"is_email_verified":  true,
	})
	InvalidateUserCache(user.ID)
	return c.Redirect("/settings?success=" + url.QueryEscape("আপনার নতুন ইমেইল সফলভাবে ভেরিফাই ও আপডেট হয়েছে!"))
}

func SettingsEnable2FA(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "লগইন করুন"})
		}
		return c.Redirect("/login")
	}

	code := strings.TrimSpace(c.FormValue("totp_code"))
	if !VerifyTOTP(user.TwoFactorSecret, code) {
		msg := "৬-ডিজিটের 2FA কোডটি সঠিক নয়"
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": msg})
		}
		return c.Redirect("/settings?error=" + url.QueryEscape(msg))
	}

	database.DB.Model(&models.User{}).Where("id = ?", user.ID).Update("two_factor_enabled", true)
	InvalidateUserCache(user.ID)
	msg := "টু-ফ্যাক্টর অথেনটিকেশন (2FA) সফলভাবে চালু হয়েছে!"
	if isFetchRequest(c) {
		return c.JSON(fiber.Map{"ok": true, "enabled": true, "message": msg})
	}
	return c.Redirect("/settings?success=" + url.QueryEscape(msg))
}

func SettingsDisable2FA(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "লগইন করুন"})
		}
		return c.Redirect("/login")
	}

	password := strings.TrimSpace(c.FormValue("password"))
	if !database.CheckPassword(password, user.Password) {
		msg := "2FA বন্ধ করতে সঠিক পাসওয়ার্ড দিন"
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": msg})
		}
		return c.Redirect("/settings?error=" + url.QueryEscape(msg))
	}

	newSecret := generateTOTPSecret()
	database.DB.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]interface{}{
		"two_factor_enabled": false,
		"two_factor_secret":  newSecret,
	})
	InvalidateUserCache(user.ID)
	msg := "টু-ফ্যাক্টর অথেনটিকেশন (2FA) বন্ধ করা হয়েছে।"
	if isFetchRequest(c) {
		return c.JSON(fiber.Map{"ok": true, "enabled": false, "message": msg})
	}
	return c.Redirect("/settings?success=" + url.QueryEscape(msg))
}

func SettingsRegenerateAPIKey(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "লগইন করুন"})
		}
		return c.Redirect("/login")
	}

	newKey := "edv_live_key_" + randomToken(16)
	database.DB.Model(&models.User{}).Where("id = ?", user.ID).Update("api_key", newKey)
	InvalidateUserCache(user.ID)
	if isFetchRequest(c) {
		return c.JSON(fiber.Map{"ok": true, "api_key": newKey, "message": "নতুন API Key জেনারেট হয়েছে! পুরনো Key বাতিল করা হয়েছে।"})
	}
	return c.Redirect("/settings?success=" + url.QueryEscape("নতুন API Key জেনারেট করা হয়েছে!"))
}
