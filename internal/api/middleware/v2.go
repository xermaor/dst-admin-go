package middleware

import (
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	apperrors "dst-admin-go/internal/platform/errors"
	"dst-admin-go/internal/platform/response"

	"github.com/gin-gonic/gin"
)

// SecurityHeaders adds conservative browser hardening headers to every
// response. It is safe to apply to both API and static routes.
func SecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		if h.Get("X-Content-Type-Options") == "" {
			h.Set("X-Content-Type-Options", "nosniff")
		}
		if h.Get("X-Frame-Options") == "" {
			h.Set("X-Frame-Options", "SAMEORIGIN")
		}
		if h.Get("Referrer-Policy") == "" {
			h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		}
		c.Next()
	}
}

// CSRFProtect rejects cross-site state-changing requests on the v2 API using
// Fetch Metadata and Origin/Referer checks. Requests without those headers
// (curl, tests, non-browser clients) pass through and still rely on session
// authentication.
func CSRFProtect() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}
		if site := c.GetHeader("Sec-Fetch-Site"); site == "cross-site" {
			response.Abort(c, apperrors.Forbidden("cross-site request rejected"))
			return
		}
		origin := c.GetHeader("Origin")
		if origin == "" {
			origin = c.GetHeader("Referer")
		}
		if origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !sameHost(u.Host, c.Request.Host) {
				response.Abort(c, apperrors.Forbidden("origin mismatch"))
				return
			}
		}
		c.Next()
	}
}

func sameHost(a, b string) bool {
	if strings.EqualFold(a, b) {
		return true
	}
	ah, ap, errA := net.SplitHostPort(a)
	bh, bp, errB := net.SplitHostPort(b)
	if errA == nil && errB == nil {
		return strings.EqualFold(ah, bh) && ap == bp
	}
	return false
}

// RateLimiter is a small in-process sliding-window limiter keyed by a caller
// supplied function (for example client IP + route class).
type RateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string][]time.Time
	now     func() time.Time
}

// NewRateLimiter limits each key to limit requests per window. Non-positive
// values disable limiting in Middleware.
func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{
		limit:   limit,
		window:  window,
		entries: make(map[string][]time.Time),
		now:     time.Now,
	}
}

// Allow reports whether key may perform one more request now.
func (l *RateLimiter) Allow(key string) bool {
	if l == nil || l.limit <= 0 || l.window <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cutoff := now.Add(-l.window)
	hits := l.entries[key]
	i := 0
	for i < len(hits) && !hits[i].After(cutoff) {
		i++
	}
	hits = hits[i:]
	if len(hits) >= l.limit {
		l.entries[key] = hits
		return false
	}
	l.entries[key] = append(hits, now)
	// Opportunistically drop stale keys to bound memory.
	if len(l.entries) > 4096 {
		for k, v := range l.entries {
			if len(v) == 0 || !v[len(v)-1].After(cutoff) {
				delete(l.entries, k)
			}
		}
	}
	return true
}

// Middleware enforces the limiter, responding with 429 ERR_RATE_LIMITED.
func (l *RateLimiter) Middleware(keyFn func(*gin.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := c.ClientIP()
		if keyFn != nil {
			key = keyFn(c)
		}
		if !l.Allow(key) {
			response.Abort(c, apperrors.TooManyRequests("too many requests"))
			return
		}
		c.Next()
	}
}
