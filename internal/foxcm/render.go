package foxcm

import (
	"embed"
	"fmt"
	"html"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin/render"
)

//go:embed templates/*.html
var embeddedTemplates embed.FS

type ViewRenderer struct {
	pages map[string]*template.Template
}

var pageFiles = []string{
	"index.html", "login.html", "play.html", "upload.html",
	"search.html", "profile.html", "favorites.html", "edit.html",
	"admin.html", "error.html", "history.html", "notifications.html",
	"playlists.html", "playlist.html", "topics.html", "topic.html",
}

func templateFuncs() template.FuncMap {
	return template.FuncMap{
		"formatBytes":     formatBytes,
		"formatCount":     formatCount,
		"timeAgo":         timeAgo,
		"coinKindLabel":   coinKindLabel,
		"signedCoins":     signedCoins,
		"appVersion":      func() string { return Version },
		"renderTopicText": renderTopicText,
		"topicURL":        func(name string) string { return "/topics/" + url.PathEscape(name) },
		"userURL":         func(id string) string { return "/user/" + url.PathEscape(strings.TrimSpace(id)) },
		"initial": func(s string) string {
			r := []rune(strings.TrimSpace(s))
			if len(r) == 0 {
				return "狐"
			}
			return string(r[0])
		},
	}
}

// renderTopicText escapes plain text and turns #话题 occurrences into links to
// the topic page. It is used for video descriptions, comments and mentions.
func renderTopicText(text string) template.HTML {
	runes := []rune(text)
	var b strings.Builder
	last := 0
	for i := 0; i < len(runes); {
		if runes[i] != '#' && runes[i] != '＃' {
			i++
			continue
		}
		j := i + 1
		for j < len(runes) && topicNameRune(runes[j]) {
			j++
		}
		if j == i+1 {
			i++
			continue
		}
		name, _, ok := normalizeTopicInput(string(runes[i+1 : j]))
		if !ok {
			i = j
			continue
		}
		b.WriteString(html.EscapeString(string(runes[last:i])))
		b.WriteString(`<a class="topic-link" href="/topics/`)
		b.WriteString(html.EscapeString(url.PathEscape(name)))
		b.WriteString(`">#`)
		b.WriteString(html.EscapeString(name))
		b.WriteString(`</a>`)
		last = j
		i = j
	}
	b.WriteString(html.EscapeString(string(runes[last:])))
	return template.HTML(b.String())
}

func newViewRenderer(templateDir string) (*ViewRenderer, error) {
	r := &ViewRenderer{pages: map[string]*template.Template{}}
	// Prefer the on-disk templates (so deployments can customise them) and
	// fall back to the embedded copies when the directory is unavailable.
	useDisk := false
	layoutPath := ""
	if templateDir != "" {
		layoutPath = filepath.Join(templateDir, "base.html")
		if info, err := os.Stat(layoutPath); err == nil && !info.IsDir() {
			useDisk = true
		}
	}
	for _, page := range pageFiles {
		var t *template.Template
		var err error
		if useDisk {
			t, err = template.New("base").Funcs(templateFuncs()).ParseFiles(layoutPath, filepath.Join(templateDir, page))
			if err != nil {
				return nil, fmt.Errorf("解析模板 %s 失败: %w", page, err)
			}
			if t.Lookup("base") == nil || t.Lookup("content") == nil {
				return nil, fmt.Errorf("模板 %s 缺少 base 或 content 定义", page)
			}
		} else {
			t, err = template.New("base").Funcs(templateFuncs()).ParseFS(embeddedTemplates, "templates/base.html", "templates/"+page)
			if err != nil {
				return nil, fmt.Errorf("解析内嵌模板 %s 失败: %w", page, err)
			}
		}
		r.pages[page] = t
	}
	return r, nil
}

func (r *ViewRenderer) Render(w http.ResponseWriter, status int, name string, data any) error {
	t, ok := r.pages[name]
	if !ok {
		return fmt.Errorf("未知模板: %s", name)
	}
	var buf strings.Builder
	if err := t.ExecuteTemplate(&buf, "base", data); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := io.WriteString(w, buf.String())
	return err
}

// Instance implements gin's HTMLRender so the engine can be assigned this
// renderer. Page handlers call Render directly to keep an explicit status code.
func (r *ViewRenderer) Instance(name string, data any) render.Render {
	t, ok := r.pages[name]
	if !ok {
		t = template.Must(template.New("missing").Parse("template not found"))
	}
	return render.HTML{Template: t, Name: "base", Data: data}
}

func formatBytes(n int64) string {
	if n <= 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	value := float64(n)
	i := 0
	for value >= 1024 && i < len(units)-1 {
		value /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d %s", n, units[i])
	}
	return fmt.Sprintf("%.1f %s", value, units[i])
}

func formatCount(n int) string {
	if n < 10000 {
		return fmt.Sprintf("%d", n)
	}
	return fmt.Sprintf("%.1f万", float64(n)/10000)
}

func timeAgo(value string) string {
	t := parseTime(value)
	if t.IsZero() {
		return value
	}
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%d 个月前", int(d.Hours()/(24*30)))
	default:
		return t.Format("2006-01-02")
	}
}
