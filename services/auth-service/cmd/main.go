// Command auth-service issues SmartHire tokens: user sign-up and login,
// refresh-token rotation, and client-credentials tokens for services.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/usamatajemumba/smart-hire/pkg/auth"
	"github.com/usamatajemumba/smart-hire/pkg/config"
	"github.com/usamatajemumba/smart-hire/pkg/database"
	"github.com/usamatajemumba/smart-hire/pkg/logger"
	"github.com/usamatajemumba/smart-hire/pkg/middleware"
	"github.com/usamatajemumba/smart-hire/pkg/server"
	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/clients"
	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/handler"
	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/keys"
	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/migrations"
	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/repository"
	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/service"
	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/token"
)

const serviceName = "auth-service"

func main() {
	addr := config.String("HTTP_ADDR", ":8083")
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

	// Signing key. Local default: generate one on first start and keep it in
	// a file (a Docker volume in Compose) so restarts don't invalidate tokens.
	keyPath := config.String("JWT_PRIVATE_KEY_FILE", "./data/keys/jwt-private.pem")
	key, generated, err := keys.Load(keyPath, config.String("JWT_GENERATE_KEY", "true") == "true")
	if err != nil {
		return err
	}
	if generated {
		log.Warn("generated a new JWT signing key (local development only)", "path", keyPath)
	}
	issuer := token.NewIssuer(key,
		config.Duration("ACCESS_TOKEN_TTL", 15*time.Minute),
		config.Duration("SERVICE_TOKEN_TTL", 5*time.Minute))

	reg, err := clients.Parse(os.Getenv("SERVICE_CLIENTS"))
	if err != nil {
		return err
	}
	log.Info("signing key loaded", "kid", issuer.JWKS().Keys[0].Kid, "service_clients", reg.Len())

	dbCfg := database.ConfigFromEnv("smarthire_auth")
	if err := database.Migrate(dbCfg, migrations.FS, log); err != nil {
		return err
	}
	db, err := database.Open(ctx, dbCfg)
	if err != nil {
		return err
	}
	if sqlDB, err := db.DB(); err == nil {
		defer sqlDB.Close()
	}

	svc := service.New(repository.New(db), issuer, reg, service.Config{
		RefreshTTL: config.Duration("REFRESH_TOKEN_TTL", 7*24*time.Hour),
		BcryptCost: config.Int("BCRYPT_COST", 12),
	})
	h := handler.New(svc, issuer, auth.NewVerifier(issuer.Keys()))

	gin.SetMode(config.String("GIN_MODE", gin.ReleaseMode))
	r := gin.New()
	r.Use(middleware.RequestID(), middleware.Logger(log), middleware.Recovery(log))
	server.RegisterHealth(r, db)
	h.Register(r)

	return server.Run(ctx, addr, r, config.Duration("SHUTDOWN_TIMEOUT", 15*time.Second), log)
}
