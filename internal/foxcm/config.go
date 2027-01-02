package foxcm

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const defaultConfigFile = "config.env"

// resolvedConfigFile is the absolute path of the config file applied at
// startup, or empty when only environment variables were used.
var resolvedConfigFile string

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
	UploadDir    string
	SessionKey   []byte
	CookieSecure bool
	// TrustedProxies lists reverse proxies whose X-Forwarded-For header is
	// trusted. Empty means no proxy is trusted, so the client address is taken
	// from the TCP connection.
	TrustedProxies []string

	// BackupDir receives periodic SQLite snapshots and copies of config.env.
	// BackupInterval <= 0 disables the background backup loop.
	BackupDir      string
	BackupInterval time.Duration
	BackupKeep     int
	ConfigFile     string

	AdminEmails map[string]bool

	CdifitBaseURL      string
	CdifitClientID     string
	CdifitClientSecret string
	CdifitRedirectURI  string
}

// loadAppConfig loads process settings from, in order of precedence:
//  1. process environment variables;
//  2. the file named by FOXCM_CONFIG;
//  3. config.env in the working directory;
//  4. config.env next to the executable.
//
// Keys already present in the process environment are never overwritten by a
// config file. When a config file is loaded, relative paths resolve from that
// file's directory, so the packaged build can be started from any directory.
// LoadAppConfig 按环境变量、配置文件与默认值合并应用配置。
func LoadAppConfig() (AppConfig, error) {
	resolvedConfigFile = ""
	if err := applyConfigFile(); err != nil {
		return AppConfig{}, err
	}
	staticDir := envOr("FOXCM_STATIC_DIR", "./static")
	dataDir := envOr("FOXCM_DATA_DIR", "./data")
	secret := os.Getenv("FOXCM_SESSION_SECRET")
	if secret == "" {
		// A random key per process would silently invalidate every cookie on
		// restart, so the generated key is persisted in the data directory.
		secret = loadOrCreateSessionSecret(dataDir)
	}
	backupInterval, err := parseBackupInterval(envOr("FOXCM_BACKUP_INTERVAL", "6h"))
	if err != nil {
		return AppConfig{}, err
	}
	backupKeep, err := strconv.Atoi(envOr("FOXCM_BACKUP_KEEP", "7"))
	if err != nil || backupKeep < 1 {
		backupKeep = 7
	}
	cfg := AppConfig{
		Addr:               envOr("FOXCM_ADDR", ":6544"),
		DataDir:            dataDir,
		StaticDir:          staticDir,
		TemplateDir:        envOr("FOXCM_TEMPLATE_DIR", "./templates"),
		VideoDir:           filepath.Join(staticDir, "uploads", "videos"),
		CoverDir:           filepath.Join(staticDir, "uploads", "covers"),
		AvatarDir:          filepath.Join(staticDir, "uploads", "avatars"),
		UploadDir:          envOr("FOXCM_UPLOAD_DIR", filepath.Join(dataDir, "upload-staging")),
		SessionKey:         []byte(secret),
		CookieSecure:       envBool("FOXCM_COOKIE_SECURE", false),
		TrustedProxies:     parseList(os.Getenv("FOXCM_TRUSTED_PROXIES")),
		BackupDir:          envOr("FOXCM_BACKUP_DIR", filepath.Join(dataDir, "backups")),
		BackupInterval:     backupInterval,
		BackupKeep:         backupKeep,
		ConfigFile:         resolvedConfigFile,
		AdminEmails:        parseAdminEmails(os.Getenv("FOXCM_ADMIN_EMAILS")),
		CdifitBaseURL:      strings.TrimRight(envOr("CDIFIT_BASE_URL", "https://www.cdifit.cn"), "/"),
		CdifitClientID:     strings.TrimSpace(os.Getenv("CDIFIT_CLIENT_ID")),
		CdifitClientSecret: strings.TrimSpace(os.Getenv("CDIFIT_CLIENT_SECRET")),
		CdifitRedirectURI:  strings.TrimSpace(os.Getenv("CDIFIT_REDIRECT_URI")),
	}
	return cfg, nil
}

// sessionSecretFile holds the auto-generated cookie signing key so that
// sessions survive a restart without requiring an environment variable.
const sessionSecretFile = "session.secret"

func loadOrCreateSessionSecret(dataDir string) string {
	path := filepath.Join(dataDir, sessionSecretFile)
	if data, err := os.ReadFile(path); err == nil {
		if secret := strings.TrimSpace(string(data)); secret != "" {
			return secret
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Errorf("generate session key: %w", err))
	}
	secret := base64.RawURLEncoding.EncodeToString(buf)
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		log.Printf("警告: 无法创建数据目录 %s，本次启动使用临时会话密钥: %v", dataDir, err)
		return secret
	}
	if err := os.WriteFile(path, []byte(secret+"\n"), 0600); err != nil {
		log.Printf("警告: 无法写入会话密钥 %s，本次启动使用临时会话密钥: %v", path, err)
		return secret
	}
	log.Printf("已生成会话密钥并保存到 %s（如需轮换请删除该文件）", path)
	return secret
}

// parseBackupInterval accepts Go durations ("6h", "30m", "0") and plain
// integers interpreted as seconds.
func parseBackupInterval(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "0" {
		return 0, nil
	}
	if seconds, err := strconv.Atoi(raw); err == nil {
		if seconds < 0 {
			return 0, fmt.Errorf("FOXCM_BACKUP_INTERVAL 不能为负数")
		}
		return time.Duration(seconds) * time.Second, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("解析 FOXCM_BACKUP_INTERVAL 失败: %q", raw)
	}
	return d, nil
}

func applyConfigFile() error {
	path := strings.TrimSpace(os.Getenv("FOXCM_CONFIG"))
	explicit := path != ""
	if !explicit {
		if isRegularFile(defaultConfigFile) {
			path = defaultConfigFile
		} else if executable, err := os.Executable(); err == nil {
			candidate := filepath.Join(filepath.Dir(executable), defaultConfigFile)
			if isRegularFile(candidate) {
				path = candidate
			}
		}
	}
	if path == "" {
		return nil
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("解析配置文件路径失败: %w", err)
	}
	data, err := os.ReadFile(absolute)
	if err != nil {
		return fmt.Errorf("读取配置文件 %s 失败: %w", absolute, err)
	}
	for key, value := range parseEnvFile(string(data)) {
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, value); err != nil {
			return fmt.Errorf("应用配置项 %s 失败: %w", key, err)
		}
	}
	if err := os.Chdir(filepath.Dir(absolute)); err != nil {
		return fmt.Errorf("切换至配置文件目录失败: %w", err)
	}
	log.Printf("已切换工作目录到配置文件所在目录：%s", filepath.Dir(absolute))
	resolvedConfigFile = filepath.Join(filepath.Dir(absolute), filepath.Base(absolute))
	return nil
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// parseEnvFile parses KEY=VALUE lines. Full-line comments and blank lines are
// ignored; matching surrounding quotes are removed. Inline comments are kept
// as part of the value so secrets containing '#' remain intact.
func parseEnvFile(content string) map[string]string {
	out := map[string]string{}
	content = strings.TrimPrefix(content, "\ufeff")
	content = strings.ReplaceAll(content, "\r\n", "\n")
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || !validEnvKey(key) {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 {
			if (value[0] == '"' && value[len(value)-1] == '"') ||
				(value[0] == '\'' && value[len(value)-1] == '\'') {
				value = value[1 : len(value)-1]
			}
		}
		out[key] = value
	}
	return out
}

func validEnvKey(key string) bool {
	if key == "" {
		return false
	}
	for i, r := range key {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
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

// parseList splits a comma-separated setting into trimmed, non-empty values.
func parseList(raw string) []string {
	out := []string{}
	for _, item := range strings.Split(raw, ",") {
		if value := strings.TrimSpace(item); value != "" {
			out = append(out, value)
		}
	}
	return out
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
