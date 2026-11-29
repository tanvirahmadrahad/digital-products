package handlers

import (
	"fmt"
	"strings"
	"time"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
	"github.com/gofiber/fiber/v2"
	"gorm.io/gorm"
)

func ApiAuthMiddleware(c *fiber.Ctx) error {
	apiKey := c.Get("X-API-KEY")
	if apiKey == "" {
		authHeader := c.Get("Authorization")
		if strings.HasPrefix(authHeader, "Bearer ") {
			apiKey = strings.TrimPrefix(authHeader, "Bearer ")
		}
	}

	if apiKey == "" {
		return c.Status(401).JSON(fiber.Map{
			"status":  "error",
			"message": "Missing API Key. Provide X-API-KEY header.",
		})
	}

	var user models.User
	if err := database.DB.Where("api_key = ?", apiKey).First(&user).Error; err != nil {
		return c.Status(401).JSON(fiber.Map{
			"status":  "error",
			"message": "Invalid API Key.",
		})
	}

	c.Locals("api_user", &user)
	return c.Next()
}

func ApiGetProducts(c *fiber.Ctx) error {
	var products []models.Product
	database.DB.Where("is_active = ?", true).
		Preload("Category").
		Preload("Plans", func(db *gorm.DB) *gorm.DB {
			return db.Where("is_active = ?", true).Order("sort_order asc")
		}).
		Find(&products)

	type PlanOut struct {
		ID                  uint    `json:"plan_id"`
		Name                string  `json:"name"`
		Duration            string  `json:"duration"`
		RegularPrice        float64 `json:"regular_price"`
		RetailPrice         float64 `json:"retail_price"`
		ResellerPrice       float64 `json:"reseller_price"`
		AvailableStockCount int64   `json:"available_stock_count"`
	}

	type ProductOut struct {
		ID           uint      `json:"product_id"`
		Name         string    `json:"name"`
		Category     string    `json:"category"`
		DeliveryType string    `json:"delivery_type"`
		Plans        []PlanOut `json:"plans"`
	}

	var output []ProductOut
	for _, p := range products {
		var plansOut []PlanOut
		for _, pl := range p.Plans {
			var stockCount int64
			database.DB.Model(&models.Stock{}).Where("product_plan_id = ? AND is_sold = ?", pl.ID, false).Count(&stockCount)
			plansOut = append(plansOut, PlanOut{
				ID:                  pl.ID,
				Name:                pl.Name,
				Duration:            pl.Duration,
				RegularPrice:        pl.RegularPrice,
				RetailPrice:         pl.SalePrice,
				ResellerPrice:       pl.ResellerPrice,
				AvailableStockCount: stockCount,
			})
		}
		output = append(output, ProductOut{
			ID:           p.ID,
			Name:         p.Name,
			Category:     p.Category.Name,
			DeliveryType: p.DeliveryType,
			Plans:        plansOut,
		})
	}

	return c.JSON(fiber.Map{
		"status":   "success",
		"products": output,
	})
}

func ApiGetBalance(c *fiber.Ctx) error {
	user := c.Locals("api_user").(*models.User)
	return c.JSON(fiber.Map{
		"status":         "success",
		"user_id":        user.ID,
		"name":           user.Name,
		"email":          user.Email,
		"wallet_balance": user.WalletBalance,
		"currency":       "BDT",
	})
}

func ApiCreateOrder(c *fiber.Ctx) error {
	user := c.Locals("api_user").(*models.User)

	type OrderReq struct {
		PlanID        uint   `json:"plan_id"`
		CustomerName  string `json:"customer_name"`
		CustomerPhone string `json:"customer_phone"`
	}

	var req OrderReq
	if err := c.BodyParser(&req); err != nil || req.PlanID == 0 {
		return c.Status(400).JSON(fiber.Map{
			"status":  "error",
			"message": "Invalid request payload. 'plan_id' is required.",
		})
	}

	var plan models.ProductPlan
	if err := database.DB.Preload("Product").First(&plan, req.PlanID).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{
			"status":  "error",
			"message": "Product plan not found.",
		})
	}

	// Cost is reseller price if available, else sale price
	cost := plan.SalePrice
	if plan.ResellerPrice > 0 {
		cost = plan.ResellerPrice
	}

	if user.WalletBalance < cost {
		return c.Status(400).JSON(fiber.Map{
			"status":  "error",
			"message": fmt.Sprintf("Insufficient wallet balance. Required: ৳%.2f, Current: ৳%.2f", cost, user.WalletBalance),
		})
	}

	// Begin Atomic Transaction
	tx := database.DB.Begin()

	// Check Stock
	var stock models.Stock
	if plan.Product.DeliveryType == "auto" {
		if err := tx.Where("product_plan_id = ? AND is_sold = ?", plan.ID, false).
			Order("id asc").First(&stock).Error; err != nil {
			tx.Rollback()
			return c.Status(400).JSON(fiber.Map{
				"status":  "error",
				"message": "Out of stock for this plan. Please contact admin.",
			})
		}
	}

	// Deduct balance
	if err := tx.Model(&models.User{}).Where("id = ?", user.ID).
		Update("wallet_balance", gorm.Expr("wallet_balance - ?", cost)).Error; err != nil {
		tx.Rollback()
		return c.Status(500).JSON(fiber.Map{"status": "error", "message": "Failed to deduct balance."})
	}

	orderNumber := fmt.Sprintf("API-%d-%s", time.Now().Unix()%1000000, strings.ToUpper(randomToken(2)))
	custName := req.CustomerName
	if custName == "" {
		custName = user.Name
	}
	custPhone := req.CustomerPhone
	if custPhone == "" {
		custPhone = user.Phone
	}

	order := models.Order{
		OrderNumber:      orderNumber,
		UserID:           &user.ID,
		CustomerName:     custName,
		CustomerPhone:    custPhone,
		CustomerEmail:    user.Email,
		ProductPlanID:    plan.ID,
		ProductName:      plan.Product.Name,
		PlanName:         plan.Name,
		TotalAmount:      cost,
		PaymentMethod:    "wallet",
		PaymentStatus:    "paid",
		OrderStatus:      "completed",
		DeliveredPayload: stock.ItemContent,
		SecretToken:      randomToken(16),
	}

	if plan.Product.DeliveryType == "auto" {
		now := time.Now()
		stock.IsSold = true
		stock.SoldAt = &now
		stock.OrderNumber = orderNumber
		tx.Save(&stock)
	} else {
		order.OrderStatus = "processing"
	}

	if err := tx.Create(&order).Error; err != nil {
		tx.Rollback()
		return c.Status(500).JSON(fiber.Map{"status": "error", "message": "Failed to save order."})
	}

	// Record transaction
	tx.Create(&models.WalletTransaction{
		UserID: user.ID,
		Type:   "purchase",
		Amount: cost,
		Status: "approved",
		TrxID:  orderNumber,
		Note:   fmt.Sprintf("API Order %s for %s (%s)", orderNumber, plan.Product.Name, plan.Name),
	})

	tx.Commit()

	// Update local user cache
	user.WalletBalance -= cost

	return c.JSON(fiber.Map{
		"status":            "success",
		"message":           "Order created successfully.",
		"order_number":      orderNumber,
		"product_name":      plan.Product.Name,
		"plan_name":         plan.Name,
		"cost":              cost,
		"remaining_balance": user.WalletBalance,
		"credentials":       order.DeliveredPayload,
	})
}

func ApiGetOrder(c *fiber.Ctx) error {
	orderNumber := c.Params("order_number")
	user := c.Locals("api_user").(*models.User)

	var order models.Order
	if err := database.DB.Where("order_number = ? AND user_id = ?", orderNumber, user.ID).First(&order).Error; err != nil {
		return c.Status(404).JSON(fiber.Map{
			"status":  "error",
			"message": "Order not found.",
		})
	}

	return c.JSON(fiber.Map{
		"status":            "success",
		"order_number":      order.OrderNumber,
		"product_name":      order.ProductName,
		"plan_name":         order.PlanName,
		"amount":            order.TotalAmount,
		"payment_status":    order.PaymentStatus,
		"order_status":      order.OrderStatus,
		"credentials":       order.DeliveredPayload,
		"created_at":        order.CreatedAt.Format(time.RFC3339),
	})
}
