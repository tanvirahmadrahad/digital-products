package models

import (
	"time"

	"gorm.io/gorm"
)

type User struct {
	ID              uint       `gorm:"primaryKey" json:"id"`
	Name            string     `gorm:"size:100;not null" json:"name"`
	Email           string     `gorm:"size:150;uniqueIndex;not null" json:"email"`
	Phone           string     `gorm:"size:30" json:"phone"`
	Password        string     `gorm:"size:255;not null" json:"-"`
	Role            string     `gorm:"size:30;default:'customer'" json:"role"` // admin, reseller, customer
	WalletBalance   float64    `gorm:"type:decimal(12,2);default:0.00" json:"wallet_balance"`
	ApiKey          string     `gorm:"size:100;uniqueIndex" json:"api_key"`
	ReferralCode    string     `gorm:"size:50" json:"referral_code"`
	Flags           string     `gorm:"size:100;default:'Verified'" json:"flags"` // e.g. "VerifiedGoogle", "Verified", "VIP", "Reseller"
	IsEmailVerified  bool       `gorm:"default:false" json:"is_email_verified"`
	VerifyToken      string     `gorm:"size:100;index" json:"-"`
	PendingEmail     string     `gorm:"size:150" json:"pending_email"`
	EmailChangeToken string     `gorm:"size:100;index" json:"-"`
	TwoFactorEnabled bool       `gorm:"default:false" json:"two_factor_enabled"`
	TwoFactorSecret  string     `gorm:"size:64" json:"-"`
	IsSuspended     bool       `gorm:"default:false;index" json:"is_suspended"`
	SuspendedReason string     `gorm:"size:255" json:"suspended_reason"`
	SuspendedAt     *time.Time `json:"suspended_at"`
	LastSeenAt      *time.Time `json:"last_seen_at"`
	DiscountPercent float64    `gorm:"type:decimal(5,2);default:0.00" json:"discount_percent"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`

	// Virtual fields for Admin View
	TotalPaid         float64 `gorm:"-" json:"total_paid"`
	LastPaidText      string  `gorm:"-" json:"last_paid_text"`
	ActiveOrdersCount int64   `gorm:"-" json:"active_orders_count"`
	LastSeenText      string  `gorm:"-" json:"last_seen_text"`
	JoinedText        string  `gorm:"-" json:"joined_text"`
}

type Category struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Name      string    `gorm:"size:100;not null" json:"name"`
	Slug      string    `gorm:"size:120;uniqueIndex;not null" json:"slug"`
	Icon      string    `gorm:"size:100" json:"icon"`
	SortOrder int       `gorm:"default:0" json:"sort_order"`
	IsActive  bool      `gorm:"default:true" json:"is_active"`
	Products  []Product `gorm:"foreignKey:CategoryID" json:"products,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Product struct {
	ID               uint          `gorm:"primaryKey" json:"id"`
	CategoryID       uint          `gorm:"index;not null" json:"category_id"`
	Category         Category      `gorm:"foreignKey:CategoryID" json:"category"`
	Name             string        `gorm:"size:150;not null" json:"name"`
	Slug             string        `gorm:"size:160;uniqueIndex;not null" json:"slug"`
	Thumbnail        string        `gorm:"size:255" json:"thumbnail"`
	Badge            string        `gorm:"size:50" json:"badge"` // e.g. "HOT", "POPULAR", "INSTANT"
	DeliveryType     string        `gorm:"size:30;default:'auto'" json:"delivery_type"` // auto, manual
	DeliveryTimeText string        `gorm:"size:100;default:'Instant (1s)'" json:"delivery_time_text"`
	ShortDescription string        `gorm:"size:500" json:"short_description"`
	FullDescription  string        `gorm:"type:text" json:"full_description"`
	SortOrder        int           `gorm:"default:0" json:"sort_order"`
	IsActive         bool          `gorm:"default:true" json:"is_active"`
	Plans            []ProductPlan `gorm:"foreignKey:ProductID" json:"plans,omitempty"`
	CreatedAt        time.Time     `json:"created_at"`
	UpdatedAt        time.Time     `json:"updated_at"`
}

type ProductPlan struct {
	ID               uint      `gorm:"primaryKey" json:"id"`
	ProductID        uint      `gorm:"index;not null" json:"product_id"`
	Product          Product   `gorm:"foreignKey:ProductID" json:"product"`
	Name             string    `gorm:"size:120;not null" json:"name"` // e.g. "7 Days (1 Device)"
	Duration         string    `gorm:"size:80;not null" json:"duration"` // e.g. "7 Days", "14 Days", "30 Days / 1 Month"
	DurationCategory string    `gorm:"size:30;index;default:'monthly'" json:"duration_category"` // "weekly", "14days", "monthly", "yearly", "3days", "other"
	RegularPrice     float64   `gorm:"type:decimal(10,2);default:0.00" json:"regular_price"`
	SalePrice        float64   `gorm:"type:decimal(10,2);not null" json:"sale_price"`
	ResellerPrice    float64   `gorm:"type:decimal(10,2);default:0.00" json:"reseller_price"`
	CostPrice        float64   `gorm:"type:decimal(10,2);default:0.00" json:"cost_price"`
	AllowPreorder    bool      `gorm:"default:true" json:"allow_preorder"`
	SortOrder        int       `gorm:"default:0" json:"sort_order"`
	IsActive         bool      `gorm:"default:true" json:"is_active"`
	Stocks           []Stock   `gorm:"foreignKey:ProductPlanID" json:"stocks,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`

	// Virtual fields for template
	AvailableStockCount int64 `gorm:"-" json:"available_stock_count"`
	TotalStockCount     int64 `gorm:"-" json:"total_stock_count"`
}

type Stock struct {
	ID            uint           `gorm:"primaryKey" json:"id"`
	ProductPlanID uint           `gorm:"index;not null" json:"product_plan_id"`
	ProductPlan   ProductPlan    `gorm:"foreignKey:ProductPlanID" json:"product_plan"`
	ItemContent   string         `gorm:"type:text;not null" json:"item_content"` // email:pass or license key
	IsSold        bool           `gorm:"default:false;index" json:"is_sold"`
	SoldAt        *time.Time     `json:"sold_at"`
	OrderID       *uint          `gorm:"index" json:"order_id"`
	OrderNumber   string         `gorm:"size:50" json:"order_number"`
	CreatedAt     time.Time      `json:"created_at"`
	DeletedAt     gorm.DeletedAt `gorm:"index" json:"-"`
}

type Order struct {
	ID               uint      `gorm:"primaryKey" json:"id"`
	OrderNumber      string    `gorm:"size:50;uniqueIndex;not null" json:"order_number"`
	UserID           *uint     `gorm:"index" json:"user_id"`
	User             *User     `gorm:"foreignKey:UserID" json:"user,omitempty"`
	CustomerName     string    `gorm:"size:100;not null" json:"customer_name"`
	CustomerPhone    string    `gorm:"size:30;not null" json:"customer_phone"`
	CustomerEmail    string    `gorm:"size:120" json:"customer_email"`
	ProductPlanID    uint      `gorm:"index" json:"product_plan_id"`
	ProductPlan      ProductPlan `gorm:"foreignKey:ProductPlanID" json:"product_plan"`
	ProductName      string    `gorm:"size:150" json:"product_name"`
	PlanName         string    `gorm:"size:120" json:"plan_name"`
	Quantity         int       `gorm:"default:1" json:"quantity"`
	TotalAmount      float64   `gorm:"type:decimal(10,2);not null" json:"total_amount"`
	CouponCode       string    `gorm:"size:50" json:"coupon_code"`
	DiscountAmount   float64   `gorm:"type:decimal(10,2);default:0.00" json:"discount_amount"`
	PaymentMethod    string    `gorm:"size:30;not null" json:"payment_method"` // bkash, nagad, rocket, wallet
	PaymentNumber    string    `gorm:"size:30" json:"payment_number"`
	TransactionID    string    `gorm:"size:100" json:"transaction_id"`
	PaymentStatus    string    `gorm:"size:30;default:'pending'" json:"payment_status"` // pending, paid, failed
	OrderStatus      string    `gorm:"size:30;default:'processing'" json:"order_status"` // completed, processing, cancelled
	DeliveredPayload string    `gorm:"type:text" json:"delivered_payload"` // ID:Pass or instructions shown to user
	IsPreorder       bool      `gorm:"default:false;index" json:"is_preorder"`
	PreorderNote     string    `gorm:"size:255" json:"preorder_note"`
	SecretToken        string    `gorm:"size:80;uniqueIndex" json:"secret_token"`
	IdempotencyKey     string    `gorm:"size:120;index" json:"idempotency_key,omitempty"`
	ExpiryReminderSent bool      `gorm:"default:false;index" json:"expiry_reminder_sent"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type WalletTransaction struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	UserID    uint      `gorm:"index;not null" json:"user_id"`
	User      User      `gorm:"foreignKey:UserID" json:"user"`
	Type      string    `gorm:"size:30;not null" json:"type"` // deposit, purchase, referral_bonus
	Amount    float64   `gorm:"type:decimal(10,2);not null" json:"amount"`
	Status    string    `gorm:"size:30;default:'approved'" json:"status"` // pending, approved, rejected
	TrxID     string    `gorm:"size:100" json:"trx_id"`
	Note      string    `gorm:"size:255" json:"note"`
	CreatedAt time.Time `json:"created_at"`
}

type SiteSetting struct {
	ID    uint   `gorm:"primaryKey" json:"id"`
	Key   string `gorm:"size:80;uniqueIndex;not null" json:"key"`
	Value string `gorm:"type:text" json:"value"`
}

type LiveNotification struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	CustomerName string    `gorm:"size:100" json:"customer_name"`
	ProductName  string    `gorm:"size:150" json:"product_name"`
	TimeAgoText  string    `gorm:"size:50" json:"time_ago_text"`
	IsActive     bool      `gorm:"default:true" json:"is_active"`
	CreatedAt    time.Time `json:"created_at"`
}

type Coupon struct {
	ID          uint       `gorm:"primaryKey" json:"id"`
	Code        string     `gorm:"size:50;uniqueIndex;not null" json:"code"`
	Type        string     `gorm:"size:20;default:'percentage'" json:"type"` // percentage, fixed
	Value       float64    `gorm:"type:decimal(10,2);not null" json:"value"`
	MinSpend    float64    `gorm:"type:decimal(10,2);default:0" json:"min_spend"`
	MaxDiscount float64    `gorm:"type:decimal(10,2);default:0" json:"max_discount"`
	IsActive    bool       `gorm:"default:true" json:"is_active"`
	UsedCount   int        `gorm:"default:0" json:"used_count"`
	ExpiresAt   *time.Time `json:"expires_at"`
	CreatedAt   time.Time  `json:"created_at"`
}

type RedeemCode struct {
	ID        uint       `gorm:"primaryKey" json:"id"`
	Code      string     `gorm:"size:50;uniqueIndex;not null" json:"code"`
	Amount    float64    `gorm:"type:decimal(10,2);not null" json:"amount"`
	IsUsed    bool       `gorm:"default:false;index" json:"is_used"`
	UsedByID  *uint      `gorm:"index" json:"used_by_id"`
	UsedAt    *time.Time `json:"used_at"`
	CreatedAt time.Time  `json:"created_at"`
}

type WarrantyClaim struct {
	ID                 uint      `gorm:"primaryKey" json:"id"`
	OrderID            uint      `gorm:"index;not null" json:"order_id"`
	Order              Order     `gorm:"foreignKey:OrderID" json:"order"`
	UserID             *uint     `gorm:"index" json:"user_id"`
	User               *User     `gorm:"foreignKey:UserID" json:"user,omitempty"`
	OrderNumber        string    `gorm:"size:60;not null" json:"order_number"`
	CustomerName       string    `gorm:"size:100" json:"customer_name"`
	CustomerPhone      string    `gorm:"size:40" json:"customer_phone"`
	ProductName        string    `gorm:"size:150" json:"product_name"`
	PlanName           string    `gorm:"size:120" json:"plan_name"`
	IssueType          string    `gorm:"size:80;default:'invalid_pass'" json:"issue_type"` // invalid_pass, expired_early, 2fa_locked, other
	Description        string    `gorm:"type:text;not null" json:"description"`
	Status             string    `gorm:"size:30;default:'pending'" json:"status"` // pending, resolved, rejected
	AdminNote          string    `gorm:"type:text" json:"admin_note"`
	ReplacementPayload string    `gorm:"type:text" json:"replacement_payload"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type SMSWebhookLog struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Sender    string    `gorm:"size:80" json:"sender"`
	RawSMS    string    `gorm:"type:text;not null" json:"raw_sms"`
	ParsedTrx string    `gorm:"size:100" json:"parsed_trx"`
	ParsedAmt float64   `gorm:"type:decimal(10,2)" json:"parsed_amt"`
	Matched   bool      `gorm:"default:false" json:"matched"`
	MatchNote string    `gorm:"size:255" json:"match_note"`
	CreatedAt time.Time `json:"created_at"`
}

type PromoBanner struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	Title        string    `gorm:"size:150;not null" json:"title"`
	Subtitle     string    `gorm:"size:255" json:"subtitle"`
	Badge        string    `gorm:"size:60" json:"badge"` // e.g. "HOT DEAL", "MEGA SALE", "B2B WHOLESALE"
	DiscountText string    `gorm:"size:60" json:"discount_text"` // e.g. "৫০% পর্যন্ত ছাড়"
	ButtonText   string    `gorm:"size:60;default:'অর্ডার করুন'" json:"button_text"`
	ButtonLink   string    `gorm:"size:255;default:'#services-hub'" json:"button_link"`
	BgGradient   string    `gorm:"size:120;default:'from-slate-900 via-emerald-950 to-slate-900'" json:"bg_gradient"`
	SortOrder    int       `gorm:"default:0" json:"sort_order"`
	IsActive     bool      `gorm:"default:true" json:"is_active"`
	CreatedAt    time.Time `json:"created_at"`
}

type LiveChatMessage struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	SessionID   string    `gorm:"size:80;index;not null" json:"session_id"`
	SenderType  string    `gorm:"size:20;default:'customer'" json:"sender_type"` // customer, admin, system
	SenderName  string    `gorm:"size:100" json:"sender_name"`
	SenderPhone string    `gorm:"size:30" json:"sender_phone"`
	Message     string    `gorm:"type:text;not null" json:"message"`
	IsRead      bool      `gorm:"default:false" json:"is_read"`
	CreatedAt   time.Time `json:"created_at"`
}

type SecurityAlert struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	IPAddress  string    `gorm:"size:60" json:"ip_address"`
	UserID     *uint     `gorm:"index" json:"user_id"`
	UserEmail  string    `gorm:"size:120" json:"user_email"`
	TrxID      string    `gorm:"size:100" json:"trx_id"`
	ActionType string    `gorm:"size:60" json:"action_type"` // duplicate_trx, brute_force, invalid_coupon
	Details    string    `gorm:"type:text" json:"details"`
	CreatedAt  time.Time `json:"created_at"`
}

type StockNotification struct {
	ID            uint      `gorm:"primaryKey" json:"id"`
	ProductPlanID uint      `gorm:"index;not null" json:"product_plan_id"`
	ProductPlan   ProductPlan `gorm:"foreignKey:ProductPlanID" json:"product_plan,omitempty"`
	Email         string      `gorm:"size:150;index;not null" json:"email"`
	Notified      bool        `gorm:"default:false;index" json:"notified"`
	CreatedAt     time.Time   `json:"created_at"`
}

type LoginLog struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	UserID    uint      `gorm:"index;not null" json:"user_id"`
	IPAddress string    `gorm:"size:60" json:"ip_address"`
	UserAgent string    `gorm:"size:255" json:"user_agent"`
	Status    string    `gorm:"size:30;default:'success'" json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

type Expense struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Title     string    `gorm:"size:150;not null" json:"title"`
	Amount    float64   `gorm:"type:decimal(10,2);not null" json:"amount"`
	Note      string    `gorm:"size:255" json:"note"`
	CreatedAt time.Time `json:"created_at"`
}

type SupportTicket struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	UserID      uint      `gorm:"index;not null" json:"user_id"`
	User        User      `gorm:"foreignKey:UserID" json:"user,omitempty"`
	OrderNumber string    `gorm:"size:50" json:"order_number"`
	Subject     string    `gorm:"size:150;not null" json:"subject"`
	Message     string    `gorm:"type:text;not null" json:"message"`
	AdminReply  string    `gorm:"type:text" json:"admin_reply"`
	Status      string    `gorm:"size:30;default:'open'" json:"status"` // open, replied, closed
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}
