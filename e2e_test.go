package main

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"elevate-digital-vault/database"
	"elevate-digital-vault/handlers"
	"elevate-digital-vault/models"
	"github.com/glebarez/sqlite"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/template/html/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func buildTestApp(t *testing.T) (*fiber.App, *gorm.DB) {
	t.Helper()
	prevDB := database.DB
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if sqlDB, err := db.DB(); err == nil {
		sqlDB.SetMaxOpenConns(1)
	}
	if err := db.AutoMigrate(
		&models.User{}, &models.Category{}, &models.Product{}, &models.ProductPlan{},
		&models.Stock{}, &models.Order{}, &models.WalletTransaction{}, &models.SiteSetting{},
		&models.LiveNotification{}, &models.Coupon{}, &models.RedeemCode{}, &models.WarrantyClaim{},
		&models.SMSWebhookLog{}, &models.PromoBanner{}, &models.LiveChatMessage{},
		&models.SecurityAlert{}, &models.StockNotification{}, &models.LoginLog{},
		&models.Expense{}, &models.SupportTicket{},
	); err != nil {
		t.Fatal(err)
	}
	database.DB = db
	t.Cleanup(func() { database.DB = prevDB })

	subFS, err := fs.Sub(templatesFS, "templates")
	if err != nil {
		t.Fatal(err)
	}
	engine := html.NewFileSystem(http.FS(subFS), ".html")
	engine.AddFunc("sub", func(a, b float64) float64 { return a - b })
	engine.AddFunc("formatMoney", func(val float64) string { return fmt.Sprintf("৳%.2f", val) })
	engine.AddFunc("whatsappEnabled", func() bool { return database.GetSetting("whatsapp_enabled", "1") != "0" })
	engine.AddFunc("announcementText", func() string { return "" })
	engine.AddFunc("flashSaleEnabled", func() bool { return false })
	engine.AddFunc("flashSaleTitle", func() string { return "" })
	engine.AddFunc("flashSaleEnd", func() string { return "" })
	engine.AddFunc("flashSaleDiscount", func() string { return "" })

	app := fiber.New(fiber.Config{Views: engine, ViewsLayout: "layouts/main"})

	// Storefront
	app.Get("/", handlers.HomePage)
	app.Get("/api/search", handlers.SearchAPI)
	app.Post("/api/coupon/validate", handlers.ValidateCoupon)
	app.Get("/product/:slug", handlers.ProductDetail)
	app.Post("/order/create", handlers.CreateOrder)
	app.Post("/order/cart-checkout", handlers.CartCheckout)
	app.Get("/order/success", handlers.OrderSuccess)
	app.Get("/order/invoice/:order_number", handlers.OrderInvoicePage)
	app.Get("/track-order", handlers.TrackOrder)
	app.Get("/faq", handlers.FaqPage)
	app.Get("/about-us", handlers.AboutUsPage)
	app.Get("/privacy-policy", handlers.PrivacyPolicyPage)
	app.Get("/terms-of-service", handlers.TermsOfServicePage)
	app.Get("/refund-policy", handlers.RefundPolicyPage)
	app.Get("/api-docs", handlers.ApiDocsPage)
	app.Get("/tools/temp-mail", handlers.TempMailPage)
	app.Get("/health", handlers.HealthCheck)
	app.Get("/robots.txt", handlers.RobotsTxt)
	app.Get("/sitemap.xml", handlers.SitemapXML)

	// Auth
	app.Get("/login", handlers.LoginPage)
	app.Post("/login", handlers.LoginSubmit)
	app.Get("/register", handlers.RegisterPage)
	app.Post("/register", handlers.RegisterSubmit)
	app.Get("/verify-pending", handlers.VerifyPendingPage)
	app.Get("/verify-email", handlers.VerifyEmailHandler)
	app.Get("/forgot-password", handlers.ForgotPasswordPage)
	app.Get("/logout", handlers.Logout)

	// User
	app.Get("/dashboard", handlers.DashboardPage)
	app.Post("/order/claim-warranty", handlers.SubmitWarrantyClaim)
	app.Post("/order/cancel-preorder/:id", handlers.CancelPreorder)
	app.Get("/wallet", handlers.WalletPage)
	app.Get("/redeem", handlers.RedeemPage)
	app.Post("/wallet/deposit", handlers.WalletDepositSubmit)
	app.Post("/api/redeem/claim", handlers.ClaimRedeemCodeAPI)
	app.Get("/referral", handlers.ReferralPage)
	app.Get("/settings", handlers.SettingsPage)
	app.Post("/settings/profile", handlers.SettingsUpdateProfile)
	app.Post("/settings/password", handlers.SettingsUpdatePassword)
	app.Post("/settings/email", handlers.SettingsRequestEmailChange)
	app.Post("/settings/api-key/regenerate", handlers.SettingsRegenerateAPIKey)
	app.Get("/tickets", handlers.TicketsPage)
	app.Post("/tickets/create", handlers.CreateTicketSubmit)
	app.Post("/api/support/chat/send", handlers.ApiSendChatMessage)
	app.Get("/api/support/chat/messages", handlers.ApiGetChatMessages)

	// REST API v1
	api := app.Group("/api/v1", handlers.ApiAuthMiddleware)
	api.Get("/products", handlers.ApiGetProducts)
	api.Get("/balance", handlers.ApiGetBalance)
	api.Post("/orders", handlers.ApiCreateOrder)
	api.Get("/orders/:order_number", handlers.ApiGetOrder)

	// Admin
	app.Get("/admin/login", handlers.AdminLoginPage)
	app.Post("/admin/login", handlers.AdminLoginSubmit)
	app.Get("/admin/dashboard", handlers.AdminDashboard)
	app.Get("/admin/stock-vault", handlers.AdminStockVault)
	app.Post("/admin/stock/add", handlers.AdminAddStock)
	app.Post("/admin/stock/delete/:id", handlers.AdminDeleteStock)
	app.Get("/admin/products", handlers.AdminProducts)
	app.Post("/admin/products/add", handlers.AdminAddProduct)
	app.Post("/admin/products/edit/:id", handlers.AdminEditProduct)
	app.Post("/admin/products/toggle/:id", handlers.AdminToggleProduct)
	app.Get("/admin/products/:id/plans", handlers.AdminProductPlans)
	app.Post("/admin/plans/add", handlers.AdminAddPlan)
	app.Post("/admin/plans/edit/:id", handlers.AdminEditPlan)
	app.Post("/admin/plans/delete/:id", handlers.AdminDeletePlan)
	app.Get("/admin/orders", handlers.AdminOrders)
	app.Post("/admin/orders/approve/:id", handlers.AdminApproveOrder)
	app.Get("/admin/users", handlers.AdminUsers)
	app.Post("/admin/users/add-balance/:id", handlers.AdminAddUserBalance)
	app.Post("/admin/users/remove-balance/:id", handlers.AdminRemoveUserBalance)
	app.Post("/admin/users/suspend/:id", handlers.AdminSuspendUser)
	app.Post("/admin/users/unsuspend/:id", handlers.AdminUnsuspendUser)
	app.Post("/admin/users/discount/:id", handlers.AdminSetUserDiscount)
	app.Post("/admin/users/reset-password/:id", handlers.AdminResetUserPassword)
	app.Post("/admin/users/delete/:id", handlers.AdminDeleteUser)
	app.Get("/admin/reseller", handlers.AdminReseller)
	app.Get("/admin/coupons", handlers.AdminCoupons)
	app.Post("/admin/coupons/add", handlers.AdminAddCoupon)
	app.Post("/admin/coupons/delete/:id", handlers.AdminDeleteCoupon)
	app.Get("/admin/redeem-codes", handlers.AdminRedeemCodes)
	app.Post("/admin/redeem-codes/generate", handlers.AdminGenerateRedeemCodes)
	app.Get("/admin/support", handlers.AdminSupport)
	app.Post("/admin/support/resolve/:id", handlers.AdminResolveWarrantyClaim)
	app.Get("/admin/tickets", handlers.AdminTicketsPage)
	app.Post("/admin/tickets/reply/:id", handlers.AdminReplyTicket)
	app.Get("/admin/banners", handlers.AdminBanners)
	app.Post("/admin/banners/add", handlers.AdminAddBanner)
	app.Post("/admin/banners/toggle/:id", handlers.AdminToggleBanner)
	app.Post("/admin/banners/delete/:id", handlers.AdminDeleteBanner)
	app.Get("/admin/live-chat", handlers.AdminLiveChat)
	app.Post("/admin/live-chat/reply", handlers.AdminLiveChatReply)
	app.Get("/admin/security-alerts", handlers.AdminSecurityAlerts)
	app.Get("/admin/settings", handlers.AdminSettings)
	app.Post("/admin/settings", handlers.AdminSettings)
	app.Post("/admin/expenses/add", handlers.AdminAddExpense)
	app.Post("/admin/expenses/delete/:id", handlers.AdminDeleteExpense)
	app.Get("/admin/orders/export.csv", handlers.AdminExportOrdersCSV)
	app.Get("/admin/users/export.csv", handlers.AdminExportUsersCSV)
	app.Get("/admin/backup/download", handlers.AdminDownloadBackup)

	return app, db
}

func doReq(t *testing.T, app *fiber.App, method, path, body, contentType, cookie string, ajax bool) (*http.Response, string) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	if ajax {
		req.Header.Set("X-Requested-With", "fetch")
	}
	resp, err := app.Test(req, 10000)
	if err != nil {
		t.Fatalf("%s %s error: %v", method, path, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, string(raw)
}

func cookieFromResp(resp *http.Response) string {
	for _, sc := range resp.Cookies() {
		if sc.Name == "vault_user_id" && sc.Value != "" {
			return sc.Name + "=" + sc.Value
		}
	}
	return ""
}

func assertPageOK(t *testing.T, app *fiber.App, path, cookie string) string {
	t.Helper()
	resp, body := doReq(t, app, "GET", path, "", "", cookie, false)
	if resp.StatusCode != 200 {
		t.Fatalf("GET %s expected 200, got %d (loc=%s)", path, resp.StatusCode, resp.Header.Get("Location"))
	}
	if strings.Contains(body, "template:") && strings.Contains(body, "executing") {
		t.Fatalf("GET %s rendered template error: %s", path, body[:min(300, len(body))])
	}
	return body
}

func TestFullE2E_AdminAndUser(t *testing.T) {
	app, db := buildTestApp(t)

	// Seed admin, category, product, plan, coupon, redeem code, banner
	admin := models.User{
		Name: "Root Admin", Email: "rootadmin@gmail.com", Phone: "01700000099",
		Password: database.HashPassword("StrongAdmin#99"), Role: "admin", IsEmailVerified: true,
	}
	db.Create(&admin)
	cat := models.Category{Name: "Premium VPN", Slug: "premium-vpn", IsActive: true}
	db.Create(&cat)
	prod := models.Product{CategoryID: cat.ID, Name: "NordVPN E2E", Slug: "nordvpn-e2e", DeliveryType: "auto", IsActive: true}
	db.Create(&prod)
	plan := models.ProductPlan{ProductID: prod.ID, Name: "30 Days", Duration: "30 Days", SalePrice: 100, ResellerPrice: 80, CostPrice: 40, IsActive: true}
	db.Create(&plan)
	db.Create(&models.Stock{ProductPlanID: plan.ID, ItemContent: "nord1@test.com:pass1", IsSold: false})
	db.Create(&models.Stock{ProductPlanID: plan.ID, ItemContent: "nord2@test.com:pass2", IsSold: false})
	db.Create(&models.Coupon{Code: "SAVE20", Type: "fixed", Value: 20, MinSpend: 50, IsActive: true})
	db.Create(&models.RedeemCode{Code: "GIFT500", Amount: 500, IsUsed: false})
	db.Create(&models.PromoBanner{Title: "E2E Deal", BgGradient: "from-slate-900 to-emerald-950", IsActive: true})

	// ===== 1. PUBLIC PAGES =====
	for _, p := range []string{"/", "/product/nordvpn-e2e", "/track-order", "/faq", "/about-us", "/privacy-policy", "/terms-of-service", "/refund-policy", "/api-docs", "/tools/temp-mail", "/login", "/register", "/forgot-password", "/admin/login", "/health", "/robots.txt", "/sitemap.xml"} {
		assertPageOK(t, app, p, "")
	}

	// ===== 2. USER REGISTER -> VERIFY -> LOGIN =====
	// Reject invalid email
	rBad, _ := doReq(t, app, "POST", "/register", url.Values{"name": {"U"}, "email": {"a.b@gmail.com"}, "phone": {"01712345678"}, "password": {"secret123"}}.Encode(), "application/x-www-form-urlencoded", "", false)
	if !strings.Contains(rBad.Header.Get("Location"), "error=") {
		t.Fatalf("expected dot-gmail rejected, got %s", rBad.Header.Get("Location"))
	}
	// Valid register
	rReg, _ := doReq(t, app, "POST", "/register", url.Values{"name": {"E2E Buyer"}, "email": {"e2ebuyer@gmail.com"}, "phone": {"01712345678"}, "password": {"secret123"}}.Encode(), "application/x-www-form-urlencoded", "", false)
	if !strings.HasPrefix(rReg.Header.Get("Location"), "/verify-pending") {
		t.Fatalf("expected /verify-pending redirect, got %s", rReg.Header.Get("Location"))
	}
	var buyer models.User
	db.Where("email = ?", "e2ebuyer@gmail.com").First(&buyer)
	// Login before verify must be blocked
	rUnv, _ := doReq(t, app, "POST", "/login", url.Values{"email": {"e2ebuyer@gmail.com"}, "password": {"secret123"}}.Encode(), "application/x-www-form-urlencoded", "", false)
	if !strings.HasPrefix(rUnv.Header.Get("Location"), "/verify-pending") {
		t.Fatalf("expected unverified login blocked, got %s", rUnv.Header.Get("Location"))
	}
	// Verify email
	rVer, _ := doReq(t, app, "GET", "/verify-email?token="+buyer.VerifyToken, "", "", "", false)
	if !strings.Contains(rVer.Header.Get("Location"), "/login?success=") {
		t.Fatalf("expected verify success redirect, got %s", rVer.Header.Get("Location"))
	}
	// Login succeeds
	rLog, _ := doReq(t, app, "POST", "/login", url.Values{"email": {"e2ebuyer@gmail.com"}, "password": {"secret123"}}.Encode(), "application/x-www-form-urlencoded", "", false)
	userCookie := cookieFromResp(rLog)
	if userCookie == "" {
		t.Fatalf("expected user session cookie after login, loc=%s", rLog.Header.Get("Location"))
	}

	// Render all authenticated user pages
	for _, p := range []string{"/dashboard", "/wallet", "/redeem", "/referral", "/settings", "/tickets"} {
		assertPageOK(t, app, p, userCookie)
	}

	// ===== 3. USER REDEEM, COUPON, ORDER, PREORDER, CANCEL, WARRANTY, TICKET, CHAT =====
	_, redBody := doReq(t, app, "POST", "/api/redeem/claim", `{"code":"GIFT500"}`, "application/json", userCookie, true)
	if !strings.Contains(redBody, `"success":true`) {
		t.Fatalf("redeem failed: %s", redBody)
	}
	// Validate coupon
	_, coupBody := doReq(t, app, "POST", "/api/coupon/validate", `{"code":"SAVE20","amount":100}`, "application/json", userCookie, true)
	if !strings.Contains(coupBody, `"valid":true`) {
		t.Fatalf("coupon validate failed: %s", coupBody)
	}
	// In-stock instant order (qty 2 consumes both stock items, with SAVE20 coupon => 200-20=180, bal 500->320)
	rOrd, _ := doReq(t, app, "POST", "/order/create", url.Values{
		"product_plan_id": {fmt.Sprintf("%d", plan.ID)},
		"quantity":        {"2"},
		"payment_method":  {"wallet"},
		"coupon_code":     {"SAVE20"},
	}.Encode(), "application/x-www-form-urlencoded", userCookie, false)
	ordLoc := rOrd.Header.Get("Location")
	if !strings.HasPrefix(ordLoc, "/order/success?") {
		t.Fatalf("expected /order/success, got %s", ordLoc)
	}
	assertPageOK(t, app, ordLoc, userCookie)
	var firstOrder models.Order
	db.Where("user_id = ?", buyer.ID).First(&firstOrder)
	assertPageOK(t, app, "/order/invoice/"+firstOrder.OrderNumber, userCookie)

	// Out-of-stock preorder (qty 2 -> ৳200, bal 320->120)
	rPre, _ := doReq(t, app, "POST", "/order/create", url.Values{
		"product_plan_id": {fmt.Sprintf("%d", plan.ID)},
		"quantity":        {"2"},
		"payment_method":  {"wallet"},
	}.Encode(), "application/x-www-form-urlencoded", userCookie, false)
	if !strings.HasPrefix(rPre.Header.Get("Location"), "/order/success?") {
		t.Fatalf("preorder failed: %s", rPre.Header.Get("Location"))
	}
	var preorder models.Order
	db.Where("user_id = ? AND order_status = 'preorder'", buyer.ID).First(&preorder)
	if preorder.ID == 0 || preorder.Quantity != 2 {
		t.Fatalf("expected preorder qty 2, got %+v", preorder)
	}

	// Cancel another preorder to verify refund (create 1 qty = ৳100 -> bal 120->20, cancel -> bal 120)
	doReq(t, app, "POST", "/order/create", url.Values{"product_plan_id": {fmt.Sprintf("%d", plan.ID)}, "quantity": {"1"}, "payment_method": {"wallet"}}.Encode(), "application/x-www-form-urlencoded", userCookie, false)
	var cancelOrd models.Order
	db.Where("user_id = ? AND quantity = 1 AND order_status = 'preorder'", buyer.ID).First(&cancelOrd)
	doReq(t, app, "POST", fmt.Sprintf("/order/cancel-preorder/%d", cancelOrd.ID), "", "", userCookie, false)
	db.First(&buyer, buyer.ID)
	if buyer.WalletBalance != 120 {
		t.Fatalf("expected balance 120 after cancel refund, got %.2f", buyer.WalletBalance)
	}

	// Warranty claim, ticket, live chat
	doReq(t, app, "POST", "/order/claim-warranty", url.Values{"order_number": {firstOrder.OrderNumber}, "issue_type": {"invalid_pass"}, "description": {"bad pass"}}.Encode(), "application/x-www-form-urlencoded", userCookie, false)
	doReq(t, app, "POST", "/tickets/create", url.Values{"order_number": {firstOrder.OrderNumber}, "subject": {"Need help"}, "message": {"test ticket"}}.Encode(), "application/x-www-form-urlencoded", userCookie, false)
	_, chatSend := doReq(t, app, "POST", "/api/support/chat/send", url.Values{"session_id": {"sess_e2e_1234"}, "message": {"Hello support"}}.Encode(), "application/x-www-form-urlencoded", userCookie, false)
	if !strings.Contains(chatSend, `"ok":true`) {
		t.Fatalf("chat send failed: %s", chatSend)
	}

	// Settings AJAX: profile, api-key revoke
	_, profRes := doReq(t, app, "POST", "/settings/profile", url.Values{"name": {"E2E Buyer Updated"}, "phone": {"01812345678"}}.Encode(), "application/x-www-form-urlencoded", userCookie, true)
	if !strings.Contains(profRes, `"ok":true`) {
		t.Fatalf("settings profile failed: %s", profRes)
	}
	oldKey := buyer.ApiKey
	_, keyRes := doReq(t, app, "POST", "/settings/api-key/regenerate", "", "", userCookie, true)
	var keyJSON map[string]interface{}
	_ = json.Unmarshal([]byte(keyRes), &keyJSON)
	newKey, _ := keyJSON["api_key"].(string)
	if newKey == "" || newKey == oldKey {
		t.Fatalf("expected new API key, got %s", keyRes)
	}
	// Old key must fail with 401
	reqOld := httptest.NewRequest("GET", "/api/v1/balance", nil)
	reqOld.Header.Set("X-API-KEY", oldKey)
	respOld, _ := app.Test(reqOld)
	if respOld.StatusCode != 401 {
		t.Fatalf("expected revoked API key 401, got %d", respOld.StatusCode)
	}
	// New key works
	reqNew := httptest.NewRequest("GET", "/api/v1/balance", nil)
	reqNew.Header.Set("X-API-KEY", newKey)
	respNew, _ := app.Test(reqNew)
	if respNew.StatusCode != 200 {
		t.Fatalf("expected new API key 200, got %d", respNew.StatusCode)
	}

	// ===== 4. ADMIN LOGIN & FULL PANEL RENDER + MUTATIONS =====
	rAdmLog, _ := doReq(t, app, "POST", "/admin/login", url.Values{"email": {"rootadmin@gmail.com"}, "password": {"StrongAdmin#99"}}.Encode(), "application/x-www-form-urlencoded", "", false)
	adminCookie := cookieFromResp(rAdmLog)
	if adminCookie == "" {
		t.Fatalf("admin login failed, loc=%s", rAdmLog.Header.Get("Location"))
	}

	adminPages := []string{
		"/admin/dashboard",
		"/admin/stock-vault",
		"/admin/products",
		fmt.Sprintf("/admin/products/%d/plans", prod.ID),
		"/admin/orders",
		"/admin/users",
		"/admin/reseller",
		"/admin/coupons",
		"/admin/redeem-codes",
		"/admin/support",
		"/admin/tickets",
		"/admin/banners",
		"/admin/live-chat",
		"/admin/security-alerts",
		"/admin/settings",
	}
	for _, p := range adminPages {
		assertPageOK(t, app, p, adminCookie)
	}

	// Admin Add Stock (3 items) -> MUST auto-fulfill waiting qty-2 preorder and leave 1 unsold stock!
	doReq(t, app, "POST", "/admin/stock/add", url.Values{
		"product_plan_id": {fmt.Sprintf("%d", plan.ID)},
		"items_content":   {"pre1:p1\npre2:p2\nextra1:p3"},
	}.Encode(), "application/x-www-form-urlencoded", adminCookie, false)
	db.First(&preorder, preorder.ID)
	if preorder.OrderStatus != "completed" || !strings.Contains(preorder.DeliveredPayload, "আইটেম #1:") {
		t.Fatalf("expected preorder auto-fulfilled with multi-qty formatting, got status=%s payload=%q", preorder.OrderStatus, preorder.DeliveredPayload)
	}

	// Admin AJAX endpoints: user balance add/rmv, suspend/unsuspend, discount, toggle product, delete plan
	_, addBal := doReq(t, app, "POST", fmt.Sprintf("/admin/users/add-balance/%d", buyer.ID), url.Values{"amount": {"250"}, "note": {"bonus"}}.Encode(), "application/x-www-form-urlencoded", adminCookie, true)
	if !strings.Contains(addBal, `"ok":true`) {
		t.Fatalf("admin add balance failed: %s", addBal)
	}
	_, rmvBal := doReq(t, app, "POST", fmt.Sprintf("/admin/users/remove-balance/%d", buyer.ID), url.Values{"amount": {"50"}, "note": {"adj"}}.Encode(), "application/x-www-form-urlencoded", adminCookie, true)
	if !strings.Contains(rmvBal, `"ok":true`) {
		t.Fatalf("admin rmv balance failed: %s", rmvBal)
	}
	_, susRes := doReq(t, app, "POST", fmt.Sprintf("/admin/users/suspend/%d", buyer.ID), url.Values{"reason": {"test"}}.Encode(), "application/x-www-form-urlencoded", adminCookie, true)
	if !strings.Contains(susRes, `"suspended":true`) {
		t.Fatalf("admin suspend failed: %s", susRes)
	}
	// Suspended user's API key must be blocked!
	reqSus := httptest.NewRequest("GET", "/api/v1/balance", nil)
	reqSus.Header.Set("X-API-KEY", newKey)
	respSus, _ := app.Test(reqSus)
	if respSus.StatusCode != 403 {
		t.Fatalf("expected suspended user API 403, got %d", respSus.StatusCode)
	}
	_, unsRes := doReq(t, app, "POST", fmt.Sprintf("/admin/users/unsuspend/%d", buyer.ID), url.Values{"note": {"ok"}}.Encode(), "application/x-www-form-urlencoded", adminCookie, true)
	if !strings.Contains(unsRes, `"suspended":false`) {
		t.Fatalf("admin unsuspend failed: %s", unsRes)
	}
	_, togRes := doReq(t, app, "POST", fmt.Sprintf("/admin/products/toggle/%d", prod.ID), "", "", adminCookie, true)
	if !strings.Contains(togRes, `"ok":true`) {
		t.Fatalf("admin toggle product failed: %s", togRes)
	}

	// Admin plan delete AJAX
	tempPlan := models.ProductPlan{ProductID: prod.ID, Name: "Temp Plan", Duration: "7D", SalePrice: 50, IsActive: true}
	db.Create(&tempPlan)
	_, delPlan := doReq(t, app, "POST", fmt.Sprintf("/admin/plans/delete/%d", tempPlan.ID), url.Values{"product_id": {fmt.Sprintf("%d", prod.ID)}}.Encode(), "application/x-www-form-urlencoded", adminCookie, true)
	if !strings.Contains(delPlan, `"ok":true`) {
		t.Fatalf("admin delete plan failed: %s", delPlan)
	}

	// Admin exports & backup
	for _, p := range []string{"/admin/orders/export.csv", "/admin/users/export.csv", "/admin/backup/download"} {
		resp, body := doReq(t, app, "GET", p, "", "", adminCookie, false)
		if resp.StatusCode != 200 || len(body) < 20 {
			t.Fatalf("GET %s failed: status=%d len=%d", p, resp.StatusCode, len(body))
		}
	}

	// Admin reply ticket & live chat reply & warranty resolve
	var ticket models.SupportTicket
	db.First(&ticket)
	doReq(t, app, "POST", fmt.Sprintf("/admin/tickets/reply/%d", ticket.ID), url.Values{"admin_reply": {"Solved!"}, "status": {"closed"}}.Encode(), "application/x-www-form-urlencoded", adminCookie, false)
	var claim models.WarrantyClaim
	db.First(&claim)
	doReq(t, app, "POST", fmt.Sprintf("/admin/support/resolve/%d", claim.ID), url.Values{"auto_vault": {"true"}, "admin_note": {"replaced"}}.Encode(), "application/x-www-form-urlencoded", adminCookie, false)
	db.First(&claim, claim.ID)
	if claim.Status != "resolved" || claim.ReplacementPayload != "extra1:p3" {
		t.Fatalf("expected warranty resolved with extra1:p3, got status=%s payload=%q", claim.Status, claim.ReplacementPayload)
	}
	doReq(t, app, "POST", "/admin/expenses/add", url.Values{"title": {"Server Cost"}, "amount": {"300"}, "note": {"Dec"}}.Encode(), "application/x-www-form-urlencoded", adminCookie, false)
}
