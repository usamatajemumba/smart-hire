// Package service implements auth-service use cases: sign-up, login,
// refresh-token rotation, logout and client-credentials service tokens.
package service

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/usamatajemumba/smart-hire/pkg/apperr"
	"github.com/usamatajemumba/smart-hire/pkg/auth"
	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/clients"
	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/domain"
	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/repository"
	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/token"
)

// Config holds tunables. Zero values get safe defaults in New.
type Config struct {
	RefreshTTL time.Duration // default 7 days
	BcryptCost int           // default 12; tests use bcrypt.MinCost
}

// Service holds the auth use cases.
type Service struct {
	repo       repository.Repository
	issuer     *token.Issuer
	clients    *clients.Registry
	refreshTTL time.Duration
	bcryptCost int
	dummyHash  []byte // compared against when the email is unknown
	now        func() time.Time
	newID      func() uuid.UUID
}

// New wires the service.
func New(repo repository.Repository, issuer *token.Issuer, reg *clients.Registry, cfg Config) *Service {
	if cfg.RefreshTTL == 0 {
		cfg.RefreshTTL = 7 * 24 * time.Hour
	}
	if cfg.BcryptCost == 0 {
		cfg.BcryptCost = 12
	}
	dummy, _ := bcrypt.GenerateFromPassword([]byte("dummy-password-for-timing"), cfg.BcryptCost)
	return &Service{
		repo: repo, issuer: issuer, clients: reg,
		refreshTTL: cfg.RefreshTTL, bcryptCost: cfg.BcryptCost, dummyHash: dummy,
		now:   func() time.Time { return time.Now().UTC() },
		newID: func() uuid.UUID { return uuid.Must(uuid.NewV7()) },
	}
}

// ---------- inputs and outputs ----------

type RegisterInput struct {
	Email    string
	Password string
	FullName string
	Role     auth.Role
}

// ClientMeta is stored with each refresh token so a user could later see
// and revoke their sessions ("Chrome on Mac, Lahore").
type ClientMeta struct {
	UserAgent string
	IP        string
}

// TokenPair is the result of login and refresh.
type TokenPair struct {
	AccessToken      string       `json:"access_token"`
	TokenType        string       `json:"token_type"`
	ExpiresIn        int          `json:"expires_in"` // seconds
	RefreshToken     string       `json:"refresh_token"`
	RefreshExpiresIn int          `json:"refresh_expires_in"` // seconds
	User             *domain.User `json:"user"`
}

// ServiceToken is the result of the client-credentials grant.
type ServiceToken struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
	Scope       string `json:"scope"`
}

var (
	errBadLogin   = apperr.Unauth("invalid email or password") // same message for unknown email and wrong password
	errBadRefresh = apperr.Unauth("invalid or expired refresh token")
	errBadClient  = apperr.Unauth("invalid client credentials")
)

// ---------- use cases ----------

// Register creates an account. It does not log the user in.
func (s *Service) Register(ctx context.Context, in RegisterInput) (*domain.User, error) {
	if len(in.Password) > 72 {
		// bcrypt only uses the first 72 bytes; reject instead of silently truncating.
		return nil, apperr.Validation("request validation failed").WithDetails(map[string]any{
			"fields": map[string]any{"password": "must be at most 72 bytes"}})
	}
	if !slices.Contains(domain.SelfRegisterRoles, in.Role) {
		return nil, apperr.Validation("role must be recruiter or candidate")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), s.bcryptCost)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	now := s.now()
	u := &domain.User{
		ID: s.newID(), Email: normalizeEmail(in.Email), PasswordHash: string(hash),
		FullName: strings.TrimSpace(in.FullName), Role: in.Role, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.repo.CreateUser(ctx, u); err != nil {
		if errors.Is(err, repository.ErrDuplicate) {
			return nil, apperr.Conflict("an account with this email already exists")
		}
		return nil, apperr.Internal(err)
	}
	slog.InfoContext(ctx, "user registered", "user_id", u.ID, "role", u.Role)
	return u, nil
}

// Login checks the password and starts a new session (a new token family).
func (s *Service) Login(ctx context.Context, email, password string, meta ClientMeta) (*TokenPair, error) {
	u, err := s.repo.GetUserByEmail(ctx, normalizeEmail(email))
	if errors.Is(err, repository.ErrNotFound) {
		// Spend the same bcrypt time as a real check, so response time does not
		// reveal which emails have accounts (user enumeration).
		_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(password))
		return nil, errBadLogin
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) != nil {
		slog.WarnContext(ctx, "login failed: wrong password", "user_id", u.ID)
		return nil, errBadLogin
	}

	var pair *TokenPair
	err = s.repo.InTx(ctx, func(r repository.Repository) error {
		now := s.now()
		if err := r.SetLastLogin(ctx, u.ID, now); err != nil {
			return err
		}
		u.LastLoginAt = &now
		var row *domain.RefreshToken
		pair, row, err = s.newPair(u, s.newID(), meta)
		if err != nil {
			return err
		}
		return r.CreateRefreshToken(ctx, row)
	})
	if err != nil {
		return nil, apperr.Internal(err)
	}
	slog.InfoContext(ctx, "user logged in", "user_id", u.ID)
	return pair, nil
}

// Refresh exchanges a refresh token for a new pair (rotation). The old token
// stops working. Presenting an already-rotated token means it was copied:
// the whole family (session) is revoked, logging out both the thief and the user.
func (s *Service) Refresh(ctx context.Context, raw string, meta ClientMeta) (*TokenPair, error) {
	var (
		pair  *TokenPair
		reuse *domain.RefreshToken
	)
	err := s.repo.InTx(ctx, func(r repository.Repository) error {
		old, err := r.GetRefreshTokenForUpdate(ctx, token.HashRefreshToken(raw))
		if errors.Is(err, repository.ErrNotFound) {
			return errBadRefresh
		}
		if err != nil {
			return err
		}
		now := s.now()
		if old.RevokedAt != nil && old.ReplacedBy != nil {
			// Reuse. Return nil so the revocation COMMITS; report the error after.
			reuse = old
			return r.RevokeFamily(ctx, old.FamilyID, now)
		}
		if !old.Usable(now) {
			return errBadRefresh // logged out or expired
		}
		u, err := r.GetUserByID(ctx, old.UserID)
		if err != nil {
			return err // user deleted: row cascades, so this is unexpected
		}
		var row *domain.RefreshToken
		pair, row, err = s.newPair(u, old.FamilyID, meta)
		if err != nil {
			return err
		}
		if err := r.CreateRefreshToken(ctx, row); err != nil {
			return err
		}
		return r.MarkRotated(ctx, old.ID, row.ID, now)
	})
	if reuse != nil && err == nil {
		slog.WarnContext(ctx, "refresh token reuse detected, session revoked",
			"user_id", reuse.UserID, "family_id", reuse.FamilyID)
		return nil, apperr.Unauth("refresh token was already used; session revoked, please log in again")
	}
	if err != nil {
		var ae *apperr.Error
		if errors.As(err, &ae) {
			return nil, ae
		}
		return nil, apperr.Internal(err)
	}
	return pair, nil
}

// Logout revokes the session the refresh token belongs to. It is idempotent:
// an unknown or already-revoked token still returns success, so a client can
// always "log out" without learning anything about the token.
func (s *Service) Logout(ctx context.Context, raw string) error {
	err := s.repo.InTx(ctx, func(r repository.Repository) error {
		t, err := r.GetRefreshTokenForUpdate(ctx, token.HashRefreshToken(raw))
		if errors.Is(err, repository.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return r.RevokeFamily(ctx, t.FamilyID, s.now())
	})
	if err != nil {
		return apperr.Internal(err)
	}
	return nil
}

// Me returns the current user.
func (s *Service) Me(ctx context.Context, id uuid.UUID) (*domain.User, error) {
	u, err := s.repo.GetUserByID(ctx, id)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, apperr.NotFound("user not found")
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return u, nil
}

// IssueServiceToken implements the OAuth2 client-credentials grant.
func (s *Service) IssueServiceToken(ctx context.Context, clientID, secret, audience string, scopes []string) (*ServiceToken, error) {
	c, ok := s.clients.Authenticate(clientID, secret)
	if !ok {
		slog.WarnContext(ctx, "service token denied: bad client credentials", "client_id", clientID)
		return nil, errBadClient
	}
	if audience == "" {
		return nil, apperr.Validation("audience is required")
	}
	if !c.AllowsAudience(audience) {
		return nil, apperr.Forbidden("client " + c.ID + " may not call " + audience)
	}
	granted, ok := c.Grant(scopes)
	if !ok {
		return nil, apperr.Forbidden("requested scope not allowed for client " + c.ID)
	}
	tok, ttl, err := s.issuer.ServiceToken(c.ID, audience, granted)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return &ServiceToken{AccessToken: tok, TokenType: "Bearer", ExpiresIn: int(ttl.Seconds()), Scope: strings.Join(granted, " ")}, nil
}

// ---------- helpers ----------

func (s *Service) newPair(u *domain.User, familyID uuid.UUID, meta ClientMeta) (*TokenPair, *domain.RefreshToken, error) {
	access, err := s.issuer.AccessToken(u)
	if err != nil {
		return nil, nil, err
	}
	raw, hash, err := token.NewRefreshToken()
	if err != nil {
		return nil, nil, err
	}
	now := s.now()
	row := &domain.RefreshToken{
		ID: s.newID(), UserID: u.ID, FamilyID: familyID, TokenHash: hash,
		ExpiresAt: now.Add(s.refreshTTL), CreatedAt: now,
		UserAgent: truncate(meta.UserAgent, 255), IP: truncate(meta.IP, 64),
	}
	return &TokenPair{
		AccessToken: access, TokenType: "Bearer", ExpiresIn: int(s.issuer.AccessTTL().Seconds()),
		RefreshToken: raw, RefreshExpiresIn: int(s.refreshTTL.Seconds()), User: u,
	}, row, nil
}

func normalizeEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
