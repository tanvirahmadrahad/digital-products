package database

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"log"
	"os"
	"sync"
	"time"

	"elevate-digital-vault/models"
	"github.com/glebarez/sqlite"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

//go:embed elevate_vault.db
var embeddedDB []byte

var DB *gorm.DB
var (
	settingsCache = make(map[string]string)
	settingsMu    sync.RWMutex
	settingsLoaded bool
)

func InitDB() *gorm.DB {
	if DB != nil {
		return DB
	}
	var err error
	if dbURL := os.Getenv("DATABASE_URL"); dbURL != "" {
		DB, err = gorm.Open(postgres.New(postgres.Config{
			DSN:                  dbURL,
			PreferSimpleProtocol: true, // Required for Neon PgBouncer transaction pooler under high concurrency
		}), &gorm.Config{
			Logger:                 logger.Default.LogMode(logger.Silent),
			SkipDefaultTransaction: true,
		})
		if err != nil {
			log.Fatalf("Failed to connect to Neon PostgreSQL: %v", err)
		}
		if sqlDB, dbErr := DB.DB(); dbErr == nil {
			sqlDB.SetMaxIdleConns(15)
			sqlDB.SetMaxOpenConns(50)
			sqlDB.SetConnMaxLifetime(10 * time.Minute)
			sqlDB.SetConnMaxIdleTime(5 * time.Minute)
		}
	} else {
		dbPath := "elevate_vault.db"
		if os.Getenv("VERCEL") == "1" {
			dbPath = "/tmp/elevate_vault.db"
			if _, statErr := os.Stat(dbPath); os.IsNotExist(statErr) {
				if len(embeddedDB) > 0 {
					_ = os.WriteFile(dbPath, embeddedDB, 0644)
				}
			}
		}

		DB, err = gorm.Open(sqlite.Open(dbPath), &gorm.Config{
			Logger:                 logger.Default.LogMode(logger.Silent),
			SkipDefaultTransaction: true,
		})
		if err != nil {
			log.Fatalf("Failed to connect to database: %v", err)
		}
	}

	// Fast boot: preload site_settings in 1 query and skip slow 150-query AutoMigrate if schema + seed already exist
	shouldMigrate := os.Getenv("RUN_MIGRATIONS") == "1" || os.Getenv("DATABASE_URL") == ""
	if !shouldMigrate {
		var allSettings []models.SiteSetting
		if findErr := DB.Find(&allSettings).Error; findErr != nil || len(allSettings) == 0 {
			shouldMigrate = true
		} else {
			settingsMu.Lock()
			for _, s := range allSettings {
				settingsCache[s.Key] = s.Value
			}
			settingsLoaded = true
			settingsMu.Unlock()
		}
	}

	if shouldMigrate {
		err = DB.AutoMigrate(
			&models.User{},
			&models.Category{},
			&models.Product{},
			&models.ProductPlan{},
			&models.Stock{},
			&models.Order{},
			&models.WalletTransaction{},
			&models.SiteSetting{},
			&models.LiveNotification{},
			&models.Coupon{},
			&models.RedeemCode{},
			&models.WarrantyClaim{},
			&models.SMSWebhookLog{},
			&models.PromoBanner{},
			&models.LiveChatMessage{},
			&models.SecurityAlert{},
			&models.StockNotification{},
			&models.LoginLog{},
			&models.Expense{},
			&models.SupportTicket{},
		)
		if err != nil {
			log.Fatalf("Failed to auto-migrate database: %v", err)
		}

		EnsureIndexes()
		SeedData()
	}
	return DB
}

// EnsureIndexes creates hot-path database indexes idempotently
func EnsureIndexes() {
	stmts := []string{
		"CREATE INDEX IF NOT EXISTS idx_stocks_plan_sold ON stocks (product_plan_id, is_sold)",
		"CREATE INDEX IF NOT EXISTS idx_plans_product_active ON product_plans (product_id, is_active)",
		"CREATE INDEX IF NOT EXISTS idx_products_active_cat ON products (is_active, category_id, sort_order)",
		"CREATE INDEX IF NOT EXISTS idx_orders_user_status ON orders (user_id, payment_status)",
		"CREATE INDEX IF NOT EXISTS idx_orders_trx ON orders (transaction_id)",
		"CREATE INDEX IF NOT EXISTS idx_orders_created_at ON orders (created_at)",
		"CREATE INDEX IF NOT EXISTS idx_orders_status_pair ON orders (order_status, payment_status)",
		"CREATE INDEX IF NOT EXISTS idx_orders_plan_status ON orders (product_plan_id, order_status)",
		"CREATE INDEX IF NOT EXISTS idx_wtx_user_status ON wallet_transactions (user_id, status)",
		"CREATE INDEX IF NOT EXISTS idx_wtx_trx_status ON wallet_transactions (trx_id, status)",
		"CREATE INDEX IF NOT EXISTS idx_users_api_key ON users (api_key)",
		"CREATE INDEX IF NOT EXISTS idx_chat_session_created ON live_chat_messages (session_id, created_at)",
		"CREATE INDEX IF NOT EXISTS idx_warranty_status ON warranty_claims (status)",
		"CREATE INDEX IF NOT EXISTS idx_tickets_user_status ON support_tickets (user_id, status)",
		"ALTER TABLE orders ADD COLUMN IF NOT EXISTS idempotency_key varchar(120)",
		"CREATE INDEX IF NOT EXISTS idx_orders_idempotency ON orders (user_id, idempotency_key)",
	}
	for _, s := range stmts {
		DB.Exec(s)
	}
}

func GetSetting(key string, defaultValue string) string {
	settingsMu.RLock()
	if settingsLoaded {
		if val, ok := settingsCache[key]; ok {
			settingsMu.RUnlock()
			return val
		}
		settingsMu.RUnlock()
		return defaultValue
	}
	settingsMu.RUnlock()

	settingsMu.Lock()
	defer settingsMu.Unlock()
	if !settingsLoaded {
		var all []models.SiteSetting
		if err := DB.Find(&all).Error; err == nil {
			for _, s := range all {
				settingsCache[s.Key] = s.Value
			}
			settingsLoaded = true
		}
	}
	if val, ok := settingsCache[key]; ok {
		return val
	}
	return defaultValue
}

func SetSetting(key string, value string) {
	var setting models.SiteSetting
	if err := DB.Where("key = ?", key).First(&setting).Error; err != nil {
		DB.Create(&models.SiteSetting{Key: key, Value: value})
	} else {
		setting.Value = value
		DB.Save(&setting)
	}
	settingsMu.Lock()
	settingsCache[key] = value
	settingsMu.Unlock()
}

// GetStockCountsByPlanIDs fetches unsold and total stock counts for multiple plans in ONE SQL query
func GetStockCountsByPlanIDs(planIDs []uint) (map[uint]int64, map[uint]int64) {
	unsold := make(map[uint]int64)
	total := make(map[uint]int64)
	if len(planIDs) == 0 {
		return unsold, total
	}
	type countRow struct {
		ProductPlanID uint  `gorm:"column:product_plan_id"`
		IsSold        bool  `gorm:"column:is_sold"`
		Cnt           int64 `gorm:"column:cnt"`
	}
	var rows []countRow
	DB.Model(&models.Stock{}).
		Select("product_plan_id, is_sold, COUNT(*) as cnt").
		Where("product_plan_id IN ?", planIDs).
		Group("product_plan_id, is_sold").
		Scan(&rows)
	for _, r := range rows {
		total[r.ProductPlanID] += r.Cnt
		if !r.IsSold {
			unsold[r.ProductPlanID] += r.Cnt
		}
	}
	return unsold, total
}

func HashPassword(password string) string {
	bytes, _ := bcrypt.GenerateFromPassword([]byte(password), 10)
	return string(bytes)
}

func CheckPassword(password, hash string) bool {
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	return err == nil
}

func randomSeedToken(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format(time.RFC3339Nano)))
	}
	return hex.EncodeToString(b)
}

func SeedData() {
	var existingSettings int64
	DB.Model(&models.SiteSetting{}).Count(&existingSettings)
	if existingSettings > 0 {
		return
	}

	// 1. Seed Site Settings
	settings := map[string]string{
		"site_name":       "Elevate Digital Vault",
		"site_tagline":    "Your Ultimate Vault for Premium Digital Subscriptions, VPNs & Growth Tools in Bangladesh.",
		"support_phone":   "+880 1700-000000",
		"support_email":   "elevatedigitalvault@gmail.com",
		"whatsapp_number": "8801700000000",
		"bkash_number":    "01700-000000 (Personal)",
		"nagad_number":    "01700-000000 (Personal)",
		"rocket_number":   "01700-000000-8 (Personal)",
		"currency_symbol": "৳",
	}
	for k, v := range settings {
		var s models.SiteSetting
		if DB.Where("key = ?", k).First(&s).Error != nil {
			DB.Create(&models.SiteSetting{Key: k, Value: v})
		}
	}

	// 2. Seed initial Admin only from explicit env vars; never ship hardcoded default credentials or static API keys.
	var adminCount int64
	DB.Model(&models.User{}).Where("role = ?", "admin").Count(&adminCount)
	if adminCount == 0 {
		adminEmail := os.Getenv("SEED_ADMIN_EMAIL")
		adminPass := os.Getenv("SEED_ADMIN_PASSWORD")
		if adminEmail != "" && adminPass != "" {
			DB.Create(&models.User{
				Name:            "Vault Administrator",
				Email:           adminEmail,
				Phone:           "01700000000",
				Password:        HashPassword(adminPass),
				Role:            "admin",
				WalletBalance:   0.00,
				ApiKey:          "edv_adm_" + randomSeedToken(16),
				IsEmailVerified: true,
			})
		} else {
			log.Println("[SEED] No admin exists and SEED_ADMIN_EMAIL/SEED_ADMIN_PASSWORD not set; skipping default admin creation.")
		}
	}

	// Demo accounts are strictly opt-in for local dev/testing (SEED_DEMO_ACCOUNTS=1).
	if os.Getenv("SEED_DEMO_ACCOUNTS") == "1" {
		var resellerCount int64
		DB.Model(&models.User{}).Where("email = ?", "reseller@bmdigital.bd").Count(&resellerCount)
		if resellerCount == 0 {
			demoPass := os.Getenv("SEED_DEMO_PASSWORD")
			if demoPass == "" {
				demoPass = randomSeedToken(16)
			}
			DB.Create(&models.User{
				Name:            "Pro Reseller Partner",
				Email:           "reseller@bmdigital.bd",
				Phone:           "01700000001",
				Password:        HashPassword(demoPass),
				Role:            "reseller",
				WalletBalance:   1540.00,
				ApiKey:          "edv_res_" + randomSeedToken(16),
				ReferralCode:    "VAULT-PRO-88",
				IsEmailVerified: true,
			})
		}

		var rabbi models.User
		if err := DB.Where("email = ?", "oprabbi31@gmail.com").First(&rabbi).Error; err != nil {
			twoHoursAgo := time.Now().Add(-2 * time.Hour)
			demoPass := os.Getenv("SEED_DEMO_PASSWORD")
			if demoPass == "" {
				demoPass = randomSeedToken(16)
			}
			newUser := models.User{
				Name:            "Op Rabbi",
				Email:           "oprabbi31@gmail.com",
				Phone:           "01712345678",
				Password:        HashPassword(demoPass),
				Role:            "customer",
				WalletBalance:   0.00,
				Flags:           "VerifiedGoogle",
				IsSuspended:     false,
				IsEmailVerified: true,
				LastSeenAt:      &twoHoursAgo,
				CreatedAt:       twoHoursAgo,
			}
			DB.Create(&newUser)

			// Create 1 order for ৳180.00 placed 2 hours ago
			DB.Create(&models.Order{
				OrderNumber:      "EDV-1900-SRV",
				UserID:           &newUser.ID,
				CustomerName:     "Op Rabbi",
				CustomerEmail:    "oprabbi31@gmail.com",
				CustomerPhone:    "01712345678",
				ProductName:      "Express VPN (1 Month Personal)",
				PlanName:         "30 Days / 1 Month",
				Quantity:         1,
				TotalAmount:      180.00,
				PaymentMethod:    "bkash",
				PaymentStatus:    "paid",
				OrderStatus:      "completed",
				DeliveredPayload: "op_rabbi_express@vault.net : " + randomSeedToken(8),
				SecretToken:      randomSeedToken(16),
				CreatedAt:        twoHoursAgo,
			})
		}
	}

	// 3. Seed Categories
	var catCount int64
	DB.Model(&models.Category{}).Count(&catCount)
	if catCount == 0 {
		categories := []models.Category{
			{Name: "Premium VPN", Slug: "premium-vpn", Icon: "fa-shield-halved", SortOrder: 1, IsActive: true},
			{Name: "Entertainment", Slug: "entertainment", Icon: "fa-clapperboard", SortOrder: 2, IsActive: true},
			{Name: "Social Service", Slug: "social-service", Icon: "fa-chart-line", SortOrder: 3, IsActive: true},
			{Name: "Ai Tools & Subscription", Slug: "ai-tools-subscription", Icon: "fa-wand-magic-sparkles", SortOrder: 4, IsActive: true},
		}
		for _, cat := range categories {
			DB.Create(&cat)
		}
	}

	// 4. Seed Products and Plans
	var prodCount int64
	DB.Model(&models.Product{}).Count(&prodCount)
	if prodCount == 0 {
		var vpnCat, entCat, socCat, aiCat models.Category
		DB.Where("slug = ?", "premium-vpn").First(&vpnCat)
		DB.Where("slug = ?", "entertainment").First(&entCat)
		DB.Where("slug = ?", "social-service").First(&socCat)
		DB.Where("slug = ?", "ai-tools-subscription").First(&aiCat)

		// Product 1: Surfshark VPN
		surfshark := models.Product{
			CategoryID:       vpnCat.ID,
			Name:             "Surfshark VPN",
			Slug:             "surfshark-vpn",
			Thumbnail:        "/static/images/products/surfshark-vpn.webp",
			Badge:            "100% PERSONAL",
			DeliveryType:     "auto",
			DeliveryTimeText: "Instant (1s)",
			ShortDescription: "সুপারফাস্ট স্পিড ও ফুল সিকিউরিটি সহ প্রিমিয়াম সার্ফশার্ক পার্সোনাল রেডি অ্যাকাউন্ট।",
			FullDescription:  "Surfshark VPN 100% Personal Ready Account. Instant ID:Pass credentials delivered automatically upon checkout.",
			SortOrder:        1,
			IsActive:         true,
		}
		DB.Create(&surfshark)

		surfsharkPlans := []models.ProductPlan{
			{ProductID: surfshark.ID, Name: "3 Days", Duration: "3 Days", DurationCategory: "3days", RegularPrice: 50, SalePrice: 35, ResellerPrice: 30, SortOrder: 1, IsActive: true},
			{ProductID: surfshark.ID, Name: "7 Days", Duration: "7 Days", DurationCategory: "weekly", RegularPrice: 90, SalePrice: 70, ResellerPrice: 60, SortOrder: 2, IsActive: true},
			{ProductID: surfshark.ID, Name: "14 Days", Duration: "14 Days", DurationCategory: "14days", RegularPrice: 160, SalePrice: 130, ResellerPrice: 115, SortOrder: 3, IsActive: true},
			{ProductID: surfshark.ID, Name: "30 Days", Duration: "30 Days", DurationCategory: "monthly", RegularPrice: 300, SalePrice: 240, ResellerPrice: 210, SortOrder: 4, IsActive: true},
		}
		for _, plan := range surfsharkPlans {
			DB.Create(&plan)
		}

		// Product 2: Nord VPN Premium
		nord := models.Product{
			CategoryID:       vpnCat.ID,
			Name:             "Nord VPN Premium",
			Slug:             "nord-vpn-premium",
			Thumbnail:        "/static/images/products/nord-vpn.webp",
			Badge:            "100% PERSONAL",
			DeliveryType:     "auto",
			DeliveryTimeText: "Instant (1s)",
			ShortDescription: "বিশ্বসেরা সিকিউরিটি এবং হাই-স্পিড পিটুপি সার্ভার নর্ড ভিপিএন পার্সোনাল রেডি অ্যাকাউন্ট।",
			FullDescription:  "NordVPN 100% Personal Ready Account. Delivered directly from the Vault.",
			SortOrder:        2,
			IsActive:         true,
		}
		DB.Create(&nord)

		nordPlans := []models.ProductPlan{
			{ProductID: nord.ID, Name: "3 Days", Duration: "3 Days", DurationCategory: "3days", RegularPrice: 60, SalePrice: 40, ResellerPrice: 35, SortOrder: 1, IsActive: true},
			{ProductID: nord.ID, Name: "7 Days", Duration: "7 Days", DurationCategory: "weekly", RegularPrice: 110, SalePrice: 85, ResellerPrice: 75, SortOrder: 2, IsActive: true},
			{ProductID: nord.ID, Name: "14 Days", Duration: "14 Days", DurationCategory: "14days", RegularPrice: 190, SalePrice: 150, ResellerPrice: 135, SortOrder: 3, IsActive: true},
			{ProductID: nord.ID, Name: "30 Days", Duration: "30 Days", DurationCategory: "monthly", RegularPrice: 350, SalePrice: 270, ResellerPrice: 240, SortOrder: 4, IsActive: true},
		}
		for _, plan := range nordPlans {
			DB.Create(&plan)
		}

		// Product 3: Netflix Premium UHD
		netflix := models.Product{
			CategoryID:       entCat.ID,
			Name:             "Netflix Premium 4K UHD",
			Slug:             "netflix-premium-4k-uhd",
			Thumbnail:        "/static/images/products/netflix.png",
			Badge:            "READY ACCOUNT",
			DeliveryType:     "auto",
			DeliveryTimeText: "Instant (1s)",
			ShortDescription: "৪কে আল্ট্রা এইচডি কোয়ালিটিতে পার্সোনাল রেডি স্ক্রিন অ্যাকাউন্ট।",
			FullDescription:  "Netflix 4K Ultra HD personal ready account with full warranty for entire duration.",
			SortOrder:        3,
			IsActive:         true,
		}
		DB.Create(&netflix)

		netflixPlans := []models.ProductPlan{
			{ProductID: netflix.ID, Name: "30 Days", Duration: "30 Days", DurationCategory: "monthly", RegularPrice: 380, SalePrice: 310, ResellerPrice: 285, SortOrder: 1, IsActive: true},
			{ProductID: netflix.ID, Name: "3 Months", Duration: "3 Months", DurationCategory: "monthly", RegularPrice: 1100, SalePrice: 890, ResellerPrice: 820, SortOrder: 2, IsActive: true},
		}
		for _, plan := range netflixPlans {
			DB.Create(&plan)
		}

		// Product 4: Facebook Page Growth & Stars
		fbService := models.Product{
			CategoryID:       socCat.ID,
			Name:             "Facebook Page Growth & Stars",
			Slug:             "facebook-page-growth-stars",
			Thumbnail:        "/static/images/products/facebook-growth.png",
			Badge:            "ORGANIC",
			DeliveryType:     "manual",
			DeliveryTimeText: "1 - 3 Hours",
			ShortDescription: "১০০% নন-ড্রপ পেজ ফলোয়ার্স এবং লাইভ স্ট্রিম স্টার প্যাক। ৩০ দিনের গ্যারান্টি।",
			FullDescription:  "High quality non-drop Facebook followers and monetized star packages.",
			SortOrder:        4,
			IsActive:         true,
		}
		DB.Create(&fbService)

		fbPlans := []models.ProductPlan{
			{ProductID: fbService.ID, Name: "1000 Followers (Non-drop 30D Warranty)", Duration: "30 Days Warranty", DurationCategory: "monthly", RegularPrice: 450, SalePrice: 350, ResellerPrice: 310, SortOrder: 1, IsActive: true},
			{ProductID: fbService.ID, Name: "500 Stars Pack (Instant Load)", Duration: "Instant Delivery", DurationCategory: "other", RegularPrice: 300, SalePrice: 240, ResellerPrice: 215, SortOrder: 2, IsActive: true},
		}
		for _, plan := range fbPlans {
			DB.Create(&plan)
		}

		// Product 5: ChatGPT Plus
		chatgpt := models.Product{
			CategoryID:       aiCat.ID,
			Name:             "ChatGPT Plus Subscription",
			Slug:             "chatgpt-plus-subscription",
			Thumbnail:        "/static/images/products/chatgpt.png",
			Badge:            "AI PRO",
			DeliveryType:     "auto",
			DeliveryTimeText: "Instant (1s)",
			ShortDescription: "GPT-4o, DALL-E ৩ ও এডভান্সড ডেটা এনালাইসিস অ্যাক্সেস।",
			FullDescription:  "Official ChatGPT Plus account access. Instant credentials issued from the vault.",
			SortOrder:        5,
			IsActive:         true,
		}
		DB.Create(&chatgpt)

		chatgptPlans := []models.ProductPlan{
			{ProductID: chatgpt.ID, Name: "30 Days Personal", Duration: "30 Days", DurationCategory: "monthly", RegularPrice: 650, SalePrice: 520, ResellerPrice: 470, SortOrder: 1, IsActive: true},
			{ProductID: chatgpt.ID, Name: "30 Days (Own Email)", Duration: "30 Days", DurationCategory: "monthly", RegularPrice: 2400, SalePrice: 2150, ResellerPrice: 2000, SortOrder: 2, IsActive: true},
		}
		for _, plan := range chatgptPlans {
			DB.Create(&plan)
		}

		// 5. Seed Real Stock Credentials for the Plans
		var allPlans []models.ProductPlan
		DB.Find(&allPlans)
		for _, plan := range allPlans {
			// Add 3-5 sample ID:Pass entries for each plan
			for i := 1; i <= 3; i++ {
				var content string
				if plan.ProductID == netflix.ID {
					content = "user_netflix_" + plan.DurationCategory + "_p" + string(rune('0'+i)) + "@vault.net : PassNetflix@8844 [PIN: 4892] Profile 2"
				} else if plan.ProductID == surfshark.ID {
					content = "surfshark_" + plan.DurationCategory + "_user" + string(rune('0'+i)) + "@vault.com : SurfPass#2026!"
				} else if plan.ProductID == nord.ID {
					content = "nord_" + plan.DurationCategory + "_acc" + string(rune('0'+i)) + "@vault.org : NordSecure#9988"
				} else {
					content = "auth_key_elevate_" + plan.DurationCategory + "_" + string(rune('0'+i)) + "_SEC-77665544"
				}

				DB.Create(&models.Stock{
					ProductPlanID: plan.ID,
					ItemContent:   content,
					IsSold:        false,
					CreatedAt:     time.Now().Add(-time.Duration(i*3) * time.Hour),
				})
			}
		}
	}

	// 6. Seed Live Notifications
	var notifCount int64
	DB.Model(&models.LiveNotification{}).Count(&notifCount)
	if notifCount == 0 {
		notifications := []models.LiveNotification{
			{CustomerName: "Sakib A.", ProductName: "Surfshark VPN · 7 Days", TimeAgoText: "12 মিনিট আগে", IsActive: true},
			{CustomerName: "Tanvir R.", ProductName: "Nord VPN · 14 Days", TimeAgoText: "28 মিনিট আগে", IsActive: true},
			{CustomerName: "Shimul Hasan", ProductName: "Netflix UHD · 30 Days", TimeAgoText: "45 মিনিট আগে", IsActive: true},
			{CustomerName: "Mehedi Hasan", ProductName: "Facebook 1000 Followers", TimeAgoText: "1 ঘণ্টা আগে", IsActive: true},
			{CustomerName: "Hasibur R.", ProductName: "Nord VPN · 3 Days", TimeAgoText: "2 ঘণ্টা আগে", IsActive: true},
		}
		for _, n := range notifications {
			DB.Create(&n)
		}
	}

	// 7. Seed Initial Coupons
	var couponCount int64
	DB.Model(&models.Coupon{}).Count(&couponCount)
	if couponCount == 0 {
		coupons := []models.Coupon{
			{Code: "WELCOME10", Type: "percentage", Value: 10, MinSpend: 50, MaxDiscount: 100, IsActive: true},
			{Code: "VAULT50", Type: "fixed", Value: 50, MinSpend: 150, MaxDiscount: 50, IsActive: true},
			{Code: "ELEVATE20", Type: "percentage", Value: 20, MinSpend: 100, MaxDiscount: 200, IsActive: true},
		}
		for _, c := range coupons {
			DB.Create(&c)
		}
	}

	// 8. Seed Initial Redeem Codes
	var redeemCount int64
	DB.Model(&models.RedeemCode{}).Count(&redeemCount)
	if redeemCount == 0 {
		redeemCodes := []models.RedeemCode{
			{Code: "REDEEM50", Amount: 50, IsUsed: false},
			{Code: "GIFT100", Amount: 100, IsUsed: false},
			{Code: "VAULT200", Amount: 200, IsUsed: false},
		}
		for _, rc := range redeemCodes {
			DB.Create(&rc)
		}
	}

	// 9. Seed Promo Banners
	var bannerCount int64
	DB.Model(&models.PromoBanner{}).Count(&bannerCount)
	if bannerCount == 0 {
		banners := []models.PromoBanner{
			{
				Title:        "প্রিমিয়াম ভিপিএন ও ডিজিটাল টুলসে মেগা ধামাকা",
				Subtitle:     "Nord, Express, Surfshark ও AI টুলস এখন সবচেয়ে সাশ্রয়ী মূল্যে সরাসরি ভল্ট থেকে নিন।",
				Badge:        "🔥 HOT MEGA DEAL",
				DiscountText: "৫০% পর্যন্ত বিশেষ ছাড়",
				ButtonText:   "স্টক চেক ও অর্ডার",
				ButtonLink:   "#services-hub",
				BgGradient:   "from-slate-900 via-emerald-950 to-slate-900",
				SortOrder:    1,
				IsActive:     true,
			},
			{
				Title:        "রিসেলারদের জন্য স্পেশাল B2B পাইকারি রেট",
				Subtitle:     "আমাদের অটোমেটেড ভল্ট থেকে রিসেলিং শুরু করুন। ইনস্ট্যান্ট ডেলিভারি ও ফুল রিপ্লেসমেন্ট ওয়ারেন্টি।",
				Badge:        "💼 B2B WHOLESALE",
				DiscountText: "সর্বোচ্চ লাভ ও দ্রুত সাপোর্ট",
				ButtonText:   "রিসেলার রেজিস্ট্রেশন",
				ButtonLink:   "/reseller",
				BgGradient:   "from-slate-900 via-blue-950 to-slate-900",
				SortOrder:    2,
				IsActive:     true,
			},
			{
				Title:        "অটোমেটেড ইনস্ট্যান্ট ডেলিভারি ও লাইভ সাপোর্ট",
				Subtitle:     "বিকাশ, নগদ ও রকেটে পেমেন্ট করলেই ১ সেকেন্ডে আইডি-পাসওয়ার্ড স্ক্রিনে প্রদর্শিত হবে।",
				Badge:        "⚡ 1-SEC INSTANT DELIVERY",
				DiscountText: "২৪/৭ নিরবচ্ছিন্ন সেবা",
				ButtonText:   "প্রোডাক্ট ক্যাটালগ",
				ButtonLink:   "#services-hub",
				BgGradient:   "from-slate-900 via-purple-950 to-slate-900",
				SortOrder:    3,
				IsActive:     true,
			},
		}
		for _, b := range banners {
			DB.Create(&b)
		}
	}
}
