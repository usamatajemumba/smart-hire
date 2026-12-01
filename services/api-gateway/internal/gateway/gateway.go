// Package gateway is the SmartHire API gateway: the single public entry point.
//
// For every request it:
//  1. rejects odd paths (encoded slashes, "..") so routing and the allowlist
//     see the same path the upstream will,
//  2. picks the upstream service by path prefix,
//  3. removes identity headers a client might forge (X-User-*),
//  4. rate-limits per client IP (strict on /auth),
//  5. verifies the access token unless the route is public,
//  6. forwards the request with X-Request-ID and X-Forwarded-For set.
//
// It does coarse authorization only (is there a valid user?). Services check
// the token again and decide what this user may do (ADR 0005).
package gateway

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/usamatajemumba/smart-hire/pkg/auth"
	"github.com/usamatajemumba/smart-hire/pkg/httpx"
	"github.com/usamatajemumba/smart-hire/pkg/middleware"
	"github.com/usamatajemumba/smart-hire/services/api-gateway/internal/ratelimit"
)

// Identity headers set by the gateway from the verified token. Informational
// (logs, debugging); services trust the JWT, not these headers.
const (
	HeaderUserID   = "X-User-ID"
	HeaderUserRole = "X-User-Role"
)

// forgeable lists headers a client must never be able to set.
var forgeable = []string{HeaderUserID, HeaderUserRole, "X-User-Email"}

// Upstream maps a path prefix to a backend service.
type Upstream struct {
	Prefix string // e.g. "/api/v1/jobs"
	URL    *url.URL
	proxy  *httputil.ReverseProxy
}

// Config wires the gateway.
type Config struct {
	Upstreams    []Upstream
	Verifier     *auth.Verifier
	General      *ratelimit.Limiter // every request, per IP
	Auth         *ratelimit.Limiter // /api/v1/auth/*, per IP (brute-force protection)
	MaxBodyBytes int64
	Log          *slog.Logger
}

// Gateway routes and guards requests.
type Gateway struct {
	cfg Config
}

// New builds the gateway and a reverse proxy per upstream.
func New(cfg Config) *Gateway {
	transport := &http.Transport{
		Proxy:                 nil, // never send internal traffic through an env proxy
		DialContext:           (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConnsPerHost:   50, // reuse connections to each service
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second, // a hung upstream can't hold the client forever
	}
	for i := range cfg.Upstreams {
		u := &cfg.Upstreams[i]
		target := u.URL
		u.proxy = &httputil.ReverseProxy{
			// Rewrite (not Director): inbound X-Forwarded-* headers are dropped
			// first, so a client cannot spoof its IP to the services.
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(target)
				pr.SetXForwarded()
			},
			// The gateway's own RequestID middleware already set X-Request-ID on
			// the response; drop the upstream copy to avoid a duplicate header.
			ModifyResponse: func(res *http.Response) error {
				res.Header.Del(middleware.RequestIDHeader)
				return nil
			},
			Transport:    transport,
			ErrorHandler: upstreamError(cfg.Log),
		}
	}
	return &Gateway{cfg: cfg}
}

// Register mounts the gateway on r: every /api/v1/* request goes through Handle.
func (g *Gateway) Register(r *gin.Engine) {
	r.Any("/api/v1/*path", g.Handle)
}

// Handle runs the pipeline described in the package doc.
func (g *Gateway) Handle(c *gin.Context) {
	req := c.Request

	// 1. Canonical paths only.
	if req.URL.RawPath != "" || path.Clean(req.URL.Path) != req.URL.Path {
		writeError(c, http.StatusBadRequest, "VALIDATION_ERROR", "non-canonical request path")
		return
	}

	// 2. Route.
	up := g.match(req.URL.Path)
	if up == nil {
		writeError(c, http.StatusNotFound, "NOT_FOUND", "no route for "+req.URL.Path)
		return
	}

	// 3. Strip forgeable identity headers.
	for _, h := range forgeable {
		req.Header.Del(h)
	}

	// 4. Rate limits.
	ip := c.ClientIP()
	if ok, wait := g.cfg.General.Allow(ip); !ok {
		tooMany(c, wait)
		return
	}
	if isAuthEndpoint(req.URL.Path) {
		if ok, wait := g.cfg.Auth.Allow(ip); !ok {
			tooMany(c, wait)
			return
		}
	}

	// 5. Authentication (coarse).
	if !isPublic(req.Method, req.URL.Path) {
		raw, ok := bearer(req.Header.Get("Authorization"))
		if !ok {
			unauthorized(c, "missing bearer token")
			return
		}
		claims, err := g.cfg.Verifier.Verify(raw, auth.AudienceAPI, auth.KindUser)
		if err != nil {
			g.cfg.Log.WarnContext(req.Context(), "gateway rejected token",
				"reason", err.Error(), "request_id", c.GetString(httpx.RequestIDKey))
			unauthorized(c, "invalid or expired token")
			return
		}
		req.Header.Set(HeaderUserID, claims.Subject)
		req.Header.Set(HeaderUserRole, string(claims.Role))
	}

	// 6. Forward. The request ID chosen by middleware.RequestID travels on so
	// one ID ties the gateway log line to the service log line and audit row.
	req.Header.Set(middleware.RequestIDHeader, c.GetString(httpx.RequestIDKey))
	if g.cfg.MaxBodyBytes > 0 {
		req.Body = http.MaxBytesReader(c.Writer, req.Body, g.cfg.MaxBodyBytes)
	}
	up.proxy.ServeHTTP(c.Writer, req)
}

// match finds the upstream whose prefix matches whole path segments:
// "/api/v1/jobs" matches "/api/v1/jobs" and "/api/v1/jobs/1", not "/api/v1/jobsx".
func (g *Gateway) match(p string) *Upstream {
	for i := range g.cfg.Upstreams {
		u := &g.cfg.Upstreams[i]
		if p == u.Prefix || strings.HasPrefix(p, u.Prefix+"/") {
			return u
		}
	}
	return nil
}

func bearer(h string) (string, bool) {
	scheme, tok, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(tok) == "" {
		return "", false
	}
	return strings.TrimSpace(tok), true
}

func writeError(c *gin.Context, status int, code, msg string) {
	c.AbortWithStatusJSON(status, httpx.ErrorBody{Error: httpx.ErrorPayload{
		Code: code, Message: msg, RequestID: c.GetString(httpx.RequestIDKey),
	}})
}

func unauthorized(c *gin.Context, msg string) {
	c.Header("WWW-Authenticate", `Bearer realm="smarthire"`)
	writeError(c, http.StatusUnauthorized, "UNAUTHENTICATED", msg)
}

func tooMany(c *gin.Context, wait time.Duration) {
	secs := int(wait.Seconds()) + 1
	c.Header("Retry-After", strconv.Itoa(secs))
	writeError(c, http.StatusTooManyRequests, "RATE_LIMITED", fmt.Sprintf("too many requests, retry in %ds", secs))
}

// upstreamError turns proxy failures into JSON: 504 on timeout, 502 otherwise.
func upstreamError(log *slog.Logger) func(http.ResponseWriter, *http.Request, error) {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		status, code, msg := http.StatusBadGateway, "UPSTREAM_UNAVAILABLE", "upstream service unavailable"
		var mbe *http.MaxBytesError
		var ne net.Error
		switch {
		case errors.As(err, &mbe):
			status, code, msg = http.StatusRequestEntityTooLarge, "VALIDATION_ERROR", "request body too large"
		case errors.As(err, &ne) && ne.Timeout():
			status, code, msg = http.StatusGatewayTimeout, "UPSTREAM_TIMEOUT", "upstream service timed out"
		}
		rid := r.Header.Get(middleware.RequestIDHeader)
		log.ErrorContext(r.Context(), "proxy error", "error", err, "host", r.URL.Host, "request_id", rid)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"error":{"code":%q,"message":%q,"request_id":%q}}`, code, msg, rid)
	}
}
