package handlers

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
	"github.com/glebarez/sqlite"
	"github.com/gofiber/fiber/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupIsolatedTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	prevDB := database.DB
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("failed to open in-memory sqlite: %v", err)
	}
	if sqlDB, err := db.DB(); err == nil {
		sqlDB.SetMaxOpenConns(1)
	}
	if err := db.AutoMigrate(
		&models.User{},
		&models.Category{},
		&models.Product{},
		&models.ProductPlan{},
		&models.Stock{},
		&models.Order{},
		&models.WalletTransaction{},
		&models.RedeemCode{},
		&models.SecurityAlert{},
		&models.SiteSetting{},
	); err != nil {
		t.Fatalf("automigrate failed: %v", err)
	}
	database.DB = db
	t.Cleanup(func() {
		database.DB = prevDB
	})
	return db
}

func TestAtomicRedeemSingleUse(t *testing.T) {
	db := setupIsolatedTestDB(t)
	user := models.User{
		Name:            "Test User",
		Email:           "testuser1@gmail.com",
		Password:        "hash",
		Role:            "customer",
		WalletBalance:   10,
		IsEmailVerified: true,
	}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	InvalidateUserCache(user.ID)

	rc := models.RedeemCode{Code: "ONCE50", Amount: 50, IsUsed: false}
	if err := db.Create(&rc).Error; err != nil {
		t.Fatal(err)
	}

	app := fiber.New()
	app.Post("/api/redeem/claim", ClaimRedeemCodeAPI)

	cookieVal := signUserID(user.ID)

	// First claim must succeed
	req1 := httptest.NewRequest(http.MethodPost, "/api/redeem/claim", strings.NewReader(`{"code":"ONCE50"}`))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Cookie", "vault_user_id="+cookieVal)
	resp1, err := app.Test(req1)
	if err != nil {
		t.Fatal(err)
	}
	if resp1.StatusCode != 200 {
		t.Fatalf("expected 200, got %d", resp1.StatusCode)
	}

	// Second claim of the same code must NOT credit balance again
	req2 := httptest.NewRequest(http.MethodPost, "/api/redeem/claim", strings.NewReader(`{"code":"ONCE50"}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Cookie", "vault_user_id="+cookieVal)
	if _, err := app.Test(req2); err != nil {
		t.Fatal(err)
	}

	var refreshed models.User
	db.First(&refreshed, user.ID)
	if refreshed.WalletBalance != 60 {
		t.Fatalf("expected balance 60 after single redeem, got %.2f", refreshed.WalletBalance)
	}
}

func TestAtomicGiftCreationPreventsOverdraft(t *testing.T) {
	db := setupIsolatedTestDB(t)
	user := models.User{
		Name:            "Gift User",
		Email:           "giftuser@gmail.com",
		Password:        "hash",
		Role:            "customer",
		WalletBalance:   100,
		IsEmailVerified: true,
	}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	InvalidateUserCache(user.ID)

	app := fiber.New()
	app.Post("/wallet/create-gift", WalletCreateGift)
	cookieVal := signUserID(user.ID)

	// Create ৳80 gift -> succeeds (balance becomes ৳20)
	form1 := url.Values{"amount": {"80"}}.Encode()
	req1 := httptest.NewRequest(http.MethodPost, "/wallet/create-gift", strings.NewReader(form1))
	req1.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req1.Header.Set("X-Requested-With", "fetch")
	req1.Header.Set("Cookie", "vault_user_id="+cookieVal)
	resp1, err := app.Test(req1)
	if err != nil || resp1.StatusCode != 200 {
		t.Fatalf("first gift creation failed: status=%d err=%v", resp1.StatusCode, err)
	}

	// Attempt second ৳80 gift -> must fail with 400 and keep balance at ৳20
	req2 := httptest.NewRequest(http.MethodPost, "/wallet/create-gift", strings.NewReader(form1))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req2.Header.Set("X-Requested-With", "fetch")
	req2.Header.Set("Cookie", "vault_user_id="+cookieVal)
	resp2, err := app.Test(req2)
	if err != nil || resp2.StatusCode != 400 {
		t.Fatalf("expected 400 overdraft rejection, got status=%d err=%v", resp2.StatusCode, err)
	}

	var refreshed models.User
	db.First(&refreshed, user.ID)
	if refreshed.WalletBalance != 20 {
		t.Fatalf("expected balance 20, got %.2f", refreshed.WalletBalance)
	}
}

func TestAdminApproveOrderIdempotent(t *testing.T) {
	db := setupIsolatedTestDB(t)
	admin := models.User{Name: "Admin", Email: "admin1@gmail.com", Password: "h", Role: "admin", IsEmailVerified: true}
	db.Create(&admin)
	InvalidateUserCache(admin.ID)

	cat := models.Category{Name: "VPN", Slug: "vpn", IsActive: true}
	db.Create(&cat)
	prod := models.Product{CategoryID: cat.ID, Name: "NordVPN", Slug: "nordvpn", DeliveryType: "auto", IsActive: true}
	db.Create(&prod)
	plan := models.ProductPlan{ProductID: prod.ID, Name: "1 Month", Duration: "30 Days", SalePrice: 120, IsActive: true}
	db.Create(&plan)

	db.Create(&models.Stock{ProductPlanID: plan.ID, ItemContent: "user1:pass1", IsSold: false})
	db.Create(&models.Stock{ProductPlanID: plan.ID, ItemContent: "user2:pass2", IsSold: false})

	order := models.Order{
		OrderNumber:   "EDV-TEST-1",
		CustomerName:  "Buyer",
		CustomerPhone: "01711111111",
		ProductPlanID: plan.ID,
		ProductName:   prod.Name,
		PlanName:      plan.Name,
		Quantity:      1,
		TotalAmount:   120,
		PaymentMethod: "bkash",
		PaymentStatus: "pending",
		OrderStatus:   "processing",
		SecretToken:   "tok123",
	}
	db.Create(&order)

	app := fiber.New()
	app.Post("/admin/orders/approve/:id", AdminApproveOrder)
	cookieVal := signUserID(admin.ID)

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/admin/orders/approve/%d", order.ID), nil)
		req.Header.Set("X-Requested-With", "fetch")
		req.Header.Set("Cookie", "vault_user_id="+cookieVal)
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("approve attempt %d failed: status=%d err=%v", i+1, resp.StatusCode, err)
		}
	}

	var unsoldCount int64
	db.Model(&models.Stock{}).Where("product_plan_id = ? AND is_sold = ?", plan.ID, false).Count(&unsoldCount)
	if unsoldCount != 1 {
		t.Fatalf("expected exactly 1 unsold stock remaining after idempotent approvals, got %d", unsoldCount)
	}
}

func TestCaseInsensitiveTrxIDBlocking(t *testing.T) {
	db := setupIsolatedTestDB(t)
	user := models.User{
		Name:            "Deposit User",
		Email:           "depuser@gmail.com",
		Password:        "h",
		Role:            "customer",
		IsEmailVerified: true,
	}
	db.Create(&user)
	InvalidateUserCache(user.ID)

	db.Create(&models.WalletTransaction{
		UserID: user.ID,
		Type:   "deposit",
		Amount: 500,
		Status: "approved",
		TrxID:  "TRX998877",
	})

	app := fiber.New()
	app.Post("/wallet/deposit", WalletDepositSubmit)
	cookieVal := signUserID(user.ID)

	form := url.Values{
		"amount":         {"500"},
		"currency":       {"bdt"},
		"payment_method": {"bkash"},
		"transaction_id": {"trx998877"},
		"sender_phone":   {"01712345678"},
	}.Encode()
	req := httptest.NewRequest(http.MethodPost, "/wallet/deposit", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", "vault_user_id="+cookieVal)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	loc := resp.Header.Get("Location")
	if !strings.Contains(loc, "error=") || (!strings.HasPrefix(loc, "/wallet?") && !strings.HasPrefix(loc, "/wallet/checkout?")) {
		t.Fatalf("expected redirect with error for duplicate lowercase TrxID, got %q", loc)
	}
}

func TestStrictGmailValidation(t *testing.T) {
	valid := []string{"tanvir12@gmail.com", "abc@gmail.com", "user2026@gmail.com"}
	for _, e := range valid {
		if !isValidStrictGmail(e) {
			t.Fatalf("expected valid gmail %q", e)
		}
	}

	invalid := []string{
		"a+b@gmail.com",
		"first.last@gmail.com",
		"user_name@gmail.com",
		"user-1@gmail.com",
		"user@yahoo.com",
		"user@outlook.com",
		"ab@gmail.com",
		"space user@gmail.com",
	}
	for _, e := range invalid {
		if isValidStrictGmail(e) {
			t.Fatalf("expected invalid email %q to be rejected", e)
		}
	}
}

func TestBDPhoneValidation(t *testing.T) {
	valid := []string{"01712345678", "01899999999", "01300000001"}
	for _, p := range valid {
		if !isValidBDPhone(p) {
			t.Fatalf("expected valid BD phone %q", p)
		}
	}

	invalid := []string{"017123", "02712345678", "017123456789", "0171234567a", "+8801712345678"}
	for _, p := range invalid {
		if isValidBDPhone(p) {
			t.Fatalf("expected invalid phone %q to be rejected", p)
		}
	}
}

func TestSignedSessionCookie(t *testing.T) {
	signed := signUserID(42)
	uid, ok := verifySignedUserID(signed)
	if !ok || uid != 42 {
		t.Fatalf("expected valid signed cookie for 42, got uid=%d ok=%v", uid, ok)
	}

	tampered := []string{"1", "42", "42.deadbeef", "43" + signed[2:], ""}
	for _, c := range tampered {
		if _, ok := verifySignedUserID(c); ok {
			t.Fatalf("expected tampered/unsigned cookie %q to fail verification", c)
		}
	}
}

func TestExactOriginCSRF(t *testing.T) {
	if !IsExactOriginAllowed("https://vpnstore.top", "vpnstore.top") {
		t.Fatal("expected exact origin match to be allowed")
	}
	blocked := []string{
		"",
		"https://vpnstore.top.evil.com",
		"https://evil.com/?x=https://vpnstore.top",
		"https://sub.vpnstore.top",
		"javascript://vpnstore.top",
		"null",
	}
	for _, orig := range blocked {
		if IsExactOriginAllowed(orig, "vpnstore.top") {
			t.Fatalf("expected spoofed origin %q to be blocked", orig)
		}
	}
}

func TestSafeRedirectAndURL(t *testing.T) {
	if got := safeRedirectPath("/dashboard", "/"); got != "/dashboard" {
		t.Fatalf("expected /dashboard, got %q", got)
	}
	for _, bad := range []string{"//evil.com", "https://evil.com", "/ok\r\nHeader:1", `\/evil`} {
		if got := safeRedirectPath(bad, "/"); got != "/" {
			t.Fatalf("expected bad redirect %q to fall back to /, got %q", bad, got)
		}
	}
	if !isSafeURLOrPath("/static/img.png") || !isSafeURLOrPath("#services") || !isSafeURLOrPath("https://vpnstore.top/a") {
		t.Fatal("expected safe URLs/paths to pass")
	}
	for _, bad := range []string{"javascript:alert(1)", "data:text/html,<script>", "//evil.com/x"} {
		if isSafeURLOrPath(bad) {
			t.Fatalf("expected dangerous URL %q to be blocked", bad)
		}
	}
}

func TestCSVFormulaSanitization(t *testing.T) {
	if csvSafeCell("=SUM(A1:A2)") != "'=SUM(A1:A2)" {
		t.Fatal("expected '=' prefix to be neutralized")
	}
	if csvSafeCell("+cmd|' /C calc'!A0") != "'+cmd|' /C calc'!A0" {
		t.Fatal("expected '+' prefix to be neutralized")
	}
	if csvSafeCell("@evil") != "'@evil" {
		t.Fatal("expected '@' prefix to be neutralized")
	}
	if csvSafeCell("Normal Name") != "Normal Name" {
		t.Fatal("expected normal string to remain unchanged")
	}
}

func TestSMSWebhookFailsClosed(t *testing.T) {
	db := setupIsolatedTestDB(t)
	database.DB.Create(&models.SiteSetting{Key: "sms_gateway_secret", Value: ""})

	app := fiber.New()
	app.Post("/api/v1/sms-webhook", HandleSMSWebhook)

	// Reset settings cache so our isolated DB value is read
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sms-webhook", strings.NewReader(`{"sender":"bKash","message":"Tk 5000 TrxID ABC12345"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 403 && resp.StatusCode != 401 {
		t.Fatalf("expected SMS webhook to fail closed (403/401) when secret empty/missing, got %d", resp.StatusCode)
	}

	_ = db
}

func TestCancelPreorderIdempotentRefund(t *testing.T) {
	db := setupIsolatedTestDB(t)
	user := models.User{Name: "PreUser", Email: "preuser@gmail.com", Password: "h", Role: "customer", WalletBalance: 50, IsEmailVerified: true}
	db.Create(&user)
	InvalidateUserCache(user.ID)

	order := models.Order{
		OrderNumber:   "EDV-PRE-1",
		UserID:        &user.ID,
		CustomerName:  user.Name,
		CustomerPhone: "01711111111",
		Quantity:      1,
		TotalAmount:   200,
		PaymentMethod: "wallet",
		PaymentStatus: "paid",
		OrderStatus:   "preorder",
		IsPreorder:    true,
		SecretToken:   "pretok1",
	}
	db.Create(&order)

	app := fiber.New()
	app.Post("/order/cancel-preorder/:id", CancelPreorder)
	cookieVal := signUserID(user.ID)

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/order/cancel-preorder/%d", order.ID), nil)
		req.Header.Set("Cookie", "vault_user_id="+cookieVal)
		if _, err := app.Test(req); err != nil {
			t.Fatal(err)
		}
	}

	var refreshed models.User
	db.First(&refreshed, user.ID)
	if refreshed.WalletBalance != 250 {
		t.Fatalf("expected single refund balance 250, got %.2f", refreshed.WalletBalance)
	}
}

func TestAdminResolveClaimIdempotent(t *testing.T) {
	db := setupIsolatedTestDB(t)
	if err := db.AutoMigrate(&models.WarrantyClaim{}); err != nil {
		t.Fatal(err)
	}
	admin := models.User{Name: "Admin", Email: "admclaim@gmail.com", Password: "h", Role: "admin", IsEmailVerified: true}
	db.Create(&admin)
	InvalidateUserCache(admin.ID)

	cat := models.Category{Name: "VPN", Slug: "vpn-c", IsActive: true}
	db.Create(&cat)
	prod := models.Product{CategoryID: cat.ID, Name: "Express", Slug: "express-c", DeliveryType: "auto", IsActive: true}
	db.Create(&prod)
	plan := models.ProductPlan{ProductID: prod.ID, Name: "1M", Duration: "30D", SalePrice: 100, IsActive: true}
	db.Create(&plan)
	db.Create(&models.Stock{ProductPlanID: plan.ID, ItemContent: "rep1:pass1", IsSold: false})
	db.Create(&models.Stock{ProductPlanID: plan.ID, ItemContent: "rep2:pass2", IsSold: false})

	order := models.Order{OrderNumber: "EDV-CLM-1", ProductPlanID: plan.ID, Quantity: 1, TotalAmount: 100, PaymentStatus: "paid", OrderStatus: "completed", SecretToken: "ctok1"}
	db.Create(&order)
	claim := models.WarrantyClaim{OrderID: order.ID, OrderNumber: order.OrderNumber, Description: "broken", Status: "pending"}
	db.Create(&claim)

	app := fiber.New()
	app.Post("/admin/support/resolve/:id", AdminResolveWarrantyClaim)
	cookieVal := signUserID(admin.ID)

	form := url.Values{"auto_vault": {"true"}, "admin_note": {"replaced"}}.Encode()
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/admin/support/resolve/%d", claim.ID), strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Cookie", "vault_user_id="+cookieVal)
		if _, err := app.Test(req); err != nil {
			t.Fatal(err)
		}
	}

	var unsold int64
	db.Model(&models.Stock{}).Where("product_plan_id = ? AND is_sold = ?", plan.ID, false).Count(&unsold)
	if unsold != 1 {
		t.Fatalf("expected 1 unsold stock after idempotent warranty resolves, got %d", unsold)
	}
}

func TestPrecompressedGzipGuestHTML(t *testing.T) {
	raw := []byte("<html><body>" + strings.Repeat("Elevate Digital Vault ", 50) + "</body></html>")
	gz := precompressGzip(raw)
	if len(gz) == 0 || len(gz) >= len(raw) {
		t.Fatalf("expected compressed gzip smaller than raw (%d vs %d)", len(gz), len(raw))
	}

	app := fiber.New()
	app.Get("/", func(c *fiber.Ctx) error {
		return sendCachedGuestHTML(c, raw, gz)
	})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected Content-Encoding: gzip, got %q", resp.Header.Get("Content-Encoding"))
	}
	gr, err := gzip.NewReader(resp.Body)
	if err != nil {
		t.Fatalf("invalid gzip body: %v", err)
	}
	out, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil || !bytes.Equal(out, raw) {
		t.Fatalf("gunzipped body mismatch: err=%v len=%d", err, len(out))
	}
}
