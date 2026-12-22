package handlers

import (
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
	"elevate-digital-vault/services"
	"github.com/gofiber/fiber/v2"
)

type cachedUserEntry struct {
	user      models.User
	expiresAt time.Time
}

var (
	userCacheMu sync.RWMutex
	userCache   = make(map[uint]cachedUserEntry)
)

// InvalidateUserCache clears a user's cached session record after balance, order, or status updates
func InvalidateUserCache(uid uint) {
	userCacheMu.Lock()
	delete(userCache, uid)
	userCacheMu.Unlock()
}

func GetCurrentUser(c *fiber.Ctx) *models.User {
	cookie := c.Cookies("vault_user_id")
	if cookie == "" {
		return nil
	}
	uid, ok := verifySignedUserID(cookie)
	if !ok {
		ClearSessionCookie(c)
		return nil
	}

	userCacheMu.RLock()
	if entry, ok := userCache[uid]; ok && time.Now().Before(entry.expiresAt) {
		userCopy := entry.user
		userCacheMu.RUnlock()
		if userCopy.IsSuspended {
			ClearSessionCookie(c)
			return nil
		}
		return &userCopy
	}
	userCacheMu.RUnlock()

	var user models.User
	if err := database.DB.First(&user, uid).Error; err != nil {
		return nil
	}
	if user.IsSuspended {
		ClearSessionCookie(c)
		InvalidateUserCache(uid)
		return nil
	}

	now := time.Now()
	if user.LastSeenAt == nil || now.Sub(*user.LastSeenAt) > 10*time.Minute {
		user.LastSeenAt = &now
		database.DB.Model(&models.User{}).Where("id = ?", user.ID).Update("last_seen_at", now)
	}

	userCacheMu.Lock()
	if len(userCache) > 5000 {
		for k, v := range userCache {
			if now.After(v.expiresAt) {
				delete(userCache, k)
			}
		}
	}
	userCache[uid] = cachedUserEntry{user: user, expiresAt: now.Add(2 * time.Minute)}
	userCacheMu.Unlock()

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
		"Success":      c.Query("success"),
		"Redirect":     redirectURL,
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

func LoginSubmit(c *fiber.Ctx) error {
	email := strings.ToLower(strings.TrimSpace(c.FormValue("email")))
	password := strings.TrimSpace(c.FormValue("password"))
	redirectURL := strings.TrimSpace(c.FormValue("redirect"))
	if redirectURL == "" {
		redirectURL = strings.TrimSpace(c.Query("redirect"))
	}

	var user models.User
	if err := database.DB.Where("LOWER(email) = ?", email).First(&user).Error; err != nil {
		return c.Redirect(fmt.Sprintf("/login?redirect=%s&error=ইমেইল+বা+পাসওয়ার্ড+সঠিক+নয়", url.QueryEscape(redirectURL)))
	}

	if !database.CheckPassword(password, user.Password) {
		return c.Redirect(fmt.Sprintf("/login?redirect=%s&error=ইমেইল+বা+পাসওয়ার্ড+সঠিক+নয়", url.QueryEscape(redirectURL)))
	}

	if user.IsSuspended {
		reason := user.SuspendedReason
		if reason == "" {
			reason = "নিয়ম লঙ্ঘনের কারণে অ্যাকাউন্ট স্থগিত করা হয়েছে।"
		}
		return c.Redirect("/login?error=" + url.QueryEscape("আপনার অ্যাকাউন্টটি সাসপেন্ড করা হয়েছে (কারণ: "+reason+")"))
	}

	if !user.IsEmailVerified && user.Role != "admin" && !strings.Contains(user.Flags, "VerifiedGoogle") {
		return c.Redirect("/verify-pending?email=" + url.QueryEscape(user.Email) + "&error=" + url.QueryEscape("আপনার ইমেইল এখনো ভেরিফাই করা হয়নি! নিচে থেকে ভেরিফিকেশন লিংক রিসেন্ড করুন।"))
	}

	ip := c.Get("CF-Connecting-IP")
	if ip == "" {
		ip = c.IP()
	}
	ua := c.Get("User-Agent")
	if len(ua) > 250 {
		ua = ua[:250]
	}

	if user.TwoFactorEnabled {
		c.Cookie(&fiber.Cookie{
			Name:     "vault_2fa_uid",
			Value:    signUserID(user.ID),
			Expires:  time.Now().Add(5 * time.Minute),
			HTTPOnly: true,
			Secure:   isHTTPSRequest(c),
			SameSite: "Lax",
		})
		database.DB.Create(&models.LoginLog{UserID: user.ID, IPAddress: ip, UserAgent: ua, Status: "2fa_pending"})
		return c.Redirect("/login/2fa?redirect=" + url.QueryEscape(redirectURL))
	}

	database.DB.Create(&models.LoginLog{UserID: user.ID, IPAddress: ip, UserAgent: ua, Status: "success"})
	SetSessionCookie(c, user.ID, 7*24*time.Hour)

	if user.Role == "admin" {
		return c.Redirect("/admin/stock-vault")
	}
	if redirectURL != "" && strings.HasPrefix(redirectURL, "/") && !strings.HasPrefix(redirectURL, "//") {
		return c.Redirect(redirectURL)
	}
	return c.Redirect("/dashboard")
}

func Login2FAPage(c *fiber.Ctx) error {
	if _, ok := verifySignedUserID(c.Cookies("vault_2fa_uid")); !ok {
		return c.Redirect("/login")
	}
	return c.Render("store/login_2fa", fiber.Map{
		"Title":        "2FA ভেরিফিকেশন — Elevate Digital Vault",
		"Redirect":     c.Query("redirect"),
		"Error":        c.Query("error"),
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

func Login2FASubmit(c *fiber.Ctx) error {
	uid, ok := verifySignedUserID(c.Cookies("vault_2fa_uid"))
	if !ok {
		return c.Redirect("/login?error=" + url.QueryEscape("2FA সেশনের মেয়াদ শেষ হয়েছে, আবার লগইন করুন"))
	}
	var user models.User
	if err := database.DB.First(&user, uid).Error; err != nil {
		return c.Redirect("/login")
	}
	code := strings.TrimSpace(c.FormValue("totp_code"))
	redirectURL := strings.TrimSpace(c.FormValue("redirect"))
	if !VerifyTOTP(user.TwoFactorSecret, code) {
		return c.Redirect("/login/2fa?redirect=" + url.QueryEscape(redirectURL) + "&error=" + url.QueryEscape("৬-ডিজিটের 2FA কোডটি সঠিক নয়"))
	}
	clearCookieNamed(c, "vault_2fa_uid")
	ip := c.Get("CF-Connecting-IP")
	if ip == "" {
		ip = c.IP()
	}
	ua := c.Get("User-Agent")
	if len(ua) > 250 {
		ua = ua[:250]
	}
	database.DB.Create(&models.LoginLog{UserID: user.ID, IPAddress: ip, UserAgent: ua, Status: "success"})
	SetSessionCookie(c, user.ID, 7*24*time.Hour)

	if redirectURL != "" && safeRedirectPath(redirectURL, "") != "" {
		return c.Redirect(safeRedirectPath(redirectURL, "/dashboard"))
	}
	if user.Role == "admin" {
		return c.Redirect("/admin/dashboard")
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

func isValidStrictGmail(email string) bool {
	if !strings.HasSuffix(email, "@gmail.com") {
		return false
	}
	local := strings.TrimSuffix(email, "@gmail.com")
	if len(local) < 3 {
		return false
	}
	for i := 0; i < len(local); i++ {
		ch := local[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')) {
			return false
		}
	}
	return true
}

func isValidBDPhone(phone string) bool {
	if len(phone) != 11 || !strings.HasPrefix(phone, "01") {
		return false
	}
	for i := 0; i < len(phone); i++ {
		if phone[i] < '0' || phone[i] > '9' {
			return false
		}
	}
	return true
}

func appBaseURL(c *fiber.Ctx) string {
	if u := strings.TrimRight(os.Getenv("APP_URL"), "/"); u != "" {
		return u
	}
	host := c.Hostname()
	if host == "" {
		return "https://vpnstore.top"
	}
	proto := c.Protocol()
	if xf := c.Get("X-Forwarded-Proto"); xf != "" {
		proto = xf
	}
	if strings.Contains(host, "vpnstore.top") || strings.Contains(host, "vercel.app") {
		proto = "https"
	}
	return proto + "://" + host
}

func RegisterSubmit(c *fiber.Ctx) error {
	name := strings.TrimSpace(c.FormValue("name"))
	email := strings.ToLower(strings.TrimSpace(c.FormValue("email")))
	phone := strings.TrimSpace(c.FormValue("phone"))
	password := strings.TrimSpace(c.FormValue("password"))
	refCode := strings.TrimSpace(c.FormValue("referral_code"))
	redirectURL := strings.TrimSpace(c.FormValue("redirect"))
	if redirectURL == "" {
		redirectURL = strings.TrimSpace(c.Query("redirect"))
	}

	if name == "" || email == "" || phone == "" || password == "" {
		return c.Redirect(fmt.Sprintf("/register?redirect=%s&error=%s", url.QueryEscape(redirectURL), url.QueryEscape("সবগুলো ঘর পূরণ করুন")))
	}
	if len(password) < 6 {
		return c.Redirect(fmt.Sprintf("/register?redirect=%s&error=%s", url.QueryEscape(redirectURL), url.QueryEscape("পাসওয়ার্ড কমপক্ষে ৬ অক্ষরের হতে হবে")))
	}

	if !isValidStrictGmail(email) {
		return c.Redirect(fmt.Sprintf("/register?redirect=%s&error=%s", url.QueryEscape(redirectURL), url.QueryEscape("শুধুমাত্র সঠিক @gmail.com দিতে হবে (+ বা . বা অন্য চিহ্ন গ্রহণযোগ্য নয়)")))
	}

	if !isValidBDPhone(phone) {
		return c.Redirect(fmt.Sprintf("/register?redirect=%s&error=%s", url.QueryEscape(redirectURL), url.QueryEscape("সঠিক ১১ ডিজিটের মোবাইল নম্বর দিন (01 দিয়ে শুরু)")))
	}

	var exists models.User
	if database.DB.Where("LOWER(email) = ?", email).First(&exists).Error == nil {
		return c.Redirect(fmt.Sprintf("/register?redirect=%s&error=%s", url.QueryEscape(redirectURL), url.QueryEscape("এই ইমেইল দিয়ে ইতিমধ্যে একাউন্ট আছে")))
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
		return c.Redirect(fmt.Sprintf("/register?redirect=%s&error=%s", url.QueryEscape(redirectURL), url.QueryEscape("একাউন্ট তৈরিতে সমস্যা হয়েছে")))
	}
	// Force false explicitly in case an existing Postgres column still carries DEFAULT true.
	if err := database.DB.Model(&newUser).Update("is_email_verified", false).Error; err != nil {
		log.Printf("[AUTH] failed to enforce is_email_verified=false for user %d: %v", newUser.ID, err)
	}

	verifyURL := fmt.Sprintf("%s/verify-email?token=%s", appBaseURL(c), verifyToken)
	services.DispatchEmail(email, "Verify Your Email — Elevate Digital Vault", fmt.Sprintf(`
		<div style="font-family:sans-serif;max-width:520px;margin:auto;padding:24px;border:1px solid #e2e8f0;border-radius:16px;">
			<h2 style="color:#009b4d;">স্বাগতম %s!</h2>
			<p>Elevate Digital Vault-এ আপনার অ্যাকাউন্টটি সক্রিয় করতে নিচের বাটনে ক্লিক করে ইমেইল ভেরিফাই করুন:</p>
			<a href="%s" style="display:inline-block;background:#009b4d;color:#fff;padding:12px 24px;border-radius:10px;text-decoration:none;font-weight:bold;margin:16px 0;">ইমেইল ভেরিফাই করুন</a>
			<p style="font-size:12px;color:#64748b;">অথবা লিংকটি কপি করুন: %s</p>
		</div>
	`, esc(name), esc(verifyURL), esc(verifyURL)))

	return c.Redirect("/verify-pending?email=" + url.QueryEscape(email))
}

func VerifyPendingPage(c *fiber.Ctx) error {
	return c.Render("store/verify_pending", fiber.Map{
		"Title":        "ইমেইল ভেরিফিকেশন — Elevate Digital Vault",
		"Email":        strings.TrimSpace(c.Query("email")),
		"Success":      c.Query("success"),
		"Error":        c.Query("error"),
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

func ResendVerificationSubmit(c *fiber.Ctx) error {
	email := strings.ToLower(strings.TrimSpace(c.FormValue("email")))
	if email == "" {
		return c.Redirect("/login?error=ভেরিফিকেশন+লিংক+পাঠাতে+ইমেইল+লিখুন")
	}
	var user models.User
	if err := database.DB.Where("email = ?", email).First(&user).Error; err != nil {
		return c.Redirect("/login?error=এই+ইমেইল+দিয়ে+কোনো+অ্যাকাউন্ট+পাওয়া+যায়নি")
	}
	if user.IsEmailVerified {
		return c.Redirect("/login?success=আপনার+ইমেইল+ইতিমধ্যে+ভেরিফায়েড!+এখন+লগইন+করুন।")
	}
	token := randomToken(16)
	database.DB.Model(&user).Update("verify_token", token)
	InvalidateUserCache(user.ID)

	verifyURL := fmt.Sprintf("%s/verify-email?token=%s", appBaseURL(c), token)
	services.DispatchEmail(user.Email, "Verify Your Email — Elevate Digital Vault", fmt.Sprintf(`
		<div style="font-family:sans-serif;max-width:520px;margin:auto;padding:24px;border:1px solid #e2e8f0;border-radius:16px;">
			<h2 style="color:#009b4d;">ইমেইল ভেরিফিকেশন লিংক</h2>
			<p>হ্যালো %s, নিচের বাটনে ক্লিক করে আপনার ইমেইল ভেরিফাই করুন:</p>
			<a href="%s" style="display:inline-block;background:#009b4d;color:#fff;padding:12px 24px;border-radius:10px;text-decoration:none;font-weight:bold;margin:16px 0;">ইমেইল ভেরিফাই করুন</a>
			<p style="font-size:12px;color:#64748b;">অথবা লিংকটি কপি করুন: %s</p>
		</div>
	`, esc(user.Name), esc(verifyURL), esc(verifyURL)))

	return c.Redirect("/login?success=নতুন+ভেরিফিকেশন+লিংক+আপনার+ইমেইলে+পাঠানো+হয়েছে!")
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
	InvalidateUserCache(user.ID)
	return c.Redirect("/login?success=ইমেইল+ভেরিফিকেশন+সফল+হয়েছে!+এখন+লগইন+করুন।")
}

func Logout(c *fiber.Ctx) error {
	ClearSessionCookie(c)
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
	if err := database.DB.Where("LOWER(email) = LOWER(?) OR phone = ?", identity, identity).First(&user).Error; err != nil {
		return c.Redirect("/forgot-password?error=এই+ইমেইল+বা+ফোন+নম্বরে+কোনো+অ্যাকাউন্ট+নেই")
	}

	// Save reset token on user record & email reset link via Resend
	resetToken := randomToken(16)
	database.DB.Model(&user).Update("verify_token", resetToken)
	InvalidateUserCache(user.ID)

	resetURL := fmt.Sprintf("%s/reset-password?email=%s&token=%s", appBaseURL(c), url.QueryEscape(user.Email), resetToken)
	services.DispatchEmail(user.Email, "Password Reset — Elevate Digital Vault", fmt.Sprintf(`
		<div style="font-family:sans-serif;max-width:520px;margin:auto;padding:24px;border:1px solid #e2e8f0;border-radius:16px;">
			<h2 style="color:#009b4d;">পাসওয়ার্ড রিসেট অনুরোধ</h2>
			<p>আপনার পাসওয়ার্ড পরিবর্তন করতে নিচের বাটনে ক্লিক করুন:</p>
			<a href="%s" style="display:inline-block;background:#009b4d;color:#fff;padding:12px 24px;border-radius:10px;text-decoration:none;font-weight:bold;margin:16px 0;">পাসওয়ার্ড রিসেট করুন</a>
		</div>
	`, resetURL))
	return c.Redirect("/forgot-password?success=পাসওয়ার্ড+রিসেট+লিংক+আপনার+ইমেইলে+পাঠানো+হয়েছে!+ইনবক্স+বা+স্প্যাম+ফোল্ডার+চেক+করুন।")
}

func ResetPasswordPage(c *fiber.Ctx) error {
	email := strings.TrimSpace(c.Query("email"))
	token := strings.TrimSpace(c.Query("token"))
	if email == "" || token == "" {
		return c.Redirect("/forgot-password?error=ভ্যালিড+রিসেট+লিংক+ব্যবহার+করুন")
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
	email := strings.ToLower(strings.TrimSpace(c.FormValue("email")))
	token := strings.TrimSpace(c.FormValue("token"))
	newPassword := strings.TrimSpace(c.FormValue("password"))
	confirmPassword := strings.TrimSpace(c.FormValue("confirm_password"))

	if len(newPassword) < 6 {
		return c.Redirect(fmt.Sprintf("/reset-password?email=%s&token=%s&error=%s", url.QueryEscape(email), url.QueryEscape(token), url.QueryEscape("পাসওয়ার্ড কমপক্ষে ৬ অক্ষরের হতে হবে")))
	}
	if newPassword != confirmPassword {
		return c.Redirect(fmt.Sprintf("/reset-password?email=%s&token=%s&error=%s", url.QueryEscape(email), url.QueryEscape(token), url.QueryEscape("পাসওয়ার্ড দুটি মিলছে না")))
	}

	var user models.User
	if err := database.DB.Where("LOWER(email) = ? AND verify_token = ? AND verify_token != ''", email, token).First(&user).Error; err != nil {
		return c.Redirect("/forgot-password?error=রিসেট+লিংকটি+সঠিক+নয়+বা+ইতিমধ্যে+ব্যবহৃত+হয়েছে")
	}
	if user.IsSuspended {
		return c.Redirect("/login?error=" + url.QueryEscape("আপনার অ্যাকাউন্টটি সাসপেন্ড করা হয়েছে।"))
	}

	user.Password = database.HashPassword(newPassword)
	user.VerifyToken = ""
	user.IsEmailVerified = true
	database.DB.Save(&user)
	InvalidateUserCache(user.ID)

	return c.Redirect("/login?success=আপনার+পাসওয়ার্ড+সফলভাবে+রিসেট+হয়েছে!+লগইন+করুন")
}

// GoogleSignInHandler disables passwordless unverified email login for account security
func GoogleSignInHandler(c *fiber.Ctx) error {
	return c.Status(403).JSON(fiber.Map{
		"ok":      false,
		"message": "অনুগ্রহ করে সাধারণ ইমেইল ও পাসওয়ার্ড দিয়ে লগইন অথবা রেজিস্ট্রেশন করুন।",
	})
}
