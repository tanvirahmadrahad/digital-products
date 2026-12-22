package handlers

import (
	"bytes"
	"compress/gzip"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"html"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func sessionSecretKey() []byte {
	if s := os.Getenv("SESSION_SECRET"); s != "" {
		return []byte(s)
	}
	// Derive a deterministic instance-consistent key from persistent deployment env
	seed := os.Getenv("DATABASE_URL") + "|" + os.Getenv("RESEND_API_KEY") + "|elevate-vault-session-v1"
	sum := sha256.Sum256([]byte(seed))
	return sum[:]
}

func signUserID(uid uint) string {
	idStr := fmt.Sprintf("%d", uid)
	mac := hmac.New(sha256.New, sessionSecretKey())
	mac.Write([]byte(idStr))
	sig := hex.EncodeToString(mac.Sum(nil))
	return idStr + "." + sig
}

func verifySignedUserID(cookieVal string) (uint, bool) {
	parts := strings.SplitN(cookieVal, ".", 2)
	if len(parts) != 2 {
		return 0, false
	}
	uidInt, err := strconv.Atoi(parts[0])
	if err != nil || uidInt <= 0 {
		return 0, false
	}
	uid := uint(uidInt)
	expected := signUserID(uid)
	if len(cookieVal) != len(expected) {
		return 0, false
	}
	if subtle.ConstantTimeCompare([]byte(cookieVal), []byte(expected)) != 1 {
		return 0, false
	}
	return uid, true
}

func isHTTPSRequest(c *fiber.Ctx) bool {
	if c.Protocol() == "https" {
		return true
	}
	return strings.EqualFold(c.Get("X-Forwarded-Proto"), "https")
}

// SetSessionCookie issues an HMAC-signed, HttpOnly session cookie
func SetSessionCookie(c *fiber.Ctx, uid uint, duration time.Duration) {
	c.Cookie(&fiber.Cookie{
		Name:     "vault_user_id",
		Value:    signUserID(uid),
		Expires:  time.Now().Add(duration),
		HTTPOnly: true,
		Secure:   isHTTPSRequest(c),
		SameSite: "Lax",
	})
}

// ClearSessionCookie removes the signed session cookie
func ClearSessionCookie(c *fiber.Ctx) {
	c.Cookie(&fiber.Cookie{
		Name:     "vault_user_id",
		Value:    "",
		Expires:  time.Now().Add(-1 * time.Hour),
		HTTPOnly: true,
		Secure:   isHTTPSRequest(c),
		SameSite: "Lax",
	})
}

// withStockLock applies FOR UPDATE SKIP LOCKED on PostgreSQL to prevent double-selling under high concurrency
func withStockLock(tx *gorm.DB) *gorm.DB {
	if tx != nil && tx.Dialector != nil && tx.Dialector.Name() == "postgres" {
		return tx.Clauses(clause.Locking{
			Strength: "UPDATE",
			Options:  "SKIP LOCKED",
		})
	}
	return tx
}

// withRowLock applies FOR UPDATE row-level lock on PostgreSQL inside transactions
func withRowLock(tx *gorm.DB) *gorm.DB {
	if tx != nil && tx.Dialector != nil && tx.Dialector.Name() == "postgres" {
		return tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	return tx
}

// isFetchRequest checks if the client requested an instant AJAX JSON response instead of a full redirect
func isFetchRequest(c *fiber.Ctx) bool {
	return c.Get("X-Requested-With") == "fetch"
}

// IsExactOriginAllowed strictly verifies that an Origin header matches the request Host
// (prevents subdomain/prefix bypass like https://vpnstore.top.evil.com or substring bypass).
func IsExactOriginAllowed(origin, host string) bool {
	if origin == "" || host == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

// safeRedirectPath ensures post-login/action redirects stay strictly on this origin
func safeRedirectPath(raw, fallback string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return fallback
	}
	if strings.ContainsAny(raw, "\\\r\n") {
		return fallback
	}
	return raw
}

// isSafeURLOrPath allows only relative paths, hash anchors, or http(s) URLs (blocks javascript:/data: XSS)
func isSafeURLOrPath(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	if strings.HasPrefix(raw, "#") || (strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//")) {
		return !strings.ContainsAny(raw, "\r\n")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http"
}

// csvSafeCell mitigates Excel/Sheets CSV formula injection
func csvSafeCell(s string) string {
	if s == "" {
		return ""
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

// esc escapes untrusted text for safe inclusion inside HTML emails and Telegram HTML messages
func esc(s string) string {
	return html.EscapeString(s)
}

// isValidPaymentMethod allowlists accepted checkout payment methods
func isValidPaymentMethod(m string) bool {
	switch m {
	case "wallet", "bkash", "nagad", "rocket":
		return true
	}
	return false
}

// constantTimeEqual compares two secrets safely without timing side channels
func constantTimeEqual(a, b string) bool {
	if a == "" || b == "" || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// precompressGzip compresses cached guest HTML once in RAM so Fiber serves it with zero per-request CPU
func precompressGzip(raw []byte) []byte {
	if len(raw) == 0 {
		return nil
	}
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil
	}
	if _, err := gw.Write(raw); err != nil {
		_ = gw.Close()
		return nil
	}
	if err := gw.Close(); err != nil {
		return nil
	}
	return buf.Bytes()
}

// clearCookieNamed expires a cookie with consistent HttpOnly, Secure, and SameSite flags
func clearCookieNamed(c *fiber.Ctx, name string) {
	c.Cookie(&fiber.Cookie{
		Name:     name,
		Value:    "",
		Expires:  time.Now().Add(-1 * time.Hour),
		HTTPOnly: true,
		Secure:   isHTTPSRequest(c),
		SameSite: "Lax",
	})
}
