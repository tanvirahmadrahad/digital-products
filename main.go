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
	app.Get("/admin", func(c *fiber.Ctx) error {
		return c.Redirect("/admin/stock-vault")
	})
	app.Get("/admin/stock-vault", handlers.AdminStockVault)
	app.Post("/admin/stock/add", handlers.AdminAddStock)
	app.Post("/admin/stock/delete/:id", handlers.AdminDeleteStock)
	app.Get("/admin/orders", handlers.AdminOrders)
	app.Post("/admin/orders/approve/:id", handlers.AdminApproveOrder)
	app.Get("/admin/reseller", handlers.AdminReseller)
	app.Post("/admin/reseller/price/:id", handlers.AdminUpdateResellerPrice)
	app.Get("/admin/users", handlers.AdminUsers)
	app.Post("/admin/users/update/:id", handlers.AdminUpdateUserBalance)
	app.Get("/admin/settings", handlers.AdminSettings)
	app.Post("/admin/settings", handlers.AdminSettings)

	// Start Server
	port := os.Getenv("PORT")
	if port == "" {
		port = "8088"
	}
	fmt.Printf("🚀 Elevate Digital Vault (Golang) starting on http://127.0.0.1:%s\n", port)
	log.Fatal(app.Listen(":" + port))
}
