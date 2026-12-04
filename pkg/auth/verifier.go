package auth

import (
	"crypto/rsa"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// KeySource looks up a public key by its kid. auth-service uses StaticKeys
// (its own key); other services use a JWKS client that fetches and caches
// auth-service's /.well-known/jwks.json.
type KeySource interface {
	PublicKey(kid string) (*rsa.PublicKey, error)
}

// StaticKeys is a fixed kid -> key map.
type StaticKeys map[string]*rsa.PublicKey

func (s StaticKeys) PublicKey(kid string) (*rsa.PublicKey, error) {
	if k, ok := s[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("unknown key id %q", kid)
}

// ErrInvalidToken is returned for every verification failure. The reason is
// wrapped for logs but clients only ever see "invalid or expired token",
// so an attacker learns nothing about why a forged token was rejected.
var ErrInvalidToken = errors.New("invalid token")

// Verifier checks signature, algorithm, issuer, audience and expiry.
type Verifier struct {
	keys   KeySource
	leeway time.Duration
}

// NewVerifier returns a Verifier that trusts keys from ks.
func NewVerifier(ks KeySource) *Verifier {
	return &Verifier{keys: ks, leeway: 30 * time.Second} // tolerate small clock skew between containers
}

// Verify parses raw and returns its claims if the token is valid for audience
// and of the expected kind.
func (v *Verifier) Verify(raw, audience string, kind Kind) (*Claims, error) {
	claims := &Claims{}
	_, err := jwt.ParseWithClaims(raw, claims, v.keyFunc,
		// Pin the algorithm. Without this, a token with alg "none" or "HS256"
		// (signed with the public key as an HMAC secret) could pass.
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithIssuer(Issuer),
		jwt.WithAudience(audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(v.leeway),
	)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	if claims.Kind != kind {
		return nil, fmt.Errorf("%w: kind %q, want %q", ErrInvalidToken, claims.Kind, kind)
	}
	return claims, nil
}

func (v *Verifier) keyFunc(t *jwt.Token) (any, error) {
	kid, _ := t.Header["kid"].(string)
	if kid == "" {
		return nil, errors.New("missing kid header")
	}
	return v.keys.PublicKey(kid)
}
