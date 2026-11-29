package handlers

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
	"github.com/gofiber/fiber/v2"
	"gorm.io/gorm"
)

func AdminLoginPage(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin != nil {
		return c.Redirect("/admin/stock-vault")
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

	return c.Redirect("/admin/stock-vault")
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
