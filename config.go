package main

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// AppConfig contains process-level configuration. Content settings (site title
// and WebDAV) live in data/system.json and are managed from the admin panel.
type AppConfig struct {
	Addr         string
	DataDir      string
	StaticDir    string
	TemplateDir  string
	VideoDir     string
	CoverDir     string
	AvatarDir    string
	SessionKey   []byte
	CookieSecure bool

	AdminEmails map[string]bool

	CdifitBaseURL      string
	CdifitClientID     string
	CdifitClientSecret string
	CdifitRedirectURI  string
}

func loadAppConfig() AppConfig {
	staticDir := envOr("FOXCM_STATIC_DIR", "./static")
	secret := os.Getenv("FOXCM_SESSION_SECRET")
	if secret == "" {
		// Sessions are kept in memory, so a per-process key is sufficient and
		// avoids shipping a hard-coded secret. Set the env var for stable keys.
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			panic(fmt.Errorf("generate session key: %w", err))
		}
		secret = base64.RawURLEncoding.EncodeToString(buf)
	}

	cfg := AppConfig{
		Addr:               envOr("FOXCM_ADDR", ":6544"),
		DataDir:            envOr("FOXCM_DATA_DIR", "./data"),
		StaticDir:          staticDir,
		TemplateDir:        envOr("FOXCM_TEMPLATE_DIR", "./templates"),
		VideoDir:           filepath.Join(staticDir, "uploads", "videos"),
		CoverDir:           filepath.Join(staticDir, "uploads", "covers"),
		AvatarDir:          filepath.Join(staticDir, "uploads", "avatars"),
		SessionKey:         []byte(secret),
		CookieSecure:       envBool("FOXCM_COOKIE_SECURE", false),
		AdminEmails:        parseAdminEmails(os.Getenv("FOXCM_ADMIN_EMAILS")),
		CdifitBaseURL:      strings.TrimRight(envOr("CDIFIT_BASE_URL", "https://www.cdifit.cn"), "/"),
		CdifitClientID:     strings.TrimSpace(os.Getenv("CDIFIT_CLIENT_ID")),
		CdifitClientSecret: strings.TrimSpace(os.Getenv("CDIFIT_CLIENT_SECRET")),
		CdifitRedirectURI:  strings.TrimSpace(os.Getenv("CDIFIT_REDIRECT_URI")),
	}
	return cfg
}

func (c AppConfig) OAuthEnabled() bool {
	return c.CdifitClientID != "" && c.CdifitClientSecret != ""
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func parseAdminEmails(raw string) map[string]bool {
	out := map[string]bool{}
	for _, item := range strings.Split(raw, ",") {
		if email := strings.ToLower(strings.TrimSpace(item)); email != "" {
			out[email] = true
		}
	}
	return out
}
