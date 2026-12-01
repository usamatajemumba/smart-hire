package service

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"sync"
	"testing"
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

// fakeRepo is an in-memory Repository. InTx is not transactional; SQL behaviour
// (locking, unique index) is covered by the end-to-end run against Postgres.
type fakeRepo struct {
	mu     sync.Mutex
	users  map[uuid.UUID]*domain.User
	tokens map[string]*domain.RefreshToken // by hash
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{users: map[uuid.UUID]*domain.User{}, tokens: map[string]*domain.RefreshToken{}}
}

func (f *fakeRepo) InTx(_ context.Context, fn func(repository.Repository) error) error { return fn(f) }

func (f *fakeRepo) CreateUser(_ context.Context, u *domain.User) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.users {
		if x.Email == u.Email {
			return repository.ErrDuplicate
		}
	}
	cp := *u
	f.users[u.ID] = &cp
	return nil
}

func (f *fakeRepo) GetUserByEmail(_ context.Context, email string) (*domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.users {
		if u.Email == email {
			cp := *u
			return &cp, nil
		}
	}
	return nil, repository.ErrNotFound
}

func (f *fakeRepo) GetUserByID(_ context.Context, id uuid.UUID) (*domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, ok := f.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, repository.ErrNotFound
}

func (f *fakeRepo) SetLastLogin(_ context.Context, id uuid.UUID, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[id].LastLoginAt = &at
	return nil
}

func (f *fakeRepo) CreateRefreshToken(_ context.Context, t *domain.RefreshToken) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *t
	f.tokens[t.TokenHash] = &cp
	return nil
}

func (f *fakeRepo) GetRefreshTokenForUpdate(_ context.Context, hash string) (*domain.RefreshToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t, ok := f.tokens[hash]; ok {
		cp := *t
		return &cp, nil
	}
	return nil, repository.ErrNotFound
}

func (f *fakeRepo) MarkRotated(_ context.Context, id, by uuid.UUID, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.tokens {
		if t.ID == id {
			t.RevokedAt, t.ReplacedBy = &at, &by
		}
	}
	return nil
}

func (f *fakeRepo) RevokeFamily(_ context.Context, fam uuid.UUID, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.tokens {
		if t.FamilyID == fam && t.RevokedAt == nil {
			t.RevokedAt = &at
		}
	}
	return nil
}

// ---------- helpers ----------

var testKey = func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
}()

func newTestService(t *testing.T) (*Service, *auth.Verifier) {
	t.Helper()
	reg, err := clients.Parse(`[{"id":"application-service","secret":"0123456789abcdef","audiences":["job-service"],"scopes":["jobs:read"]}]`)
	if err != nil {
		t.Fatal(err)
	}
	iss := token.NewIssuer(testKey, 15*time.Minute, 5*time.Minute)
	return New(newFakeRepo(), iss, reg, Config{BcryptCost: bcrypt.MinCost}), auth.NewVerifier(iss.Keys())
}

func kind(t *testing.T, err error) apperr.Kind {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	return apperr.KindOf(err)
}

func register(t *testing.T, s *Service) *domain.User {
	t.Helper()
	u, err := s.Register(context.Background(), RegisterInput{
		Email: "  Alice@Example.com ", Password: "correct-horse", FullName: "Alice", Role: auth.RoleRecruiter})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// ---------- tests ----------

func TestRegister(t *testing.T) {
	s, _ := newTestService(t)
	ctx := context.Background()
	u := register(t, s)
	if u.Email != "alice@example.com" {
		t.Fatalf("email not normalized: %q", u.Email)
	}
	if u.PasswordHash == "correct-horse" || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte("correct-horse")) != nil {
		t.Fatal("password not hashed with bcrypt")
	}

	_, err := s.Register(ctx, RegisterInput{Email: "ALICE@example.com", Password: "another-pass", FullName: "A", Role: auth.RoleCandidate})
	if kind(t, err) != apperr.KindConflict {
		t.Fatalf("duplicate email: want CONFLICT, got %v", err)
	}
	long := make([]byte, 73)
	for i := range long {
		long[i] = 'a'
	}
	_, err = s.Register(ctx, RegisterInput{Email: "b@example.com", Password: string(long), FullName: "B", Role: auth.RoleCandidate})
	if kind(t, err) != apperr.KindValidation {
		t.Fatalf("73-byte password: want VALIDATION_ERROR, got %v", err)
	}
}

func TestLogin(t *testing.T) {
	s, v := newTestService(t)
	ctx := context.Background()
	u := register(t, s)

	pair, err := s.Login(ctx, "alice@EXAMPLE.com", "correct-horse", ClientMeta{})
	if err != nil {
		t.Fatal(err)
	}
	c, err := v.Verify(pair.AccessToken, auth.AudienceAPI, auth.KindUser)
	if err != nil {
		t.Fatalf("access token does not verify: %v", err)
	}
	if c.Subject != u.ID.String() || c.Role != auth.RoleRecruiter {
		t.Fatalf("wrong claims: %+v", c)
	}
	if pair.RefreshToken == "" || pair.ExpiresIn != 900 {
		t.Fatalf("unexpected pair: %+v", pair)
	}

	for _, tc := range []struct{ email, pass string }{
		{"alice@example.com", "wrong-password"},
		{"nobody@example.com", "correct-horse"},
	} {
		_, err := s.Login(ctx, tc.email, tc.pass, ClientMeta{})
		if kind(t, err) != apperr.KindUnauth || err.Error() != errBadLogin.Error() {
			t.Fatalf("%s: want the same UNAUTHENTICATED error, got %v", tc.email, err)
		}
	}
}

func TestRefreshRotationAndReuse(t *testing.T) {
	s, _ := newTestService(t)
	ctx := context.Background()
	register(t, s)
	first, _ := s.Login(ctx, "alice@example.com", "correct-horse", ClientMeta{})

	second, err := s.Refresh(ctx, first.RefreshToken, ClientMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if second.RefreshToken == first.RefreshToken {
		t.Fatal("refresh token was not rotated")
	}

	// Replaying the old token = theft signal: rejected, and the whole family dies.
	if _, err := s.Refresh(ctx, first.RefreshToken, ClientMeta{}); kind(t, err) != apperr.KindUnauth {
		t.Fatalf("reuse: want UNAUTHENTICATED, got %v", err)
	}
	if _, err := s.Refresh(ctx, second.RefreshToken, ClientMeta{}); kind(t, err) != apperr.KindUnauth {
		t.Fatalf("after reuse the newest token must be revoked too, got %v", err)
	}
}

func TestRefreshExpiredAndUnknown(t *testing.T) {
	s, _ := newTestService(t)
	ctx := context.Background()
	register(t, s)
	pair, _ := s.Login(ctx, "alice@example.com", "correct-horse", ClientMeta{})

	if _, err := s.Refresh(ctx, "made-up-token", ClientMeta{}); kind(t, err) != apperr.KindUnauth {
		t.Fatalf("unknown token: want UNAUTHENTICATED, got %v", err)
	}
	s.now = func() time.Time { return time.Now().UTC().Add(8 * 24 * time.Hour) }
	if _, err := s.Refresh(ctx, pair.RefreshToken, ClientMeta{}); kind(t, err) != apperr.KindUnauth {
		t.Fatalf("expired token: want UNAUTHENTICATED, got %v", err)
	}
}

func TestLogout(t *testing.T) {
	s, _ := newTestService(t)
	ctx := context.Background()
	register(t, s)
	pair, _ := s.Login(ctx, "alice@example.com", "correct-horse", ClientMeta{})

	if err := s.Logout(ctx, pair.RefreshToken); err != nil {
		t.Fatal(err)
	}
	if err := s.Logout(ctx, pair.RefreshToken); err != nil {
		t.Fatalf("logout must be idempotent, got %v", err)
	}
	if _, err := s.Refresh(ctx, pair.RefreshToken, ClientMeta{}); kind(t, err) != apperr.KindUnauth {
		t.Fatalf("refresh after logout: want UNAUTHENTICATED, got %v", err)
	}
}

func TestServiceToken(t *testing.T) {
	s, v := newTestService(t)
	ctx := context.Background()

	tok, err := s.IssueServiceToken(ctx, "application-service", "0123456789abcdef", "job-service", nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := v.Verify(tok.AccessToken, "job-service", auth.KindService)
	if err != nil {
		t.Fatalf("service token does not verify: %v", err)
	}
	if c.Subject != "svc:application-service" || !c.HasScope("jobs:read") {
		t.Fatalf("wrong claims: %+v", c)
	}
	if _, err := v.Verify(tok.AccessToken, auth.AudienceAPI, auth.KindUser); err == nil {
		t.Fatal("service token must not pass as a user token")
	}

	cases := []struct {
		name, id, secret, aud string
		scopes                []string
		want                  apperr.Kind
	}{
		{"wrong secret", "application-service", "wrong-secret-xxxxx", "job-service", nil, apperr.KindUnauth},
		{"unknown client", "nobody", "0123456789abcdef", "job-service", nil, apperr.KindUnauth},
		{"audience not allowed", "application-service", "0123456789abcdef", "candidate-service", nil, apperr.KindForbidden},
		{"scope not allowed", "application-service", "0123456789abcdef", "job-service", []string{"jobs:write"}, apperr.KindForbidden},
	}
	for _, tc := range cases {
		_, err := s.IssueServiceToken(ctx, tc.id, tc.secret, tc.aud, tc.scopes)
		if kind(t, err) != tc.want {
			t.Errorf("%s: want %s, got %v", tc.name, tc.want, err)
		}
	}
}

func TestErrorsAreAppErrors(t *testing.T) {
	s, _ := newTestService(t)
	_, err := s.Me(context.Background(), uuid.New())
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Kind != apperr.KindNotFound {
		t.Fatalf("want NOT_FOUND, got %v", err)
	}
}
