package main

import (
	"embed"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"

	"elevate-digital-vault/database"
	"elevate-digital-vault/handlers"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/filesystem"
	"github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/gofiber/template/html/v2"
)

//go:embed templates
var templatesFS embed.FS

//go:embed public
var publicFS embed.FS

func main() {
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

	// 3. Initialize Fiber App
	app := fiber.New(fiber.Config{
		Views:       engine,
		ViewsLayout: "layouts/main",
		AppName:     "Elevate Digital Vault v1.0",
	})

	app.Use(recover.New())
	app.Use(logger.New())

	// Static Assets
	if pubSub, err := fs.Sub(publicFS, "public"); err == nil {
		app.Use("/static", filesystem.New(filesystem.Config{
			Root: http.FS(pubSub),
		}))
	} else {
		app.Static("/static", "./public")
	}

	// --- Storefront Routes ---
	app.Get("/", handlers.HomePage)
	app.Get("/api/search", handlers.SearchAPI)
	app.Post("/api/coupon/validate", handlers.ValidateCoupon)
	app.Get("/product/:slug", handlers.ProductDetail)
	app.Post("/order/create", handlers.CreateOrder)
	app.Post("/order/cart-checkout", handlers.CartCheckout)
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
	app.Post("/login", handlers.LoginSubmit)
	app.Get("/register", handlers.RegisterPage)
	app.Post("/register", handlers.RegisterSubmit)
	app.Get("/forgot-password", handlers.ForgotPasswordPage)
	app.Post("/forgot-password", handlers.ForgotPasswordSubmit)
	app.Get("/reset-password", handlers.ResetPasswordPage)
	app.Post("/reset-password", handlers.ResetPasswordSubmit)
	app.Get("/logout", handlers.Logout)

	// --- Customer Dashboard & Wallet Routes ---
	app.Get("/dashboard", handlers.DashboardPage)
	app.Post("/order/claim-warranty", handlers.SubmitWarrantyClaim)
	app.Post("/api/payment/webhook", handlers.PaymentWebhook)
	app.Get("/wallet", handlers.WalletPage)
	app.Post("/wallet/deposit", handlers.WalletDepositSubmit)
	app.Post("/wallet/redeem", handlers.WalletRedeemSubmit)
	app.Post("/api/redeem/claim", handlers.ClaimRedeemCodeAPI)
	app.Get("/referral", handlers.ReferralPage)

	// --- Developer REST API v1 ---
	api := app.Group("/api/v1", handlers.ApiAuthMiddleware)
	api.Get("/products", handlers.ApiGetProducts)
	api.Get("/balance", handlers.ApiGetBalance)
	api.Post("/orders", handlers.ApiCreateOrder)
	api.Get("/orders/:order_number", handlers.ApiGetOrder)

	// --- Admin Panel Routes ---
	app.Get("/admin/login", handlers.AdminLoginPage)
	app.Post("/admin/login", handlers.AdminLoginSubmit)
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
	app.Get("/admin/reseller", handlers.AdminReseller)
	app.Post("/admin/reseller/price/:id", handlers.AdminUpdateResellerPrice)
	app.Get("/admin/users", handlers.AdminUsers)
	app.Post("/admin/users/update/:id", handlers.AdminUpdateUserBalance)
	app.Get("/admin/settings", handlers.AdminSettings)
	app.Post("/admin/settings", handlers.AdminSettings)
	app.Post("/admin/settings/test-telegram", handlers.AdminTestTelegram)

	// Start Server
	port := os.Getenv("PORT")
	if port == "" {
		port = "8088"
	}
	fmt.Printf("🚀 Elevate Digital Vault (Golang) starting on http://127.0.0.1:%s\n", port)
	log.Fatal(app.Listen(":" + port))
}
