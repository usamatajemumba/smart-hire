package gateway

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"github.com/usamatajemumba/smart-hire/pkg/auth"
	"github.com/usamatajemumba/smart-hire/pkg/middleware"
	"github.com/usamatajemumba/smart-hire/services/api-gateway/internal/ratelimit"
)

func TestIsPublic(t *testing.T) {
	cases := []struct {
		method, path string
		want         bool
	}{
		{"POST", "/api/v1/auth/login", true},
		{"POST", "/api/v1/auth/register", true},
		{"POST", "/api/v1/auth/refresh", true},
		{"POST", "/api/v1/auth/logout", true},
		{"GET", "/api/v1/auth/me", false},
		{"GET", "/api/v1/auth/login", false},
		{"GET", "/api/v1/jobs", true},
		{"GET", "/api/v1/jobs/0193a000-0000-7000-8000-000000000001", true},
		{"GET", "/api/v1/jobs/0193a000-0000-7000-8000-000000000001/audit", false},
		{"POST", "/api/v1/jobs", false},
		{"DELETE", "/api/v1/jobs/1", false},
		{"GET", "/api/v1/candidates", false},
		{"GET", "/internal/v1/jobs/1", false},
	}
	for _, tc := range cases {
		if got := isPublic(tc.method, tc.path); got != tc.want {
			t.Errorf("%s %s: got %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

// harness: a gateway in front of a fake upstream that echoes what it received.
type harness struct {
	gw   http.Handler
	key  *rsa.PrivateKey
	kid  string
	seen *http.Request
}

func newHarness(t *testing.T, authPerMin float64) *harness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	h := &harness{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.seen = r.Clone(r.Context())
		w.Header().Set(middleware.RequestIDHeader, "upstream-copy")
		_ = json.NewEncoder(w).Encode(map[string]string{"path": r.URL.Path})
	}))
	t.Cleanup(upstream.Close)
	u, _ := url.Parse(upstream.URL)

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	h.key, h.kid = key, auth.Thumbprint(&key.PublicKey)

	g := New(Config{
		Upstreams: []Upstream{
			{Prefix: "/api/v1/auth", URL: u},
			{Prefix: "/api/v1/jobs", URL: u},
			{Prefix: "/api/v1/candidates", URL: u},
		},
		Verifier: auth.NewVerifier(auth.StaticKeys{h.kid: &key.PublicKey}),
		General:  ratelimit.New(1000, 1000),
		Auth:     ratelimit.New(authPerMin/60, int(authPerMin)),
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	r := gin.New()
	r.Use(middleware.RequestID())
	g.Register(r)
	h.gw = r
	return h
}

func (h *harness) token(t *testing.T, kind auth.Kind, aud string) string {
	t.Helper()
	now := time.Now()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, auth.Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: auth.Issuer, Subject: "user-123", Audience: jwt.ClaimStrings{aud},
			IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute)),
		},
		Kind: kind, Role: auth.RoleRecruiter,
	})
	tok.Header["kid"] = h.kid
	s, err := tok.SignedString(h.key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (h *harness) do(method, path, token string, hdr map[string]string) *httptest.ResponseRecorder {
	h.seen = nil
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = "203.0.113.7:5555"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.gw.ServeHTTP(closeNotifyRecorder{rec}, req)
	return rec
}

// closeNotifyRecorder: httputil.ReverseProxy calls CloseNotify on gin's
// writer, which panics if the underlying writer lacks it. Real servers have it.
type closeNotifyRecorder struct{ *httptest.ResponseRecorder }

func (closeNotifyRecorder) CloseNotify() <-chan bool { return make(chan bool) }

func TestGatewayAuth(t *testing.T) {
	h := newHarness(t, 1000)
	valid := h.token(t, auth.KindUser, auth.AudienceAPI)

	// Public route: no token needed, forwarded.
	if rec := h.do("GET", "/api/v1/jobs", "", nil); rec.Code != 200 || h.seen == nil {
		t.Fatalf("public route: got %d", rec.Code)
	}
	// Protected route without token: 401 and never reaches the upstream.
	if rec := h.do("GET", "/api/v1/candidates", "", nil); rec.Code != 401 || h.seen != nil {
		t.Fatalf("no token: got %d, forwarded=%v", rec.Code, h.seen != nil)
	}
	// Service token on a user route: 401.
	if rec := h.do("GET", "/api/v1/candidates", h.token(t, auth.KindService, auth.AudienceAPI), nil); rec.Code != 401 {
		t.Fatalf("service token: got %d", rec.Code)
	}
	// Valid token + forged identity header: forwarded, header replaced with the token's subject.
	rec := h.do("GET", "/api/v1/candidates", valid, map[string]string{"X-User-ID": "admin", "X-User-Role": "admin"})
	if rec.Code != 200 || h.seen == nil {
		t.Fatalf("valid token: got %d", rec.Code)
	}
	if got := h.seen.Header.Get("X-User-ID"); got != "user-123" {
		t.Fatalf("X-User-ID forwarded as %q, want token subject", got)
	}
	if h.seen.Header.Get("Authorization") == "" {
		t.Fatal("Authorization must be forwarded so services can verify the token too")
	}
	// Forged header on a public route is stripped, not forwarded.
	h.do("GET", "/api/v1/jobs", "", map[string]string{"X-User-ID": "admin"})
	if got := h.seen.Header.Get("X-User-ID"); got != "" {
		t.Fatalf("forged X-User-ID reached upstream: %q", got)
	}
}

func TestGatewayRouting(t *testing.T) {
	h := newHarness(t, 1000)
	valid := h.token(t, auth.KindUser, auth.AudienceAPI)

	cases := []struct {
		path string
		want int
	}{
		{"/api/v1/unknown", 404},
		{"/api/v1/jobsx", 404},              // prefix must match whole segments
		{"/api/v1/jobs/../candidates", 400}, // non-canonical
		{"/api/v1/jobs/a%2Fb", 400},         // encoded slash
		{"/internal/v1/jobs/1", 404},        // internal routes are never exposed
	}
	for _, tc := range cases {
		if rec := h.do("GET", tc.path, valid, nil); rec.Code != tc.want {
			t.Errorf("%s: got %d, want %d", tc.path, rec.Code, tc.want)
		}
	}

	rec := h.do("GET", "/api/v1/jobs", "", map[string]string{"X-Forwarded-For": "1.2.3.4"})
	if got := h.seen.Header.Get("X-Forwarded-For"); got != "203.0.113.7" {
		t.Fatalf("X-Forwarded-For = %q, want only the real client IP", got)
	}
	if ids := rec.Header().Values(middleware.RequestIDHeader); len(ids) != 1 || ids[0] == "upstream-copy" {
		t.Fatalf("want exactly the gateway's request id, got %v", ids)
	}
	if h.seen.Header.Get(middleware.RequestIDHeader) != rec.Header().Get(middleware.RequestIDHeader) {
		t.Fatal("request id not propagated to upstream")
	}
}

func TestGatewayAuthRateLimit(t *testing.T) {
	h := newHarness(t, 3) // 3 per minute, burst 3
	for i := range 3 {
		if rec := h.do("POST", "/api/v1/auth/login", "", nil); rec.Code != 200 {
			t.Fatalf("attempt %d: got %d", i+1, rec.Code)
		}
	}
	rec := h.do("POST", "/api/v1/auth/login", "", nil)
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("4th attempt: got %d, Retry-After=%q", rec.Code, rec.Header().Get("Retry-After"))
	}
	// Other routes are not affected by the auth limiter.
	if rec := h.do("GET", "/api/v1/jobs", "", nil); rec.Code != 200 {
		t.Fatalf("jobs after auth limit: got %d", rec.Code)
	}
}
