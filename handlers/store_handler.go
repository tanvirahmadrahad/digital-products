package handlers

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"strconv"
	"strings"
	"time"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
	"github.com/gofiber/fiber/v2"
	"gorm.io/gorm"
)

func randomToken(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// HomePage renders the primary storefront with Category & Duration interactive hub
func HomePage(c *fiber.Ctx) error {
	var categories []models.Category
	database.DB.Where("is_active = ?", true).Order("sort_order asc").Find(&categories)

	var products []models.Product
	database.DB.Where("is_active = ?", true).
		Preload("Category").
		Preload("Plans", func(db *gorm.DB) *gorm.DB {
			return db.Where("is_active = ? ", true).Order("sort_order asc")
		}).
		Order("sort_order asc").
		Find(&products)

	// Build catalog JSON for AlpineJS
	type PlanJSON struct {
		ID               uint    `json:"id"`
		Name             string  `json:"name"`
		Duration         string  `json:"duration"`
		DurationCategory string  `json:"duration_category"`
		RegularPrice     float64 `json:"regular_price"`
		SalePrice        float64 `json:"sale_price"`
		ResellerPrice    float64 `json:"reseller_price"`
	}
	type ProductJSON struct {
		ID               uint       `json:"id"`
		Name             string     `json:"name"`
		Slug             string     `json:"slug"`
		CategorySlug     string     `json:"category_slug"`
		CategoryName     string     `json:"category_name"`
		Thumbnail        string     `json:"thumbnail"`
		Badge            string     `json:"badge"`
		DeliveryType     string     `json:"delivery_type"`
		DeliveryTimeText string     `json:"delivery_time_text"`
		ShortDescription string     `json:"short_description"`
		AccountType      string     `json:"account_type"`
		ValidityText     string     `json:"validity_text"`
		MinPrice         float64    `json:"min_price"`
		MaxPrice         float64    `json:"max_price"`
		Url              string     `json:"url"`
		Plans            []PlanJSON `json:"plans"`
	}

	var catalog []ProductJSON
	for _, p := range products {
		var minPrice float64 = 999999
		var maxPrice float64 = 0
		var plansJSON []PlanJSON
		var durations []string
		for _, pl := range p.Plans {
			if pl.SalePrice < minPrice {
				minPrice = pl.SalePrice
			}
			if pl.SalePrice > maxPrice {
				maxPrice = pl.SalePrice
			}
			plansJSON = append(plansJSON, PlanJSON{
				ID:               pl.ID,
				Name:             pl.Name,
				Duration:         pl.Duration,
				DurationCategory: pl.DurationCategory,
				RegularPrice:     pl.RegularPrice,
				SalePrice:        pl.SalePrice,
				ResellerPrice:    pl.ResellerPrice,
			})
			// Track duration for validity text
			dur := strings.TrimSpace(pl.Duration)
			found := false
			for _, d := range durations {
				if d == dur {
					found = true
					break
				}
			}
			if !found && dur != "" {
				durations = append(durations, dur)
			}
		}
		if minPrice == 999999 {
			minPrice = 0
		}
		if maxPrice == 0 {
			maxPrice = minPrice
		}

		accountType := "Personal account"
		if p.Slug == "capcut-pro" {
			accountType = "2 Device Personal Account"
		}

		var validityText string
		if len(durations) == 1 {
			validityText = "Validity: " + durations[0]
		} else if len(durations) == 2 {
			validityText = fmt.Sprintf("Validity: %s & %s", durations[0], durations[1])
		} else if len(durations) > 2 {
			validityText = "Validity: " + strings.Join(durations, " & ")
		} else {
			validityText = "Validity: Instant Access"
		}

		catalog = append(catalog, ProductJSON{
			ID:               p.ID,
			Name:             p.Name,
			Slug:             p.Slug,
			CategorySlug:     p.Category.Slug,
			CategoryName:     p.Category.Name,
			Thumbnail:        p.Thumbnail,
			Badge:            p.Badge,
			DeliveryType:     p.DeliveryType,
			DeliveryTimeText: p.DeliveryTimeText,
			ShortDescription: p.ShortDescription,
			AccountType:      accountType,
			ValidityText:     validityText,
			MinPrice:         minPrice,
			MaxPrice:         maxPrice,
			Url:              "/product/" + p.Slug,
			Plans:            plansJSON,
		})
	}

	catalogBytes, _ := json.Marshal(catalog)
	catalogRaw := template.HTML(catalogBytes)

	// Filter 4 popular products specified by user: Nord VPN, Express VPN, Proton VPN, Surfshark VPN
	var popularSlugs = []string{"nord-vpn", "express-vpn", "proton-vpn", "surfshark-vpn"}
	var popularProducts []ProductJSON
	for _, slug := range popularSlugs {
		for _, item := range catalog {
			if item.Slug == slug {
				popularProducts = append(popularProducts, item)
				break
			}
		}
	}

	var notifications []models.LiveNotification
	database.DB.Where("is_active = ?", true).Order("created_at desc").Limit(8).Find(&notifications)

	user := GetCurrentUser(c)

	return c.Render("store/index", fiber.Map{
		"Title":           "Elevate Digital Vault — Instant VPN, OTT & Growth Subscriptions",
		"Categories":      categories,
		"Products":        products,
		"ProductList":     catalog,
		"PopularProducts": popularProducts,
		"CatalogRaw":      catalogRaw,
		"Notifications":   notifications,
		"User":            user,
		"SiteName":        database.GetSetting("site_name", "Elevate Digital Vault"),
		"SupportPhone":    database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail":    database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":        database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

// SearchAPI returns instant autocomplete search results
func SearchAPI(c *fiber.Ctx) error {
	query := strings.TrimSpace(c.Query("q"))
	if len(query) < 2 {
		return c.JSON([]fiber.Map{})
	}

	var products []models.Product
	database.DB.Where("is_active = ? AND (name LIKE ? OR short_description LIKE ?)", true, "%"+query+"%", "%"+query+"%").
		Preload("Category").
		Preload("Plans").
		Limit(8).
		Find(&products)

	var results []fiber.Map
	for _, p := range products {
		var minPrice float64 = 0
		if len(p.Plans) > 0 {
			minPrice = p.Plans[0].SalePrice
			for _, pl := range p.Plans {
				if pl.SalePrice < minPrice {
					minPrice = pl.SalePrice
				}
			}
		}

		results = append(results, fiber.Map{
			"id":        p.ID,
			"name":      p.Name,
			"category":  p.Category.Name,
			"thumbnail": p.Thumbnail,
			"min_price": minPrice,
			"url":       "/product/" + p.Slug,
		})
	}

	return c.JSON(results)
}

// ProductDetail renders the product page with available plans and stock status
func ProductDetail(c *fiber.Ctx) error {
	slug := c.Params("slug")
	var product models.Product
	err := database.DB.Where("slug = ? AND is_active = ?", slug, true).
		Preload("Category").
		Preload("Plans", func(db *gorm.DB) *gorm.DB {
			return db.Where("is_active = ?", true).Order("sort_order asc")
		}).
		First(&product).Error

	if err != nil {
		return c.Redirect("/")
	}

	// Calculate stock count for each plan
	for i := range product.Plans {
		var availableCount int64
		database.DB.Model(&models.Stock{}).Where("product_plan_id = ? AND is_sold = ?", product.Plans[i].ID, false).Count(&availableCount)
		product.Plans[i].AvailableStockCount = availableCount
	}

	user := GetCurrentUser(c)

	return c.Render("store/product", fiber.Map{
		"Title":        product.Name + " — Elevate Digital Vault",
		"Product":      product,
		"User":         user,
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
		"BkashNumber":  database.GetSetting("bkash_number", "01700-000000 (Personal)"),
		"NagadNumber":  database.GetSetting("nagad_number", "01700-000000 (Personal)"),
		"RocketNumber": database.GetSetting("rocket_number", "01700-000000-8 (Personal)"),
	}, "layouts/main")
}

// CreateOrder processes checkout atomically
func CreateOrder(c *fiber.Ctx) error {
	planID := c.FormValue("product_plan_id")
	customerName := strings.TrimSpace(c.FormValue("customer_name"))
	customerPhone := strings.TrimSpace(c.FormValue("customer_phone"))
	paymentMethod := strings.TrimSpace(c.FormValue("payment_method"))
	paymentNumber := strings.TrimSpace(c.FormValue("payment_number"))
	transactionID := strings.TrimSpace(c.FormValue("transaction_id"))

	user := GetCurrentUser(c)
	if customerName == "" {
		if user != nil && user.Name != "" {
			customerName = user.Name
		} else {
			customerName = "Customer"
		}
	}
	if customerPhone == "" {
		if user != nil && user.Phone != "" {
			customerPhone = user.Phone
		} else {
			customerPhone = "01700000000"
		}
	}

	if planID == "" {
		return c.Status(400).SendString("দয়া করে একটি প্যাকেজ প্ল্যান নির্বাচন করুন।")
	}

	var plan models.ProductPlan
	if err := database.DB.Preload("Product").First(&plan, planID).Error; err != nil {
		return c.Status(404).SendString("প্ল্যান পাওয়া যায়নি।")
	}

	quantityStr := strings.TrimSpace(c.FormValue("quantity"))
	quantity := 1
	if q, err := strconv.Atoi(quantityStr); err == nil && q > 1 {
		quantity = q
	}

	// Validate available stock limit: cannot order more than available stock
	var availableStockCount int64
	database.DB.Model(&models.Stock{}).Where("product_plan_id = ? AND is_sold = ?", plan.ID, false).Count(&availableStockCount)
	if availableStockCount > 0 && int64(quantity) > availableStockCount {
		return c.Status(400).SendString(fmt.Sprintf("দুঃখিত! এই প্ল্যানে মাত্র %d টি স্টক মজুদ রয়েছে। আপনি সর্বোচ্চ %d টি নির্বাচন করতে পারবেন।", availableStockCount, availableStockCount))
	}

	orderNumber := fmt.Sprintf("EDV-%d-%s", time.Now().Unix()%1000000, strings.ToUpper(randomToken(2)))
	secretToken := randomToken(16)

	// Price check: if reseller, apply wholesale price
	unitPrice := plan.SalePrice
	if user != nil && user.Role == "reseller" && plan.ResellerPrice > 0 {
		unitPrice = plan.ResellerPrice
	}
	totalAmount := unitPrice * float64(quantity)

	// Wallet payment validation
	if paymentMethod == "wallet" {
		if user == nil {
			return c.Status(401).SendString("ওয়ালেট পেমেন্টের জন্য লগইন করুন।")
		}
		if user.WalletBalance < totalAmount {
			return c.Status(400).SendString(fmt.Sprintf("অপর্যাপ্ত ওয়ালেট ব্যালেন্স! প্রয়োজন ৳%.2f, বর্তমান ব্যালেন্স ৳%.2f", totalAmount, user.WalletBalance))
		}
	}

	var order models.Order
	order = models.Order{
		OrderNumber:   orderNumber,
		CustomerName:  customerName,
		CustomerPhone: customerPhone,
		ProductPlanID: plan.ID,
		ProductName:   plan.Product.Name,
		PlanName:      plan.Name,
		Quantity:      quantity,
		TotalAmount:   totalAmount,
		PaymentMethod: paymentMethod,
		PaymentNumber: paymentNumber,
		TransactionID: transactionID,
		SecretToken:   secretToken,
	}

	if user != nil {
		order.UserID = &user.ID
		order.CustomerEmail = user.Email
	}

	// Database Transaction with Atomic Stock Lock
	tx := database.DB.Begin()

	// If Wallet payment: deduct instantly and mark paid
	if paymentMethod == "wallet" {
		order.PaymentStatus = "paid"
		if err := tx.Model(&models.User{}).Where("id = ?", user.ID).
			Update("wallet_balance", gorm.Expr("wallet_balance - ?", totalAmount)).Error; err != nil {
			tx.Rollback()
			return c.Status(500).SendString("ওয়ালেট ব্যালেন্স কাটতে ব্যর্থ হয়েছে।")
		}

		// Record wallet transaction
		tx.Create(&models.WalletTransaction{
			UserID: user.ID,
			Type:   "purchase",
			Amount: totalAmount,
			Status: "approved",
			TrxID:  orderNumber,
			Note:   fmt.Sprintf("অর্ডার %s পরিশোধ (পণ্য: %s x%d)", orderNumber, plan.Product.Name, quantity),
		})
	}

	// Auto delivery stock check
	if plan.Product.DeliveryType == "auto" {
		var stocks []models.Stock
		// Lock quantity rows
		if err := tx.Where("product_plan_id = ? AND is_sold = ?", plan.ID, false).
			Order("id asc").Limit(quantity).Find(&stocks).Error; err == nil && len(stocks) == quantity {
			
			// If payment is paid (e.g. via wallet), mark stock sold right away!
			if order.PaymentStatus == "paid" {
				now := time.Now()
				var payloads []string
				for i := range stocks {
					stocks[i].IsSold = true
					stocks[i].SoldAt = &now
					stocks[i].OrderNumber = orderNumber
					tx.Save(&stocks[i])
					if quantity > 1 {
						payloads = append(payloads, fmt.Sprintf("আইটেম #%d:\n%s", i+1, stocks[i].ItemContent))
					} else {
						payloads = append(payloads, stocks[i].ItemContent)
					}
				}

				order.OrderStatus = "completed"
				order.DeliveredPayload = strings.Join(payloads, "\n\n-------------------------\n\n")
			}
		}
	}

	if err := tx.Create(&order).Error; err != nil {
		tx.Rollback()
		return c.Status(500).SendString("অর্ডার তৈরিতে সমস্যা হয়েছে।")
	}

	tx.Commit()

	return c.Redirect(fmt.Sprintf("/order/success?order_number=%s&token=%s", order.OrderNumber, order.SecretToken))
}

// OrderSuccess shows order details and auto-delivered ID:Pass
func OrderSuccess(c *fiber.Ctx) error {
	orderNumber := c.Query("order_number")
	token := c.Query("token")

	var order models.Order
	err := database.DB.Where("order_number = ? AND secret_token = ?", orderNumber, token).
		Preload("ProductPlan.Product").
		First(&order).Error

	if err != nil {
		return c.Redirect("/")
	}

	user := GetCurrentUser(c)

	return c.Render("store/order_success", fiber.Map{
		"Title":        "অর্ডার সম্পন্ন — Elevate Digital Vault",
		"Order":        order,
		"User":         user,
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

// TrackOrder handles order lookup
func TrackOrder(c *fiber.Ctx) error {
	query := strings.TrimSpace(c.Query("q"))
	user := GetCurrentUser(c)

	var orders []models.Order
	if query != "" {
		database.DB.Where("order_number = ? OR customer_phone = ?", query, query).
			Preload("ProductPlan.Product").
			Order("created_at desc").
			Limit(5).
			Find(&orders)
	}

	return c.Render("store/track_order", fiber.Map{
		"Title":        "অর্ডার ট্র্যাক করুন — Elevate Digital Vault",
		"Query":        query,
		"Orders":       orders,
		"User":         user,
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"SiteTagline":  database.GetSetting("site_tagline", "১০০% পার্সোনাল রেডি অ্যাকাউন্ট ও আধুনিক অটোমেটেড সাবস্ক্রিপশন প্ল্যাটফর্ম"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

// ResellerPage renders wholesale partner information
func ResellerPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	var products []models.Product
	database.DB.Where("is_active = ?", true).
		Preload("Category").
		Preload("Plans", func(db *gorm.DB) *gorm.DB {
			return db.Where("is_active = ?", true).Order("sort_order asc")
		}).
		Find(&products)

	return c.Render("store/reseller", fiber.Map{
		"Title":    "রিসেলার ও পাইকারি পার্টনার প্রোগ্রাম — Elevate Vault",
		"Products": products,
		"User":     user,
		"WhatsApp": database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

// ApiDocsPage displays REST API documentation
func ApiDocsPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	return c.Render("store/api_docs", fiber.Map{
		"Title": "Developer REST API Documentation — Elevate Digital Vault",
		"User":  user,
	}, "layouts/main")
}

// FaqPage renders dedicated FAQ knowledgebase
func FaqPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	return c.Render("store/faq", fiber.Map{
		"Title":        "সচরাচর জিজ্ঞাসিত প্রশ্নাবলী (FAQ) — Elevate Digital Vault",
		"User":         user,
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
	}, "layouts/main")
}

// AboutUsPage renders our mission and story
func AboutUsPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	return c.Render("store/about_us", fiber.Map{
		"Title":        "আমাদের সম্পর্কে (About Us) — Elevate Digital Vault",
		"User":         user,
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
	}, "layouts/main")
}

// PrivacyPolicyPage renders privacy policy
func PrivacyPolicyPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	return c.Render("store/privacy_policy", fiber.Map{
		"Title":        "গোপনীয়তা নীতি (Privacy Policy) — Elevate Digital Vault",
		"User":         user,
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
	}, "layouts/main")
}

// TermsOfServicePage renders terms of service
func TermsOfServicePage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	return c.Render("store/terms_of_service", fiber.Map{
		"Title":        "ব্যবহারের শর্তাবলী (Terms of Service) — Elevate Digital Vault",
		"User":         user,
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
	}, "layouts/main")
}

// RefundPolicyPage renders refund and replacement policy
func RefundPolicyPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	return c.Render("store/refund_policy", fiber.Map{
		"Title":        "রিটার্ন ও রিফান্ড নীতি (Return & Refund Policy) — Elevate Digital Vault",
		"User":         user,
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
		"SupportPhone": database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail": database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
	}, "layouts/main")
}
