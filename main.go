package main

import (
	"embed"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"elevate-digital-vault/database"
	"elevate-digital-vault/handlers"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/compress"
	"github.com/gofiber/fiber/v2/middleware/filesystem"
	"github.com/gofiber/fiber/v2/middleware/limiter"
	"github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/gofiber/template/html/v2"
)

//go:embed templates
var templatesFS embed.FS

//go:embed public
var publicFS embed.FS

func loadDotEnv() {
	data, err := os.ReadFile(".env")
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			k = strings.TrimSpace(k)
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			if os.Getenv(k) == "" {
				_ = os.Setenv(k, v)
			}
		}
	}
}

func main() {
	loadDotEnv()
	// 1. Initialize SQLite Database & Seeds
	database.InitDB()

	// 2. Setup Go HTML Template Engine
	subFS, err := fs.Sub(templatesFS, "templates")
	var engine *html.Engine
	if err == nil {
		engine = html.NewFileSystem(http.FS(subFS), ".html")
	} else {
		engine = html.New("./templates", ".html")
	}
	engine.AddFunc("sub", func(a, b float64) float64 {
		return a - b
	})
	engine.AddFunc("formatMoney", func(val float64) string {
		return fmt.Sprintf("৳%.2f", val)
	})
	engine.AddFunc("whatsappEnabled", func() bool {
		return database.GetSetting("whatsapp_enabled", "1") != "0"
	})
	engine.AddFunc("announcementText", func() string {
		if database.GetSetting("announcement_enabled", "0") != "1" {
			return ""
		}
		return database.GetSetting("announcement_text", "")
	})
	engine.AddFunc("flashSaleEnabled", func() bool {
		return database.GetSetting("flash_sale_enabled", "0") == "1" && database.GetSetting("flash_sale_end", "") != ""
	})
	engine.AddFunc("flashSaleTitle", func() string {
		return database.GetSetting("flash_sale_title", "⚡ ফ্ল্যাশ সেল চলছে!")
	})
	engine.AddFunc("flashSaleEnd", func() string {
		return database.GetSetting("flash_sale_end", "")
	})
	engine.AddFunc("flashSaleDiscount", func() string {
		return database.GetSetting("flash_sale_discount", "বিশেষ ছাড়")
	})

	// 3. Initialize Fiber App
	app := fiber.New(fiber.Config{
		Views:           engine,
		ViewsLayout:     "layouts/main",
		AppName:         "Elevate Digital Vault v1.0",
		ReadBufferSize:  16384,
		WriteBufferSize: 16384,
		ReadTimeout:     15 * time.Second,
		WriteTimeout:    15 * time.Second,
		IdleTimeout:     60 * time.Second,
		BodyLimit:       6 * 1024 * 1024, // 6MB max upload (covers 5MB bulk stock txt)
	})
	handlers.RegisterStoreApp(app)
	go handlers.PrewarmStoreCache()
	if os.Getenv("DATABASE_URL") != "" {
		go database.EnsureIndexes()
	}

	app.Use(recover.New())
	app.Use(compress.New(compress.Config{
		Level: compress.LevelBestSpeed,
	}))
	if os.Getenv("VERCEL") != "1" {
		app.Use(logger.New())
	}

	// Security Headers & Same-Origin CSRF Protection
	app.Use(func(c *fiber.Ctx) error {
		c.Set("X-Content-Type-Options", "nosniff")
		c.Set("X-Frame-Options", "SAMEORIGIN")
		c.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		c.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")

		method := c.Method()
		path := c.Path()
		if (method == "POST" || method == "PUT" || method == "DELETE" || method == "PATCH") &&
			!strings.HasPrefix(path, "/api/v1/") &&
			!strings.HasPrefix(path, "/api/payment/webhook") &&
			!strings.HasPrefix(path, "/api/v1/sms") {
			if origin := c.Get("Origin"); origin != "" {
				if !handlers.IsExactOriginAllowed(origin, c.Hostname()) {
					return c.Status(403).SendString("Cross-origin request blocked")
				}
			} else if secFetch := c.Get("Sec-Fetch-Site"); secFetch == "cross-site" {
				return c.Status(403).SendString("Cross-site request blocked")
			}
		}
		return c.Next()
	})

	// Rate Limiter for auth, coupon, redeem & admin login endpoints
	rateKey := func(c *fiber.Ctx) string {
		if ip := c.Get("CF-Connecting-IP"); ip != "" {
			return ip
		}
		if ip := c.Get("X-Forwarded-For"); ip != "" {
			return strings.TrimSpace(strings.Split(ip, ",")[0])
		}
		return c.IP()
	}
	authLimiter := limiter.New(limiter.Config{
		Max:          20,
		Expiration:   1 * time.Minute,
		KeyGenerator: rateKey,
		LimitReached: func(c *fiber.Ctx) error {
			return c.Status(429).SendString("অনুগ্রহ করে কিছুক্ষণ পর আবার চেষ্টা করুন (Too many requests)")
		},
	})
	actionLimiter := limiter.New(limiter.Config{
		Max:          30,
		Expiration:   1 * time.Minute,
		KeyGenerator: rateKey,
		LimitReached: func(c *fiber.Ctx) error {
			return c.Status(429).JSON(fiber.Map{"ok": false, "success": false, "message": "অনেক দ্রুত রিকোয়েস্ট পাঠানো হয়েছে। কিছুক্ষণ পর আবার চেষ্টা করুন।"})
		},
	})

	// Health & SEO Endpoints
	app.Get("/health", handlers.HealthCheck)
	app.Get("/robots.txt", handlers.RobotsTxt)
	app.Get("/sitemap.xml", handlers.SitemapXML)

	// Static Assets with aggressive Edge & Browser Caching (1 year immutable)
	app.Use("/static", func(c *fiber.Ctx) error {
		c.Set("Cache-Control", "public, max-age=31536000, s-maxage=31536000, immutable")
		return c.Next()
	})
	if pubSub, err := fs.Sub(publicFS, "public"); err == nil {
		app.Use("/static", filesystem.New(filesystem.Config{
			Root:   http.FS(pubSub),
			MaxAge: 31536000,
		}))
	} else {
		app.Static("/static", "./public", fiber.Static{
			MaxAge: 31536000,
		})
	}

	// --- Storefront Routes ---
	app.Get("/", handlers.HomePage)
	app.Get("/api/search", handlers.SearchAPI)
	app.Post("/api/coupon/validate", authLimiter, handlers.ValidateCoupon)
	app.Post("/api/stock/notify", authLimiter, handlers.ApiNotifyStock)
	app.Get("/product/:slug", handlers.ProductDetail)
	app.Post("/order/create", actionLimiter, handlers.CreateOrder)
	app.Post("/order/cart-checkout", actionLimiter, handlers.CartCheckout)
	app.Get("/order/success", handlers.OrderSuccess)
	app.Get("/track-order", handlers.TrackOrder)
	app.Get("/faq", handlers.FaqPage)
	app.Get("/about-us", handlers.AboutUsPage)
	app.Get("/privacy-policy", handlers.PrivacyPolicyPage)
	app.Get("/terms-of-service", handlers.TermsOfServicePage)
	app.Get("/refund-policy", handlers.RefundPolicyPage)
	app.Get("/reseller", func(c *fiber.Ctx) error {
		return c.Redirect("/")
	})
	app.Get("/api-docs", handlers.ApiDocsPage)

	// --- Authentication Routes ---
	app.Get("/login", handlers.LoginPage)
	app.Post("/login", authLimiter, handlers.LoginSubmit)
	app.Get("/login/2fa", handlers.Login2FAPage)
	app.Post("/login/2fa", authLimiter, handlers.Login2FASubmit)
	app.Get("/register", handlers.RegisterPage)
	app.Post("/register", authLimiter, handlers.RegisterSubmit)
	app.Get("/verify-email", handlers.VerifyEmailHandler)
	app.Get("/verify-pending", handlers.VerifyPendingPage)
	app.Post("/resend-verification", authLimiter, handlers.ResendVerificationSubmit)
	app.Get("/forgot-password", handlers.ForgotPasswordPage)
	app.Post("/forgot-password", authLimiter, handlers.ForgotPasswordSubmit)
	app.Get("/reset-password", handlers.ResetPasswordPage)
	app.Post("/reset-password", authLimiter, handlers.ResetPasswordSubmit)
	app.Get("/logout", handlers.Logout)

	// --- Customer Dashboard & Wallet Routes ---
	app.Get("/dashboard", handlers.DashboardPage)
	app.Post("/order/claim-warranty", actionLimiter, handlers.SubmitWarrantyClaim)
	app.Post("/order/cancel-preorder/:id", actionLimiter, handlers.CancelPreorder)
	app.Post("/api/payment/webhook", handlers.PaymentWebhook)
	app.Get("/wallet", handlers.WalletPage)
	app.Get("/wallet/checkout", handlers.WalletCheckoutPage)
	app.Get("/wallet/checkout/result", handlers.WalletCheckoutResultPage)
	app.Get("/redeem", handlers.RedeemPage)
	app.Post("/wallet/deposit", actionLimiter, handlers.WalletDepositSubmit)
	app.Post("/wallet/redeem", authLimiter, handlers.WalletRedeemSubmit)
	app.Post("/wallet/create-gift", authLimiter, handlers.WalletCreateGift)
	app.Get("/tickets", handlers.TicketsPage)
	app.Post("/tickets/create", authLimiter, handlers.CreateTicketSubmit)
	app.Post("/tickets/close/:id", actionLimiter, handlers.CloseTicketSubmit)
	app.Post("/api/redeem/claim", authLimiter, handlers.ClaimRedeemCodeAPI)
	app.Get("/referral", handlers.ReferralPage)
	app.Get("/settings", handlers.SettingsPage)
	app.Post("/settings/profile", handlers.SettingsUpdateProfile)
	app.Post("/settings/password", authLimiter, handlers.SettingsUpdatePassword)
	app.Post("/settings/email", authLimiter, handlers.SettingsRequestEmailChange)
	app.Get("/settings/verify-email", handlers.SettingsVerifyEmailChange)
	app.Post("/settings/2fa/enable", authLimiter, handlers.SettingsEnable2FA)
	app.Post("/settings/2fa/disable", authLimiter, handlers.SettingsDisable2FA)
	app.Post("/settings/api-key/regenerate", authLimiter, handlers.SettingsRegenerateAPIKey)

	// --- Developer REST API v1 ---
	api := app.Group("/api/v1", handlers.ApiAuthMiddleware)
	api.Get("/products", handlers.ApiGetProducts)
	api.Get("/balance", handlers.ApiGetBalance)
	api.Get("/orders", handlers.ApiListOrders)
	api.Post("/orders", handlers.ApiCreateOrder)
	api.Get("/orders/:order_number", handlers.ApiGetOrder)

	// --- Admin Panel Routes ---
	app.Get("/admin/login", handlers.AdminLoginPage)
	app.Post("/admin/login", authLimiter, handlers.AdminLoginSubmit)
	app.Get("/admin", handlers.AdminDashboard)
	app.Get("/admin/dashboard", handlers.AdminDashboard)
	app.Get("/admin/stock-vault", handlers.AdminStockVault)
	app.Post("/admin/stock/add", handlers.AdminAddStock)
	app.Post("/admin/stock/delete/:id", handlers.AdminDeleteStock)

	// Admin Products & Plans Management
	app.Get("/admin/products", handlers.AdminProducts)
	app.Post("/admin/products/add", handlers.AdminAddProduct)
	app.Post("/admin/products/edit/:id", handlers.AdminEditProduct)
	app.Post("/admin/products/toggle/:id", handlers.AdminToggleProduct)
	app.Get("/admin/products/:id/plans", handlers.AdminProductPlans)
	app.Post("/admin/plans/add", handlers.AdminAddPlan)
	app.Post("/admin/plans/edit/:id", handlers.AdminEditPlan)
	app.Post("/admin/plans/delete/:id", handlers.AdminDeletePlan)

	// Admin Coupons & Gift Cards
	app.Get("/admin/coupons", handlers.AdminCoupons)
	app.Post("/admin/coupons/add", handlers.AdminAddCoupon)
	app.Post("/admin/coupons/delete/:id", handlers.AdminDeleteCoupon)
	app.Get("/admin/redeem-codes", handlers.AdminRedeemCodes)
	app.Post("/admin/redeem-codes/generate", handlers.AdminGenerateRedeemCodes)

	// Admin Warranty & Support Claims
	app.Get("/admin/support", handlers.AdminSupport)
	app.Post("/admin/support/resolve/:id", handlers.AdminResolveWarrantyClaim)
	app.Post("/admin/support/reject/:id", handlers.AdminRejectWarrantyClaim)

	app.Get("/admin/orders", handlers.AdminOrders)
	app.Post("/admin/orders/approve/:id", handlers.AdminApproveOrder)
	app.Post("/admin/orders/send-expiry-reminders", handlers.AdminSendExpiryReminders)
	app.Get("/admin/reseller", handlers.AdminReseller)
	app.Post("/admin/reseller/price/:id", handlers.AdminUpdateResellerPrice)
	// Admin Users Management (Zero-Bot & Pterodactyl features)
	app.Get("/admin/users", handlers.AdminUsers)
	app.Post("/admin/users/update/:id", handlers.AdminUpdateUserBalance)
	app.Post("/admin/users/suspend/:id", handlers.AdminSuspendUser)
	app.Post("/admin/users/unsuspend/:id", handlers.AdminUnsuspendUser)
	app.Post("/admin/users/add-balance/:id", handlers.AdminAddUserBalance)
	app.Post("/admin/users/remove-balance/:id", handlers.AdminRemoveUserBalance)
	app.Post("/admin/users/reset-password/:id", handlers.AdminResetUserPassword)
	app.Post("/admin/users/discount/:id", handlers.AdminSetUserDiscount)
	app.Post("/admin/users/delete/:id", handlers.AdminDeleteUser)

	// Admin CSV Exports
	app.Get("/admin/orders/export.csv", handlers.AdminExportOrdersCSV)
	app.Get("/admin/users/export.csv", handlers.AdminExportUsersCSV)

	// Admin Live Chat, Security Alerts & Promo Banners
	app.Get("/admin/live-chat", handlers.AdminLiveChat)
	app.Get("/admin/live-chat/poll", handlers.AdminLiveChatPoll)
	app.Post("/admin/live-chat/reply", handlers.AdminLiveChatReply)
	app.Get("/admin/security-alerts", handlers.AdminSecurityAlerts)
	app.Get("/admin/banners", handlers.AdminBanners)
	app.Post("/admin/banners/add", handlers.AdminAddBanner)
	app.Post("/admin/banners/toggle/:id", handlers.AdminToggleBanner)
	app.Post("/admin/banners/delete/:id", handlers.AdminDeleteBanner)

	// Admin Backup Download & Telegram Backup/Report
	app.Get("/admin/backup/download", handlers.AdminDownloadBackup)
	app.Post("/admin/backup/telegram", handlers.AdminSendBackupTelegram)
	app.Post("/admin/expenses/add", handlers.AdminAddExpense)
	app.Post("/admin/expenses/delete/:id", handlers.AdminDeleteExpense)
	app.Post("/admin/broadcast-email", handlers.AdminBroadcastEmail)
	app.Get("/admin/tickets", handlers.AdminTicketsPage)
	app.Post("/admin/tickets/reply/:id", handlers.AdminReplyTicket)
	app.Get("/admin/sms-logs", handlers.AdminSMSLogsPage)
	app.Post("/admin/sms-logs/match", handlers.AdminMatchSMSLog)
	app.Get("/admin/deposits", handlers.AdminDepositsPage)
	app.Post("/admin/deposits/approve/:id", handlers.AdminApproveDeposit)
	app.Post("/admin/deposits/reject/:id", handlers.AdminRejectDeposit)

	if os.Getenv("VERCEL") != "1" {
		go handlers.StartDailyBackupAndReportScheduler()
		go handlers.StartRenewalReminderScheduler()
	}

	// Invoicing
	app.Get("/order/invoice/:order_number", handlers.OrderInvoicePage)

	// Live Chat Support API
	app.Post("/api/support/chat/send", actionLimiter, handlers.ApiSendChatMessage)
	app.Get("/api/support/chat/messages", handlers.ApiGetChatMessages)

	// Social Auth / Google One-Tap
	app.Post("/auth/google", handlers.GoogleSignInHandler)

	// Android SMS Gateway Webhook (POST only; requires sms_gateway_secret configured)
	app.Post("/api/v1/sms-webhook", handlers.HandleSMSWebhook)
	app.Post("/api/v1/sms/webhook", handlers.HandleSMSWebhook)

	// Temp Mail & Live OTP Extractor Tools
	app.Get("/tools/temp-mail", handlers.TempMailPage)
	app.Post("/api/tools/temp-mail/generate", actionLimiter, handlers.ApiGenerateTempMail)
	app.Get("/api/tools/temp-mail/inbox", actionLimiter, handlers.ApiGetTempMailInbox)

	app.Get("/admin/settings", handlers.AdminSettings)
	app.Post("/admin/settings", handlers.AdminSettings)
	app.Post("/admin/settings/test-telegram", handlers.AdminTestTelegram)

	// Start Server
	port := os.Getenv("PORT")
	if port == "" {
		port = os.Getenv("SERVER_PORT")
	}
	if port == "" {
		port = "8088"
	}
	fmt.Printf("🚀 Elevate Digital Vault (Golang) starting on http://127.0.0.1:%s\n", port)
	log.Fatal(app.Listen(":" + port))
}
