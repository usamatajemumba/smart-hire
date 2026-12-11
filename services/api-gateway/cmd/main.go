// Command api-gateway is the single public entry point to SmartHire (ADR 0005).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/usamatajemumba/smart-hire/pkg/auth"
	"github.com/usamatajemumba/smart-hire/pkg/config"
	"github.com/usamatajemumba/smart-hire/pkg/logger"
	"github.com/usamatajemumba/smart-hire/pkg/middleware"
	"github.com/usamatajemumba/smart-hire/pkg/server"
	"github.com/usamatajemumba/smart-hire/services/api-gateway/internal/gateway"
	"github.com/usamatajemumba/smart-hire/services/api-gateway/internal/ratelimit"
)

const serviceName = "api-gateway"

func main() {
	addr := config.String("HTTP_ADDR", ":8080")
	server.MaybeRunHealthcheck(addr)

	log := logger.New(serviceName, config.String("LOG_LEVEL", "info"))
	slog.SetDefault(log)

	if err := run(addr, log); err != nil {
		log.Error("service stopped with error", "error", err)
		os.Exit(1)
	}
	log.Info("service stopped cleanly")
}

func run(addr string, log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	authURL := config.String("AUTH_SERVICE_URL", "http://localhost:8083")
	routes := []struct{ prefix, env, def string }{
		{"/api/v1/auth", "AUTH_SERVICE_URL", "http://localhost:8083"},
		{"/api/v1/jobs", "JOB_SERVICE_URL", "http://localhost:8081"},
		{"/api/v1/candidates", "CANDIDATE_SERVICE_URL", "http://localhost:8082"},
		{"/api/v1/applications", "APPLICATION_SERVICE_URL", ""}, // skipped until set
	}
	var ups []gateway.Upstream
	for _, r := range routes {
		raw := config.String(r.env, r.def)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("%s: invalid URL %q", r.env, raw)
		}
		ups = append(ups, gateway.Upstream{Prefix: r.prefix, URL: u})
		log.Info("route", "prefix", r.prefix, "upstream", u.String())
	}

	keys := auth.NewRemoteKeys(config.String("JWKS_URL", authURL+"/.well-known/jwks.json"))
	gw := gateway.New(gateway.Config{
		Upstreams: ups,
		Verifier:  auth.NewVerifier(keys),
		General:   ratelimit.New(float64(config.Int("RATE_LIMIT_RPS", 20)), config.Int("RATE_LIMIT_BURST", 40)),
		// Login/register: 10 per minute per IP, burst 10. Slows password guessing.
		Auth:         ratelimit.New(float64(config.Int("AUTH_RATE_LIMIT_PER_MIN", 10))/60, config.Int("AUTH_RATE_LIMIT_BURST", 10)),
		MaxBodyBytes: int64(config.Int("MAX_BODY_BYTES", 10<<20)), // resumes are <= 5 MiB
		Log:          log,
	})

	gin.SetMode(config.String("GIN_MODE", gin.ReleaseMode))
	r := gin.New()
	// Which hops may set X-Forwarded-For. Default: none, so ClientIP is the TCP
	// peer and a client can't fake its IP to dodge rate limits. Behind a load
	// balancer, set TRUSTED_PROXIES to its CIDR.
	if err := r.SetTrustedProxies(splitList(config.String("TRUSTED_PROXIES", ""))); err != nil {
		return fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}
	r.Use(middleware.RequestID(), middleware.Logger(log), middleware.Recovery(log))
	r.GET("/healthz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	r.GET("/readyz", func(c *gin.Context) {
		// Ready = we can verify tokens, i.e. the JWKS has been loaded.
		rctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if !keys.Ready() {
			if err := keys.Refresh(rctx); err != nil {
				c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable", "jwks": err.Error()})
				return
			}
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready", "jwks": "ok"})
	})
	gw.Register(r)

	return server.Run(ctx, addr, r, config.Duration("SHUTDOWN_TIMEOUT", 15*time.Second), log)
}

func splitList(s string) []string {
	var out []string
	for p := range strings.SplitSeq(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
