package handlers

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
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
