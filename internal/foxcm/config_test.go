package foxcm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseEnvFile(t *testing.T) {
	parsed := parseEnvFile(strings.Join([]string{
		"\ufeff# comment",
		"",
		"FOXCM_ADDR = 127.0.0.1:7000 ",
		`export FOXCM_DATA_DIR="./runtime data"`,
		"FOXCM_SESSION_SECRET='secret#with-hash'",
		"FOXCM_ADMIN_EMAILS=a@example.com,b@example.com",
		"INVALID LINE",
		"1BAD=value",
		"FOXCM_COOKIE_SECURE=true",
	}, "\n"))

	want := map[string]string{
		"FOXCM_ADDR":           "127.0.0.1:7000",
		"FOXCM_DATA_DIR":       "./runtime data",
		"FOXCM_SESSION_SECRET": "secret#with-hash",
		"FOXCM_ADMIN_EMAILS":   "a@example.com,b@example.com",
		"FOXCM_COOKIE_SECURE":  "true",
	}
	if len(parsed) != len(want) {
		t.Fatalf("parsed %d keys, want %d: %#v", len(parsed), len(want), parsed)
	}
	for key, value := range want {
		if parsed[key] != value {
			t.Errorf("%s = %q, want %q", key, parsed[key], value)
		}
	}
}

func TestLoadAppConfigReadsConfigFileAndHonorsEnvironment(t *testing.T) {
	configKeys := []string{
		"FOXCM_CONFIG", "FOXCM_ADDR", "FOXCM_DATA_DIR", "FOXCM_STATIC_DIR",
		"FOXCM_TEMPLATE_DIR", "FOXCM_SESSION_SECRET", "FOXCM_COOKIE_SECURE",
		"FOXCM_ADMIN_EMAILS", "CDIFIT_BASE_URL", "CDIFIT_CLIENT_ID",
		"CDIFIT_CLIENT_SECRET", "CDIFIT_REDIRECT_URI",
	}
	savedEnv := map[string]string{}
	presentEnv := map[string]bool{}
	for _, key := range configKeys {
		value, present := os.LookupEnv(key)
		savedEnv[key] = value
		presentEnv[key] = present
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	originalWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, key := range configKeys {
			if presentEnv[key] {
				_ = os.Setenv(key, savedEnv[key])
			} else {
				_ = os.Unsetenv(key)
			}
		}
	})

	releaseDir := filepath.Join(t.TempDir(), "release")
	// Register after TempDir so this cleanup runs before TempDir removes the
	// directory that loadAppConfig makes the working directory.
	t.Cleanup(func() { _ = os.Chdir(originalWD) })
	if err := os.MkdirAll(releaseDir, 0755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(releaseDir, "config.env")
	content := strings.Join([]string{
		"FOXCM_ADDR=:7001",
		"FOXCM_DATA_DIR=./data-from-file",
		"FOXCM_STATIC_DIR=./public",
		"FOXCM_TEMPLATE_DIR=./pages",
		"FOXCM_SESSION_SECRET=file-secret",
		"FOXCM_COOKIE_SECURE=true",
		"FOXCM_ADMIN_EMAILS=Admin@Example.com",
		"CDIFIT_BASE_URL=https://auth.example.com/",
		"CDIFIT_CLIENT_ID=file-client",
		"CDIFIT_CLIENT_SECRET=file-secret",
		"CDIFIT_REDIRECT_URI=https://video.example.com/auth/oauth/callback",
	}, "\n")
	if err := os.WriteFile(configPath, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("FOXCM_CONFIG", configPath); err != nil {
		t.Fatal(err)
	}
	// Environment variables win over values from the config file.
	if err := os.Setenv("FOXCM_ADDR", "127.0.0.1:7999"); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadAppConfig()
	if err != nil {
		t.Fatalf("loadAppConfig: %v", err)
	}
	if cfg.Addr != "127.0.0.1:7999" {
		t.Errorf("Addr = %q, want environment override", cfg.Addr)
	}
	if cfg.DataDir != "./data-from-file" {
		t.Errorf("DataDir = %q, want value from file", cfg.DataDir)
	}
	if cfg.StaticDir != "./public" || cfg.TemplateDir != "./pages" {
		t.Errorf("asset dirs = %q / %q, want values from file", cfg.StaticDir, cfg.TemplateDir)
	}
	if string(cfg.SessionKey) != "file-secret" {
		t.Errorf("SessionKey = %q, want file value", cfg.SessionKey)
	}
	if !cfg.CookieSecure || !cfg.AdminEmails["admin@example.com"] {
		t.Errorf("CookieSecure=%v AdminEmails=%#v, want file values", cfg.CookieSecure, cfg.AdminEmails)
	}
	if cfg.CdifitBaseURL != "https://auth.example.com" || cfg.CdifitClientID != "file-client" ||
		cfg.CdifitClientSecret != "file-secret" || cfg.CdifitRedirectURI != "https://video.example.com/auth/oauth/callback" {
		t.Errorf("unexpected Cdifit config: %#v", cfg)
	}
	resolvedReleaseDir, err := filepath.EvalSymlinks(releaseDir)
	if err != nil {
		resolvedReleaseDir = releaseDir
	}
	currentWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if currentWD != resolvedReleaseDir && currentWD != releaseDir {
		t.Errorf("working directory = %q, want config directory %q", currentWD, releaseDir)
	}
	if _, err := os.Stat(filepath.Join(currentWD, "data-from-file")); !os.IsNotExist(err) {
		t.Errorf("loading config should not create data directories")
	}
}

func TestLoadAppConfigMissingExplicitFile(t *testing.T) {
	saved, present := os.LookupEnv("FOXCM_CONFIG")
	if err := os.Setenv("FOXCM_CONFIG", filepath.Join(t.TempDir(), "missing.env")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if present {
			_ = os.Setenv("FOXCM_CONFIG", saved)
		} else {
			_ = os.Unsetenv("FOXCM_CONFIG")
		}
	})
	if _, err := LoadAppConfig(); err == nil || !strings.Contains(err.Error(), "读取配置文件") {
		t.Fatalf("loadAppConfig error = %v, want config read error", err)
	}
}
