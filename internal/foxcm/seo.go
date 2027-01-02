package foxcm

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func requestOrigin(c *gin.Context) string {
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	if proto := strings.TrimSpace(strings.Split(c.GetHeader("X-Forwarded-Proto"), ",")[0]); proto == "http" || proto == "https" {
		scheme = proto
	}
	host := c.Request.Host
	if forwarded := strings.TrimSpace(strings.Split(c.GetHeader("X-Forwarded-Host"), ",")[0]); forwarded != "" {
		host = forwarded
	}
	if host == "" {
		host = "localhost"
	}
	return scheme + "://" + host
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// handleRobots serves robots.txt pointing crawlers at the sitemap.
func (a *App) handleRobots(c *gin.Context) {
	c.String(http.StatusOK, "User-agent: *\nAllow: /\nDisallow: /admin\nDisallow: /api/\nDisallow: /upload\nDisallow: /history\nDisallow: /notifications\nDisallow: /playlists\nSitemap: %s/sitemap.xml\n", requestOrigin(c))
}

func (a *App) handleSitemap(c *gin.Context) {
	origin := requestOrigin(c)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	add := func(loc, lastmod string) {
		b.WriteString("<url><loc>" + xmlEscape(loc) + "</loc>")
		if lastmod != "" {
			b.WriteString("<lastmod>" + xmlEscape(lastmod) + "</lastmod>")
		}
		b.WriteString("</url>\n")
	}
	add(origin+"/", "")
	add(origin+"/search", "")
	videos := a.feedVideos(500)
	for _, v := range videos {
		lastmod := parseTime(v.UpdatedAt)
		if lastmod.IsZero() {
			lastmod = parseTime(v.CreatedAt)
		}
		mod := ""
		if !lastmod.IsZero() {
			mod = lastmod.Format(time.RFC3339)
		}
		add(origin+v.PlayURL(), mod)
	}
	b.WriteString("</urlset>\n")
	c.Header("Content-Type", "application/xml; charset=utf-8")
	c.Header("Cache-Control", "public, max-age=600")
	c.String(http.StatusOK, b.String())
}

func (a *App) handleRSS(c *gin.Context) {
	origin := requestOrigin(c)
	title := a.store.Config().Title
	videos := a.feedVideos(50)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<rss version="2.0"><channel>` + "\n")
	b.WriteString("<title>" + xmlEscape(title) + "</title>\n")
	b.WriteString("<link>" + xmlEscape(origin+"/") + "</link>\n")
	b.WriteString("<description>" + xmlEscape(title+" 最新视频") + "</description>\n")
	b.WriteString("<language>zh-CN</language>\n")
	for _, v := range videos {
		b.WriteString("<item>\n")
		b.WriteString("<title>" + xmlEscape(v.Title) + "</title>\n")
		b.WriteString("<link>" + xmlEscape(origin+v.PlayURL()) + "</link>\n")
		b.WriteString("<guid isPermaLink=\"true\">" + xmlEscape(origin+v.PlayURL()) + "</guid>\n")
		b.WriteString("<description>" + xmlEscape(v.Description) + "</description>\n")
		if t := parseTime(v.CreatedAt); !t.IsZero() {
			b.WriteString("<pubDate>" + t.Format(time.RFC1123Z) + "</pubDate>\n")
		}
		if author := v.Uploader; author != "" {
			b.WriteString("<author>" + xmlEscape(author) + "</author>\n")
		}
		b.WriteString("</item>\n")
	}
	b.WriteString("</channel></rss>\n")
	c.Header("Content-Type", "application/rss+xml; charset=utf-8")
	c.Header("Cache-Control", "public, max-age=600")
	c.String(http.StatusOK, b.String())
}

func (a *App) feedVideos(limit int) []Video {
	videos := a.store.Videos()
	sort.SliceStable(videos, func(i, j int) bool {
		return parseTime(videos[i].CreatedAt).After(parseTime(videos[j].CreatedAt))
	})
	if len(videos) > limit {
		videos = videos[:limit]
	}
	return videos
}

func (a *App) handleOEmbed(c *gin.Context) {
	raw := strings.TrimSpace(c.Query("url"))
	if raw == "" {
		apiError(c, http.StatusBadRequest, "缺少 url 参数")
		return
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		apiError(c, http.StatusBadRequest, "url 参数无效")
		return
	}
	path := parsed.Path
	id := ""
	if strings.HasPrefix(path, "/play/") {
		id = strings.TrimPrefix(path, "/play/")
	}
	if id == "" {
		apiError(c, http.StatusNotFound, "未找到对应的视频")
		return
	}
	if decoded, err := url.PathUnescape(id); err == nil {
		id = decoded
	}
	video, ok := a.store.GetVideo(id)
	if !ok {
		apiError(c, http.StatusNotFound, "未找到对应的视频")
		return
	}
	origin := requestOrigin(c)
	payload := gin.H{
		"type":             "video",
		"version":          "1.0",
		"provider_name":    a.store.Config().Title,
		"provider_url":     origin + "/",
		"title":            video.Title,
		"author_name":      video.Uploader,
		"author_url":       origin + "/user/" + url.PathEscape(video.UserID),
		"thumbnail_url":    origin + video.CoverURLPath(),
		"thumbnail_width":  video.Width,
		"thumbnail_height": video.Height,
		"width":            video.Width,
		"height":           video.Height,
	}
	if video.Width == 0 || video.Height == 0 {
		payload["width"] = 1280
		payload["height"] = 720
	}
	if strings.EqualFold(c.Query("format"), "xml") {
		c.Header("Content-Type", "text/xml; charset=utf-8")
		c.String(http.StatusOK, oEmbedXML(payload))
		return
	}
	c.Header("Access-Control-Allow-Origin", "*")
	c.JSON(http.StatusOK, payload)
}

func oEmbedXML(payload gin.H) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>`+"\n"+
		`<oembed><type>video</type><version>1.0</version><provider_name>%s</provider_name>`+
		`<provider_url>%s</provider_url><title>%s</title><author_name>%s</author_name>`+
		`<author_url>%s</author_url><thumbnail_url>%s</thumbnail_url>`+
		`<width>%d</width><height>%d</height></oembed>`,
		xmlEscape(fmt.Sprint(payload["provider_name"])), xmlEscape(fmt.Sprint(payload["provider_url"])),
		xmlEscape(fmt.Sprint(payload["title"])), xmlEscape(fmt.Sprint(payload["author_name"])),
		xmlEscape(fmt.Sprint(payload["author_url"])), xmlEscape(fmt.Sprint(payload["thumbnail_url"])),
		payload["width"], payload["height"])
}

func (a *App) handleManifest(c *gin.Context) {
	title := a.store.Config().Title
	c.Header("Content-Type", "application/manifest+json; charset=utf-8")
	c.JSON(http.StatusOK, gin.H{
		"name":             title,
		"short_name":       title,
		"start_url":        "/",
		"display":          "standalone",
		"background_color": "#0f1117",
		"theme_color":      "#0f1117",
		"lang":             "zh-CN",
		"icons": []gin.H{
			{"src": "/static/favicon.png", "sizes": "192x192", "type": "image/png"},
			{"src": "/static/favicon.png", "sizes": "512x512", "type": "image/png", "purpose": "any maskable"},
		},
	})
}

const serviceWorkerSource = `// FoxCM service worker: caches static assets and visited pages for offline use.
const CACHE = '__CACHE__';
const STATIC_CACHE = '__STATIC_CACHE__';
self.addEventListener('install', (event) => {
  self.skipWaiting();
});
self.addEventListener('activate', (event) => {
  event.waitUntil((async () => {
    const keys = await caches.keys();
    await Promise.all(keys
      .filter((key) => key !== CACHE && key !== STATIC_CACHE)
      .map((key) => caches.delete(key)));
    await self.clients.claim();
  })());
});
self.addEventListener('fetch', (event) => {
  const req = event.request;
  if (req.method !== 'GET') return;
  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;
  if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/media/') || url.pathname.startsWith('/admin') || url.pathname === '/healthz') return;
  if (url.pathname.startsWith('/static/')) {
    // Network-first so a deployment is picked up immediately even when the
    // release keeps the same version query; the cache stays as an offline
    // fallback only.
    event.respondWith((async () => {
      const cache = await caches.open(STATIC_CACHE);
      try {
        const resp = await fetch(req);
        if (resp && resp.ok) cache.put(req, resp.clone());
        return resp;
      } catch (err) {
        return (await cache.match(req)) || Response.error();
      }
    })());
    return;
  }
  event.respondWith(fetch(req).then((resp) => {
    if (resp && resp.ok && resp.headers.get('content-type')?.includes('text/html')) {
      const copy = resp.clone();
      caches.open(CACHE).then((cache) => cache.put(req, copy));
    }
    return resp;
  }).catch(async () => {
    const cache = await caches.open(CACHE);
    return (await cache.match(req)) || new Response('离线状态下无法访问该页面', {status: 503, headers: {'Content-Type': 'text/plain; charset=utf-8'}});
  }));
});
`

func (a *App) handleServiceWorker(c *gin.Context) {
	c.Header("Content-Type", "application/javascript; charset=utf-8")
	c.Header("Cache-Control", "no-cache")
	c.Header("Service-Worker-Allowed", "/")
	// Versioned cache names make each release start from a clean cache.
	source := strings.ReplaceAll(serviceWorkerSource, "__CACHE__", "foxcm-"+Version)
	source = strings.ReplaceAll(source, "__STATIC_CACHE__", "foxcm-static-"+Version)
	c.String(http.StatusOK, source)
}
