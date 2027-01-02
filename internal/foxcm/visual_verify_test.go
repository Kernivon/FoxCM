package foxcm

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func copyVisualStatic(t *testing.T, repoRoot, target string) {
	t.Helper()
	for _, rel := range []string{"css", "js", "vendor"} {
		source := filepath.Join(repoRoot, "static", rel)
		err := filepath.Walk(source, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sub, _ := filepath.Rel(source, path)
			dest := filepath.Join(target, rel, sub)
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return err
			}
			return os.WriteFile(dest, data, 0o600)
		})
		if err != nil {
			t.Fatalf("copy static %s: %v", rel, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(repoRoot, "static", "favicon.png")); err == nil {
		_ = os.WriteFile(filepath.Join(target, "favicon.png"), data, 0o600)
	}
}

func TestVisualVerifyServer(t *testing.T) {
	if os.Getenv("FOXCM_VISUAL") != "1" {
		t.Skip("visual harness")
	}
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, func(cfg *AppConfig) {
		cfg.AdminEmails = map[string]bool{"user@example.com": true}
	})
	repoRoot, _ := filepath.Abs("../..")
	copyVisualStatic(t, repoRoot, site.app.cfg.StaticDir)

	ownerClient := site.client()
	if resp := site.login(ownerClient, "user@example.com", "secret"); resp.StatusCode != 303 {
		t.Fatalf("owner login: %d", resp.StatusCode)
	}
	owner := findTestUser(t, site, "user@example.com")
	video := seedTestVideo(t, site, owner, "FCV-VISUAL000001")
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Y9Z2S8AAAAASUVORK5CYII=")
	if err := os.WriteFile(filepath.Join(site.app.cfg.CoverDir, video.CoverFilename), png, 0o600); err != nil {
		t.Fatalf("cover: %v", err)
	}

	u, _ := url.Parse(site.server.URL)
	var cookies []string
	for _, cookie := range ownerClient.Jar.Cookies(u) {
		cookies = append(cookies, cookie.Name+"="+cookie.Value)
	}
	fmt.Println("VISUAL_URL=" + site.server.URL)
	fmt.Println("VISUAL_COOKIE=" + strings.Join(cookies, "; "))
	fmt.Println("VISUAL_OWNER=" + owner.ID)
	fmt.Println("VISUAL_VIDEO=" + video.FCVID)
	fmt.Println("VISUAL_READY")
	time.Sleep(10 * time.Minute)
}
