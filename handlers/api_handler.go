package handlers

import (
	"fmt"
	"strings"
	"time"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
	"elevate-digital-vault/services"
	"github.com/gofiber/fiber/v2"
	"gorm.io/gorm"
)

func ApiAuthMiddleware(c *fiber.Ctx) error {
	apiKey := strings.TrimSpace(c.Get("X-API-KEY"))
	if apiKey == "" {
		authHeader := c.Get("Authorization")
		if strings.HasPrefix(authHeader, "Bearer ") {
			apiKey = strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
		}
	}

	if apiKey == "" {
		return c.Status(401).JSON(fiber.Map{
			"status":  "error",
			"message": "Missing API Key. Provide X-API-KEY header.",
		})
	}

	var user models.User
	if err := database.DB.Where("api_key = ? AND api_key != ''", apiKey).First(&user).Error; err != nil {
		return c.Status(401).JSON(fiber.Map{
			"status":  "error",
			"message": "Invalid API Key.",
		})
	}
	if user.IsSuspended {
		return c.Status(403).JSON(fiber.Map{
			"status":  "error",
			"message": "Account is suspended.",
		})
	}

	c.Locals("api_user", &user)
	return c.Next()
}

func ApiGetProducts(c *fiber.Ctx) error {
	q := strings.ToLower(strings.TrimSpace(c.Query("q")))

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
		Slug         string    `json:"slug"`
		Name         string    `json:"name"`
		Category     string    `json:"category"`
		DeliveryType string    `json:"delivery_type"`
		Plans        []PlanOut `json:"plans"`
	}

	var apiPlanIDs []uint
	for _, p := range products {
		for _, pl := range p.Plans {
			apiPlanIDs = append(apiPlanIDs, pl.ID)
		}
	}
	apiAvailMap, _ := getCachedStockCounts(apiPlanIDs)

	var output []ProductOut
	for _, p := range products {
		if q != "" {
			haystack := strings.ToLower(p.Name + " " + p.Slug + " " + p.Category.Name)
			if !strings.Contains(haystack, q) {
				continue
			}
		}
		var plansOut []PlanOut
		for _, pl := range p.Plans {
			stockCount := apiAvailMap[pl.ID]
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
			Slug:         p.Slug,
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
		ProductSlug   string `json:"product_slug"`
		PlanName      string `json:"plan_name"`
		Quantity      int    `json:"quantity"`
		CustomerName  string `json:"customer_name"`
		CustomerPhone string `json:"customer_phone"`
	}

	var req OrderReq
	if err := c.BodyParser(&req); err != nil || (req.PlanID == 0 && strings.TrimSpace(req.ProductSlug) == "") {
		return c.Status(400).JSON(fiber.Map{
			"status":  "error",
			"message": "Invalid request payload. Provide 'plan_id' or 'product_slug'.",
		})
	}
	qty := req.Quantity
	if qty <= 0 {
		qty = 1
	}
	if qty > 50 {
		return c.Status(400).JSON(fiber.Map{
			"status":  "error",
			"message": "Maximum quantity per API request is 50.",
		})
	}

	idemKey := strings.TrimSpace(c.Get("Idempotency-Key"))
	if len(idemKey) > 120 {
		idemKey = idemKey[:120]
	}
	if idemKey != "" {
		var existing models.Order
		if err := database.DB.Where("user_id = ? AND idempotency_key = ?", user.ID, idemKey).First(&existing).Error; err == nil {
			return c.JSON(fiber.Map{
				"status":            "success",
				"idempotent_replay": true,
				"message":           "Order retrieved from Idempotency-Key.",
				"order_number":      existing.OrderNumber,
				"product_name":      existing.ProductName,
				"plan_name":         existing.PlanName,
				"quantity":          existing.Quantity,
				"cost":              existing.TotalAmount,
				"order_status":      existing.OrderStatus,
				"remaining_balance": user.WalletBalance,
				"credentials":       existing.DeliveredPayload,
			})
		}
	}

	var plan models.ProductPlan
	if req.PlanID > 0 {
		if err := database.DB.Preload("Product").Where("id = ? AND is_active = ?", req.PlanID, true).First(&plan).Error; err != nil || !plan.Product.IsActive {
			return c.Status(404).JSON(fiber.Map{
				"status":  "error",
				"message": "Product plan not found or inactive.",
			})
		}
	} else {
		slug := strings.ToLower(strings.TrimSpace(req.ProductSlug))
		var prod models.Product
		if err := database.DB.Preload("Plans", "is_active = ?", true).Where("LOWER(slug) = ? AND is_active = ?", slug, true).First(&prod).Error; err != nil {
			return c.Status(404).JSON(fiber.Map{
				"status":  "error",
				"message": "Product not found for given product_slug.",
			})
		}
		targetPlan := strings.ToLower(strings.TrimSpace(req.PlanName))
		var matched *models.ProductPlan
		if targetPlan == "" && len(prod.Plans) == 1 {
			matched = &prod.Plans[0]
		} else {
			for i := range prod.Plans {
				pName := strings.ToLower(strings.TrimSpace(prod.Plans[i].Name))
				pDur := strings.ToLower(strings.TrimSpace(prod.Plans[i].Duration))
				if targetPlan != "" && (pName == targetPlan || pDur == targetPlan || strings.Contains(pName, targetPlan)) {
					matched = &prod.Plans[i]
					break
				}
			}
		}
		if matched == nil {
			return c.Status(400).JSON(fiber.Map{
				"status":  "error",
				"message": "Matching plan not found. Provide 'plan_name' (e.g. '30 Days') or check GET /api/v1/products.",
			})
		}
		plan = *matched
		plan.Product = prod
	}

	// Unit cost is reseller price if available, else sale price
	unitCost := plan.SalePrice
	if plan.ResellerPrice > 0 {
		unitCost = plan.ResellerPrice
	}
	totalCost := unitCost * float64(qty)

	if user.WalletBalance < totalCost {
		return c.Status(400).JSON(fiber.Map{
			"status":  "error",
			"message": fmt.Sprintf("Insufficient wallet balance. Required: ৳%.2f, Current: ৳%.2f", totalCost, user.WalletBalance),
		})
	}

	// Begin Atomic Transaction
	tx := database.DB.Begin()

	// Check Stock (atomic FOR UPDATE SKIP LOCKED on PostgreSQL)
	var stocks []models.Stock
	if plan.Product.DeliveryType == "auto" {
		withStockLock(tx).Where("product_plan_id = ? AND is_sold = ?", plan.ID, false).
			Order("id asc").Limit(qty).Find(&stocks)
		if len(stocks) < qty {
			tx.Rollback()
			return c.Status(400).JSON(fiber.Map{
				"status":  "error",
				"message": fmt.Sprintf("Insufficient stock. Requested: %d, Available: %d", qty, len(stocks)),
			})
		}
	}

	// Deduct balance atomically with wallet_balance >= totalCost guard
	deductRes := tx.Model(&models.User{}).Where("id = ? AND wallet_balance >= ?", user.ID, totalCost).
		Update("wallet_balance", gorm.Expr("wallet_balance - ?", totalCost))
	if deductRes.Error != nil || deductRes.RowsAffected == 0 {
		tx.Rollback()
		return c.Status(400).JSON(fiber.Map{"status": "error", "message": "Insufficient wallet balance."})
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

	var deliveredPayload string
	orderStatus := "processing"
	if plan.Product.DeliveryType == "auto" {
		now := time.Now()
		var payloads []string
		stockIDs := make([]uint, 0, len(stocks))
		for i := range stocks {
			stockIDs = append(stockIDs, stocks[i].ID)
			if qty > 1 {
				payloads = append(payloads, fmt.Sprintf("আইটেম #%d:\n%s", i+1, stocks[i].ItemContent))
			} else {
				payloads = append(payloads, stocks[i].ItemContent)
			}
		}
		tx.Model(&models.Stock{}).Where("id IN ?", stockIDs).Updates(map[string]interface{}{
			"is_sold":      true,
			"sold_at":      &now,
			"order_number": orderNumber,
		})
		deliveredPayload = strings.Join(payloads, "\n\n-------------------------\n\n")
		orderStatus = "completed"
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
		Quantity:         qty,
		TotalAmount:      totalCost,
		PaymentMethod:    "wallet",
		PaymentStatus:    "paid",
		OrderStatus:      orderStatus,
		DeliveredPayload: deliveredPayload,
		SecretToken:      randomToken(16),
		IdempotencyKey:   idemKey,
	}

	if err := tx.Create(&order).Error; err != nil {
		tx.Rollback()
		return c.Status(500).JSON(fiber.Map{"status": "error", "message": "Failed to save order."})
	}

	// Record transaction
	tx.Create(&models.WalletTransaction{
		UserID: user.ID,
		Type:   "purchase",
		Amount: totalCost,
		Status: "approved",
		TrxID:  orderNumber,
		Note:   fmt.Sprintf("API Order %s (%dx %s - %s)", orderNumber, qty, plan.Product.Name, plan.Name),
	})

	tx.Commit()

	// Invalidate user & store cache after API purchase
	InvalidateUserCache(user.ID)
	InvalidateStoreCache()
	user.WalletBalance -= totalCost

	return c.JSON(fiber.Map{
		"status":            "success",
		"message":           "Order created successfully.",
		"order_number":      orderNumber,
		"product_name":      plan.Product.Name,
		"plan_name":         plan.Name,
		"quantity":          qty,
		"unit_cost":         unitCost,
		"cost":              totalCost,
		"order_status":      orderStatus,
		"remaining_balance": user.WalletBalance,
		"credentials":       order.DeliveredPayload,
	})
}

// ApiListOrders returns paginated orders for the authenticated API user
func ApiListOrders(c *fiber.Ctx) error {
	user := c.Locals("api_user").(*models.User)
	page := c.QueryInt("page", 1)
	if page < 1 {
		page = 1
	}
	limit := c.QueryInt("limit", 20)
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	offset := (page - 1) * limit

	var total int64
	database.DB.Model(&models.Order{}).Where("user_id = ?", user.ID).Count(&total)

	var orders []models.Order
	database.DB.Where("user_id = ?", user.ID).Order("id desc").Limit(limit).Offset(offset).Find(&orders)

	type OrderSummary struct {
		OrderNumber   string  `json:"order_number"`
		ProductName   string  `json:"product_name"`
		PlanName      string  `json:"plan_name"`
		Quantity      int     `json:"quantity"`
		Amount        float64 `json:"amount"`
		PaymentStatus string  `json:"payment_status"`
		OrderStatus   string  `json:"order_status"`
		CreatedAt     string  `json:"created_at"`
	}
	out := make([]OrderSummary, 0, len(orders))
	for _, o := range orders {
		out = append(out, OrderSummary{
			OrderNumber:   o.OrderNumber,
			ProductName:   o.ProductName,
			PlanName:      o.PlanName,
			Quantity:      o.Quantity,
			Amount:        o.TotalAmount,
			PaymentStatus: o.PaymentStatus,
			OrderStatus:   o.OrderStatus,
			CreatedAt:     o.CreatedAt.Format(time.RFC3339),
		})
	}

	return c.JSON(fiber.Map{
		"status": "success",
		"page":   page,
		"limit":  limit,
		"total":  total,
		"orders": out,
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

// SMSForwarderInput maps JSON from Android SMS Forwarder / MacroDroid
type SMSForwarderInput struct {
	From      string `json:"from"`
	Sender    string `json:"sender"`
	Message   string `json:"message"`
	Text      string `json:"text"`
	Secret    string `json:"secret"`
	Timestamp int64  `json:"timestamp"`
}

// HandleSMSWebhook processes incoming SMS notifications from Android phone
func HandleSMSWebhook(c *fiber.Ctx) error {
	var input SMSForwarderInput
	if err := c.BodyParser(&input); err != nil {
		input.Sender = c.FormValue("sender", c.FormValue("from"))
		input.Message = c.FormValue("message", c.FormValue("text"))
		input.Secret = c.FormValue("secret")
	}

	sender := input.Sender
	if sender == "" {
		sender = input.From
	}
	message := input.Message
	if message == "" {
		message = input.Text
	}

	secretKey := strings.TrimSpace(database.GetSetting("sms_gateway_secret", ""))
	if secretKey == "" {
		return c.Status(403).JSON(fiber.Map{
			"ok":      false,
			"code":    "WEBHOOK_DISABLED",
			"message": "SMS gateway secret is not configured. Set sms_gateway_secret in Admin Settings.",
		})
	}
	providedSecret := strings.TrimSpace(input.Secret)
	if providedSecret == "" {
		providedSecret = strings.TrimSpace(c.Get("X-Webhook-Secret"))
	}
	if !constantTimeEqual(providedSecret, secretKey) {
		return c.Status(401).JSON(fiber.Map{
			"ok":      false,
			"code":    "UNAUTHORIZED",
			"message": "Invalid SMS gateway webhook secret",
		})
	}

	if message == "" {
		return c.Status(400).JSON(fiber.Map{"ok": false, "code": "EMPTY_MESSAGE"})
	}

	parsed := services.ParseIncomingSMS(sender, message)

	logEntry := models.SMSWebhookLog{
		Sender:    sender,
		RawSMS:    message,
		ParsedTrx: parsed.TrxID,
		ParsedAmt: parsed.Amount,
		Matched:   false,
	}

	if parsed.IsValid {
		trxUpper := strings.ToUpper(parsed.TrxID)

		// 1. Check pending Order (atomic row-lock to prevent double approval/stock issue)
		var order models.Order
		tx := database.DB.Begin()
		if err := withRowLock(tx).Preload("ProductPlan.Product").Where("UPPER(transaction_id) = ? AND payment_status = ?", trxUpper, "pending").First(&order).Error; err == nil && order.TotalAmount <= parsed.Amount+1.0 {
			order.PaymentStatus = "paid"

			if order.ProductPlan.Product.DeliveryType == "auto" && order.DeliveredPayload == "" {
				reqQty := order.Quantity
				if reqQty <= 0 {
					reqQty = 1
				}
				var stocks []models.Stock
				withStockLock(tx).Where("product_plan_id = ? AND is_sold = ?", order.ProductPlanID, false).Order("id asc").Limit(reqQty).Find(&stocks)
				if len(stocks) >= reqQty {
					now := time.Now()
					var payloads []string
					stockIDs := make([]uint, 0, len(stocks))
					for i := range stocks {
						stockIDs = append(stockIDs, stocks[i].ID)
						if reqQty > 1 {
							payloads = append(payloads, fmt.Sprintf("আইটেম #%d:\n%s", i+1, stocks[i].ItemContent))
						} else {
							payloads = append(payloads, stocks[i].ItemContent)
						}
					}
					tx.Model(&models.Stock{}).Where("id IN ?", stockIDs).Updates(map[string]interface{}{
						"is_sold":      true,
						"sold_at":      &now,
						"order_number": order.OrderNumber,
					})

					order.DeliveredPayload = strings.Join(payloads, "\n\n-------------------------\n\n")
					order.OrderStatus = "completed"
				}
			} else {
				order.OrderStatus = "completed"
			}

			tx.Save(&order)
			tx.Commit()

			InvalidateStoreCache()
			sendOrderEmailIfPossible(order)
			logEntry.Matched = true
			logEntry.MatchNote = fmt.Sprintf("Matched Order #%s (%s)", order.OrderNumber, order.ProductName)
			services.SendTelegramAlert(fmt.Sprintf("✅ Auto-matched SMS! Order #%s (৳%.2f) auto-approved via %s (TrxID: %s)", esc(order.OrderNumber), parsed.Amount, esc(parsed.Provider), esc(parsed.TrxID)))
		} else {
			tx.Rollback()
		}

		// 2. Check pending Wallet Deposit (atomic status='pending' guard + amount verification)
		if !logEntry.Matched {
			var wTx models.WalletTransaction
			tx2 := database.DB.Begin()
			if err := withRowLock(tx2).Where("UPPER(trx_id) = ? AND status = ?", trxUpper, "pending").First(&wTx).Error; err == nil && wTx.Amount <= parsed.Amount+1.0 {
				updRes := tx2.Model(&models.WalletTransaction{}).
					Where("id = ? AND status = ?", wTx.ID, "pending").
					Updates(map[string]interface{}{
						"status": "approved",
						"note":   fmt.Sprintf("%s (Auto-approved via SMS Gateway)", wTx.Note),
					})
				if updRes.Error == nil && updRes.RowsAffected == 1 {
					tx2.Model(&models.User{}).Where("id = ?", wTx.UserID).Update("wallet_balance", gorm.Expr("wallet_balance + ?", wTx.Amount))
					tx2.Commit()

					InvalidateUserCache(wTx.UserID)
					var wUser models.User
					if err := database.DB.First(&wUser, wTx.UserID).Error; err == nil && wUser.Email != "" {
						services.DispatchEmail(wUser.Email, "ওয়ালেট ব্যালেন্স যুক্ত হয়েছে — Elevate Vault", fmt.Sprintf(`
							<div style="font-family:sans-serif;max-width:520px;margin:auto;padding:24px;border:1px solid #e2e8f0;border-radius:16px;">
								<h2 style="color:#009b4d;">ডিপোজিট সফল হয়েছে!</h2>
								<p>হ্যালো %s, আপনার <strong>৳%.2f</strong> টাকার ডিপোজিট (TrxID: <strong>%s</strong>) ভেরিফাই হয়ে ওয়ালেটে যুক্ত হয়েছে।</p>
							</div>
						`, esc(wUser.Name), wTx.Amount, esc(wTx.TrxID)))
					}

					logEntry.Matched = true
					logEntry.MatchNote = fmt.Sprintf("Matched Wallet Deposit #%d for User %d (৳%.2f)", wTx.ID, wTx.UserID, wTx.Amount)
					services.SendTelegramAlert(fmt.Sprintf("💰 Auto-matched SMS! Deposit for User %d (৳%.2f) auto-credited via %s (TrxID: %s)", wTx.UserID, wTx.Amount, esc(parsed.Provider), esc(parsed.TrxID)))
				} else {
					tx2.Rollback()
				}
			} else {
				tx2.Rollback()
			}
		}
	}

	database.DB.Create(&logEntry)

	return c.JSON(fiber.Map{
		"ok":         true,
		"status":     "processed",
		"provider":   parsed.Provider,
		"trx_id":     parsed.TrxID,
		"amount":     parsed.Amount,
		"matched":    logEntry.Matched,
		"match_note": logEntry.MatchNote,
	})
}

// TempMailPage renders disposable temp mail UI instantly (inbox loads async on client init)
func TempMailPage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	admin := GetAdminUser(c)

	initialEmail := services.GenerateRandomTempMail()
	inbox := services.TempMailResponse{
		Success: true,
		Email:   initialEmail,
	}

	return c.Render("store/temp_mail", fiber.Map{
		"Title":        "টেম্প মেইল ও ওটিপি ভেরিফায়ার (Disposable Temp Mail & Live OTP)",
		"User":         user,
		"Admin":        admin,
		"InitialEmail": initialEmail,
		"Inbox":        inbox,
		"SiteName":     database.GetSetting("site_name", "Elevate Digital Vault"),
		"WhatsApp":     database.GetSetting("whatsapp_number", "8801700000000"),
	}, "layouts/main")
}

// ApiGenerateTempMail generates random email
func ApiGenerateTempMail(c *fiber.Ctx) error {
	newEmail := services.GenerateRandomTempMail()
	return c.JSON(fiber.Map{
		"ok":    true,
		"email": newEmail,
	})
}

// ApiGetTempMailInbox fetches latest emails and extracts OTP
func ApiGetTempMailInbox(c *fiber.Ctx) error {
	email := strings.TrimSpace(c.Query("email"))
	if email == "" {
		return c.Status(400).JSON(fiber.Map{"ok": false, "message": "Email is required"})
	}

	inbox := services.FetchTempMailInbox(email, 15)
	return c.JSON(inbox)
}

// ApiSendChatMessage handles customer live chat messages
func ApiSendChatMessage(c *fiber.Ctx) error {
	sessionID := strings.TrimSpace(c.FormValue("session_id"))
	message := strings.TrimSpace(c.FormValue("message"))
	senderName := strings.TrimSpace(c.FormValue("sender_name"))
	senderPhone := strings.TrimSpace(c.FormValue("sender_phone"))

	if len(sessionID) < 4 || len(sessionID) > 80 || message == "" {
		return c.Status(400).JSON(fiber.Map{"ok": false, "message": "Valid Session ID and message are required"})
	}
	if len(message) > 2000 {
		message = message[:2000]
	}
	if len(senderName) > 80 {
		senderName = senderName[:80]
	}
	if len(senderPhone) > 30 {
		senderPhone = senderPhone[:30]
	}

	user := GetCurrentUser(c)
	if user != nil {
		if senderName == "" {
			senderName = user.Name
		}
		if senderPhone == "" {
			senderPhone = user.Phone
		}
	}
	if senderName == "" {
		senderName = "Guest Visitor"
	}

	chatMsg := models.LiveChatMessage{
		SessionID:   sessionID,
		SenderType:  "customer",
		SenderName:  senderName,
		SenderPhone: senderPhone,
		Message:     message,
		CreatedAt:   time.Now(),
	}

	if err := database.DB.Create(&chatMsg).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"ok": false, "message": "Failed to save message"})
	}

	// Send instant alert to admin Telegram (HTML-escaped)
	services.SendTelegramAlert(fmt.Sprintf(`💬 <b>নতুন লাইভ চ্যাট মেসেজ!</b>
━━━━━━━━━━━━━━━━━━━━
👤 <b>কাস্টমার:</b> %s
📱 <b>ফোন:</b> %s
💬 <b>মেসেজ:</b> %s
🆔 <b>সেশন:</b> <code>%s</code>
🕒 %s`,
		esc(senderName), esc(senderPhone), esc(message), esc(sessionID), time.Now().Format("02 Jan 15:04")))

	return c.JSON(fiber.Map{
		"ok":      true,
		"message": chatMsg,
	})
}

// ApiGetChatMessages returns chat history for a session
func ApiGetChatMessages(c *fiber.Ctx) error {
	sessionID := strings.TrimSpace(c.Query("session_id"))
	if len(sessionID) < 4 || len(sessionID) > 80 {
		return c.Status(400).JSON(fiber.Map{"ok": false, "message": "Valid Session ID required"})
	}

	var messages []models.LiveChatMessage
	database.DB.Where("session_id = ?", sessionID).Order("created_at asc").Limit(50).Find(&messages)

	return c.JSON(fiber.Map{
		"ok":       true,
		"messages": messages,
	})
}
