package foxcm

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestVisualDanmakuPreview is a temporary manual browser harness. It only runs
// when FOXCM_VISUAL is set and is removed before release.
func TestVisualDanmakuPreview(t *testing.T) {
	if os.Getenv("FOXCM_VISUAL") == "" {
		t.Skip("visual preview harness disabled")
	}
	cdifit := newFakeCdifit(t)
	site := newTestSite(t, cdifit, nil)
	copyVisualTree(t, filepath.Join("..", "..", "static"), site.app.cfg.StaticDir)
	client := site.client()
	if resp := site.login(client, "admin@example.com", "secret"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("owner login status: %d", resp.StatusCode)
	}
	owner := findTestUser(t, site, "admin@example.com")
	video := seedTestVideo(t, site, owner, "FCV-DANMAKU00001")
	for _, pair := range [][2]string{
		{filepath.Join("..", "..", ".visual-media", "sample.mp4"), filepath.Join(site.app.cfg.VideoDir, video.VideoFilename)},
		{filepath.Join("..", "..", "static", "favicon.png"), filepath.Join(site.app.cfg.CoverDir, video.CoverFilename)},
	} {
		raw, err := os.ReadFile(pair[0])
		if err != nil {
			t.Fatalf("read visual fixture %s: %v", pair[0], err)
		}
		if err := os.WriteFile(pair[1], raw, 0o600); err != nil {
			t.Fatalf("write visual fixture %s: %v", pair[1], err)
		}
	}
	for _, seed := range []struct {
		text  string
		color string
		mode  string
		at    float64
	}{
		{"开场打卡 👋", "#ffd166", "scroll", 0.2},
		{"画质好清晰！", "#4ecdc4", "scroll", 0.8},
		{"前排提醒：音量注意", "#ff7a85", "top", 1.2},
		{"这一段太治愈了", "#a78bfa", "scroll", 1.6},
		{"弹幕测试 XSS <b>文本节点</b>", "#7dd3fc", "scroll", 2.0},
	} {
		if _, err := site.app.store.AddDanmaku(video.FCVID, owner, seed.text, seed.color, seed.mode, seed.at); err != nil {
			t.Fatalf("seed danmaku: %v", err)
		}
	}
	u, _ := url.Parse(site.server.URL)
	pairs := make([]string, 0, 2)
	for _, c := range client.Jar.Cookies(u) {
		pairs = append(pairs, c.Name+"="+c.Value)
	}
	fmt.Printf("VISUAL_URL=%s\nVISUAL_COOKIE=%s\nVISUAL_VIDEO=%s\n", site.server.URL, strings.Join(pairs, "; "), video.FCVID)
	select {}
}

func copyVisualTree(t *testing.T, source, target string) {
	t.Helper()
	err := filepath.Walk(source, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		dest := filepath.Join(target, rel)
		if info.IsDir() {
			return os.MkdirAll(dest, 0o755)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dest, raw, 0o600)
	})
	if err != nil {
		t.Fatalf("copy visual static tree: %v", err)
	}
}
