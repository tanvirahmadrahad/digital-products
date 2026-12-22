package handlers

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"elevate-digital-vault/database"
	"elevate-digital-vault/models"
	"github.com/gofiber/fiber/v2"
)

var (
	sitemapMu      sync.RWMutex
	sitemapCache   string
	sitemapCacheAt time.Time
)

// RobotsTxt serves crawler directives cleanly
func RobotsTxt(c *fiber.Ctx) error {
	base := appBaseURL(c)
	c.Set("Content-Type", "text/plain; charset=utf-8")
	c.Set("Cache-Control", "public, max-age=86400")
	return c.SendString(fmt.Sprintf("User-agent: *\nAllow: /\nDisallow: /admin/\nDisallow: /dashboard\nDisallow: /wallet\nSitemap: %s/sitemap.xml\n", base))
}

// SitemapXML generates and caches (10m) an XML sitemap for all active products and public pages
func SitemapXML(c *fiber.Ctx) error {
	sitemapMu.RLock()
	if sitemapCache != "" && time.Since(sitemapCacheAt) < 10*time.Minute {
		xmlStr := sitemapCache
		sitemapMu.RUnlock()
		c.Set("Content-Type", "application/xml; charset=utf-8")
		c.Set("Cache-Control", "public, max-age=3600")
		return c.SendString(xmlStr)
	}
	sitemapMu.RUnlock()

	base := appBaseURL(c)
	staticPaths := []string{
		"/", "/track-order", "/tools/temp-mail", "/api-docs",
		"/faq", "/about-us", "/terms-of-service", "/privacy-policy", "/refund-policy",
	}

	var products []models.Product
	database.DB.Select("slug, updated_at").Where("is_active = ?", true).Order("sort_order asc").Find(&products)

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	for _, p := range staticPaths {
		b.WriteString(fmt.Sprintf("  <url><loc>%s%s</loc><changefreq>daily</changefreq></url>\n", esc(base), p))
	}
	for _, pr := range products {
		lastmod := pr.UpdatedAt.Format("2006-01-02")
		if lastmod == "0001-01-01" {
			lastmod = time.Now().Format("2006-01-02")
		}
		b.WriteString(fmt.Sprintf("  <url><loc>%s/product/%s</loc><lastmod>%s</lastmod><changefreq>daily</changefreq></url>\n", esc(base), esc(pr.Slug), lastmod))
	}
	b.WriteString(`</urlset>`)
	xmlStr := b.String()

	sitemapMu.Lock()
	sitemapCache = xmlStr
	sitemapCacheAt = time.Now()
	sitemapMu.Unlock()

	c.Set("Content-Type", "application/xml; charset=utf-8")
	c.Set("Cache-Control", "public, max-age=3600")
	return c.SendString(xmlStr)
}

// HealthCheck provides fast uptime & DB connectivity probe
func HealthCheck(c *fiber.Ctx) error {
	sqlDB, err := database.DB.DB()
	if err != nil || sqlDB.Ping() != nil {
		return c.Status(503).JSON(fiber.Map{"ok": false, "status": "degraded"})
	}
	return c.JSON(fiber.Map{
		"ok":     true,
		"status": "healthy",
		"time":   time.Now().Format(time.RFC3339),
	})
}
