package handlers

import (
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"
	"time"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
	"elevate-digital-vault/services"
	"github.com/gofiber/fiber/v2"
	"gorm.io/gorm"
)

func AdminLoginPage(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin != nil {
		return c.Redirect("/admin/dashboard")
	}
	return c.Render("admin/login", fiber.Map{
		"Title": "Admin Login — Elevate Vault",
		"Error": c.Query("error"),
	}, "layouts/admin")
}

func AdminLoginSubmit(c *fiber.Ctx) error {
	email := strings.TrimSpace(c.FormValue("email"))
	password := strings.TrimSpace(c.FormValue("password"))

	var user models.User
	if err := database.DB.Where("email = ? AND role = ?", email, "admin").First(&user).Error; err != nil {
		return c.Redirect("/admin/login?error=এডমিন+লগইন+ব্যর্থ+হয়েছে")
	}

	if !database.CheckPassword(password, user.Password) {
		return c.Redirect("/admin/login?error=এডমিন+লগইন+ব্যর্থ+হয়েছে")
	}

	c.Cookie(&fiber.Cookie{
		Name:     "vault_user_id",
		Value:    fmt.Sprint(user.ID),
		Expires:  time.Now().Add(7 * 24 * time.Hour),
		HTTPOnly: true,
	})

	return c.Redirect("/admin/dashboard")
}

// AdminDashboard provides comprehensive business overview, metrics & live sales stats
func AdminDashboard(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	var totalSales float64
	database.DB.Model(&models.Order{}).Where("payment_status = ?", "paid").Select("COALESCE(SUM(total_amount), 0)").Scan(&totalSales)

	todayStart := time.Now().Truncate(24 * time.Hour)
	var todaySales float64
	database.DB.Model(&models.Order{}).Where("payment_status = ? AND created_at >= ?", "paid", todayStart).Select("COALESCE(SUM(total_amount), 0)").Scan(&todaySales)

	var totalOrdersCount, completedOrdersCount, pendingOrdersCount int64
	database.DB.Model(&models.Order{}).Count(&totalOrdersCount)
	database.DB.Model(&models.Order{}).Where("order_status = ?", "completed").Count(&completedOrdersCount)
	database.DB.Model(&models.Order{}).Where("payment_status = ? OR order_status = ?", "pending", "processing").Count(&pendingOrdersCount)

	var totalUsersCount, totalResellersCount int64
	database.DB.Model(&models.User{}).Count(&totalUsersCount)
	database.DB.Model(&models.User{}).Where("role = ?", "reseller").Count(&totalResellersCount)

	var availableStocksCount, soldStocksCount, totalStocksCount int64
	database.DB.Model(&models.Stock{}).Count(&totalStocksCount)
	database.DB.Model(&models.Stock{}).Where("is_sold = ?", false).Count(&availableStocksCount)
	database.DB.Model(&models.Stock{}).Where("is_sold = ?", true).Count(&soldStocksCount)

	var pendingClaimsCount int64
	database.DB.Model(&models.WarrantyClaim{}).Where("status = ?", "pending").Count(&pendingClaimsCount)

	var recentOrders []models.Order
	database.DB.Preload("ProductPlan.Product").Order("id desc").Limit(8).Find(&recentOrders)

	// Low stock plans (unsold stock <= 2)
	var allPlans []models.ProductPlan
	database.DB.Preload("Product").Where("is_active = ?", true).Find(&allPlans)
	var lowStockPlans []models.ProductPlan
	for _, p := range allPlans {
		var count int64
		database.DB.Model(&models.Stock{}).Where("product_plan_id = ? AND is_sold = ?", p.ID, false).Count(&count)
		p.AvailableStockCount = count
		if count <= 2 {
			lowStockPlans = append(lowStockPlans, p)
		}
	}

	return c.Render("admin/dashboard", fiber.Map{
		"Title":                "Admin Analytics Dashboard — Elevate Vault",
		"Admin":                admin,
		"TotalSales":           totalSales,
		"TodaySales":           todaySales,
		"TotalOrdersCount":     totalOrdersCount,
		"CompletedOrdersCount": completedOrdersCount,
		"PendingOrdersCount":   pendingOrdersCount,
		"TotalUsersCount":      totalUsersCount,
		"TotalResellersCount":  totalResellersCount,
		"AvailableStocksCount": availableStocksCount,
		"SoldStocksCount":      soldStocksCount,
		"TotalStocksCount":     totalStocksCount,
		"PendingClaimsCount":   pendingClaimsCount,
		"RecentOrders":         recentOrders,
		"LowStockPlans":        lowStockPlans,
		"Success":              c.Query("success"),
	}, "layouts/admin")
}

// AdminStockVault satisfies the user's primary requirement:
// Duration filtering (all, weekly, 14days, monthly, yearly) -> Products list -> Plan inspector with ID:Pass credentials, quantity, added time, and bulk add!
func AdminStockVault(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	durationFilter := c.Query("duration", "all")
	planIDStr := c.Query("plan_id")

	// 1. Fetch plans according to duration filter
	plansQuery := database.DB.Preload("Product.Category").Where("is_active = ?", true)
	if durationFilter != "all" {
		if durationFilter == "weekly" {
			plansQuery = plansQuery.Where("duration_category = ? OR duration LIKE ? OR name LIKE ?", "weekly", "%7%", "%Week%")
		} else if durationFilter == "14days" {
			plansQuery = plansQuery.Where("duration_category = ? OR duration LIKE ? OR name LIKE ?", "14days", "%14%", "%14 Days%")
		} else if durationFilter == "monthly" {
			plansQuery = plansQuery.Where("duration_category = ? OR duration LIKE ? OR name LIKE ?", "monthly", "%30%", "%Month%")
		} else if durationFilter == "yearly" {
			plansQuery = plansQuery.Where("duration_category = ? OR duration LIKE ? OR name LIKE ?", "yearly", "%Year%", "%12 Month%")
		}
	}

	var plans []models.ProductPlan
	plansQuery.Order("product_id asc, sort_order asc").Find(&plans)

	// Calculate stock counts for each plan in the list
	for i := range plans {
		var available, total int64
		database.DB.Model(&models.Stock{}).Where("product_plan_id = ? AND is_sold = ?", plans[i].ID, false).Count(&available)
		database.DB.Model(&models.Stock{}).Where("product_plan_id = ?", plans[i].ID).Count(&total)
		plans[i].AvailableStockCount = available
		plans[i].TotalStockCount = total
	}

	// 2. Select active plan to inspect
	var selectedPlan *models.ProductPlan
	var stocks []models.Stock

	if planIDStr != "" {
		planID, _ := strconv.Atoi(planIDStr)
		for i := range plans {
			if plans[i].ID == uint(planID) {
				selectedPlan = &plans[i]
				break
			}
		}
	}

	// Default to first plan if none selected
	if selectedPlan == nil && len(plans) > 0 {
		selectedPlan = &plans[0]
	}

	if selectedPlan != nil {
		database.DB.Where("product_plan_id = ?", selectedPlan.ID).
			Order("is_sold asc, id desc").
			Find(&stocks)
	}

	// Calculate overall vault stats
	var totalStocksCount, availableStocksCount, soldStocksCount int64
	database.DB.Model(&models.Stock{}).Count(&totalStocksCount)
	database.DB.Model(&models.Stock{}).Where("is_sold = ?", false).Count(&availableStocksCount)
	database.DB.Model(&models.Stock{}).Where("is_sold = ?", true).Count(&soldStocksCount)

	// All plans for the Add Stock dropdown
	var allPlans []models.ProductPlan
	database.DB.Preload("Product").Where("is_active = ?", true).Order("product_id asc").Find(&allPlans)

	return c.Render("admin/stock_vault", fiber.Map{
		"Title":                "Digital Stock Vault — Elevate Admin",
		"Admin":                admin,
		"DurationFilter":       durationFilter,
		"Plans":                plans,
		"SelectedPlan":         selectedPlan,
		"Stocks":               stocks,
		"AllPlans":             allPlans,
		"TotalStocksCount":     totalStocksCount,
		"AvailableStocksCount": availableStocksCount,
		"SoldStocksCount":      soldStocksCount,
		"Success":              c.Query("success"),
		"Error":                c.Query("error"),
	}, "layouts/admin")
}

// AdminAddStock processes bulk or single stock addition
func AdminAddStock(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	planIDStr := strings.TrimSpace(c.FormValue("product_plan_id"))
	contentRaw := strings.TrimSpace(c.FormValue("items_content"))

	planID, err := strconv.Atoi(planIDStr)
	if err != nil || planID == 0 || contentRaw == "" {
		return c.Redirect("/admin/stock-vault?error=প্ল্যান+এবং+স্টক+আইডি+পাস+দিন")
	}

	// Split by newline for bulk insert
	lines := strings.Split(contentRaw, "\n")
	var count int
	now := time.Now()

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		stock := models.Stock{
			ProductPlanID: uint(planID),
			ItemContent:   trimmed,
			IsSold:        false,
			CreatedAt:     now,
		}
		database.DB.Create(&stock)
		count++
	}

	return c.Redirect(fmt.Sprintf("/admin/stock-vault?plan_id=%d&success=সফলভাবে+%dটি+স্টক+ভল্টে+যোগ+করা+হয়েছে!", planID, count))
}

// AdminDeleteStock removes an unsold stock entry
func AdminDeleteStock(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	stockID := c.Params("id")
	var stock models.Stock
	if err := database.DB.First(&stock, stockID).Error; err == nil {
		if !stock.IsSold {
			database.DB.Delete(&stock)
		}
	}

	return c.Redirect(c.Get("Referer", "/admin/stock-vault"))
}

// AdminOrders lists all orders with status filter & approval action
func AdminOrders(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	statusFilter := c.Query("status", "all")
	ordersQuery := database.DB.Preload("ProductPlan.Product").Preload("User")

	if statusFilter != "all" {
		ordersQuery = ordersQuery.Where("order_status = ?", statusFilter)
	}

	var orders []models.Order
	ordersQuery.Order("id desc").Find(&orders)

	return c.Render("admin/orders", fiber.Map{
		"Title":        "Order Management — Elevate Admin",
		"Admin":        admin,
		"Orders":       orders,
		"StatusFilter": statusFilter,
		"Success":      c.Query("success"),
	}, "layouts/admin")
}

// AdminApproveOrder approves pending payment and issues stock
func AdminApproveOrder(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	orderID := c.Params("id")
	var order models.Order
	if err := database.DB.Preload("ProductPlan.Product").First(&order, orderID).Error; err != nil {
		return c.Redirect("/admin/orders?error=অর্ডার+পাওয়া+যায়নি")
	}

	tx := database.DB.Begin()
	order.PaymentStatus = "paid"

	// If auto delivery, assign available stock if not already assigned
	if order.DeliveredPayload == "" && order.ProductPlan.Product.DeliveryType == "auto" {
		var stock models.Stock
		if err := tx.Where("product_plan_id = ? AND is_sold = ?", order.ProductPlanID, false).
			Order("id asc").First(&stock).Error; err == nil {
			now := time.Now()
			stock.IsSold = true
			stock.SoldAt = &now
			stock.OrderNumber = order.OrderNumber
			tx.Save(&stock)

			order.DeliveredPayload = stock.ItemContent
			order.OrderStatus = "completed"
		}
	} else {
		order.OrderStatus = "completed"
	}

	tx.Save(&order)
	tx.Commit()

	return c.Redirect("/admin/orders?success=অর্ডার+অনুমোদিত+এবং+স্টক+ডেলিভার+হয়েছে")
}

// AdminUsers lists registered users and manages balances
func AdminUsers(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	var users []models.User
	database.DB.Order("id desc").Find(&users)

	return c.Render("admin/users", fiber.Map{
		"Title":   "User Management — Elevate Admin",
		"Admin":   admin,
		"Users":   users,
		"Success": c.Query("success"),
	}, "layouts/admin")
}

// AdminUpdateUserBalance adds/sets user wallet balance
func AdminUpdateUserBalance(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	userID := c.Params("id")
	amountStr := strings.TrimSpace(c.FormValue("amount"))
	role := strings.TrimSpace(c.FormValue("role"))

	var user models.User
	if err := database.DB.First(&user, userID).Error; err != nil {
		return c.Redirect("/admin/users")
	}

	if amountStr != "" {
		if amount, err := strconv.ParseFloat(amountStr, 64); err == nil {
			user.WalletBalance = amount
		}
	}
	if role != "" {
		user.Role = role
	}

	database.DB.Save(&user)
	return c.Redirect("/admin/users?success=ইউজার+তথ্য+আপডেট+হয়েছে")
}

// AdminSettings displays and updates site settings
func AdminSettings(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	if c.Method() == "POST" {
		database.SetSetting("site_name", c.FormValue("site_name"))
		database.SetSetting("site_tagline", c.FormValue("site_tagline"))
		database.SetSetting("support_phone", c.FormValue("support_phone"))
		database.SetSetting("support_email", c.FormValue("support_email"))
		database.SetSetting("whatsapp_number", c.FormValue("whatsapp_number"))
		database.SetSetting("bkash_number", c.FormValue("bkash_number"))
		database.SetSetting("nagad_number", c.FormValue("nagad_number"))
		database.SetSetting("rocket_number", c.FormValue("rocket_number"))

		// Telegram Bot Settings
		database.SetSetting("telegram_bot_token", strings.TrimSpace(c.FormValue("telegram_bot_token")))
		database.SetSetting("telegram_chat_id", strings.TrimSpace(c.FormValue("telegram_chat_id")))
		database.SetSetting("telegram_alerts_enabled", c.FormValue("telegram_alerts_enabled"))

		// Automated Payment Gateway Settings
		database.SetSetting("gateway_enabled", c.FormValue("gateway_enabled"))
		database.SetSetting("gateway_api_url", strings.TrimSpace(c.FormValue("gateway_api_url")))
		database.SetSetting("gateway_api_key", strings.TrimSpace(c.FormValue("gateway_api_key")))

		return c.Redirect("/admin/settings?success=সেটিংস+সংরক্ষিত+হয়েছে")
	}

	var settings []models.SiteSetting
	database.DB.Find(&settings)
	settingsMap := make(map[string]string)
	for _, s := range settings {
		settingsMap[s.Key] = s.Value
	}

	return c.Render("admin/settings", fiber.Map{
		"Title":    "Site Settings — Elevate Admin",
		"Admin":    admin,
		"Settings": settingsMap,
		"Success":  c.Query("success"),
	}, "layouts/admin")
}

// AdminReseller displays wholesale pricing and reseller partners
func AdminReseller(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	var products []models.Product
	database.DB.Preload("Category").
		Preload("Plans", func(db *gorm.DB) *gorm.DB {
			return db.Order("sort_order asc")
		}).
		Find(&products)

	var resellers []models.User
	database.DB.Where("role = ?", "reseller").Order("id desc").Find(&resellers)

	return c.Render("admin/reseller", fiber.Map{
		"Title":     "Reseller Management — Elevate Admin",
		"Admin":     admin,
		"Products":  products,
		"Resellers": resellers,
		"Success":   c.Query("success"),
		"Error":     c.Query("error"),
	}, "layouts/admin")
}

// AdminUpdateResellerPrice updates wholesale rate for a plan
func AdminUpdateResellerPrice(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	planID := c.Params("id")
	priceStr := strings.TrimSpace(c.FormValue("reseller_price"))
	price, err := strconv.ParseFloat(priceStr, 64)
	if err != nil {
		return c.Redirect("/admin/reseller?error=সঠিক+মূল্য+দিন")
	}

	database.DB.Model(&models.ProductPlan{}).Where("id = ?", planID).Update("reseller_price", price)
	return c.Redirect("/admin/reseller?success=রিসেলার+পাইকারি+রেট+আপডেট+হয়েছে")
}

// Helper to generate voucher codes
func generateRandomCode(prefix string, length int) string {
	const charset = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, length)
	rand.Read(b)
	for i := range b {
		b[i] = charset[int(b[i])%len(charset)]
	}
	return prefix + string(b)
}

// AdminProducts lists all products with category and stock counts
func AdminProducts(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	var products []models.Product
	database.DB.Preload("Category").
		Preload("Plans", func(db *gorm.DB) *gorm.DB {
			return db.Order("sort_order asc")
		}).
		Order("category_id asc, sort_order asc").
		Find(&products)

	for pIdx := range products {
		for plIdx := range products[pIdx].Plans {
			var avail int64
			database.DB.Model(&models.Stock{}).Where("product_plan_id = ? AND is_sold = ?", products[pIdx].Plans[plIdx].ID, false).Count(&avail)
			products[pIdx].Plans[plIdx].AvailableStockCount = avail
		}
	}

	var categories []models.Category
	database.DB.Where("is_active = ?", true).Order("sort_order asc").Find(&categories)

	return c.Render("admin/products", fiber.Map{
		"Title":      "Product Management — Elevate Admin",
		"Admin":      admin,
		"Products":   products,
		"Categories": categories,
		"Success":    c.Query("success"),
		"Error":      c.Query("error"),
	}, "layouts/admin")
}

// AdminAddProduct creates a new product
func AdminAddProduct(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	name := strings.TrimSpace(c.FormValue("name"))
	catIDStr := strings.TrimSpace(c.FormValue("category_id"))
	slug := strings.ToLower(strings.TrimSpace(c.FormValue("slug")))
	thumbnail := strings.TrimSpace(c.FormValue("thumbnail"))
	badge := strings.TrimSpace(c.FormValue("badge"))
	deliveryType := strings.TrimSpace(c.FormValue("delivery_type"))
	deliveryTime := strings.TrimSpace(c.FormValue("delivery_time_text"))
	shortDesc := strings.TrimSpace(c.FormValue("short_description"))
	fullDesc := strings.TrimSpace(c.FormValue("full_description"))
	sortOrder, _ := strconv.Atoi(c.FormValue("sort_order"))

	if name == "" || catIDStr == "" {
		return c.Redirect("/admin/products?error=নাম+ও+ক্যাটাগরি+বাধ্যতামূলক")
	}

	catID, _ := strconv.Atoi(catIDStr)

	if slug == "" {
		slug = strings.ReplaceAll(strings.ToLower(name), " ", "-")
	}
	if deliveryType == "" {
		deliveryType = "auto"
	}
	if deliveryTime == "" {
		deliveryTime = "Instant (1s)"
	}

	prod := models.Product{
		Name:             name,
		CategoryID:       uint(catID),
		Slug:             slug,
		Thumbnail:        thumbnail,
		Badge:            badge,
		DeliveryType:     deliveryType,
		DeliveryTimeText: deliveryTime,
		ShortDescription: shortDesc,
		FullDescription:  fullDesc,
		SortOrder:        sortOrder,
		IsActive:         true,
	}

	if err := database.DB.Create(&prod).Error; err != nil {
		return c.Redirect("/admin/products?error=প্রোডাক্ট+তৈরিতে+সমস্যা+হয়েছে+(Slug+সম্ভবত+ডুপ্লিকেট)")
	}

	return c.Redirect("/admin/products?success=নতুন+প্রোডাক্ট+সফলভাবে+যুক্ত+হয়েছে")
}

// AdminEditProduct updates an existing product
func AdminEditProduct(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	id := c.Params("id")
	name := strings.TrimSpace(c.FormValue("name"))
	catIDStr := strings.TrimSpace(c.FormValue("category_id"))
	thumbnail := strings.TrimSpace(c.FormValue("thumbnail"))
	badge := strings.TrimSpace(c.FormValue("badge"))
	deliveryType := strings.TrimSpace(c.FormValue("delivery_type"))
	deliveryTime := strings.TrimSpace(c.FormValue("delivery_time_text"))
	shortDesc := strings.TrimSpace(c.FormValue("short_description"))
	fullDesc := strings.TrimSpace(c.FormValue("full_description"))
	sortOrder, _ := strconv.Atoi(c.FormValue("sort_order"))

	catID, _ := strconv.Atoi(catIDStr)

	updates := map[string]interface{}{
		"name":               name,
		"category_id":        uint(catID),
		"thumbnail":          thumbnail,
		"badge":              badge,
		"delivery_type":      deliveryType,
		"delivery_time_text": deliveryTime,
		"short_description":  shortDesc,
		"full_description":   fullDesc,
		"sort_order":         sortOrder,
	}

	database.DB.Model(&models.Product{}).Where("id = ?", id).Updates(updates)
	return c.Redirect("/admin/products?success=প্রোডাক্ট+সফলভাবে+আপডেট+হয়েছে")
}

// AdminToggleProduct toggles product active/inactive
func AdminToggleProduct(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	id := c.Params("id")
	var prod models.Product
	if err := database.DB.First(&prod, id).Error; err == nil {
		prod.IsActive = !prod.IsActive
		database.DB.Save(&prod)
	}
	return c.Redirect("/admin/products?success=প্রোডাক্ট+স্ট্যাটাস+পরিবর্তন+হয়েছে")
}

// AdminProductPlans lists plans under a product
func AdminProductPlans(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	productID := c.Params("id")
	var product models.Product
	if err := database.DB.Preload("Category").Preload("Plans").First(&product, productID).Error; err != nil {
		return c.Redirect("/admin/products?error=প্রোডাক্ট+পাওয়া+যায়নি")
	}

	for i := range product.Plans {
		var avail int64
		database.DB.Model(&models.Stock{}).Where("product_plan_id = ? AND is_sold = ?", product.Plans[i].ID, false).Count(&avail)
		product.Plans[i].AvailableStockCount = avail
	}

	return c.Render("admin/product_plans", fiber.Map{
		"Title":    fmt.Sprintf("%s Plans — Elevate Admin", product.Name),
		"Admin":    admin,
		"Product":  product,
		"Success":  c.Query("success"),
		"Error":    c.Query("error"),
	}, "layouts/admin")
}

// AdminAddPlan creates a new plan under a product
func AdminAddPlan(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	prodIDStr := c.FormValue("product_id")
	prodID, _ := strconv.Atoi(prodIDStr)
	name := strings.TrimSpace(c.FormValue("name"))
	duration := strings.TrimSpace(c.FormValue("duration"))
	durCategory := strings.TrimSpace(c.FormValue("duration_category"))
	regularPrice, _ := strconv.ParseFloat(c.FormValue("regular_price"), 64)
	salePrice, _ := strconv.ParseFloat(c.FormValue("sale_price"), 64)
	resellerPrice, _ := strconv.ParseFloat(c.FormValue("reseller_price"), 64)
	sortOrder, _ := strconv.Atoi(c.FormValue("sort_order"))

	if name == "" || salePrice <= 0 {
		return c.Redirect(fmt.Sprintf("/admin/products/%d/plans?error=প্ল্যান+নাম+ও+সঠিক+মূল্য+দিন", prodID))
	}

	if durCategory == "" {
		durCategory = "monthly"
	}
	if resellerPrice <= 0 {
		resellerPrice = salePrice
	}

	plan := models.ProductPlan{
		ProductID:        uint(prodID),
		Name:             name,
		Duration:         duration,
		DurationCategory: durCategory,
		RegularPrice:     regularPrice,
		SalePrice:        salePrice,
		ResellerPrice:    resellerPrice,
		SortOrder:        sortOrder,
		IsActive:         true,
	}

	database.DB.Create(&plan)
	return c.Redirect(fmt.Sprintf("/admin/products/%d/plans?success=নতুন+প্ল্যান+সফলভাবে+যুক্ত+হয়েছে", prodID))
}

// AdminEditPlan updates a plan
func AdminEditPlan(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	planID := c.Params("id")
	prodIDStr := c.FormValue("product_id")
	name := strings.TrimSpace(c.FormValue("name"))
	duration := strings.TrimSpace(c.FormValue("duration"))
	durCategory := strings.TrimSpace(c.FormValue("duration_category"))
	regularPrice, _ := strconv.ParseFloat(c.FormValue("regular_price"), 64)
	salePrice, _ := strconv.ParseFloat(c.FormValue("sale_price"), 64)
	resellerPrice, _ := strconv.ParseFloat(c.FormValue("reseller_price"), 64)
	sortOrder, _ := strconv.Atoi(c.FormValue("sort_order"))

	updates := map[string]interface{}{
		"name":              name,
		"duration":          duration,
		"duration_category": durCategory,
		"regular_price":     regularPrice,
		"sale_price":        salePrice,
		"reseller_price":    resellerPrice,
		"sort_order":        sortOrder,
	}

	database.DB.Model(&models.ProductPlan{}).Where("id = ?", planID).Updates(updates)
	return c.Redirect(fmt.Sprintf("/admin/products/%s/plans?success=প্ল্যান+আপডেট+হয়েছে", prodIDStr))
}

// AdminDeletePlan toggles plan inactive
func AdminDeletePlan(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	planID := c.Params("id")
	prodIDStr := c.FormValue("product_id")

	database.DB.Model(&models.ProductPlan{}).Where("id = ?", planID).Update("is_active", false)
	return c.Redirect(fmt.Sprintf("/admin/products/%s/plans?success=প্ল্যান+নিষ্ক্রিয়+করা+হয়েছে", prodIDStr))
}

// AdminCoupons lists discount coupons
func AdminCoupons(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	var coupons []models.Coupon
	database.DB.Order("id desc").Find(&coupons)

	return c.Render("admin/coupons", fiber.Map{
		"Title":   "Coupons & Discounts — Elevate Admin",
		"Admin":   admin,
		"Coupons": coupons,
		"Success": c.Query("success"),
		"Error":   c.Query("error"),
	}, "layouts/admin")
}

// AdminAddCoupon creates a new discount coupon
func AdminAddCoupon(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	code := strings.ToUpper(strings.TrimSpace(c.FormValue("code")))
	cType := strings.TrimSpace(c.FormValue("type"))
	valStr := strings.TrimSpace(c.FormValue("value"))
	minSpendStr := strings.TrimSpace(c.FormValue("min_spend"))
	maxDiscStr := strings.TrimSpace(c.FormValue("max_discount"))

	val, _ := strconv.ParseFloat(valStr, 64)
	minSpend, _ := strconv.ParseFloat(minSpendStr, 64)
	maxDisc, _ := strconv.ParseFloat(maxDiscStr, 64)

	if code == "" || val <= 0 {
		return c.Redirect("/admin/coupons?error=কোড+ও+ডিসকাউন্টের+সঠিক+মান+দিন")
	}

	coupon := models.Coupon{
		Code:        code,
		Type:        cType,
		Value:       val,
		MinSpend:    minSpend,
		MaxDiscount: maxDisc,
		IsActive:    true,
	}

	if err := database.DB.Create(&coupon).Error; err != nil {
		return c.Redirect("/admin/coupons?error=কুপনটি+তৈরিতে+সমস্যা+হয়েছে+(সম্ভবত+কোডটি+বিদ্যমান)")
	}

	return c.Redirect("/admin/coupons?success=নতুন+কুপন+কোড+তৈরি+হয়েছে")
}

// AdminDeleteCoupon removes a coupon
func AdminDeleteCoupon(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	id := c.Params("id")
	database.DB.Delete(&models.Coupon{}, id)
	return c.Redirect("/admin/coupons?success=কুপন+ডিলিট+হয়েছে")
}

// AdminRedeemCodes manages vouchers and gift cards
func AdminRedeemCodes(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	var codes []models.RedeemCode
	database.DB.Order("id desc").Limit(150).Find(&codes)

	var totalCount, usedCount, unusedCount int64
	var totalAmount float64
	database.DB.Model(&models.RedeemCode{}).Count(&totalCount)
	database.DB.Model(&models.RedeemCode{}).Where("is_used = ?", true).Count(&usedCount)
	database.DB.Model(&models.RedeemCode{}).Where("is_used = ?", false).Count(&unusedCount)
	database.DB.Model(&models.RedeemCode{}).Select("COALESCE(SUM(amount), 0)").Scan(&totalAmount)

	return c.Render("admin/redeem_codes", fiber.Map{
		"Title":       "Redeem Vouchers & Gift Cards — Elevate Admin",
		"Admin":       admin,
		"Codes":       codes,
		"TotalCount":  totalCount,
		"UsedCount":   usedCount,
		"UnusedCount": unusedCount,
		"TotalAmount": totalAmount,
		"Success":     c.Query("success"),
		"Error":       c.Query("error"),
	}, "layouts/admin")
}

// AdminGenerateRedeemCodes bulk-generates gift vouchers
func AdminGenerateRedeemCodes(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	qtyStr := c.FormValue("quantity")
	amtStr := c.FormValue("amount")
	prefix := strings.ToUpper(strings.TrimSpace(c.FormValue("prefix")))

	qty, _ := strconv.Atoi(qtyStr)
	amt, _ := strconv.ParseFloat(amtStr, 64)

	if qty <= 0 || qty > 100 {
		qty = 5
	}
	if amt <= 0 {
		return c.Redirect("/admin/redeem-codes?error=সঠিক+টাকার+পরিমাণ+দিন")
	}
	if prefix == "" {
		prefix = "VAULT-"
	}

	tx := database.DB.Begin()
	for i := 0; i < qty; i++ {
		code := generateRandomCode(prefix, 8)
		rc := models.RedeemCode{
			Code:   code,
			Amount: amt,
			IsUsed: false,
		}
		tx.Create(&rc)
	}
	tx.Commit()

	return c.Redirect(fmt.Sprintf("/admin/redeem-codes?success=%d+টি+গিফট+ভাউচার+কোড+সফলভাবে+জেনারেট+হয়েছে", qty))
}

// AdminSupport manages customer warranty & replacement claims
func AdminSupport(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	statusFilter := c.Query("status", "all")
	query := database.DB.Preload("Order").Preload("User")
	if statusFilter != "all" {
		query = query.Where("status = ?", statusFilter)
	}

	var claims []models.WarrantyClaim
	query.Order("id desc").Find(&claims)

	var pendingCount, resolvedCount, rejectedCount int64
	database.DB.Model(&models.WarrantyClaim{}).Where("status = ?", "pending").Count(&pendingCount)
	database.DB.Model(&models.WarrantyClaim{}).Where("status = ?", "resolved").Count(&resolvedCount)
	database.DB.Model(&models.WarrantyClaim{}).Where("status = ?", "rejected").Count(&rejectedCount)

	return c.Render("admin/support", fiber.Map{
		"Title":         "Warranty & Support Claims — Elevate Admin",
		"Admin":         admin,
		"Claims":        claims,
		"StatusFilter":  statusFilter,
		"PendingCount":  pendingCount,
		"ResolvedCount": resolvedCount,
		"RejectedCount": rejectedCount,
		"Success":       c.Query("success"),
		"Error":         c.Query("error"),
	}, "layouts/admin")
}

// AdminResolveWarrantyClaim handles delivering replacement credentials
func AdminResolveWarrantyClaim(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	claimID := c.Params("id")
	replacementPayload := strings.TrimSpace(c.FormValue("replacement_payload"))
	adminNote := strings.TrimSpace(c.FormValue("admin_note"))
	autoVault := c.FormValue("auto_vault") == "true"

	var claim models.WarrantyClaim
	if err := database.DB.Preload("Order").First(&claim, claimID).Error; err != nil {
		return c.Redirect("/admin/support?error=ক্লেইমটি+পাওয়া+যায়নি")
	}

	tx := database.DB.Begin()

	if autoVault && replacementPayload == "" && claim.Order.ProductPlanID > 0 {
		var stock models.Stock
		if err := tx.Where("product_plan_id = ? AND is_sold = ?", claim.Order.ProductPlanID, false).
			Order("id asc").First(&stock).Error; err == nil {
			now := time.Now()
			stock.IsSold = true
			stock.SoldAt = &now
			stock.OrderNumber = fmt.Sprintf("REPLACE-%s", claim.OrderNumber)
			tx.Save(&stock)

			replacementPayload = stock.ItemContent
		}
	}

	if replacementPayload == "" {
		tx.Rollback()
		return c.Redirect("/admin/support?error=দয়া+করে+নতুন+ক্রেডেনশিয়াল+লিখুন+অথবা+ভল্ট+সিলেক্ট+করুন")
	}

	claim.Status = "resolved"
	claim.ReplacementPayload = replacementPayload
	claim.AdminNote = adminNote
	claim.UpdatedAt = time.Now()
	tx.Save(&claim)

	tx.Commit()

	return c.Redirect("/admin/support?success=রিপ্লেসমেন্ট+সফলভাবে+সরবরাহ+করা+হয়েছে")
}

// AdminRejectWarrantyClaim rejects a claim
func AdminRejectWarrantyClaim(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	claimID := c.Params("id")
	adminNote := strings.TrimSpace(c.FormValue("admin_note"))

	database.DB.Model(&models.WarrantyClaim{}).Where("id = ?", claimID).Updates(map[string]interface{}{
		"status":     "rejected",
		"admin_note": adminNote,
		"updated_at": time.Now(),
	})

	return c.Redirect("/admin/support?success=ক্লেইম+রিজেক্ট+করা+হয়েছে")
}

// AdminTestTelegram tests bot token and chat ID
func AdminTestTelegram(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Status(401).JSON(fiber.Map{"success": false, "message": "Unauthorized"})
	}

	token := strings.TrimSpace(c.FormValue("telegram_bot_token"))
	chatID := strings.TrimSpace(c.FormValue("telegram_chat_id"))

	if token == "" {
		token = database.GetSetting("telegram_bot_token", "")
	}
	if chatID == "" {
		chatID = database.GetSetting("telegram_chat_id", "")
	}

	ok, msg := services.TestTelegramConnection(token, chatID)
	return c.JSON(fiber.Map{
		"success": ok,
		"message": msg,
	})
}
