package handlers

import (
	"fmt"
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
	if !strings.Contains(loc, "/wallet?error=") {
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
