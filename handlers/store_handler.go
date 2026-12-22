package handlers

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
	"elevate-digital-vault/services"
	"github.com/gofiber/fiber/v2"
	"gorm.io/gorm"
)

func randomToken(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// PlanJSON and ProductJSON represent cached storefront catalog entries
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
	ID                      uint       `json:"id"`
	Name                    string     `json:"name"`
	Slug                    string     `json:"slug"`
	CategorySlug            string     `json:"category_slug"`
	CategoryName            string     `json:"category_name"`
	Thumbnail               string     `json:"thumbnail"`
	Badge                   string     `json:"badge"`
	DeliveryType            string     `json:"delivery_type"`
	DeliveryTimeText        string     `json:"delivery_time_text"`
	ShortDescription        string     `json:"short_description"`
	AccountType             string     `json:"account_type"`
	ValidityText            string     `json:"validity_text"`
	MinPrice                float64    `json:"min_price"`
	MaxPrice                float64    `json:"max_price"`
	Url                     string     `json:"url"`
	DefaultPlanID           uint       `json:"default_plan_id"`
	DefaultPlanName         string     `json:"default_plan_name"`
	DefaultPlanPrice        float64    `json:"default_plan_price"`
	DefaultPlanRegularPrice float64    `json:"default_plan_regular_price"`
	Plans                   []PlanJSON `json:"plans"`
}

type cachedProductEntry struct {
	product   models.Product
	expiresAt time.Time
}

var (
	homeCacheMu      sync.RWMutex
	homeCacheAt      time.Time
	homeCacheData    fiber.Map
	homeGuestHTML    []byte
	homeGuestGzip    []byte
	homeCatalogCache []ProductJSON

	productCacheMu   sync.RWMutex
	productCache     = make(map[string]cachedProductEntry)
	productGuestHTML = make(map[string]cachedHTMLPage)

	stockCacheMu    sync.RWMutex
	stockCountCache = make(map[uint]int64)
	stockTotalCache = make(map[uint]int64)
	stockCacheAt    time.Time
	stockCacheFull  bool

	storeAppRef   *fiber.App
	prewarmActive atomic.Bool
)

type cachedHTMLPage struct {
	html      []byte
	gzip      []byte
	expiresAt time.Time
}

// sendCachedGuestHTML serves pre-rendered, pre-gzipped bytes from RAM with zero template/gzip CPU
func sendCachedGuestHTML(c *fiber.Ctx, raw, gz []byte) error {
	c.Set("Cache-Control", "public, max-age=15, stale-while-revalidate=60")
	c.Set("Vary", "Cookie, Accept-Encoding")
	c.Type("html", "utf-8")
	if len(gz) > 0 && strings.Contains(c.Get("Accept-Encoding"), "gzip") {
		c.Set("Content-Encoding", "gzip")
		return c.Send(gz)
	}
	return c.Send(raw)
}

// RegisterStoreApp registers the Fiber app instance for background cache pre-warming
func RegisterStoreApp(app *fiber.App) {
	storeAppRef = app
}

// getCachedStockCounts serves plan stock counts from memory (15m TTL) to eliminate Singapore DB RTTs on reads
func getCachedStockCounts(planIDs []uint) (map[uint]int64, map[uint]int64) {
	unsold := make(map[uint]int64, len(planIDs))
	total := make(map[uint]int64, len(planIDs))
	if len(planIDs) == 0 {
		return unsold, total
	}

	stockCacheMu.RLock()
	if stockCacheFull && time.Since(stockCacheAt) < 15*time.Minute {
		for _, id := range planIDs {
			unsold[id] = stockCountCache[id]
			total[id] = stockTotalCache[id]
		}
		stockCacheMu.RUnlock()
		return unsold, total
	}
	stockCacheMu.RUnlock()

	freshUnsold, freshTotal := database.GetStockCountsByPlanIDs(planIDs)
	stockCacheMu.Lock()
	for _, id := range planIDs {
		stockCountCache[id] = freshUnsold[id]
		stockTotalCache[id] = freshTotal[id]
	}
	if stockCacheAt.IsZero() {
		stockCacheAt = time.Now()
	}
	stockCacheMu.Unlock()
	return freshUnsold, freshTotal
}

// PrewarmStoreCache warms all active products, batched stock counts, and guest storefront HTML in RAM
func PrewarmStoreCache() {
	if !prewarmActive.CompareAndSwap(false, true) {
		return
	}
	defer prewarmActive.Store(false)

	var products []models.Product
	if err := database.DB.Where("is_active = ?", true).
		Preload("Category").
		Preload("Plans", func(db *gorm.DB) *gorm.DB {
			return db.Where("is_active = ?", true).Order("sort_order asc")
		}).
		Order("sort_order asc, id asc").
		Find(&products).Error; err == nil {

		allPlanIDs := make([]uint, 0, len(products)*2)
		newProductCache := make(map[string]cachedProductEntry, len(products))
		expires := time.Now().Add(15 * time.Minute)
		for _, p := range products {
			newProductCache[p.Slug] = cachedProductEntry{product: p, expiresAt: expires}
			for _, pl := range p.Plans {
				allPlanIDs = append(allPlanIDs, pl.ID)
			}
		}

		unsoldMap, totalMap := database.GetStockCountsByPlanIDs(allPlanIDs)
		stockCacheMu.Lock()
		stockCountCache = unsoldMap
		stockTotalCache = totalMap
		stockCacheAt = time.Now()
		stockCacheFull = true
		stockCacheMu.Unlock()

		productCacheMu.Lock()
		productCache = newProductCache
		productCacheMu.Unlock()
	}

	// Warm HomePage cache + rendered guest HTML via Fiber's in-process handler if registered
	if storeAppRef != nil {
		req := httptest.NewRequest("GET", "/", nil)
		resp, err := storeAppRef.Test(req, 15000)
		if err == nil && resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		// Warm top product detail pages so first clicks respond in microseconds
		for i, p := range products {
			if i >= 12 {
				break
			}
			pReq := httptest.NewRequest("GET", "/product/"+p.Slug, nil)
			pResp, pErr := storeAppRef.Test(pReq, 10000)
			if pErr == nil && pResp != nil && pResp.Body != nil {
				_ = pResp.Body.Close()
			}
		}
	}
}

// InvalidateStoreCache clears homepage, search, stock count, and product detail caches on catalog/stock changes
func InvalidateStoreCache() {
	homeCacheMu.Lock()
	homeCacheData = nil
	homeGuestHTML = nil
	homeGuestGzip = nil
	homeCatalogCache = nil
	homeCacheMu.Unlock()

	productCacheMu.Lock()
	productCache = make(map[string]cachedProductEntry)
	productGuestHTML = make(map[string]cachedHTMLPage)
	productCacheMu.Unlock()

	stockCacheMu.Lock()
	stockCacheFull = false
	stockCacheAt = time.Time{}
	stockCountCache = make(map[uint]int64)
	stockTotalCache = make(map[uint]int64)
	stockCacheMu.Unlock()

	if storeAppRef != nil {
		go PrewarmStoreCache()
	}
}

func sendOrderEmailIfPossible(order models.Order) {
	if order.CustomerEmail == "" {
		return
	}
	credBlock := ""
	if order.DeliveredPayload != "" {
		credBlock = fmt.Sprintf(`<div style="background:#0f172a;color:#34d399;padding:14px;border-radius:10px;font-family:monospace;white-space:pre-wrap;margin:14px 0;">%s</div>`, html.EscapeString(order.DeliveredPayload))
	}
	services.DispatchEmail(order.CustomerEmail, fmt.Sprintf("অর্ডার কনফার্মেশন #%s — Elevate Digital Vault", order.OrderNumber), fmt.Sprintf(`
		<div style="font-family:sans-serif;max-width:540px;margin:auto;padding:24px;border:1px solid #e2e8f0;border-radius:16px;">
			<h2 style="color:#009b4d;">অর্ডার কনফার্মেশন (#%s)</h2>
			<p>হ্যালো %s, আপনার অর্ডারটি সফলভাবে গৃহীত হয়েছে।</p>
			<p><strong>প্রোডাক্ট:</strong> %s (%s)<br><strong>পরিমাণ:</strong> %d<br><strong>মোট মূল্য:</strong> ৳%.2f<br><strong>স্ট্যাটাস:</strong> %s</p>
			%s
			<a href="https://vpnstore.top/order/invoice/%s" style="display:inline-block;background:#009b4d;color:#fff;padding:10px 20px;border-radius:10px;text-decoration:none;font-weight:bold;">ইনভয়েস দেখুন</a>
		</div>
	`, html.EscapeString(order.OrderNumber), html.EscapeString(order.CustomerName), html.EscapeString(order.ProductName), html.EscapeString(order.PlanName), order.Quantity, order.TotalAmount, html.EscapeString(order.OrderStatus), credBlock, url.PathEscape(order.OrderNumber)))
}

// HomePage renders the primary storefront with Category & Duration interactive hub
func HomePage(c *fiber.Ctx) error {
	user := GetCurrentUser(c)

	homeCacheMu.RLock()
	if user == nil && len(homeGuestHTML) > 0 && time.Since(homeCacheAt) < 15*time.Minute {
		htmlCopy := homeGuestHTML
		gzCopy := homeGuestGzip
		homeCacheMu.RUnlock()
		return sendCachedGuestHTML(c, htmlCopy, gzCopy)
	}
	if homeCacheData != nil && time.Since(homeCacheAt) < 15*time.Minute {
		cached := make(fiber.Map, len(homeCacheData)+1)
		for k, v := range homeCacheData {
			cached[k] = v
		}
		homeCacheMu.RUnlock()
		cached["User"] = user
		return c.Render("store/index", cached, "layouts/main")
	}
	homeCacheMu.RUnlock()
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

		var defaultPlanID uint = 0
		var defaultPlanName string = ""
		var defaultPlanPrice float64 = minPrice
		var defaultPlanRegularPrice float64 = minPrice
		if len(p.Plans) > 0 {
			defaultPlanID = p.Plans[0].ID
			defaultPlanName = p.Plans[0].Name
			defaultPlanPrice = p.Plans[0].SalePrice
			defaultPlanRegularPrice = p.Plans[0].RegularPrice
		}

		catalog = append(catalog, ProductJSON{
			ID:                      p.ID,
			Name:                    p.Name,
			Slug:                    p.Slug,
			CategorySlug:            p.Category.Slug,
			CategoryName:            p.Category.Name,
			Thumbnail:               p.Thumbnail,
			Badge:                   p.Badge,
			DeliveryType:            p.DeliveryType,
			DeliveryTimeText:        p.DeliveryTimeText,
			ShortDescription:        p.ShortDescription,
			AccountType:             accountType,
			ValidityText:            validityText,
			MinPrice:                minPrice,
			MaxPrice:                maxPrice,
			Url:                     "/product/" + p.Slug,
			DefaultPlanID:           defaultPlanID,
			DefaultPlanName:         defaultPlanName,
			DefaultPlanPrice:        defaultPlanPrice,
			DefaultPlanRegularPrice: defaultPlanRegularPrice,
			Plans:                   plansJSON,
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

	var banners []models.PromoBanner
	database.DB.Where("is_active = ?", true).Order("sort_order asc").Find(&banners)

	baseData := fiber.Map{
		"Title":           "Elevate Digital Vault — Instant VPN, OTT & Growth Subscriptions",
		"Categories":      categories,
		"Products":        products,
		"ProductList":     catalog,
		"PopularProducts": popularProducts,
		"CatalogRaw":      catalogRaw,
		"Notifications":   notifications,
		"Banners":         banners,
		"SiteName":        database.GetSetting("site_name", "Elevate Digital Vault"),
		"SupportPhone":    database.GetSetting("support_phone", "+880 1700-000000"),
		"SupportEmail":    database.GetSetting("support_email", "elevatedigitalvault@gmail.com"),
		"WhatsApp":        database.GetSetting("whatsapp_number", "8801700000000"),
	}

	var builtGuestHTML []byte
	if views := c.App().Config().Views; views != nil {
		guestData := make(fiber.Map, len(baseData)+1)
		for k, v := range baseData {
			guestData[k] = v
		}
		guestData["User"] = nil
		var buf bytes.Buffer
		if err := views.Render(&buf, "store/index", guestData, "layouts/main"); err == nil {
			builtGuestHTML = buf.Bytes()
		}
	}

	builtGuestGzip := precompressGzip(builtGuestHTML)

	homeCacheMu.Lock()
	homeCacheData = baseData
	homeGuestHTML = builtGuestHTML
	homeGuestGzip = builtGuestGzip
	homeCatalogCache = catalog
	homeCacheAt = time.Now()
	homeCacheMu.Unlock()

	if user == nil && len(builtGuestHTML) > 0 {
		return sendCachedGuestHTML(c, builtGuestHTML, builtGuestGzip)
	}

	renderData := make(fiber.Map, len(baseData)+1)
	for k, v := range baseData {
		renderData[k] = v
	}
	renderData["User"] = user

	return c.Render("store/index", renderData, "layouts/main")
}

// SearchAPI returns instant autocomplete search results (0 DB queries when catalog is cached)
func SearchAPI(c *fiber.Ctx) error {
	query := strings.ToLower(strings.TrimSpace(c.Query("q")))
	if len(query) < 1 {
		return c.JSON([]fiber.Map{})
	}

	homeCacheMu.RLock()
	cachedCatalog := homeCatalogCache
	homeCacheMu.RUnlock()

	if len(cachedCatalog) > 0 {
		var results []fiber.Map
		for _, item := range cachedCatalog {
			if strings.Contains(strings.ToLower(item.Name), query) ||
				strings.Contains(strings.ToLower(item.ShortDescription), query) ||
				strings.Contains(strings.ToLower(item.CategoryName), query) {
				results = append(results, fiber.Map{
					"id":        item.ID,
					"name":      item.Name,
					"category":  item.CategoryName,
					"thumbnail": item.Thumbnail,
					"min_price": item.MinPrice,
					"url":       item.Url,
				})
				if len(results) >= 8 {
					break
				}
			}
		}
		return c.JSON(results)
	}

	var products []models.Product
	like := "%" + query + "%"
	database.DB.Where("is_active = ? AND (LOWER(name) LIKE ? OR LOWER(short_description) LIKE ?)", true, like, like).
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

// ProductDetail renders the product page with cached metadata & cached stock counts
func ProductDetail(c *fiber.Ctx) error {
	slug := c.Params("slug")
	user := GetCurrentUser(c)

	if user == nil {
		productCacheMu.RLock()
		if entry, ok := productGuestHTML[slug]; ok && len(entry.html) > 0 && time.Now().Before(entry.expiresAt) {
			htmlCopy := entry.html
			gzCopy := entry.gzip
			productCacheMu.RUnlock()
			return sendCachedGuestHTML(c, htmlCopy, gzCopy)
		}
		productCacheMu.RUnlock()
	}

	var product models.Product
	foundCached := false

	productCacheMu.RLock()
	if entry, ok := productCache[slug]; ok && time.Now().Before(entry.expiresAt) {
		product = entry.product
		// Deep copy Plans slice so stock mutation stays isolated
		plansCopy := make([]models.ProductPlan, len(entry.product.Plans))
		copy(plansCopy, entry.product.Plans)
		product.Plans = plansCopy
		foundCached = true
	}
	productCacheMu.RUnlock()

	if !foundCached {
		err := database.DB.Where("slug = ? AND is_active = ?", slug, true).
			Preload("Category").
			Preload("Plans", func(db *gorm.DB) *gorm.DB {
				return db.Where("is_active = ?", true).Order("sort_order asc")
			}).
			First(&product).Error
		if err != nil {
			return c.Redirect("/")
		}
		productCacheMu.Lock()
		productCache[slug] = cachedProductEntry{product: product, expiresAt: time.Now().Add(15 * time.Minute)}
		productCacheMu.Unlock()
	}

	// Served from 15m RAM stock count cache (falls back to 1 batched GROUP BY query if missing)
	planIDs := make([]uint, len(product.Plans))
	for i := range product.Plans {
		planIDs[i] = product.Plans[i].ID
	}
	unsoldMap, _ := getCachedStockCounts(planIDs)
	for i := range product.Plans {
		product.Plans[i].AvailableStockCount = unsoldMap[product.Plans[i].ID]
	}

	renderData := fiber.Map{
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
		"BanglaQR":     database.GetSetting("bangla_qr_url", ""),
	}

	if user == nil {
		if views := c.App().Config().Views; views != nil {
			var buf bytes.Buffer
			if err := views.Render(&buf, "store/product", renderData, "layouts/main"); err == nil {
				htmlBytes := buf.Bytes()
				gzBytes := precompressGzip(htmlBytes)
				productCacheMu.Lock()
				productGuestHTML[slug] = cachedHTMLPage{html: htmlBytes, gzip: gzBytes, expiresAt: time.Now().Add(15 * time.Minute)}
				productCacheMu.Unlock()
				return sendCachedGuestHTML(c, htmlBytes, gzBytes)
			}
		}
	}

	return c.Render("store/product", renderData, "layouts/main")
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

	if !isValidPaymentMethod(paymentMethod) {
		return c.Status(400).SendString("সঠিক পেমেন্ট মেথড নির্বাচন করুন।")
	}

	var plan models.ProductPlan
	if err := database.DB.Preload("Product.Category").Where("id = ? AND is_active = ?", planID, true).First(&plan).Error; err != nil || !plan.Product.IsActive {
		return c.Status(404).SendString("প্ল্যানটি পাওয়া যায়নি অথবা বর্তমানে বন্ধ রয়েছে।")
	}

	quantityStr := strings.TrimSpace(c.FormValue("quantity"))
	quantity := 1
	if quantityStr != "" {
		q, err := strconv.Atoi(quantityStr)
		if err != nil || q <= 0 {
			return c.Status(400).SendString("সঠিক পরিমাণ (Quantity) প্রদান করুন।")
		}
		quantity = q
	}

	isSMM := plan.Product.Category.Slug == "social-service"
	smmLink := strings.TrimSpace(c.FormValue("smm_link"))
	if !isSMM && quantity > 100 {
		return c.Status(400).SendString("একবারে সর্বোচ্চ ১০০টি অর্ডার করা যাবে।")
	}
	if isSMM && (quantity < 10 || quantity > 100000) {
		return c.Status(400).SendString("SMM অর্ডারের পরিমাণ ১০ থেকে ১,০০,০০০-এর মধ্যে হতে হবে।")
	}

	// Validate available stock limit: allow pre-order if stock is 0 (skip for SMM API orders)
	isPreorder := false
	if !isSMM {
		var availableStockCount int64
		database.DB.Model(&models.Stock{}).Where("product_plan_id = ? AND is_sold = ?", plan.ID, false).Count(&availableStockCount)
		if availableStockCount == 0 {
			isPreorder = true
		} else if int64(quantity) > availableStockCount {
			return c.Status(400).SendString(fmt.Sprintf("দুঃখিত! এই প্ল্যানে মাত্র %d টি স্টক মজুদ রয়েছে। আপনি সর্বোচ্চ %d টি নির্বাচন করতে পারবেন।", availableStockCount, availableStockCount))
		}
	}

	orderNumber := fmt.Sprintf("EDV-%d-%s", time.Now().Unix()%1000000, strings.ToUpper(randomToken(2)))
	secretToken := randomToken(16)

	// Price check: if reseller, apply wholesale price
	unitPrice := plan.SalePrice
	if user != nil && user.Role == "reseller" && plan.ResellerPrice > 0 {
		unitPrice = plan.ResellerPrice
	}
	totalAmount := unitPrice * float64(quantity)
	if isSMM {
		totalAmount = (unitPrice / 1000.0) * float64(quantity)
	}

	// User-specific VIP discount or Coupon code discount
	couponCode := strings.ToUpper(strings.TrimSpace(c.FormValue("coupon_code")))
	var discountAmount float64 = 0
	var validCoupon *models.Coupon
	if couponCode != "" {
		var coupon models.Coupon
		if err := database.DB.Where("code = ? AND is_active = ?", couponCode, true).First(&coupon).Error; err == nil {
			if coupon.ExpiresAt == nil || coupon.ExpiresAt.After(time.Now()) {
				if totalAmount >= coupon.MinSpend {
					validCoupon = &coupon
					if coupon.Type == "percentage" {
						discountAmount = totalAmount * (coupon.Value / 100.0)
						if coupon.MaxDiscount > 0 && discountAmount > coupon.MaxDiscount {
							discountAmount = coupon.MaxDiscount
						}
					} else {
						discountAmount = coupon.Value
						if discountAmount > totalAmount {
							discountAmount = totalAmount
						}
					}
					if discountAmount > 0 {
						totalAmount = totalAmount - discountAmount
						if totalAmount < 0 {
							totalAmount = 0
						}
					}
				}
			}
		}
	} else if user != nil && user.DiscountPercent > 0 {
		// Auto apply user-specific discount
		userDiscount := totalAmount * (user.DiscountPercent / 100.0)
		discountAmount = userDiscount
		couponCode = fmt.Sprintf("VIP-%.0f%%", user.DiscountPercent)
		totalAmount = totalAmount - discountAmount
		if totalAmount < 0 {
			totalAmount = 0
		}
	}

	// Wallet payment validation
	if paymentMethod == "wallet" {
		if user == nil {
			return c.Redirect(fmt.Sprintf("/login?redirect=/product/%s&error=অর্ডার+করতে+প্রথমে+লগইন+করুন", plan.Product.Slug))
		}
		if user.WalletBalance < totalAmount {
			return c.Redirect("/wallet?error=অপর্যাপ্ত+ওয়ালেট+ব্যালেন্স!+দয়া+করে+টাকা+যোগ+করুন")
		}
	}

	// Anti-Fraud check: if transactionID is provided, verify it has not been used before (case-insensitive)
	if transactionID != "" {
		upperTrx := strings.ToUpper(transactionID)
		var duplicateCount int64
		database.DB.Model(&models.Order{}).Where("UPPER(transaction_id) = ? AND (payment_status = 'paid' OR order_status = 'completed')", upperTrx).Count(&duplicateCount)
		var duplicateWalletCount int64
		database.DB.Model(&models.WalletTransaction{}).Where("UPPER(trx_id) = ? AND status = 'approved'", upperTrx).Count(&duplicateWalletCount)
		if duplicateCount > 0 || duplicateWalletCount > 0 {
			var uid *uint
			uEmail := ""
			if user != nil {
				uid = &user.ID
				uEmail = user.Email
			}
			database.DB.Create(&models.SecurityAlert{
				IPAddress:  c.IP(),
				UserID:     uid,
				UserEmail:  uEmail,
				TrxID:      transactionID,
				ActionType: "duplicate_trx",
				Details:    fmt.Sprintf("Attempted to reuse verified TrxID %s on plan %s", transactionID, plan.Name),
			})
			return c.Status(400).SendString("এই ট্রানজেকশন আইডি (TrxID) ইতিপূর্বে ব্যবহার করা হয়েছে! অনুগ্রহ করে নতুন ও সঠিক TrxID প্রদান করুন।")
		}
	}

	var order models.Order
	order = models.Order{
		OrderNumber:    orderNumber,
		CustomerName:   customerName,
		CustomerPhone:  customerPhone,
		ProductPlanID:  plan.ID,
		ProductName:    plan.Product.Name,
		PlanName:       plan.Name,
		Quantity:       quantity,
		TotalAmount:    totalAmount,
		CouponCode:     couponCode,
		DiscountAmount: discountAmount,
		PaymentMethod:  paymentMethod,
		PaymentNumber:  paymentNumber,
		TransactionID:  transactionID,
		SecretToken:    secretToken,
	}

	if user != nil {
		order.UserID = &user.ID
		order.CustomerEmail = user.Email
	}
	if isSMM && smmLink != "" {
		order.DeliveredPayload = fmt.Sprintf("SMM Target Link: %s | Quantity: %d", smmLink, quantity)
	}

	// Database Transaction with Atomic Stock Lock
	tx := database.DB.Begin()

	// If Wallet payment: deduct instantly and mark paid
	if paymentMethod == "wallet" {
		order.PaymentStatus = "paid"
		deductRes := tx.Model(&models.User{}).Where("id = ? AND wallet_balance >= ?", user.ID, totalAmount).
			Update("wallet_balance", gorm.Expr("wallet_balance - ?", totalAmount))
		if deductRes.Error != nil || deductRes.RowsAffected == 0 {
			tx.Rollback()
			return c.Redirect("/wallet?error=অপর্যাপ্ত+ওয়ালেট+ব্যালেন্স!+দয়া+করে+টাকা+যোগ+করুন")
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

	// Auto delivery stock check (atomic FOR UPDATE SKIP LOCKED on PostgreSQL)
	if plan.Product.DeliveryType == "auto" {
		var stocks []models.Stock
		err := withStockLock(tx).Where("product_plan_id = ? AND is_sold = ?", plan.ID, false).
			Order("id asc").Limit(quantity).Find(&stocks).Error
		if err == nil && len(stocks) == quantity {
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
		} else if !isPreorder && !isSMM && order.PaymentStatus == "paid" {
			// Concurrent buyer claimed remaining stock before our lock: refund/abort instead of taking payment with zero stock
			tx.Rollback()
			return c.Status(409).SendString("দুঃখিত! স্টক এই মুহূর্তে শেষ হয়ে গেছে। অনুগ্রহ করে পুনরায় চেষ্টা করুন।")
		}
	}

	if isPreorder {
		order.IsPreorder = true
		order.OrderStatus = "preorder"
		order.PreorderNote = "স্টক শূন্য। নতুন স্টক যুক্ত হওয়ামাত্র স্বয়ংক্রিয়ভাবে ডেলিভারি হবে।"
	}

	if err := tx.Create(&order).Error; err != nil {
		tx.Rollback()
		return c.Status(500).SendString("অর্ডার তৈরিতে সমস্যা হয়েছে।")
	}

	if validCoupon != nil {
		tx.Model(validCoupon).Update("used_count", gorm.Expr("used_count + 1"))
	}

	tx.Commit()

	if user != nil {
		InvalidateUserCache(user.ID)
	}
	InvalidateStoreCache()

	// Dispatch Telegram & Order Confirmation Email via Resend
	services.NotifyNewOrder(order)
	if !isSMM {
		var remainingStock int64
		database.DB.Model(&models.Stock{}).Where("product_plan_id = ? AND is_sold = ?", plan.ID, false).Count(&remainingStock)
		if remainingStock <= 2 {
			services.NotifyLowStock(plan.Product.Name, plan.Name, remainingStock)
		}
	}
	if order.PaymentStatus == "paid" || order.OrderStatus == "completed" {
		sendOrderEmailIfPossible(order)
	}

	return c.Redirect(fmt.Sprintf("/order/success?order_number=%s&token=%s", order.OrderNumber, order.SecretToken))
}

// OrderSuccess shows order details and auto-delivered ID:Pass
func OrderSuccess(c *fiber.Ctx) error {
	orderNumber := strings.TrimSpace(c.Query("order_number"))
	token := strings.TrimSpace(c.Query("token"))
	if orderNumber == "" || token == "" {
		return c.Redirect("/")
	}

	var order models.Order
	err := database.DB.Where("order_number = ?", orderNumber).
		Preload("ProductPlan.Product.Category").
		First(&order).Error

	if err != nil || !constantTimeEqual(token, order.SecretToken) {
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
		// Mask sensitive credentials on public lookup unless owned by logged-in user or admin
		for i := range orders {
			isOwner := user != nil && (user.Role == "admin" || (orders[i].UserID != nil && *orders[i].UserID == user.ID))
			if !isOwner && orders[i].DeliveredPayload != "" {
				orders[i].DeliveredPayload = "🔒 ডেলিভারি ক্রেডেনশিয়াল দেখতে আপনার অ্যাকাউন্টে লগইন করে ড্যাশবোর্ড বা ইনভয়েস দেখুন।"
			}
		}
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

// ValidateCoupon validates a coupon code against current subtotal
func ValidateCoupon(c *fiber.Ctx) error {
	type CouponReq struct {
		Code   string  `json:"code" form:"code"`
		Amount float64 `json:"amount" form:"amount"`
	}
	var req CouponReq
	if err := c.BodyParser(&req); err != nil {
		req.Code = c.FormValue("code")
		if a, err := strconv.ParseFloat(c.FormValue("amount"), 64); err == nil {
			req.Amount = a
		}
	}
	if req.Code == "" {
		req.Code = c.Query("code")
	}
	if req.Amount <= 0 {
		if a, err := strconv.ParseFloat(c.Query("amount"), 64); err == nil {
			req.Amount = a
		}
	}

	code := strings.ToUpper(strings.TrimSpace(req.Code))
	if code == "" {
		return c.JSON(fiber.Map{
			"valid":   false,
			"message": "দয়া করে কুপন কোড লিখুন।",
		})
	}

	var coupon models.Coupon
	if err := database.DB.Where("code = ? AND is_active = ?", code, true).First(&coupon).Error; err != nil {
		return c.JSON(fiber.Map{
			"valid":   false,
			"message": "দুঃখিত! কুপন কোডটি ভুল অথবা অকার্যকর।",
		})
	}

	if coupon.ExpiresAt != nil && coupon.ExpiresAt.Before(time.Now()) {
		return c.JSON(fiber.Map{
			"valid":   false,
			"message": "দুঃখিত! কুপন কোডের মেয়াদ শেষ হয়ে গেছে।",
		})
	}

	if req.Amount > 0 && req.Amount < coupon.MinSpend {
		return c.JSON(fiber.Map{
			"valid":   false,
			"message": fmt.Sprintf("এই কুপনটি ব্যবহার করতে ন্যূনতম ৳%.0f টাকার অর্ডার করতে হবে।", coupon.MinSpend),
		})
	}

	var discount float64 = 0
	if coupon.Type == "percentage" {
		discount = req.Amount * (coupon.Value / 100.0)
		if coupon.MaxDiscount > 0 && discount > coupon.MaxDiscount {
			discount = coupon.MaxDiscount
		}
	} else {
		discount = coupon.Value
		if req.Amount > 0 && discount > req.Amount {
			discount = req.Amount
		}
	}

	finalAmount := req.Amount - discount
	if finalAmount < 0 {
		finalAmount = 0
	}

	return c.JSON(fiber.Map{
		"valid":        true,
		"code":         coupon.Code,
		"type":         coupon.Type,
		"value":        coupon.Value,
		"discount":     discount,
		"final_amount": finalAmount,
		"message":      fmt.Sprintf("কুপন কোড '%s' সফলভাবে প্রয়োগ হয়েছে! ৳%.0f ডিসকাউন্ট।", coupon.Code, discount),
	})
}

// CartCheckout processes all cart items atomically
func CartCheckout(c *fiber.Ctx) error {
	user := GetCurrentUser(c)
	if user == nil {
		return c.Status(401).JSON(fiber.Map{
			"success":  false,
			"message":  "অর্ডার সম্পন্ন করতে প্রথমে অ্যাকাউন্টে লগইন করুন।",
			"redirect": "/login?redirect=/",
		})
	}

	type CartItemReq struct {
		PlanID  uint   `json:"plan_id"`
		Quantity int   `json:"quantity"`
		SMMQty  int    `json:"smm_qty"`
		SMMLink string `json:"smm_link"`
	}
	type CheckoutReq struct {
		Items      []CartItemReq `json:"items"`
		CouponCode string        `json:"coupon_code"`
	}

	var req CheckoutReq
	if err := c.BodyParser(&req); err != nil || len(req.Items) == 0 {
		return c.Status(400).JSON(fiber.Map{
			"success": false,
			"message": "কার্টে কোনো আইটেম পাওয়া যায়নি।",
		})
	}

	// Calculate total amount & prepare items
	type ValidatedItem struct {
		Plan     models.ProductPlan
		Quantity int
		Subtotal float64
		IsSMM    bool
		SMMLink  string
	}
	var validatedItems []ValidatedItem
	var rawTotal float64 = 0

	for _, it := range req.Items {
		if it.Quantity <= 0 {
			it.Quantity = 1
		}
		var plan models.ProductPlan
		if err := database.DB.Preload("Product.Category").Where("id = ? AND is_active = ?", it.PlanID, true).First(&plan).Error; err != nil || !plan.Product.IsActive {
			return c.Status(404).JSON(fiber.Map{
				"success": false,
				"message": fmt.Sprintf("প্ল্যান আইডি %d পাওয়া যায়নি বা বন্ধ রয়েছে।", it.PlanID),
			})
		}

		unitPrice := plan.SalePrice
		if user.Role == "reseller" && plan.ResellerPrice > 0 {
			unitPrice = plan.ResellerPrice
		}

		isSMM := plan.Product.Category.Slug == "social-service"
		actualQty := it.Quantity
		var subtotal float64
		if isSMM {
			if it.SMMQty >= 100 {
				actualQty = it.SMMQty
			} else if it.Quantity >= 100 {
				actualQty = it.Quantity
			} else {
				actualQty = 1000
			}
			subtotal = (unitPrice / 1000.0) * float64(actualQty)
		} else {
			subtotal = unitPrice * float64(actualQty)
		}
		if actualQty <= 0 || (!isSMM && actualQty > 100) || (isSMM && actualQty > 100000) {
			return c.Status(400).JSON(fiber.Map{
				"success": false,
				"message": "অবৈধ পরিমাণ (Quantity) প্রদান করা হয়েছে।",
			})
		}
		rawTotal += subtotal

		validatedItems = append(validatedItems, ValidatedItem{
			Plan:     plan,
			Quantity: actualQty,
			Subtotal: subtotal,
			IsSMM:    isSMM,
			SMMLink:  strings.TrimSpace(it.SMMLink),
		})
	}

	// Calculate coupon discount
	couponCode := strings.ToUpper(strings.TrimSpace(req.CouponCode))
	var discountAmount float64 = 0
	var validCoupon *models.Coupon
	if couponCode != "" {
		var coupon models.Coupon
		if err := database.DB.Where("code = ? AND is_active = ?", couponCode, true).First(&coupon).Error; err == nil {
			if coupon.ExpiresAt == nil || coupon.ExpiresAt.After(time.Now()) {
				if rawTotal >= coupon.MinSpend {
					validCoupon = &coupon
					if coupon.Type == "percentage" {
						discountAmount = rawTotal * (coupon.Value / 100.0)
						if coupon.MaxDiscount > 0 && discountAmount > coupon.MaxDiscount {
							discountAmount = coupon.MaxDiscount
						}
					} else {
						discountAmount = coupon.Value
						if discountAmount > rawTotal {
							discountAmount = rawTotal
						}
					}
				}
			}
		}
	}

	finalTotal := rawTotal - discountAmount
	if finalTotal < 0 {
		finalTotal = 0
	}

	// Check user wallet balance
	if user.WalletBalance < finalTotal {
		shortage := finalTotal - user.WalletBalance
		return c.Status(400).JSON(fiber.Map{
			"success":  false,
			"message":  fmt.Sprintf("অপর্যাপ্ত ওয়ালেট ব্যালেন্স! আপনার আরও ৳%.2f টাকা প্রয়োজন।", shortage),
			"shortage": shortage,
			"redirect": "/wallet",
		})
	}

	// Atomic DB transaction
	tx := database.DB.Begin()

	// Deduct wallet balance atomically with wallet_balance >= finalTotal guard
	deductRes := tx.Model(&models.User{}).Where("id = ? AND wallet_balance >= ?", user.ID, finalTotal).
		Update("wallet_balance", gorm.Expr("wallet_balance - ?", finalTotal))
	if deductRes.Error != nil || deductRes.RowsAffected == 0 {
		tx.Rollback()
		return c.Status(400).JSON(fiber.Map{
			"success": false,
			"message": "অপর্যাপ্ত ওয়ালেট ব্যালেন্স! দয়া করে টাকা যোগ করুন।",
		})
	}

	// Record coupon used count if any
	if validCoupon != nil {
		tx.Model(validCoupon).Update("used_count", gorm.Expr("used_count + 1"))
	}

	var createdOrders []models.Order
	var firstOrderNumber string
	var firstSecretToken string

	for idx, it := range validatedItems {
		orderNumber := fmt.Sprintf("EDV-%d-%s%d", time.Now().Unix()%1000000, strings.ToUpper(randomToken(2)), idx+1)
		secretToken := randomToken(16)
		if idx == 0 {
			firstOrderNumber = orderNumber
			firstSecretToken = secretToken
		}

		itemDiscount := float64(0)
		if rawTotal > 0 && discountAmount > 0 {
			itemDiscount = (it.Subtotal / rawTotal) * discountAmount
		}
		itemFinalTotal := it.Subtotal - itemDiscount
		if itemFinalTotal < 0 {
			itemFinalTotal = 0
		}

		ord := models.Order{
			OrderNumber:    orderNumber,
			UserID:         &user.ID,
			CustomerName:   user.Name,
			CustomerPhone:  user.Phone,
			CustomerEmail:  user.Email,
			ProductPlanID:  it.Plan.ID,
			ProductName:    it.Plan.Product.Name,
			PlanName:       it.Plan.Name,
			Quantity:       it.Quantity,
			TotalAmount:    itemFinalTotal,
			CouponCode:     couponCode,
			DiscountAmount: itemDiscount,
			PaymentMethod:  "wallet",
			PaymentStatus:  "paid",
			OrderStatus:    "processing",
			SecretToken:    secretToken,
		}

		if it.IsSMM && it.SMMLink != "" {
			ord.DeliveredPayload = fmt.Sprintf("SMM Target Link: %s | Quantity: %d", it.SMMLink, it.Quantity)
		} else if it.Plan.Product.DeliveryType == "auto" {
			var stocks []models.Stock
			if err := withStockLock(tx).Where("product_plan_id = ? AND is_sold = ?", it.Plan.ID, false).
				Order("id asc").Limit(it.Quantity).Find(&stocks).Error; err == nil && len(stocks) == it.Quantity {
				now := time.Now()
				var payloads []string
				for sIdx := range stocks {
					stocks[sIdx].IsSold = true
					stocks[sIdx].SoldAt = &now
					stocks[sIdx].OrderNumber = orderNumber
					tx.Save(&stocks[sIdx])
					if it.Quantity > 1 {
						payloads = append(payloads, fmt.Sprintf("আইটেম #%d:\n%s", sIdx+1, stocks[sIdx].ItemContent))
					} else {
						payloads = append(payloads, stocks[sIdx].ItemContent)
					}
				}
				ord.OrderStatus = "completed"
				ord.DeliveredPayload = strings.Join(payloads, "\n\n-------------------------\n\n")
			} else {
				ord.IsPreorder = true
				ord.OrderStatus = "preorder"
				ord.PreorderNote = "স্টক শূন্য। নতুন স্টক যুক্ত হওয়ামাত্র স্বয়ংক্রিয়ভাবে ডেলিভারি হবে।"
			}
		}

		if err := tx.Create(&ord).Error; err != nil {
			tx.Rollback()
			return c.Status(500).JSON(fiber.Map{
				"success": false,
				"message": "অর্ডার তৈরিতে সমস্যা হয়েছে।",
			})
		}

		createdOrders = append(createdOrders, ord)
	}

	// Record Wallet Transaction
	tx.Create(&models.WalletTransaction{
		UserID: user.ID,
		Type:   "purchase",
		Amount: finalTotal,
		Status: "approved",
		TrxID:  firstOrderNumber,
		Note:   fmt.Sprintf("কার্ট চেকআউট পরিশোধ (%d টি পণ্য)", len(validatedItems)),
	})

	tx.Commit()

	InvalidateUserCache(user.ID)
	InvalidateStoreCache()

	// Dispatch Telegram & Email notifications for cart orders
	for _, cord := range createdOrders {
		services.NotifyNewOrder(cord)
		sendOrderEmailIfPossible(cord)
		var remainingStock int64
		database.DB.Model(&models.Stock{}).Where("product_plan_id = ? AND is_sold = ?", cord.ProductPlanID, false).Count(&remainingStock)
		if remainingStock <= 2 {
			services.NotifyLowStock(cord.ProductName, cord.PlanName, remainingStock)
		}
	}

	redirectUrl := fmt.Sprintf("/order/success?order_number=%s&token=%s", firstOrderNumber, firstSecretToken)
	if len(createdOrders) > 1 {
		redirectUrl = "/dashboard"
	}

	return c.JSON(fiber.Map{
		"success":      true,
		"message":      "আপনার কার্ট অর্ডার সফলভাবে সম্পন্ন হয়েছে!",
		"redirect":     redirectUrl,
		"orders_count": len(createdOrders),
	})
}

// PaymentWebhook receives instant IPN webhook from payment gateway (e.g. UddoktaPay)
func PaymentWebhook(c *fiber.Ctx) error {
	apiKey := strings.TrimSpace(database.GetSetting("gateway_api_key", ""))
	headerKey := strings.TrimSpace(c.Get("RT-UDDOKTAPAY-API-KEY"))
	if apiKey == "" || !constantTimeEqual(headerKey, apiKey) {
		return c.Status(401).SendString("Unauthorized webhook key")
	}

	var payload services.UddoktaPayWebhookPayload
	if err := c.BodyParser(&payload); err != nil {
		return c.Status(400).SendString("Invalid JSON payload")
	}

	if payload.Status == "COMPLETED" {
		orderNumber := strings.TrimSpace(payload.Metadata["order_number"])
		if orderNumber != "" {
			tx := database.DB.Begin()
			var order models.Order
			if err := withRowLock(tx).Preload("ProductPlan.Product").Where("order_number = ?", orderNumber).First(&order).Error; err == nil && order.PaymentStatus != "paid" {
				if paidAmt, parseErr := strconv.ParseFloat(strings.TrimSpace(payload.Amount), 64); parseErr == nil && paidAmt+1.0 < order.TotalAmount {
					tx.Rollback()
					return c.Status(400).SendString("Insufficient payment amount")
				}
				order.PaymentStatus = "paid"
				order.TransactionID = payload.TransactionID
				if payload.PaymentMethod != "" {
					order.PaymentMethod = strings.ToLower(payload.PaymentMethod)
				}

				if order.DeliveredPayload == "" && order.ProductPlan.Product.DeliveryType == "auto" {
					reqQty := order.Quantity
					if reqQty <= 0 {
						reqQty = 1
					}
					var stocks []models.Stock
					if err := withStockLock(tx).Where("product_plan_id = ? AND is_sold = ?", order.ProductPlanID, false).
						Order("id asc").Limit(reqQty).Find(&stocks).Error; err == nil && len(stocks) >= reqQty {
						now := time.Now()
						var payloads []string
						for i := range stocks {
							stocks[i].IsSold = true
							stocks[i].SoldAt = &now
							stocks[i].OrderNumber = order.OrderNumber
							tx.Save(&stocks[i])
							if reqQty > 1 {
								payloads = append(payloads, fmt.Sprintf("আইটেম #%d:\n%s", i+1, stocks[i].ItemContent))
							} else {
								payloads = append(payloads, stocks[i].ItemContent)
							}
						}
						order.OrderStatus = "completed"
						order.DeliveredPayload = strings.Join(payloads, "\n\n-------------------------\n\n")
					}
				}
				tx.Save(&order)
				tx.Commit()

				InvalidateStoreCache()
				services.NotifyNewOrder(order)
				sendOrderEmailIfPossible(order)
			} else {
				tx.Rollback()
			}
		}
	}

	return c.SendStatus(200)
}

// ApiNotifyStock registers a customer email for back-in-stock alerts
func ApiNotifyStock(c *fiber.Ctx) error {
	planIDStr := strings.TrimSpace(c.FormValue("plan_id"))
	email := strings.ToLower(strings.TrimSpace(c.FormValue("email")))
	planID, err := strconv.Atoi(planIDStr)
	if err != nil || planID <= 0 || !strings.Contains(email, "@") {
		return c.Status(400).JSON(fiber.Map{"ok": false, "message": "সঠিক প্ল্যান ও ইমেইল দিন।"})
	}

	var existing models.StockNotification
	if database.DB.Where("product_plan_id = ? AND email = ? AND notified = ?", planID, email, false).First(&existing).Error == nil {
		return c.JSON(fiber.Map{"ok": true, "message": "আপনার ইমেইল ইতিমধ্যে তালিকায় আছে! স্টক এলেই জানিয়ে দেওয়া হবে।"})
	}

	notif := models.StockNotification{
		ProductPlanID: uint(planID),
		Email:         email,
		Notified:      false,
	}
	if err := database.DB.Create(&notif).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"ok": false, "message": "রিকোয়েস্ট সেভ করতে সমস্যা হয়েছে।"})
	}
	return c.JSON(fiber.Map{"ok": true, "message": "সফল! স্টক এলেই আপনার ইমেইলে নোটিফিকেশন চলে যাবে।"})
}
