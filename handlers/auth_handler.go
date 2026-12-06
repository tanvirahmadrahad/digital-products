package handlers

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
	"elevate-digital-vault/services"
	"github.com/gofiber/fiber/v2"
)

func GetCurrentUser(c *fiber.Ctx) *models.User {
	cookie := c.Cookies("vault_user_id")
	if cookie == "" {
		return nil
	}
	id, err := strconv.Atoi(cookie)
	if err != nil {
		return nil
	}
	var user models.User
	if err := database.DB.First(&user, id).Error; err != nil {
		return nil
	}
	if user.IsSuspended {
		c.ClearCookie("vault_user_id")
		return nil
	}
	// Update LastSeenAt asynchronously or with quick throttle
	now := time.Now()
	if user.LastSeenAt == nil || now.Sub(*user.LastSeenAt) > 2*time.Minute {
		user.LastSeenAt = &now
		go func(uid uint, t time.Time) {
			database.DB.Model(&models.User{}).Where("id = ?", uid).Update("last_seen_at", t)
		}(user.ID, now)
	}
	return &user
}

func GetAdminUser(c *fiber.Ctx) *models.User {
	user := GetCurrentUser(c)
	if user != nil && user.Role == "admin" {
		return user
	}
	return nil
}

func LoginPage(c *fiber.Ctx) error {
	redirectURL := c.Query("redirect")
	if GetCurrentUser(c) != nil {
		if redirectURL != "" && strings.HasPrefix(redirectURL, "/") && !strings.HasPrefix(redirectURL, "//") {
			return c.Redirect(redirectURL)
		}
		return c.Redirect("/dashboard")
	}
	return c.Render("store/login", fiber.Map{
		"Title":        "লগইন — Elevate Digital Vault",
		"Error":        c.Query("error"),
		"Redirect":     redirectURL,
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

func LoginSubmit(c *fiber.Ctx) error {
	email := strings.TrimSpace(c.FormValue("email"))
	password := strings.TrimSpace(c.FormValue("password"))
	redirectURL := strings.TrimSpace(c.FormValue("redirect"))
	if redirectURL == "" {
		redirectURL = strings.TrimSpace(c.Query("redirect"))
	}

	var user models.User
	if err := database.DB.Where("email = ?", email).First(&user).Error; err != nil {
		return c.Redirect(fmt.Sprintf("/login?redirect=%s&error=ইমেইল+বা+পাসওয়ার্ড+সঠিক+নয়", redirectURL))
	}

	if !database.CheckPassword(password, user.Password) {
		return c.Redirect(fmt.Sprintf("/login?redirect=%s&error=ইমেইল+বা+পাসওয়ার্ড+সঠিক+নয়", redirectURL))
	}

	if user.IsSuspended {
		reason := user.SuspendedReason
		if reason == "" {
			reason = "নিয়ম লঙ্ঘনের কারণে অ্যাকাউন্ট স্থগিত করা হয়েছে।"
		}
		return c.Redirect(fmt.Sprintf("/login?error=আপনার+অ্যাকাউন্টটি+সাসপেন্ড+করা+হয়েছে+(কারণ:+%s)", strings.ReplaceAll(reason, " ", "+")))
	}

	if !user.IsEmailVerified && user.Role != "admin" && !strings.Contains(user.Flags, "VerifiedGoogle") {
		return c.Redirect("/login?error=দয়া+করে+প্রথমে+আপনার+ইমেইল+ভেরিফাই+করুন!")
	}

	c.Cookie(&fiber.Cookie{
		Name:     "vault_user_id",
		Value:    fmt.Sprint(user.ID),
		Expires:  time.Now().Add(7 * 24 * time.Hour),
		HTTPOnly: true,
	})

	if user.Role == "admin" {
		return c.Redirect("/admin/stock-vault")
	}
	if redirectURL != "" && strings.HasPrefix(redirectURL, "/") && !strings.HasPrefix(redirectURL, "//") {
		return c.Redirect(redirectURL)
	}
	return c.Redirect("/dashboard")
}

func RegisterPage(c *fiber.Ctx) error {
	redirectURL := c.Query("redirect")
	if GetCurrentUser(c) != nil {
		if redirectURL != "" && strings.HasPrefix(redirectURL, "/") && !strings.HasPrefix(redirectURL, "//") {
			return c.Redirect(redirectURL)
		}
		return c.Redirect("/dashboard")
	}
	return c.Render("store/register", fiber.Map{
		"Title":        "নতুন একাউন্ট নিবন্ধন — Elevate Vault",
		"Ref":          c.Query("ref"),
		"Error":        c.Query("error"),
		"Redirect":     redirectURL,
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

func RegisterSubmit(c *fiber.Ctx) error {
	name := strings.TrimSpace(c.FormValue("name"))
	email := strings.TrimSpace(c.FormValue("email"))
	phone := strings.TrimSpace(c.FormValue("phone"))
	password := strings.TrimSpace(c.FormValue("password"))
	refCode := strings.TrimSpace(c.FormValue("referral_code"))
	redirectURL := strings.TrimSpace(c.FormValue("redirect"))
	if redirectURL == "" {
		redirectURL = strings.TrimSpace(c.Query("redirect"))
	}

	if name == "" || email == "" || password == "" {
		return c.Redirect(fmt.Sprintf("/register?redirect=%s&error=সবগুলো+ঘর+পূরণ+করুন", redirectURL))
	}

	var exists models.User
	if database.DB.Where("email = ?", email).First(&exists).Error == nil {
		return c.Redirect(fmt.Sprintf("/register?redirect=%s&error=এই+ইমেইল+দিয়ে+ইতিমধ্যে+একাউন্ট+আছে", redirectURL))
	}

	apiKey := "edv_live_key_" + randomToken(16)
	verifyToken := randomToken(16)
	newUser := models.User{
		Name:            name,
		Email:           email,
		Phone:           phone,
		Password:        database.HashPassword(password),
		Role:            "customer",
		WalletBalance:   0.00,
		ApiKey:          apiKey,
		ReferralCode:    refCode,
		IsEmailVerified: false,
		VerifyToken:     verifyToken,
	}

	if err := database.DB.Create(&newUser).Error; err != nil {
		return c.Redirect(fmt.Sprintf("/register?redirect=%s&error=একাউন্ট+তৈরিতে+সমস্যা+হয়েছে", redirectURL))
	}

	verifyURL := fmt.Sprintf("https://digital-products-sand.vercel.app/verify-email?token=%s", verifyToken)
	go services.SendResendEmail(email, "Verify Your Email — Elevate Digital Vault", fmt.Sprintf(`
		<div style="font-family:sans-serif;max-width:520px;margin:auto;padding:24px;border:1px solid #e2e8f0;border-radius:16px;">
			<h2 style="color:#009b4d;">স্বাগতম %s!</h2>
			<p>Elevate Digital Vault-এ আপনার অ্যাকাউন্টটি সক্রিয় করতে নিচের বাটনে ক্লিক করে ইমেইল ভেরিফাই করুন:</p>
			<a href="%s" style="display:inline-block;background:#009b4d;color:#fff;padding:12px 24px;border-radius:10px;text-decoration:none;font-weight:bold;margin:16px 0;">ইমেইল ভেরিফাই করুন</a>
			<p style="font-size:12px;color:#64748b;">অথবা লিংকটি কপি করুন: %s</p>
		</div>
	`, name, verifyURL, verifyURL))

	return c.Redirect("/login?success=অ্যাকাউন্ট+তৈরি+হয়েছে!+লগইন+করতে+আপনার+ইমেইলে+পাঠানো+লিংক+থেকে+ভেরিফাই+করুন।")
}

func VerifyEmailHandler(c *fiber.Ctx) error {
	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		return c.Redirect("/login?error=ভেরিফিকেশন+টোকেন+পাওয়া+যায়নি")
	}
	var user models.User
	if err := database.DB.Where("verify_token = ?", token).First(&user).Error; err != nil {
		return c.Redirect("/login?error=ভেরিফিকেশন+লিংকটি+সঠিক+নয়+বা+মেয়াদ+শেষ")
	}
	database.DB.Model(&user).Updates(map[string]interface{}{
		"is_email_verified": true,
		"verify_token":      "",
	})
	return c.Redirect("/login?success=ইমেইল+ভেরিফিকেশন+সফল+হয়েছে!+এখন+লগইন+করুন।")
}

func Logout(c *fiber.Ctx) error {
	c.Cookie(&fiber.Cookie{
		Name:     "vault_user_id",
		Value:    "",
		Expires:  time.Now().Add(-1 * time.Hour),
		HTTPOnly: true,
	})
	return c.Redirect("/")
}

func ForgotPasswordPage(c *fiber.Ctx) error {
	return c.Render("store/forgot_password", fiber.Map{
		"Title":        "পাসওয়ার্ড রিসেট — Elevate Digital Vault",
		"Error":        c.Query("error"),
		"Success":      c.Query("success"),
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

func ForgotPasswordSubmit(c *fiber.Ctx) error {
	identity := strings.TrimSpace(c.FormValue("identity"))
	if identity == "" {
		return c.Redirect("/forgot-password?error=ইমেইল+বা+মোবাইল+নম্বর+লিখুন")
	}

	var user models.User
	if err := database.DB.Where("email = ? OR phone = ?", identity, identity).First(&user).Error; err != nil {
		return c.Redirect("/forgot-password?error=এই+ইমেইল+বা+ফোন+নম্বরে+কোনো+অ্যাকাউন্ট+নেই")
	}

	// Generate secure token, send email via Resend, and redirect
	resetToken := randomToken(8)
	resetURL := fmt.Sprintf("https://digital-products-sand.vercel.app/reset-password?email=%s&token=%s", user.Email, resetToken)
	go services.SendResendEmail(user.Email, "Password Reset — Elevate Digital Vault", fmt.Sprintf(`
		<div style="font-family:sans-serif;max-width:520px;margin:auto;padding:24px;border:1px solid #e2e8f0;border-radius:16px;">
			<h2 style="color:#009b4d;">পাসওয়ার্ড রিসেট অনুরোধ</h2>
			<p>আপনার পাসওয়ার্ড পরিবর্তন করতে নিচের বাটনে ক্লিক করুন:</p>
			<a href="%s" style="display:inline-block;background:#009b4d;color:#fff;padding:12px 24px;border-radius:10px;text-decoration:none;font-weight:bold;margin:16px 0;">পাসওয়ার্ড রিসেট করুন</a>
		</div>
	`, resetURL))
	return c.Redirect(fmt.Sprintf("/reset-password?email=%s&token=%s&success=পাসওয়ার্ড+রিসেট+লিংক+আপনার+ইমেইলে+পাঠানো+হয়েছে!", user.Email, resetToken))
}

func ResetPasswordPage(c *fiber.Ctx) error {
	email := c.Query("email")
	token := c.Query("token")
	if email == "" {
		return c.Redirect("/forgot-password")
	}

	return c.Render("store/reset_password", fiber.Map{
		"Title":        "নতুন পাসওয়ার্ড নির্ধারণ করুন — Elevate Vault",
		"Email":        email,
		"Token":        token,
		"Error":        c.Query("error"),
		"Success":      c.Query("success"),
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

func ResetPasswordSubmit(c *fiber.Ctx) error {
	email := strings.TrimSpace(c.FormValue("email"))
	newPassword := strings.TrimSpace(c.FormValue("password"))
	confirmPassword := strings.TrimSpace(c.FormValue("confirm_password"))

	if len(newPassword) < 6 {
		return c.Redirect(fmt.Sprintf("/reset-password?email=%s&error=পাসওয়ার্ড+কমপক্ষে+৬+অক্ষরের+হতে+হবে", email))
	}
	if newPassword != confirmPassword {
		return c.Redirect(fmt.Sprintf("/reset-password?email=%s&error=পাসওয়ার্ড+দুটি+মিলছে+না", email))
	}

	var user models.User
	if err := database.DB.Where("email = ?", email).First(&user).Error; err != nil {
		return c.Redirect("/forgot-password?error=ইউজার+পাওয়া+যায়নি")
	}

	user.Password = database.HashPassword(newPassword)
	database.DB.Save(&user)

	return c.Redirect("/login?success=আপনার+পাসওয়ার্ড+সফলভাবে+রিসেট+হয়েছে!+লগইন+করুন")
}

// GoogleSignInHandler allows 1-click Google Sign-in / registration
func GoogleSignInHandler(c *fiber.Ctx) error {
	email := strings.TrimSpace(strings.ToLower(c.FormValue("email")))
	name := strings.TrimSpace(c.FormValue("name"))

	if email == "" {
		return c.Status(400).JSON(fiber.Map{"ok": false, "message": "Email is required"})
	}
	if name == "" {
		name = strings.Split(email, "@")[0]
	}

	var user models.User
	err := database.DB.Where("email = ?", email).First(&user).Error
	if err != nil {
		// Create new Google verified user
		apiKey := "edv_live_key_" + randomToken(16)
		user = models.User{
			Name:          name,
			Email:         email,
			Password:      database.HashPassword("GoogleOAuth-" + randomToken(8)),
			Role:          "customer",
			Flags:         "VerifiedGoogle",
			ApiKey:        apiKey,
			WalletBalance: 0,
		}
		if err := database.DB.Create(&user).Error; err != nil {
			return c.Status(500).JSON(fiber.Map{"ok": false, "message": "Failed to create user"})
		}
	} else {
		// Existing user: ensure VerifiedGoogle flag
		if !strings.Contains(user.Flags, "VerifiedGoogle") {
			if user.Flags != "" {
				user.Flags = user.Flags + ",VerifiedGoogle"
			} else {
				user.Flags = "VerifiedGoogle"
			}
			database.DB.Model(&user).Update("flags", user.Flags)
		}
		if user.IsSuspended {
			return c.Status(403).JSON(fiber.Map{"ok": false, "message": "আপনার অ্যাকাউন্ট সাসপেন্ড করা হয়েছে: " + user.SuspendedReason})
		}
	}

	// Set session cookie
	c.Cookie(&fiber.Cookie{
		Name:     "vault_user_id",
		Value:    fmt.Sprintf("%d", user.ID),
		Expires:  time.Now().Add(30 * 24 * time.Hour),
		HTTPOnly: true,
	})

	return c.JSON(fiber.Map{
		"ok":          true,
		"redirect_to": "/dashboard",
	})
}
