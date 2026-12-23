package handlers

import (
	"bytes"
	"crypto/rand"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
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
	email := strings.ToLower(strings.TrimSpace(c.FormValue("email")))
	password := strings.TrimSpace(c.FormValue("password"))

	var user models.User
	if err := database.DB.Where("LOWER(email) = ? AND role = ?", email, "admin").First(&user).Error; err != nil {
		return c.Redirect("/admin/login?error=এডমিন+লগইন+ব্যর্থ+হয়েছে")
	}

	if !database.CheckPassword(password, user.Password) {
		return c.Redirect("/admin/login?error=এডমিন+লগইন+ব্যর্থ+হয়েছে")
	}

	if user.IsSuspended {
		return c.Redirect("/admin/login?error=অ্যাকাউন্টটি+সাসপেন্ড+করা+হয়েছে")
	}

	if user.TwoFactorEnabled {
		c.Cookie(&fiber.Cookie{
			Name:     "vault_2fa_uid",
			Value:    signUserID(user.ID),
			Expires:  time.Now().Add(5 * time.Minute),
			HTTPOnly: true,
			Secure:   isHTTPSRequest(c),
			SameSite: "Lax",
		})
		return c.Redirect("/login/2fa?redirect=/admin/dashboard")
	}

	SetSessionCookie(c, user.ID, 7*24*time.Hour)

	return c.Redirect("/admin/dashboard")
}

// AdminDashboard provides comprehensive business overview, metrics & live sales stats
func AdminDashboard(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	now := time.Now()
	todayStart := now.Truncate(24 * time.Hour)
	weekStart := now.AddDate(0, 0, -6)
	weekStart = time.Date(weekStart.Year(), weekStart.Month(), weekStart.Day(), 0, 0, 0, 0, now.Location())
	monthStart := now.AddDate(0, 0, -29)

	// Single aggregated query for all order metrics (replaces 7 sequential round-trips!)
	type orderStatsRow struct {
		TotalSales      float64 `gorm:"column:total_sales"`
		TodaySales      float64 `gorm:"column:today_sales"`
		WeekSales       float64 `gorm:"column:week_sales"`
		MonthSales      float64 `gorm:"column:month_sales"`
		TotalOrders     int64   `gorm:"column:total_orders"`
		CompletedOrders int64   `gorm:"column:completed_orders"`
		PendingOrders   int64   `gorm:"column:pending_orders"`
	}
	var osr orderStatsRow
	database.DB.Model(&models.Order{}).Select(`
		COALESCE(SUM(CASE WHEN payment_status = 'paid' THEN total_amount ELSE 0 END), 0) AS total_sales,
		COALESCE(SUM(CASE WHEN payment_status = 'paid' AND created_at >= ? THEN total_amount ELSE 0 END), 0) AS today_sales,
		COALESCE(SUM(CASE WHEN payment_status = 'paid' AND created_at >= ? THEN total_amount ELSE 0 END), 0) AS week_sales,
		COALESCE(SUM(CASE WHEN payment_status = 'paid' AND created_at >= ? THEN total_amount ELSE 0 END), 0) AS month_sales,
		COUNT(*) AS total_orders,
		COALESCE(SUM(CASE WHEN order_status = 'completed' THEN 1 ELSE 0 END), 0) AS completed_orders,
		COALESCE(SUM(CASE WHEN payment_status = 'pending' OR order_status = 'processing' THEN 1 ELSE 0 END), 0) AS pending_orders
	`, todayStart, weekStart, monthStart).Scan(&osr)
	totalSales := osr.TotalSales
	todaySales := osr.TodaySales
	weekSales := osr.WeekSales
	monthSales := osr.MonthSales
	totalOrdersCount := osr.TotalOrders
	completedOrdersCount := osr.CompletedOrders
	pendingOrdersCount := osr.PendingOrders

	type userStatsRow struct {
		TotalUsers     int64 `gorm:"column:total_users"`
		TotalResellers int64 `gorm:"column:total_resellers"`
	}
	var usr userStatsRow
	database.DB.Model(&models.User{}).Select(`
		COUNT(*) AS total_users,
		COALESCE(SUM(CASE WHEN role = 'reseller' THEN 1 ELSE 0 END), 0) AS total_resellers
	`).Scan(&usr)
	totalUsersCount := usr.TotalUsers
	totalResellersCount := usr.TotalResellers

	type stockStatsRow struct {
		TotalStocks     int64 `gorm:"column:total_stocks"`
		AvailableStocks int64 `gorm:"column:available_stocks"`
		SoldStocks      int64 `gorm:"column:sold_stocks"`
	}
	var ssr stockStatsRow
	database.DB.Model(&models.Stock{}).Select(`
		COUNT(*) AS total_stocks,
		COALESCE(SUM(CASE WHEN is_sold = false THEN 1 ELSE 0 END), 0) AS available_stocks,
		COALESCE(SUM(CASE WHEN is_sold = true THEN 1 ELSE 0 END), 0) AS sold_stocks
	`).Scan(&ssr)
	totalStocksCount := ssr.TotalStocks
	availableStocksCount := ssr.AvailableStocks
	soldStocksCount := ssr.SoldStocks

	var pendingClaimsCount int64
	database.DB.Model(&models.WarrantyClaim{}).Where("status = ?", "pending").Count(&pendingClaimsCount)

	var recentOrders []models.Order
	database.DB.Preload("ProductPlan.Product").Order("id desc").Limit(8).Find(&recentOrders)

	// Cost, Net Profit, 7-day Sales Analytics
	var totalCost float64
	database.DB.Table("orders").
		Joins("LEFT JOIN product_plans ON product_plans.id = orders.product_plan_id").
		Where("orders.payment_status = ?", "paid").
		Select("COALESCE(SUM(COALESCE(product_plans.cost_price, 0) * CASE WHEN orders.quantity > 1 THEN orders.quantity ELSE 1 END), 0)").
		Scan(&totalCost)
	netProfit := totalSales - totalCost

	var totalExpenses float64
	database.DB.Model(&models.Expense{}).Select("COALESCE(SUM(amount), 0)").Scan(&totalExpenses)
	var expensesList []models.Expense
	database.DB.Order("id desc").Limit(15).Find(&expensesList)
	netProfit = netProfit - totalExpenses

	type dayBar struct {
		Label     string
		Revenue   float64
		Profit    float64
		HeightPct int
	}
	var paidWeekOrders []models.Order
	database.DB.Preload("ProductPlan").Where("payment_status = ? AND created_at >= ?", "paid", weekStart).Find(&paidWeekOrders)
	revByDay := make(map[string]float64)
	profByDay := make(map[string]float64)
	for _, o := range paidWeekOrders {
		k := o.CreatedAt.Format("02 Jan")
		revByDay[k] += o.TotalAmount
		qty := o.Quantity
		if qty <= 0 {
			qty = 1
		}
		profByDay[k] += o.TotalAmount - (o.ProductPlan.CostPrice * float64(qty))
	}
	var chartDays []dayBar
	maxRev := 1.0
	for i := 0; i < 7; i++ {
		d := weekStart.AddDate(0, 0, i)
		lbl := d.Format("02 Jan")
		r := revByDay[lbl]
		if r > maxRev {
			maxRev = r
		}
		chartDays = append(chartDays, dayBar{Label: lbl, Revenue: r, Profit: profByDay[lbl]})
	}
	for i := range chartDays {
		pct := int((chartDays[i].Revenue / maxRev) * 100)
		if chartDays[i].Revenue > 0 && pct < 10 {
			pct = 10
		}
		chartDays[i].HeightPct = pct
	}

	type topProductRow struct {
		ProductName string  `gorm:"column:product_name"`
		OrderCount  int64   `gorm:"column:order_count"`
		Revenue     float64 `gorm:"column:revenue"`
	}
	var topProducts []topProductRow
	database.DB.Model(&models.Order{}).
		Select("product_name, COUNT(*) as order_count, COALESCE(SUM(total_amount), 0) as revenue").
		Where("payment_status = ?", "paid").
		Group("product_name").
		Order("revenue desc").
		Limit(5).
		Scan(&topProducts)

	// Low stock plans (unsold stock <= 2)
	var allPlans []models.ProductPlan
	database.DB.Preload("Product").Where("is_active = ?", true).Find(&allPlans)
	dashPlanIDs := make([]uint, 0, len(allPlans))
	for _, p := range allPlans {
		dashPlanIDs = append(dashPlanIDs, p.ID)
	}
	dashAvailMap, _ := database.GetStockCountsByPlanIDs(dashPlanIDs)
	var lowStockPlans []models.ProductPlan
	for _, p := range allPlans {
		count := dashAvailMap[p.ID]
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
		"WeekSales":            weekSales,
		"MonthSales":           monthSales,
		"TotalCost":            totalCost + totalExpenses,
		"TotalExpenses":        totalExpenses,
		"ExpensesList":         expensesList,
		"NetProfit":            netProfit,
		"ChartDays":            chartDays,
		"TopProducts":          topProducts,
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
	vaultPlanIDs := make([]uint, 0, len(plans))
	for i := range plans {
		vaultPlanIDs = append(vaultPlanIDs, plans[i].ID)
	}
	availMap, totalMap := database.GetStockCountsByPlanIDs(vaultPlanIDs)
	for i := range plans {
		plans[i].AvailableStockCount = availMap[plans[i].ID]
		plans[i].TotalStockCount = totalMap[plans[i].ID]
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

	// Calculate overall vault stats in 1 query (replaces 3 sequential COUNT queries)
	type vaultStatsRow struct {
		TotalStocks     int64 `gorm:"column:total_stocks"`
		AvailableStocks int64 `gorm:"column:available_stocks"`
		SoldStocks      int64 `gorm:"column:sold_stocks"`
	}
	var vsr vaultStatsRow
	database.DB.Model(&models.Stock{}).Select(`
		COUNT(*) AS total_stocks,
		COALESCE(SUM(CASE WHEN is_sold = false THEN 1 ELSE 0 END), 0) AS available_stocks,
		COALESCE(SUM(CASE WHEN is_sold = true THEN 1 ELSE 0 END), 0) AS sold_stocks
	`).Scan(&vsr)
	totalStocksCount := vsr.TotalStocks
	availableStocksCount := vsr.AvailableStocks
	soldStocksCount := vsr.SoldStocks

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

	if fh, errFile := c.FormFile("stock_file"); errFile == nil && fh != nil && fh.Size > 0 {
		if f, openErr := fh.Open(); openErr == nil {
			buf, _ := io.ReadAll(io.LimitReader(f, 5<<20)) // cap at 5MB to prevent OOM
			_ = f.Close()
			if len(buf) > 0 {
				if contentRaw != "" {
					contentRaw += "\n" + string(buf)
				} else {
					contentRaw = string(buf)
				}
			}
		}
	}

	planID, err := strconv.Atoi(planIDStr)
	if err != nil || planID == 0 || contentRaw == "" {
		return c.Redirect("/admin/stock-vault?error=প্ল্যান+এবং+স্টক+আইডি+পাস+দিন")
	}

	// Deduplicate against existing unsold stocks for this plan
	var existingContents []string
	database.DB.Model(&models.Stock{}).Where("product_plan_id = ? AND is_sold = ?", planID, false).Pluck("item_content", &existingContents)
	seen := make(map[string]bool, len(existingContents))
	for _, ec := range existingContents {
		seen[strings.TrimSpace(ec)] = true
	}

	// Split by newline for bulk insert
	lines := strings.Split(strings.ReplaceAll(contentRaw, "\r\n", "\n"), "\n")
	now := time.Now()
	var stocksToCreate []models.Stock
	var skippedDupes int

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if seen[trimmed] {
			skippedDupes++
			continue
		}
		seen[trimmed] = true
		stocksToCreate = append(stocksToCreate, models.Stock{
			ProductPlanID: uint(planID),
			ItemContent:   trimmed,
			IsSold:        false,
			CreatedAt:     now,
		})
	}

	count := len(stocksToCreate)
	if count > 0 {
		if err := database.DB.CreateInBatches(&stocksToCreate, 100).Error; err != nil {
			return c.Redirect(fmt.Sprintf("/admin/stock-vault?plan_id=%d&error=স্টক+সেভ+করতে+সমস্যা+হয়েছে", planID))
		}
	}

	// Auto-fulfill pending pre-orders on this plan!
	var pendingPreorders []models.Order
	database.DB.Where("product_plan_id = ? AND order_status = 'preorder'", planID).Order("id asc").Find(&pendingPreorders)
	var fulfilledPreordersCount int
	for i := range pendingPreorders {
		po := &pendingPreorders[i]
		reqQty := po.Quantity
		if reqQty <= 0 {
			reqQty = 1
		}
		tx := database.DB.Begin()
		var availStocks []models.Stock
		withStockLock(tx).Where("product_plan_id = ? AND is_sold = ?", planID, false).Order("id asc").Limit(reqQty).Find(&availStocks)
		if len(availStocks) == reqQty {
			nowTime := time.Now()
			var payloads []string
			stockIDs := make([]uint, 0, len(availStocks))
			for j := range availStocks {
				stockIDs = append(stockIDs, availStocks[j].ID)
				if reqQty > 1 {
					payloads = append(payloads, fmt.Sprintf("আইটেম #%d:\n%s", j+1, availStocks[j].ItemContent))
				} else {
					payloads = append(payloads, availStocks[j].ItemContent)
				}
			}
			tx.Model(&models.Stock{}).Where("id IN ?", stockIDs).Updates(map[string]interface{}{
				"is_sold":      true,
				"sold_at":      &nowTime,
				"order_number": po.OrderNumber,
			})

			po.DeliveredPayload = strings.Join(payloads, "\n\n-------------------------\n\n")
			po.OrderStatus = "completed"
			po.PaymentStatus = "paid"
			tx.Save(po)
			tx.Commit()
			sendOrderEmailIfPossible(*po)
			fulfilledPreordersCount++
		} else {
			tx.Rollback()
		}
	}

	InvalidateStoreCache()

	// Notify waiting "Notify Me" subscribers if stock was added
	if count > 0 {
		var subs []models.StockNotification
		database.DB.Where("product_plan_id = ? AND notified = ?", planID, false).Find(&subs)
		if len(subs) > 0 {
			var planInfo models.ProductPlan
			database.DB.Preload("Product").First(&planInfo, planID)
			prodURL := fmt.Sprintf("https://vpnstore.top/product/%s", planInfo.Product.Slug)
			for _, sub := range subs {
				services.DispatchEmail(sub.Email, fmt.Sprintf("স্টক এসেছে: %s (%s) — Elevate Vault", planInfo.Product.Name, planInfo.Name), fmt.Sprintf(`
					<div style="font-family:sans-serif;max-width:520px;margin:auto;padding:24px;border:1px solid #e2e8f0;border-radius:16px;">
						<h2 style="color:#009b4d;">সুখবর! আপনার পছন্দের প্রোডাক্ট এখন স্টকে আছে</h2>
						<p><strong>%s — %s</strong> এখন ইনস্ট্যান্ট ডেলিভারির জন্য প্রস্তুত।</p>
						<a href="%s" style="display:inline-block;background:#009b4d;color:#fff;padding:12px 24px;border-radius:10px;text-decoration:none;font-weight:bold;margin:12px 0;">এখনই অর্ডার করুন →</a>
					</div>
				`, esc(planInfo.Product.Name), esc(planInfo.Name), esc(prodURL)))
			}
			database.DB.Model(&models.StockNotification{}).Where("product_plan_id = ? AND notified = ?", planID, false).Update("notified", true)
		}
	}

	successMsg := fmt.Sprintf("সফলভাবে %dটি স্টক ভল্টে যোগ করা হয়েছে!", count)
	if skippedDupes > 0 {
		successMsg += fmt.Sprintf(" (%dটি ডুপ্লিকেট বাদ দেওয়া হয়েছে)", skippedDupes)
	}
	if fulfilledPreordersCount > 0 {
		successMsg += fmt.Sprintf(" সাথে %dটি প্রি-অর্ডার স্বয়ংক্রিয়ভাবে ডেলিভারি সম্পন্ন হয়েছে!", fulfilledPreordersCount)
	}

	return c.Redirect(fmt.Sprintf("/admin/stock-vault?plan_id=%d&success=%s", planID, successMsg))
}

// AdminDeleteStock removes an unsold stock entry
func AdminDeleteStock(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "Unauthorized"})
		}
		return c.Redirect("/admin/login")
	}

	stockID := c.Params("id")
	var stock models.Stock
	deleted := false
	if err := database.DB.First(&stock, stockID).Error; err == nil {
		if !stock.IsSold {
			database.DB.Delete(&stock)
			InvalidateStoreCache()
			deleted = true
		}
	}

	if isFetchRequest(c) {
		if !deleted {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": "বিক্রিত বা অনুপস্থিত স্টক ডিলিট করা যাবে না"})
		}
		return c.JSON(fiber.Map{"ok": true, "id": stock.ID, "message": "স্টকটি সফলভাবে মুছে ফেলা হয়েছে।"})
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
	userIDFilter := c.Query("user_id")
	searchQ := strings.TrimSpace(c.Query("q"))
	ordersQuery := database.DB.Preload("ProductPlan.Product").Preload("User")

	if statusFilter != "all" {
		ordersQuery = ordersQuery.Where("order_status = ?", statusFilter)
	}
	if userIDFilter != "" {
		ordersQuery = ordersQuery.Where("user_id = ?", userIDFilter)
	}
	if searchQ != "" {
		like := "%" + strings.ToLower(searchQ) + "%"
		ordersQuery = ordersQuery.Where("LOWER(order_number) LIKE ? OR LOWER(customer_phone) LIKE ? OR LOWER(customer_email) LIKE ?", like, like, like)
	}

	var orders []models.Order
	ordersQuery.Order("id desc").Limit(250).Find(&orders)

	return c.Render("admin/orders", fiber.Map{
		"Title":        "Order Management — Elevate Admin",
		"Admin":        admin,
		"Orders":       orders,
		"StatusFilter": statusFilter,
		"UserIDFilter": userIDFilter,
		"Success":      c.Query("success"),
	}, "layouts/admin")
}

// AdminApproveOrder approves pending payment and issues stock idempotently
func AdminApproveOrder(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "Unauthorized"})
		}
		return c.Redirect("/admin/login")
	}

	orderID := c.Params("id")
	tx := database.DB.Begin()
	var order models.Order
	if err := withRowLock(tx).Preload("ProductPlan.Product").First(&order, orderID).Error; err != nil {
		tx.Rollback()
		if isFetchRequest(c) {
			return c.Status(404).JSON(fiber.Map{"ok": false, "message": "অর্ডার পাওয়া যায়নি"})
		}
		return c.Redirect("/admin/orders?error=অর্ডার+পাওয়া+যায়নি")
	}

	if order.PaymentStatus == "paid" && order.OrderStatus == "completed" {
		tx.Rollback()
		if isFetchRequest(c) {
			return c.JSON(fiber.Map{
				"ok":                true,
				"already_completed": true,
				"order_id":          order.ID,
				"order_status":      order.OrderStatus,
				"delivered_payload": order.DeliveredPayload,
				"message":           "অর্ডারটি ইতিমধ্যে সম্পন্ন হয়েছে।",
			})
		}
		return c.Redirect("/admin/orders?success=অর্ডারটি+ইতিমধ্যে+সম্পন্ন+হয়েছে")
	}

	order.PaymentStatus = "paid"

	// If auto delivery, assign available stock if not already assigned
	if order.DeliveredPayload == "" && order.ProductPlan.Product.DeliveryType == "auto" {
		reqQty := order.Quantity
		if reqQty <= 0 {
			reqQty = 1
		}
		var stocks []models.Stock
		withStockLock(tx).Where("product_plan_id = ? AND is_sold = ?", order.ProductPlanID, false).
			Order("id asc").Limit(reqQty).Find(&stocks)
		if len(stocks) > 0 {
			now := time.Now()
			var payloads []string
			stockIDs := make([]uint, 0, len(stocks))
			for i := range stocks {
				stockIDs = append(stockIDs, stocks[i].ID)
				payloads = append(payloads, stocks[i].ItemContent)
			}
			tx.Model(&models.Stock{}).Where("id IN ?", stockIDs).Updates(map[string]interface{}{
				"is_sold":      true,
				"sold_at":      &now,
				"order_number": order.OrderNumber,
			})

			order.DeliveredPayload = strings.Join(payloads, "\n")
			order.OrderStatus = "completed"
		}
	} else {
		order.OrderStatus = "completed"
	}

	tx.Save(&order)
	tx.Commit()

	InvalidateStoreCache()
	sendOrderEmailIfPossible(order)

	if isFetchRequest(c) {
		return c.JSON(fiber.Map{
			"ok":                true,
			"order_id":          order.ID,
			"order_status":      order.OrderStatus,
			"delivered_payload": order.DeliveredPayload,
			"message":           "অর্ডার অনুমোদিত এবং স্টক ডেলিভার হয়েছে!",
		})
	}
	return c.Redirect("/admin/orders?success=অর্ডার+অনুমোদিত+এবং+স্টক+ডেলিভার+হয়েছে")
}

// AdminSendExpiryReminders emails renewal reminders for 30-day orders nearing expiration
func AdminSendExpiryReminders(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	windowStart := time.Now().AddDate(0, 0, -30)
	windowEnd := time.Now().AddDate(0, 0, -27)

	var orders []models.Order
	database.DB.Preload("ProductPlan.Product").
		Where("order_status = ? AND expiry_reminder_sent = ? AND created_at BETWEEN ? AND ?", "completed", false, windowStart, windowEnd).
		Limit(100).
		Find(&orders)

	sent := 0
	for _, ord := range orders {
		if ord.CustomerEmail == "" {
			continue
		}
		renewURL := "https://vpnstore.top/product/" + ord.ProductPlan.Product.Slug
		services.DispatchEmail(ord.CustomerEmail, fmt.Sprintf("মেয়াদ শেষের রিমাইন্ডার: %s — Elevate Vault", ord.ProductName), fmt.Sprintf(`
			<div style="font-family:sans-serif;max-width:520px;margin:auto;padding:24px;border:1px solid #e2e8f0;border-radius:16px;">
				<h2 style="color:#009b4d;">আপনার সাবস্ক্রিপশনের মেয়াদ প্রায় শেষ!</h2>
				<p>হ্যালো %s, আপনার <strong>%s (%s)</strong> অর্ডার (#%s)-এর মেয়াদ খুব শীঘ্রই শেষ হতে যাচ্ছে।</p>
				<a href="%s" style="display:inline-block;background:#009b4d;color:#fff;padding:12px 24px;border-radius:10px;text-decoration:none;font-weight:bold;margin:12px 0;">১-ক্লিকে রিনিউ করুন →</a>
			</div>
		`, esc(ord.CustomerName), esc(ord.ProductName), esc(ord.PlanName), esc(ord.OrderNumber), esc(renewURL)))
		database.DB.Model(&models.Order{}).Where("id = ?", ord.ID).Update("expiry_reminder_sent", true)
		sent++
	}

	return c.Redirect(fmt.Sprintf("/admin/orders?success=%d+জন+কাস্টমারকে+মেয়াদ+শেষের+রিমাইন্ডার+ইমেইল+পাঠানো+হয়েছে", sent))
}

// FormatTimeAgo formats a time into a human-readable relative string
func FormatTimeAgo(t time.Time) string {
	diff := time.Since(t)
	if diff < time.Minute {
		return "just now"
	} else if diff < time.Hour {
		mins := int(diff.Minutes())
		if mins <= 1 {
			return "1 min ago"
		}
		return fmt.Sprintf("%d mins ago", mins)
	} else if diff < 24*time.Hour {
		hours := int(diff.Hours())
		if hours <= 1 {
			return "1 hour ago"
		}
		return fmt.Sprintf("%d hours ago", hours)
	} else if diff < 30*24*time.Hour {
		days := int(diff.Hours() / 24)
		if days <= 1 {
			return "1 day ago"
		}
		return fmt.Sprintf("%d days ago", days)
	}
	return t.Format("Jan 02, 2006")
}

// AdminUsers lists registered users with full zero-bot/pterodactyl metrics
func AdminUsers(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	search := strings.TrimSpace(c.Query("q"))
	roleFilter := strings.TrimSpace(c.Query("role"))
	statusFilter := strings.TrimSpace(c.Query("status"))

	query := database.DB.Model(&models.User{})
	if search != "" {
		like := "%" + strings.ToLower(search) + "%"
		query = query.Where("LOWER(name) LIKE ? OR LOWER(email) LIKE ? OR LOWER(phone) LIKE ?", like, like, like)
	}
	if roleFilter != "" && roleFilter != "all" {
		query = query.Where("role = ?", roleFilter)
	}
	if statusFilter == "active" {
		query = query.Where("is_suspended = ?", false)
	} else if statusFilter == "suspended" {
		query = query.Where("is_suspended = ?", true)
	}

	var users []models.User
	query.Order("id desc").Limit(250).Find(&users)

	type usersSummaryRow struct {
		TotalUsers     int64   `gorm:"column:total_users"`
		TotalWalletSum float64 `gorm:"column:total_wallet_sum"`
		ActiveUsers    int64   `gorm:"column:active_users"`
		SuspendedUsers int64   `gorm:"column:suspended_users"`
	}
	var usrSummary usersSummaryRow
	database.DB.Model(&models.User{}).Select(`
		COUNT(*) AS total_users,
		COALESCE(SUM(wallet_balance), 0) AS total_wallet_sum,
		COALESCE(SUM(CASE WHEN is_suspended = false THEN 1 ELSE 0 END), 0) AS active_users,
		COALESCE(SUM(CASE WHEN is_suspended = true THEN 1 ELSE 0 END), 0) AS suspended_users
	`).Scan(&usrSummary)
	totalUsersCount := usrSummary.TotalUsers
	totalWalletSum := usrSummary.TotalWalletSum
	activeUsersCount := usrSummary.ActiveUsers
	suspendedUsersCount := usrSummary.SuspendedUsers

	var totalPlatformPaid float64
	database.DB.Model(&models.Order{}).Where("payment_status = ?", "paid").Select("COALESCE(SUM(total_amount), 0)").Scan(&totalPlatformPaid)

	// Batched aggregates (eliminates 3*N N+1 queries)
	userIDs := make([]uint, 0, len(users))
	for i := range users {
		userIDs = append(userIDs, users[i].ID)
	}
	paidMap := make(map[uint]float64, len(userIDs))
	orderCountMap := make(map[uint]int64, len(userIDs))
	lastPaidMap := make(map[uint]time.Time, len(userIDs))
	if len(userIDs) > 0 {
		type paidAggRow struct {
			UserID    uint    `gorm:"column:user_id"`
			TotalPaid float64 `gorm:"column:total_paid"`
		}
		var paidRows []paidAggRow
		database.DB.Model(&models.Order{}).
			Select("user_id, COALESCE(SUM(total_amount), 0) as total_paid").
			Where("user_id IN ? AND payment_status = ?", userIDs, "paid").
			Group("user_id").
			Scan(&paidRows)
		for _, r := range paidRows {
			paidMap[r.UserID] = r.TotalPaid
		}

		type countAggRow struct {
			UserID uint  `gorm:"column:user_id"`
			Cnt    int64 `gorm:"column:cnt"`
		}
		var countRows []countAggRow
		database.DB.Model(&models.Order{}).
			Select("user_id, COUNT(*) as cnt").
			Where("user_id IN ?", userIDs).
			Group("user_id").
			Scan(&countRows)
		for _, r := range countRows {
			orderCountMap[r.UserID] = r.Cnt
		}

		var latestPaidOrders []models.Order
		database.DB.Select("user_id, created_at").
			Where("id IN (?)", database.DB.Model(&models.Order{}).Select("MAX(id)").Where("user_id IN ? AND payment_status = ?", userIDs, "paid").Group("user_id")).
			Find(&latestPaidOrders)
		for _, lo := range latestPaidOrders {
			if lo.UserID != nil {
				lastPaidMap[*lo.UserID] = lo.CreatedAt
			}
		}
	}

	for i := range users {
		u := &users[i]
		u.TotalPaid = paidMap[u.ID]
		if lastT, ok := lastPaidMap[u.ID]; ok {
			u.LastPaidText = "last " + FormatTimeAgo(lastT)
		} else {
			u.LastPaidText = "—"
		}
		u.ActiveOrdersCount = orderCountMap[u.ID]

		// 3. LastSeenText
		if u.LastSeenAt != nil {
			if time.Since(*u.LastSeenAt) < 5*time.Minute {
				u.LastSeenText = "seen just now"
			} else {
				u.LastSeenText = "seen " + FormatTimeAgo(*u.LastSeenAt)
			}
		} else {
			u.LastSeenText = "seen " + FormatTimeAgo(u.CreatedAt)
		}

		// 4. JoinedText
		u.JoinedText = fmt.Sprintf("%s (%s)", u.CreatedAt.Format("Jan 02, 2006"), FormatTimeAgo(u.CreatedAt))

		// 5. Flags
		if u.Flags == "" {
			if strings.HasSuffix(strings.ToLower(u.Email), "@gmail.com") {
				u.Flags = "VerifiedGoogle"
			} else {
				u.Flags = "Verified"
			}
		}
	}

	return c.Render("admin/users", fiber.Map{
		"Title":               "Users & Client Management — Elevate Admin",
		"Admin":               admin,
		"Users":               users,
		"TotalUsersCount":     totalUsersCount,
		"ActiveUsersCount":    activeUsersCount,
		"SuspendedUsersCount": suspendedUsersCount,
		"TotalWalletSum":      totalWalletSum,
		"TotalPlatformPaid":   totalPlatformPaid,
		"Search":              search,
		"RoleFilter":          roleFilter,
		"StatusFilter":        statusFilter,
		"Success":             c.Query("success"),
		"Error":               c.Query("error"),
	}, "layouts/admin")
}

// AdminSuspendUser suspends account with a reason note
func AdminSuspendUser(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "Unauthorized"})
		}
		return c.Redirect("/admin/login")
	}
	userID := c.Params("id")
	reason := strings.TrimSpace(c.FormValue("reason"))
	if reason == "" {
		reason = "অ্যাকাউন্ট নিয়ম লঙ্ঘনের কারণে সাময়িক স্থগিত করা হয়েছে।"
	}

	var user models.User
	if err := database.DB.First(&user, userID).Error; err != nil {
		if isFetchRequest(c) {
			return c.Status(404).JSON(fiber.Map{"ok": false, "message": "ইউজার পাওয়া যায়নি"})
		}
		return c.Redirect("/admin/users?error=ইউজার+পাওয়া+যায়নি")
	}

	if user.Role == "admin" && user.ID == admin.ID {
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": "নিজের এডমিন আইডি সাসপেন্ড করা সম্ভব নয়"})
		}
		return c.Redirect("/admin/users?error=নিজের+এডমিন+আইডি+সাসপেন্ড+করা+সম্ভব+নয়")
	}

	now := time.Now()
	user.IsSuspended = true
	user.SuspendedReason = reason
	user.SuspendedAt = &now
	database.DB.Save(&user)
	InvalidateUserCache(user.ID)

	msg := fmt.Sprintf("ইউজার %s-কে সাসপেন্ড করা হয়েছে।", user.Name)
	if isFetchRequest(c) {
		return c.JSON(fiber.Map{"ok": true, "id": user.ID, "suspended": true, "reason": reason, "message": msg})
	}
	return c.Redirect(fmt.Sprintf("/admin/users?success=ইউজার+%s-কে+সাসপেন্ড+করা+হয়েছে।+নোট:+%s", user.Name, reason))
}

// AdminUnsuspendUser removes suspension with an unsuspend note
func AdminUnsuspendUser(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "Unauthorized"})
		}
		return c.Redirect("/admin/login")
	}
	userID := c.Params("id")
	note := strings.TrimSpace(c.FormValue("note"))

	var user models.User
	if err := database.DB.First(&user, userID).Error; err != nil {
		if isFetchRequest(c) {
			return c.Status(404).JSON(fiber.Map{"ok": false, "message": "ইউজার পাওয়া যায়নি"})
		}
		return c.Redirect("/admin/users?error=ইউজার+পাওয়া+যায়নি")
	}

	user.IsSuspended = false
	user.SuspendedReason = ""
	user.SuspendedAt = nil
	database.DB.Save(&user)
	InvalidateUserCache(user.ID)

	msg := fmt.Sprintf("ইউজার %s-এর সাসপেনশন সফলভাবে প্রত্যাহার করা হয়েছে।", user.Name)
	if note != "" {
		msg += " নোট: " + note
	}
	if isFetchRequest(c) {
		return c.JSON(fiber.Map{"ok": true, "id": user.ID, "suspended": false, "message": msg})
	}
	return c.Redirect("/admin/users?success=" + msg)
}

// AdminAddUserBalance adds funds to user wallet with mandatory audit note
func AdminAddUserBalance(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}
	userID := c.Params("id")
	amountStr := strings.TrimSpace(c.FormValue("amount"))
	note := strings.TrimSpace(c.FormValue("note"))
	if note == "" {
		note = "এডমিন কর্তৃক ম্যানুয়াল ব্যালেন্স ক্রেডিট"
	}

	amount, err := strconv.ParseFloat(amountStr, 64)
	if err != nil || amount != amount || amount <= 0 || amount > 1000000 {
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": "সঠিক টাকার পরিমাণ দিন"})
		}
		return c.Redirect("/admin/users?error=সঠিক+টাকার+পরিমাণ+দিন")
	}

	var user models.User
	if err := database.DB.First(&user, userID).Error; err != nil {
		if isFetchRequest(c) {
			return c.Status(404).JSON(fiber.Map{"ok": false, "message": "ইউজার পাওয়া যায়নি"})
		}
		return c.Redirect("/admin/users?error=ইউজার+পাওয়া+যায়নি")
	}

	tx := database.DB.Begin()
	if err := tx.Model(&models.User{}).Where("id = ?", user.ID).
		Update("wallet_balance", gorm.Expr("wallet_balance + ?", amount)).Error; err != nil {
		tx.Rollback()
		if isFetchRequest(c) {
			return c.Status(500).JSON(fiber.Map{"ok": false, "message": "ব্যালেন্স যোগ ব্যর্থ হয়েছে"})
		}
		return c.Redirect("/admin/users?error=ব্যালেন্স+যোগ+ব্যর্থ+হয়েছে")
	}

	tx.Create(&models.WalletTransaction{
		UserID: user.ID,
		Type:   "deposit",
		Amount: amount,
		Status: "approved",
		TrxID:  fmt.Sprintf("ADM-%d", time.Now().Unix()),
		Note:   fmt.Sprintf("[Admin Add] %s (by %s)", note, admin.Name),
	})
	tx.Commit()
	InvalidateUserCache(user.ID)

	var updatedBal models.User
	database.DB.Select("wallet_balance").First(&updatedBal, user.ID)
	user.WalletBalance = updatedBal.WalletBalance

	if user.Email != "" {
		services.DispatchEmail(user.Email, "ওয়ালেট ব্যালেন্স যুক্ত হয়েছে — Elevate Vault", fmt.Sprintf(`
			<div style="font-family:sans-serif;max-width:520px;margin:auto;padding:24px;border:1px solid #e2e8f0;border-radius:16px;">
				<h2 style="color:#009b4d;">আপনার ওয়ালেটে ব্যালেন্স যুক্ত হয়েছে!</h2>
				<p>হ্যালো %s, আপনার একাউন্টে <strong>৳%.2f</strong> টাকা যুক্ত করা হয়েছে।</p>
				<p>নোট: %s</p>
				<p>বর্তমান ব্যালেন্স: <strong>৳%.2f</strong></p>
			</div>
		`, esc(user.Name), amount, esc(note), user.WalletBalance))
	}

	if c.Get("X-Requested-With") == "fetch" {
		return c.JSON(fiber.Map{
			"ok":          true,
			"new_balance": user.WalletBalance,
			"message":     fmt.Sprintf("%s-এর ওয়ালেটে ৳%.2f যোগ করা হয়েছে।", user.Name, amount),
		})
	}

	return c.Redirect(fmt.Sprintf("/admin/users?success=%s-এর+ওয়ালেটে+৳%.2f+যোগ+করা+হয়েছে।+(নোট:+%s)", user.Name, amount, note))
}

// AdminRemoveUserBalance deducts funds from user wallet atomically with mandatory audit note
func AdminRemoveUserBalance(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "Unauthorized"})
		}
		return c.Redirect("/admin/login")
	}
	userID := c.Params("id")
	amountStr := strings.TrimSpace(c.FormValue("amount"))
	note := strings.TrimSpace(c.FormValue("note"))
	if note == "" {
		note = "এডমিন কর্তৃক ব্যালেন্স সমন্বয় / চার্জব্যাক"
	}

	amount, err := strconv.ParseFloat(amountStr, 64)
	if err != nil || amount != amount || amount <= 0 {
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": "সঠিক টাকার পরিমাণ দিন"})
		}
		return c.Redirect("/admin/users?error=সঠিক+টাকার+পরিমাণ+দিন")
	}

	var user models.User
	if err := database.DB.First(&user, userID).Error; err != nil {
		if isFetchRequest(c) {
			return c.Status(404).JSON(fiber.Map{"ok": false, "message": "ইউজার পাওয়া যায়নি"})
		}
		return c.Redirect("/admin/users?error=ইউজার+পাওয়া+যায়নি")
	}

	if user.WalletBalance < amount {
		amount = user.WalletBalance
	}
	if amount <= 0 {
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": "ইউজারের ওয়ালেটে কোনো ব্যালেন্স নেই"})
		}
		return c.Redirect("/admin/users?error=ইউজারের+ওয়ালেটে+কোনো+ব্যালেন্স+নেই")
	}

	tx := database.DB.Begin()
	res := tx.Model(&models.User{}).Where("id = ? AND wallet_balance >= ?", user.ID, amount).
		Update("wallet_balance", gorm.Expr("wallet_balance - ?", amount))
	if res.Error != nil || res.RowsAffected == 0 {
		tx.Rollback()
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": "ব্যালেন্স কাটা ব্যর্থ হয়েছে"})
		}
		return c.Redirect("/admin/users?error=ব্যালেন্স+কাটা+ব্যর্থ+হয়েছে")
	}

	tx.Create(&models.WalletTransaction{
		UserID: user.ID,
		Type:   "deduct",
		Amount: amount,
		Status: "approved",
		TrxID:  fmt.Sprintf("ADMDED-%d", time.Now().Unix()),
		Note:   fmt.Sprintf("[Admin Deduct] %s (by %s)", note, admin.Name),
	})
	tx.Commit()
	InvalidateUserCache(user.ID)

	var updated models.User
	database.DB.Select("wallet_balance").First(&updated, user.ID)
	msg := fmt.Sprintf("%s-এর ওয়ালেট থেকে ৳%.2f কেটে নেওয়া হয়েছে।", user.Name, amount)
	if isFetchRequest(c) {
		return c.JSON(fiber.Map{"ok": true, "id": user.ID, "new_balance": updated.WalletBalance, "message": msg})
	}
	return c.Redirect(fmt.Sprintf("/admin/users?success=%s-এর+ওয়ালেট+থেকে+৳%.2f+কেটে+নেওয়া+হয়েছে।+(নোট:+%s)", user.Name, amount, note))
}

// AdminResetUserPassword sets or auto-generates a new password for the user
func AdminResetUserPassword(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "Unauthorized"})
		}
		return c.Redirect("/admin/login")
	}
	userID := c.Params("id")
	newPassword := strings.TrimSpace(c.FormValue("new_password"))
	if newPassword == "" {
		newPassword = fmt.Sprintf("Vault%s#%d", strings.ToUpper(randomToken(3)), time.Now().Unix()%1000)
	}

	var user models.User
	if err := database.DB.First(&user, userID).Error; err != nil {
		if isFetchRequest(c) {
			return c.Status(404).JSON(fiber.Map{"ok": false, "message": "ইউজার পাওয়া যায়নি"})
		}
		return c.Redirect("/admin/users?error=ইউজার+পাওয়া+যায়নি")
	}

	user.Password = database.HashPassword(newPassword)
	database.DB.Save(&user)
	InvalidateUserCache(user.ID)

	if user.Email != "" {
		services.DispatchEmail(user.Email, "নতুন পাসওয়ার্ড সেট করা হয়েছে — Elevate Vault", fmt.Sprintf(`
			<div style="font-family:sans-serif;max-width:520px;margin:auto;padding:24px;border:1px solid #e2e8f0;border-radius:16px;">
				<h2 style="color:#009b4d;">অ্যাডমিন কর্তৃক পাসওয়ার্ড রিসেট</h2>
				<p>হ্যালো %s, আপনার একাউন্টের জন্য নতুন পাসওয়ার্ড সেট করা হয়েছে:</p>
				<div style="background:#0f172a;color:#6ee7b7;padding:12px;border-radius:8px;font-family:monospace;font-size:15px;">%s</div>
				<p style="font-size:12px;color:#64748b;margin-top:12px;">নিরাপত্তার জন্য লগইন করার পর পাসওয়ার্ড পরিবর্তন করে নেবেন।</p>
			</div>
		`, esc(user.Name), esc(newPassword)))
	}

	if isFetchRequest(c) {
		return c.JSON(fiber.Map{"ok": true, "id": user.ID, "new_password": newPassword, "message": fmt.Sprintf("%s-এর নতুন পাসওয়ার্ড (%s) সেট হয়েছে ও ইমেইল পাঠানো হয়েছে।", user.Name, newPassword)})
	}
	return c.Redirect(fmt.Sprintf("/admin/users?success=%s-এর+নতুন+পাসওয়ার্ড+রিসেট+করা+হয়েছে+এবং+ইমেইলে+পাঠানো+হয়েছে", user.Name))
}

// AdminSetUserDiscount sets a user-specific VIP/Wholesale discount percentage
func AdminSetUserDiscount(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "Unauthorized"})
		}
		return c.Redirect("/admin/login")
	}
	userID := c.Params("id")
	discountStr := strings.TrimSpace(c.FormValue("discount_percent"))
	role := strings.TrimSpace(c.FormValue("role"))
	flags := strings.TrimSpace(c.FormValue("flags"))

	var user models.User
	if err := database.DB.First(&user, userID).Error; err != nil {
		if isFetchRequest(c) {
			return c.Status(404).JSON(fiber.Map{"ok": false, "message": "ইউজার পাওয়া যায়নি"})
		}
		return c.Redirect("/admin/users?error=ইউজার+পাওয়া+যায়নি")
	}

	if discountStr != "" {
		if d, err := strconv.ParseFloat(discountStr, 64); err == nil && d >= 0 && d <= 100 {
			user.DiscountPercent = d
		}
	}
	if role == "customer" || role == "reseller" || role == "admin" {
		user.Role = role
	}
	if flags != "" {
		user.Flags = flags
	}

	database.DB.Save(&user)
	InvalidateUserCache(user.ID)
	if isFetchRequest(c) {
		return c.JSON(fiber.Map{
			"ok":               true,
			"id":               user.ID,
			"role":             user.Role,
			"discount_percent": user.DiscountPercent,
			"flags":            user.Flags,
			"message":          fmt.Sprintf("%s-এর রোল ও ডিসকাউন্ট তথ্য আপডেট হয়েছে।", user.Name),
		})
	}
	return c.Redirect(fmt.Sprintf("/admin/users?success=%s-এর+রোল+ও+ডিসকাউন্ট+তথ্য+আপডেট+হয়েছে", user.Name))
}

// AdminDeleteUser removes user account safely
func AdminDeleteUser(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "Unauthorized"})
		}
		return c.Redirect("/admin/login")
	}
	userID := c.Params("id")
	var user models.User
	if err := database.DB.First(&user, userID).Error; err != nil {
		if isFetchRequest(c) {
			return c.Status(404).JSON(fiber.Map{"ok": false, "message": "ইউজার পাওয়া যায়নি"})
		}
		return c.Redirect("/admin/users?error=ইউজার+পাওয়া+যায়নি")
	}

	if user.Role == "admin" && user.ID == admin.ID {
		if isFetchRequest(c) {
			return c.Status(400).JSON(fiber.Map{"ok": false, "message": "নিজের এডমিন অ্যাকাউন্ট ডিলিট করা যাবে না"})
		}
		return c.Redirect("/admin/users?error=নিজের+এডমিন+অ্যাকাউন্ট+ডিলিট+করা+যাবে+না")
	}

	database.DB.Delete(&user)
	InvalidateUserCache(user.ID)
	if isFetchRequest(c) {
		return c.JSON(fiber.Map{"ok": true, "id": user.ID, "message": fmt.Sprintf("ইউজার %s-এর অ্যাকাউন্ট মুছে ফেলা হয়েছে।", user.Name)})
	}
	return c.Redirect(fmt.Sprintf("/admin/users?success=ইউজার+%s-এর+অ্যাকাউন্ট+সফলভাবে+মুছে+ফেলা+হয়েছে", user.Name))
}

// buildBackupSnapshot builds a full JSON backup payload of the active database
func buildBackupSnapshot(exportedBy string) ([]byte, string, error) {
	var users []models.User
	database.DB.Select("id, name, email, phone, role, wallet_balance, is_email_verified, is_suspended, discount_percent, flags, created_at").Find(&users)
	var categories []models.Category
	database.DB.Find(&categories)
	var products []models.Product
	database.DB.Preload("Plans").Find(&products)
	var stocks []models.Stock
	database.DB.Find(&stocks)
	var orders []models.Order
	database.DB.Order("id desc").Limit(5000).Find(&orders)
	var walletTxs []models.WalletTransaction
	database.DB.Order("id desc").Limit(5000).Find(&walletTxs)
	var coupons []models.Coupon
	database.DB.Find(&coupons)
	var settings []models.SiteSetting
	database.DB.Find(&settings)

	snapshot := fiber.Map{
		"exported_at":         time.Now().Format(time.RFC3339),
		"exported_by":         exportedBy,
		"users":               users,
		"categories":          categories,
		"products":            products,
		"stocks":              stocks,
		"orders":              orders,
		"wallet_transactions": walletTxs,
		"coupons":             coupons,
		"site_settings":       settings,
	}

	payload, err := json.MarshalIndent(snapshot, "", "  ")
	filename := fmt.Sprintf("elevate_vault_backup_%s.json", time.Now().Format("2006-01-02_150405"))
	return payload, filename, err
}

// AdminDownloadBackup exports a live database snapshot (JSON) directly from the active DB
func AdminDownloadBackup(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	payload, filename, err := buildBackupSnapshot(admin.Email)
	if err != nil {
		return c.Status(500).SendString("ব্যাকআপ তৈরি করতে সমস্যা হয়েছে।")
	}

	c.Set("Content-Type", "application/json; charset=utf-8")
	c.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s", filename))
	return c.Send(payload)
}

// AdminSendBackupTelegram sends the DB backup + A-to-Z summary to Admin Telegram
func AdminSendBackupTelegram(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}
	sendDailyTelegramBackupAndReport(admin.Email)
	return c.Redirect("/admin/dashboard?success=টেলিগ্রামে+ডাটাবেজ+ব্যাকআপ+ও+রিপোর্ট+পাঠানো+হয়েছে!")
}

func sendDailyTelegramBackupAndReport(triggeredBy string) {
	bdLoc := time.FixedZone("Asia/Dhaka", 6*3600)
	nowBD := time.Now().In(bdLoc)
	dayStart := time.Date(nowBD.Year(), nowBD.Month(), nowBD.Day(), 0, 0, 0, 0, bdLoc).Add(-24 * time.Hour)
	if triggeredBy != "daily_cron" {
		dayStart = time.Date(nowBD.Year(), nowBD.Month(), nowBD.Day(), 0, 0, 0, 0, bdLoc)
	}

	var sales, cost, expenses float64
	var ordersCount, newUsers, availStock int64
	database.DB.Model(&models.Order{}).Where("payment_status = ? AND created_at >= ?", "paid", dayStart).Select("COALESCE(SUM(total_amount), 0)").Scan(&sales)
	database.DB.Table("orders").Joins("LEFT JOIN product_plans ON product_plans.id = orders.product_plan_id").
		Where("orders.payment_status = ? AND orders.created_at >= ?", "paid", dayStart).
		Select("COALESCE(SUM(COALESCE(product_plans.cost_price, 0) * CASE WHEN orders.quantity > 1 THEN orders.quantity ELSE 1 END), 0)").Scan(&cost)
	database.DB.Model(&models.Expense{}).Where("created_at >= ?", dayStart).Select("COALESCE(SUM(amount), 0)").Scan(&expenses)
	database.DB.Model(&models.Order{}).Where("created_at >= ?", dayStart).Count(&ordersCount)
	database.DB.Model(&models.User{}).Where("created_at >= ?", dayStart).Count(&newUsers)
	database.DB.Model(&models.Stock{}).Where("is_sold = ?", false).Count(&availStock)
	totalCost := cost + expenses

	report := fmt.Sprintf(`📊 <b>ডেইলি A-to-Z রিপোর্ট ও ব্যাকআপ</b>
━━━━━━━━━━━━━━━━━━━━
📅 <b>তারিখ:</b> %s
💰 <b>মোট বিক্রি:</b> ৳%.0f
💸 <b>মোট খরচ (Cost):</b> ৳%.0f
📈 <b>নেট লাভ (Profit):</b> ৳%.0f
📦 <b>নতুন অর্ডার:</b> %d টি
👥 <b>নতুন ইউজার:</b> %d জন
🗄️ <b>ভল্টে স্টক:</b> %d টি`,
		nowBD.Format("02 Jan 2006 03:04 PM"), sales, totalCost, sales-totalCost, ordersCount, newUsers, availStock)

	services.SendTelegramAlert(report)

	if payload, filename, err := buildBackupSnapshot(triggeredBy); err == nil {
		_ = services.SendTelegramDocument(filename, payload, "🗄️ Daily DB Backup: "+filename)
	}
}

// StartDailyBackupAndReportScheduler runs daily at 12:00 AM Asia/Dhaka (BD time)
func StartDailyBackupAndReportScheduler() {
	bdLoc := time.FixedZone("Asia/Dhaka", 6*3600)
	for {
		now := time.Now().In(bdLoc)
		nextMidnight := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 5, 0, bdLoc)
		time.Sleep(time.Until(nextMidnight))
		sendDailyTelegramBackupAndReport("daily_cron")
	}
}

// AdminUpdateUserBalance adds/sets user wallet balance (legacy compat)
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
		if amount, err := strconv.ParseFloat(amountStr, 64); err == nil && amount == amount && amount >= 0 && amount <= 1000000 {
			user.WalletBalance = amount
		}
	}
	if role == "customer" || role == "reseller" || role == "admin" {
		user.Role = role
	}

	database.DB.Save(&user)
	InvalidateUserCache(user.ID)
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
		waEnabled := "0"
		if c.FormValue("whatsapp_enabled") == "1" {
			waEnabled = "1"
		}
		database.SetSetting("whatsapp_enabled", waEnabled)
		annEnabled := "0"
		if c.FormValue("announcement_enabled") == "1" {
			annEnabled = "1"
		}
		database.SetSetting("announcement_enabled", annEnabled)
		database.SetSetting("announcement_text", strings.TrimSpace(c.FormValue("announcement_text")))

		fsEnabled := "0"
		if c.FormValue("flash_sale_enabled") == "1" {
			fsEnabled = "1"
		}
		database.SetSetting("flash_sale_enabled", fsEnabled)
		database.SetSetting("flash_sale_title", strings.TrimSpace(c.FormValue("flash_sale_title")))
		database.SetSetting("flash_sale_discount", strings.TrimSpace(c.FormValue("flash_sale_discount")))
		database.SetSetting("flash_sale_end", strings.TrimSpace(c.FormValue("flash_sale_end")))
		database.SetSetting("bkash_number", c.FormValue("bkash_number"))
		database.SetSetting("nagad_number", c.FormValue("nagad_number"))
		database.SetSetting("rocket_number", c.FormValue("rocket_number"))
		qrURL := strings.TrimSpace(c.FormValue("bangla_qr_url"))
		if !isSafeURLOrPath(qrURL) {
			qrURL = ""
		}
		database.SetSetting("bangla_qr_url", qrURL)

		// Telegram Bot Settings
		database.SetSetting("telegram_bot_token", strings.TrimSpace(c.FormValue("telegram_bot_token")))
		database.SetSetting("telegram_chat_id", strings.TrimSpace(c.FormValue("telegram_chat_id")))
		database.SetSetting("telegram_channel_id", strings.TrimSpace(c.FormValue("telegram_channel_id")))
		database.SetSetting("telegram_alerts_enabled", c.FormValue("telegram_alerts_enabled"))

		// Automated Payment Gateway Settings
		database.SetSetting("gateway_enabled", c.FormValue("gateway_enabled"))
		database.SetSetting("gateway_api_url", strings.TrimSpace(c.FormValue("gateway_api_url")))
		database.SetSetting("gateway_api_key", strings.TrimSpace(c.FormValue("gateway_api_key")))

		// SMMGen API Settings
		database.SetSetting("smm_api_url", strings.TrimSpace(c.FormValue("smm_api_url")))
		database.SetSetting("smm_api_key", strings.TrimSpace(c.FormValue("smm_api_key")))

		InvalidateStoreCache()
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
	if err != nil || price != price || price < 0 || price > 1000000 {
		return c.Redirect("/admin/reseller?error=সঠিক+মূল্য+দিন")
	}

	database.DB.Model(&models.ProductPlan{}).Where("id = ?", planID).Update("reseller_price", price)
	InvalidateStoreCache()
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

	var prodPlanIDs []uint
	for pIdx := range products {
		for plIdx := range products[pIdx].Plans {
			prodPlanIDs = append(prodPlanIDs, products[pIdx].Plans[plIdx].ID)
		}
	}
	prodAvailMap, _ := database.GetStockCountsByPlanIDs(prodPlanIDs)
	for pIdx := range products {
		for plIdx := range products[pIdx].Plans {
			products[pIdx].Plans[plIdx].AvailableStockCount = prodAvailMap[products[pIdx].Plans[plIdx].ID]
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
	if !isSafeURLOrPath(thumbnail) {
		thumbnail = ""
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

	InvalidateStoreCache()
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
	if !isSafeURLOrPath(thumbnail) {
		thumbnail = ""
	}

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
	InvalidateStoreCache()
	return c.Redirect("/admin/products?success=প্রোডাক্ট+সফলভাবে+আপডেট+হয়েছে")
}

// AdminToggleProduct toggles product active/inactive
func AdminToggleProduct(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "Unauthorized"})
		}
		return c.Redirect("/admin/login")
	}

	id := c.Params("id")
	var prod models.Product
	if err := database.DB.First(&prod, id).Error; err == nil {
		prod.IsActive = !prod.IsActive
		database.DB.Save(&prod)
		InvalidateStoreCache()
		if isFetchRequest(c) {
			return c.JSON(fiber.Map{"ok": true, "id": prod.ID, "is_active": prod.IsActive, "message": "প্রোডাক্ট স্ট্যাটাস পরিবর্তন হয়েছে"})
		}
	}
	if isFetchRequest(c) {
		return c.Status(404).JSON(fiber.Map{"ok": false, "message": "প্রোডাক্ট পাওয়া যায়নি"})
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

	planIDs := make([]uint, 0, len(product.Plans))
	for i := range product.Plans {
		planIDs = append(planIDs, product.Plans[i].ID)
	}
	planAvailMap, _ := database.GetStockCountsByPlanIDs(planIDs)
	for i := range product.Plans {
		product.Plans[i].AvailableStockCount = planAvailMap[product.Plans[i].ID]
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
	costPrice, _ := strconv.ParseFloat(c.FormValue("cost_price"), 64)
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
		CostPrice:        costPrice,
		SortOrder:        sortOrder,
		IsActive:         true,
	}

	database.DB.Create(&plan)
	InvalidateStoreCache()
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
	costPrice, _ := strconv.ParseFloat(c.FormValue("cost_price"), 64)
	sortOrder, _ := strconv.Atoi(c.FormValue("sort_order"))

	updates := map[string]interface{}{
		"name":              name,
		"duration":          duration,
		"duration_category": durCategory,
		"regular_price":     regularPrice,
		"sale_price":        salePrice,
		"reseller_price":    resellerPrice,
		"cost_price":        costPrice,
		"sort_order":        sortOrder,
	}

	database.DB.Model(&models.ProductPlan{}).Where("id = ?", planID).Updates(updates)
	InvalidateStoreCache()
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
	InvalidateStoreCache()
	if isFetchRequest(c) {
		return c.JSON(fiber.Map{"ok": true, "id": planID, "message": "প্ল্যানটি সফলভাবে ডিলিট/নিষ্ক্রিয় করা হয়েছে।"})
	}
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

	if cType != "percentage" && cType != "fixed" {
		cType = "fixed"
	}
	if code == "" || val != val || val <= 0 || (cType == "percentage" && val > 100) {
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

	InvalidateStoreCache()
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
	InvalidateStoreCache()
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

	type redeemStatsRow struct {
		TotalCount  int64   `gorm:"column:total_count"`
		UsedCount   int64   `gorm:"column:used_count"`
		UnusedCount int64   `gorm:"column:unused_count"`
		TotalAmount float64 `gorm:"column:total_amount"`
	}
	var rsr redeemStatsRow
	database.DB.Model(&models.RedeemCode{}).Select(`
		COUNT(*) AS total_count,
		COALESCE(SUM(CASE WHEN is_used = true THEN 1 ELSE 0 END), 0) AS used_count,
		COALESCE(SUM(CASE WHEN is_used = false THEN 1 ELSE 0 END), 0) AS unused_count,
		COALESCE(SUM(amount), 0) AS total_amount
	`).Scan(&rsr)
	totalCount := rsr.TotalCount
	usedCount := rsr.UsedCount
	unusedCount := rsr.UnusedCount
	totalAmount := rsr.TotalAmount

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
	if amt != amt || amt <= 0 || amt > 100000 {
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

	type claimStatsRow struct {
		PendingCount  int64 `gorm:"column:pending_count"`
		ResolvedCount int64 `gorm:"column:resolved_count"`
		RejectedCount int64 `gorm:"column:rejected_count"`
	}
	var csr claimStatsRow
	database.DB.Model(&models.WarrantyClaim{}).Select(`
		COALESCE(SUM(CASE WHEN status = 'pending' THEN 1 ELSE 0 END), 0) AS pending_count,
		COALESCE(SUM(CASE WHEN status = 'resolved' THEN 1 ELSE 0 END), 0) AS resolved_count,
		COALESCE(SUM(CASE WHEN status = 'rejected' THEN 1 ELSE 0 END), 0) AS rejected_count
	`).Scan(&csr)
	pendingCount := csr.PendingCount
	resolvedCount := csr.ResolvedCount
	rejectedCount := csr.RejectedCount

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

	tx := database.DB.Begin()
	var claim models.WarrantyClaim
	if err := withRowLock(tx).Preload("Order").First(&claim, claimID).Error; err != nil {
		tx.Rollback()
		return c.Redirect("/admin/support?error=ক্লেইমটি+পাওয়া+যায়নি")
	}
	if claim.Status == "resolved" {
		tx.Rollback()
		return c.Redirect("/admin/support?success=এই+ক্লেইমটি+ইতিমধ্যে+সমাধান+করা+হয়েছে")
	}

	if autoVault && replacementPayload == "" && claim.Order.ProductPlanID > 0 {
		var stock models.Stock
		if err := withStockLock(tx).Where("product_plan_id = ? AND is_sold = ?", claim.Order.ProductPlanID, false).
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
	InvalidateStoreCache()

	if claim.Order.CustomerEmail != "" {
		services.DispatchEmail(claim.Order.CustomerEmail, fmt.Sprintf("ওয়ারেন্টি রিপ্লেসমেন্ট সম্পন্ন: অর্ডার #%s — Elevate Vault", claim.OrderNumber), fmt.Sprintf(`
			<div style="font-family:sans-serif;max-width:560px;margin:auto;padding:24px;border:1px solid #e2e8f0;border-radius:16px;">
				<h2 style="color:#009b4d;">আপনার রিপ্লেসমেন্ট ক্রেডেনশিয়াল প্রস্তুত!</h2>
				<p>অর্ডার নম্বর: <strong>%s</strong></p>
				<div style="background:#0f172a;color:#a7f3d0;padding:14px;border-radius:10px;font-family:monospace;white-space:pre-wrap;margin:14px 0;">%s</div>
				<p style="color:#475569;font-size:13px;">নোট: %s</p>
			</div>
		`, esc(claim.OrderNumber), esc(replacementPayload), esc(adminNote)))
	}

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
	channelID := strings.TrimSpace(c.FormValue("telegram_channel_id"))

	if token == "" {
		token = database.GetSetting("telegram_bot_token", "")
	}
	if chatID == "" {
		chatID = database.GetSetting("telegram_chat_id", "")
	}
	if channelID == "" {
		channelID = database.GetSetting("telegram_channel_id", "")
	}

	ok, msg := services.TestTelegramConnection(token, chatID, channelID)
	return c.JSON(fiber.Map{
		"success": ok,
		"message": msg,
	})
}

// AdminExportOrdersCSV streams a full orders CSV with UTF-8 BOM
func AdminExportOrdersCSV(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	var orders []models.Order
	database.DB.Order("created_at desc").Find(&orders)

	var buf bytes.Buffer
	// UTF-8 BOM so Microsoft Excel renders Bengali text without corruption
	buf.WriteString("\xef\xbb\xbf")
	writer := csv.NewWriter(&buf)

	_ = writer.Write([]string{
		"Order ID", "Date", "Customer Name", "Customer Email", "Customer Phone",
		"Product Name", "Plan Name", "Quantity", "Unit Price (BDT)", "Total Amount (BDT)",
		"Discount (BDT)", "Coupon Code", "Payment Method", "Transaction ID",
		"Payment Status", "Order Status", "Delivered Payload",
	})

	for _, o := range orders {
		cleanPayload := strings.ReplaceAll(o.DeliveredPayload, "\n", " | ")
		cleanPayload = strings.ReplaceAll(cleanPayload, "\r", "")
		unitPrice := o.TotalAmount
		if o.Quantity > 0 {
			unitPrice = o.TotalAmount / float64(o.Quantity)
		}
		_ = writer.Write([]string{
			csvSafeCell(o.OrderNumber),
			o.CreatedAt.Format("2006-01-02 15:04:05"),
			csvSafeCell(o.CustomerName),
			csvSafeCell(o.CustomerEmail),
			csvSafeCell(o.CustomerPhone),
			csvSafeCell(o.ProductName),
			csvSafeCell(o.PlanName),
			strconv.Itoa(o.Quantity),
			fmt.Sprintf("%.2f", unitPrice),
			fmt.Sprintf("%.2f", o.TotalAmount),
			fmt.Sprintf("%.2f", o.DiscountAmount),
			csvSafeCell(o.CouponCode),
			csvSafeCell(o.PaymentMethod),
			csvSafeCell(o.TransactionID),
			csvSafeCell(o.PaymentStatus),
			csvSafeCell(o.OrderStatus),
			csvSafeCell(cleanPayload),
		})
	}
	writer.Flush()

	filename := fmt.Sprintf("orders_export_%s.csv", time.Now().Format("20060102_150405"))
	c.Set("Content-Type", "text/csv; charset=utf-8")
	c.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s", filename))
	return c.Send(buf.Bytes())
}

// AdminExportUsersCSV streams a full users CSV with UTF-8 BOM
func AdminExportUsersCSV(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	var users []models.User
	database.DB.Order("id desc").Find(&users)

	var buf bytes.Buffer
	buf.WriteString("\xef\xbb\xbf")
	writer := csv.NewWriter(&buf)

	_ = writer.Write([]string{
		"User ID", "Name", "Email", "Phone", "Role", "Wallet Balance (BDT)",
		"Flags", "Is Suspended", "Suspend Reason", "VIP Discount %", "Joined Date",
	})

	for _, u := range users {
		_ = writer.Write([]string{
			strconv.Itoa(int(u.ID)),
			csvSafeCell(u.Name),
			csvSafeCell(u.Email),
			csvSafeCell(u.Phone),
			csvSafeCell(u.Role),
			fmt.Sprintf("%.2f", u.WalletBalance),
			csvSafeCell(u.Flags),
			strconv.FormatBool(u.IsSuspended),
			csvSafeCell(u.SuspendedReason),
			fmt.Sprintf("%.1f", u.DiscountPercent),
			u.CreatedAt.Format("2006-01-02 15:04:05"),
		})
	}
	writer.Flush()

	filename := fmt.Sprintf("users_export_%s.csv", time.Now().Format("20060102_150405"))
	c.Set("Content-Type", "text/csv; charset=utf-8")
	c.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s", filename))
	return c.Send(buf.Bytes())
}

type LiveChatSessionGroup struct {
	SessionID   string                   `json:"session_id"`
	SenderName  string                   `json:"sender_name"`
	SenderPhone string                   `json:"sender_phone"`
	LastMessage string                   `json:"last_message"`
	LastTime    string                   `json:"last_time"`
	UnreadCount int                      `json:"unread_count"`
	Messages    []models.LiveChatMessage `json:"messages"`
}

func buildLiveChatSessions() ([]LiveChatSessionGroup, []models.LiveChatMessage) {
	var messages []models.LiveChatMessage
	database.DB.Order("created_at asc").Limit(400).Find(&messages)

	bySession := make(map[string]*LiveChatSessionGroup)
	var order []string
	for _, m := range messages {
		g, ok := bySession[m.SessionID]
		if !ok {
			g = &LiveChatSessionGroup{
				SessionID:  m.SessionID,
				SenderName: m.SenderName,
			}
			bySession[m.SessionID] = g
			order = append(order, m.SessionID)
		}
		if m.SenderType == "customer" {
			if m.SenderName != "" {
				g.SenderName = m.SenderName
			}
			if m.SenderPhone != "" {
				g.SenderPhone = m.SenderPhone
			}
			if !m.IsRead {
				g.UnreadCount++
			}
		}
		g.LastMessage = m.Message
		g.LastTime = m.CreatedAt.Format("02 Jan, 03:04 PM")
		g.Messages = append(g.Messages, m)
	}
	// Reverse order so newest active session appears first
	sessions := make([]LiveChatSessionGroup, 0, len(order))
	for i := len(order) - 1; i >= 0; i-- {
		sessions = append(sessions, *bySession[order[i]])
	}
	return sessions, messages
}

// AdminLiveChat displays all live chat sessions and messages
func AdminLiveChat(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	sessions, messages := buildLiveChatSessions()

	// Mark unread as read
	database.DB.Model(&models.LiveChatMessage{}).Where("is_read = ?", false).Update("is_read", true)

	sessionsJSON, _ := json.Marshal(sessions)
	return c.Render("admin/live_chat", fiber.Map{
		"Title":        "Live Chat Inbox — Elevate Admin",
		"Admin":        admin,
		"Messages":     messages,
		"Sessions":     sessions,
		"SessionsJSON": string(sessionsJSON),
		"Success":      c.Query("success"),
	}, "layouts/admin")
}

// AdminLiveChatPoll returns grouped live chat sessions as JSON for real-time admin polling
func AdminLiveChatPoll(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Status(401).JSON(fiber.Map{"ok": false, "message": "Unauthorized"})
	}
	sessions, _ := buildLiveChatSessions()
	database.DB.Model(&models.LiveChatMessage{}).Where("is_read = ?", false).Update("is_read", true)
	return c.JSON(fiber.Map{"ok": true, "sessions": sessions})
}

// AdminLiveChatReply sends an admin reply to a session
func AdminLiveChatReply(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		if strings.Contains(c.Get("Accept"), "application/json") {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "Unauthorized"})
		}
		return c.Redirect("/admin/login")
	}

	sessionID := strings.TrimSpace(c.FormValue("session_id"))
	reply := strings.TrimSpace(c.FormValue("message"))
	if sessionID != "" && reply != "" {
		msg := models.LiveChatMessage{
			SessionID:  sessionID,
			SenderType: "admin",
			SenderName: admin.Name,
			Message:    reply,
			IsRead:     true,
			CreatedAt:  time.Now(),
		}
		database.DB.Create(&msg)
		if strings.Contains(c.Get("Accept"), "application/json") || c.Get("X-Requested-With") == "fetch" {
			return c.JSON(fiber.Map{"ok": true, "message": msg})
		}
	} else if strings.Contains(c.Get("Accept"), "application/json") || c.Get("X-Requested-With") == "fetch" {
		return c.Status(400).JSON(fiber.Map{"ok": false, "message": "Session ID and message required"})
	}
	return c.Redirect("/admin/live-chat?success=রিপ্লাই+পাঠানো+হয়েছে")
}

// AdminSecurityAlerts displays anti-fraud security alerts
func AdminSecurityAlerts(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	var alerts []models.SecurityAlert
	database.DB.Order("created_at desc").Limit(100).Find(&alerts)

	return c.Render("admin/security_alerts", fiber.Map{
		"Title":  "Security & Anti-Fraud Alerts — Elevate Admin",
		"Admin":  admin,
		"Alerts": alerts,
	}, "layouts/admin")
}

// AdminBanners displays promo banner management
func AdminBanners(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	var banners []models.PromoBanner
	database.DB.Order("sort_order asc, id desc").Find(&banners)

	return c.Render("admin/banners", fiber.Map{
		"Title":   "Promo Banners — Elevate Admin",
		"Admin":   admin,
		"Banners": banners,
		"Success": c.Query("success"),
	}, "layouts/admin")
}

// AdminAddBanner creates a new promo banner
func AdminAddBanner(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		return c.Redirect("/admin/login")
	}

	sortOrder, _ := strconv.Atoi(c.FormValue("sort_order"))
	banner := models.PromoBanner{
		Title:        strings.TrimSpace(c.FormValue("title")),
		Subtitle:     strings.TrimSpace(c.FormValue("subtitle")),
		Badge:        strings.TrimSpace(c.FormValue("badge")),
		DiscountText: strings.TrimSpace(c.FormValue("discount_text")),
		ButtonText:   strings.TrimSpace(c.FormValue("button_text")),
		ButtonLink:   strings.TrimSpace(c.FormValue("button_link")),
		BgGradient:   strings.TrimSpace(c.FormValue("bg_gradient")),
		SortOrder:    sortOrder,
		IsActive:     true,
	}
	if banner.ButtonText == "" {
		banner.ButtonText = "অর্ডার করুন"
	}
	if banner.ButtonLink == "" || !isSafeURLOrPath(banner.ButtonLink) {
		banner.ButtonLink = "#services-hub"
	}
	if banner.BgGradient == "" {
		banner.BgGradient = "from-slate-900 via-emerald-950 to-slate-900"
	}
	if banner.Title != "" {
		database.DB.Create(&banner)
		InvalidateStoreCache()
	}
	return c.Redirect("/admin/banners?success=নতুন+ব্যানার+যোগ+করা+হয়েছে")
}

// AdminToggleBanner toggles active status of a promo banner
func AdminToggleBanner(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "Unauthorized"})
		}
		return c.Redirect("/admin/login")
	}
	id := c.Params("id")
	var banner models.PromoBanner
	if err := database.DB.First(&banner, id).Error; err == nil {
		banner.IsActive = !banner.IsActive
		database.DB.Save(&banner)
		InvalidateStoreCache()
		if isFetchRequest(c) {
			return c.JSON(fiber.Map{"ok": true, "id": banner.ID, "is_active": banner.IsActive, "message": "ব্যানার স্ট্যাটাস আপডেট হয়েছে"})
		}
	}
	if isFetchRequest(c) {
		return c.Status(404).JSON(fiber.Map{"ok": false, "message": "ব্যানার পাওয়া যায়নি"})
	}
	return c.Redirect("/admin/banners?success=ব্যানার+স্ট্যাটাস+আপডেট+হয়েছে")
}

// AdminDeleteBanner deletes a promo banner
func AdminDeleteBanner(c *fiber.Ctx) error {
	admin := GetAdminUser(c)
	if admin == nil {
		if isFetchRequest(c) {
			return c.Status(401).JSON(fiber.Map{"ok": false, "message": "Unauthorized"})
		}
		return c.Redirect("/admin/login")
	}
	id := c.Params("id")
	database.DB.Delete(&models.PromoBanner{}, id)
	InvalidateStoreCache()
	if isFetchRequest(c) {
		return c.JSON(fiber.Map{"ok": true, "id": id, "message": "ব্যানার ডিলিট করা হয়েছে"})
	}
	return c.Redirect("/admin/banners?success=ব্যানার+ডিলিট+করা+হয়েছে")
}
