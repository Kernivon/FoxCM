package foxcm

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// actionRateLimiter is a per-key token bucket used for write endpoints. Limits
// are configured per action as (rate per minute, burst).
type actionRateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*tokenBucket
	now     func() time.Time
}

type tokenBucket struct {
	tokens   float64
	last     time.Time
	lastSeen time.Time
}

func newActionRateLimiter() *actionRateLimiter {
	return &actionRateLimiter{buckets: map[string]*tokenBucket{}, now: time.Now}
}

// allow consumes one token for key and reports whether the request may
// proceed. If it may not, retryAfter is the seconds until the next token.
func (l *actionRateLimiter) allow(key string, perMinute, burst float64) (bool, int) {
	if perMinute <= 0 {
		return true, 0
	}
	if burst < 1 {
		burst = 1
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	bucket, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) > 20000 {
			for k, b := range l.buckets {
				if now.Sub(b.lastSeen) > 30*time.Minute {
					delete(l.buckets, k)
				}
			}
		}
		bucket = &tokenBucket{tokens: burst, last: now}
		l.buckets[key] = bucket
	}
	elapsed := now.Sub(bucket.last).Minutes()
	if elapsed > 0 {
		bucket.tokens = math.Min(burst, bucket.tokens+elapsed*perMinute)
		bucket.last = now
	}
	bucket.lastSeen = now
	if bucket.tokens < 1 {
		wait := time.Duration((1-bucket.tokens)/perMinute*float64(time.Minute)) + time.Second
		return false, int(math.Ceil(wait.Seconds()))
	}
	bucket.tokens--
	return true, 0
}

// action identifies the bucket: authenticated users are tracked per account,
// anonymous callers per client address.
func (a *App) rateLimitKey(c *gin.Context) string {
	if user, ok := a.currentUser(c); ok {
		return "user:" + user.ID
	}
	return "ip:" + c.ClientIP()
}

// globalRateLimit throttles every dynamic route per account/address so that
// read endpoints, SSE reconnects and admin APIs are all protected too. Static
// assets, media streaming and health probes are exempt so page loads do not
// consume the API budget and orchestrator checks stay reliable.
func (a *App) globalRateLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		if strings.HasPrefix(path, "/static/") || strings.HasPrefix(path, "/media/") ||
			path == "/healthz" || path == "/favicon.ico" {
			c.Next()
			return
		}
		key := "global|" + a.rateLimitKey(c)
		if ok, retry := a.writeLimiter.allow(key, 600, 240); !ok {
			c.Header("Retry-After", strconv.Itoa(retry))
			apiError(c, http.StatusTooManyRequests, "请求过于频繁，请稍后再试")
			c.Abort()
			return
		}
		c.Next()
	}
}

func (a *App) rateLimit(action string, perMinute, burst float64) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := action + "|" + a.rateLimitKey(c)
		if ok, retry := a.writeLimiter.allow(key, perMinute, burst); !ok {
			c.Header("Retry-After", strconv.Itoa(retry))
			apiError(c, http.StatusTooManyRequests, "操作过于频繁，请稍后再试")
			c.Abort()
			return
		}
		c.Next()
	}
}

// playDeduper collapses repeated play reports for the same viewer and video
// inside a short window, so page refreshes and retries cannot inflate counters.
type playDeduper struct {
	mu   sync.Mutex
	ttl  time.Duration
	seen map[string]time.Time
	now  func() time.Time
}

func newPlayDeduper(ttl time.Duration) *playDeduper {
	return &playDeduper{ttl: ttl, seen: map[string]time.Time{}, now: time.Now}
}

// allow records the play and reports whether it should be counted.
func (d *playDeduper) allow(key string) bool {
	if d == nil || key == "" {
		return true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if len(d.seen) > 20000 {
		for k, at := range d.seen {
			if now.Sub(at) > d.ttl {
				delete(d.seen, k)
			}
		}
	}
	if at, ok := d.seen[key]; ok && now.Sub(at) < d.ttl {
		return false
	}
	d.seen[key] = now
	return true
}
