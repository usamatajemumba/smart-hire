// Package token mints the JWTs and refresh tokens auth-service hands out.
package token

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/usamatajemumba/smart-hire/pkg/auth"
	"github.com/usamatajemumba/smart-hire/services/auth-service/internal/domain"
)

// Issuer signs access tokens and service tokens with one RSA key.
type Issuer struct {
	key        *rsa.PrivateKey
	kid        string
	accessTTL  time.Duration
	serviceTTL time.Duration
	now        func() time.Time
}

// NewIssuer returns an Issuer. The kid is the key's RFC 7638 thumbprint.
func NewIssuer(key *rsa.PrivateKey, accessTTL, serviceTTL time.Duration) *Issuer {
	return &Issuer{
		key: key, kid: auth.Thumbprint(&key.PublicKey),
		accessTTL: accessTTL, serviceTTL: serviceTTL,
		now: func() time.Time { return time.Now().UTC() },
	}
}

// AccessTTL is how long user access tokens live.
func (i *Issuer) AccessTTL() time.Duration { return i.accessTTL }

// AccessToken signs a short-lived user token for the public API.
func (i *Issuer) AccessToken(u *domain.User) (string, error) {
	now := i.now()
	return i.sign(auth.Claims{
		RegisteredClaims: i.registered(u.ID.String(), auth.AudienceAPI, now, i.accessTTL),
		Kind:             auth.KindUser,
		Role:             u.Role,
		Email:            u.Email,
	})
}

// ServiceToken signs a client-credentials token for one target service.
func (i *Issuer) ServiceToken(clientID, audience string, scopes []string) (string, time.Duration, error) {
	now := i.now()
	tok, err := i.sign(auth.Claims{
		RegisteredClaims: i.registered(auth.ServiceSubjectPrefix+clientID, audience, now, i.serviceTTL),
		Kind:             auth.KindService,
		Scope:            strings.Join(scopes, " "),
	})
	return tok, i.serviceTTL, err
}

func (i *Issuer) registered(sub, aud string, now time.Time, ttl time.Duration) jwt.RegisteredClaims {
	return jwt.RegisteredClaims{
		Issuer:    auth.Issuer,
		Subject:   sub,
		Audience:  jwt.ClaimStrings{aud},
		IssuedAt:  jwt.NewNumericDate(now),
		NotBefore: jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		ID:        uuid.NewString(), // jti: lets a future denylist revoke one token
	}
}

func (i *Issuer) sign(c auth.Claims) (string, error) {
	t := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
	t.Header["kid"] = i.kid
	return t.SignedString(i.key)
}

// JWKS is the public key set served at /.well-known/jwks.json.
func (i *Issuer) JWKS() auth.JWKS {
	return auth.JWKS{Keys: []auth.JWK{auth.PublicJWK(&i.key.PublicKey, i.kid)}}
}

// Keys lets auth-service verify its own tokens (for GET /me).
func (i *Issuer) Keys() auth.StaticKeys {
	return auth.StaticKeys{i.kid: &i.key.PublicKey}
}

// NewRefreshToken returns a random opaque token and the hash to store.
// 32 bytes from crypto/rand: unguessable, so no signature is needed.
func NewRefreshToken() (raw, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	raw = base64.RawURLEncoding.EncodeToString(b)
	return raw, HashRefreshToken(raw), nil
}

// HashRefreshToken is the lookup key stored in the database. A fast hash is
// fine here (unlike passwords): the input is 256 bits of randomness, so
// brute-forcing the hash is infeasible.
func HashRefreshToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
