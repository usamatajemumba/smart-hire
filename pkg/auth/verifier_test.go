package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func newKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func signed(t *testing.T, key *rsa.PrivateKey, kid string, c Claims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
	tok.Header["kid"] = kid
	s, err := tok.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func userClaims(aud string, exp time.Time) Claims {
	now := time.Now()
	return Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: Issuer, Subject: "u1", Audience: jwt.ClaimStrings{aud},
			IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(exp),
		},
		Kind: KindUser, Role: RoleRecruiter,
	}
}

func TestVerify(t *testing.T) {
	key, other := newKey(t), newKey(t)
	kid := Thumbprint(&key.PublicKey)
	v := NewVerifier(StaticKeys{kid: &key.PublicKey})
	future := time.Now().Add(time.Hour)

	hs := jwt.NewWithClaims(jwt.SigningMethodHS256, userClaims(AudienceAPI, future))
	hs.Header["kid"] = kid
	hsToken, _ := hs.SignedString([]byte("secret"))

	tests := []struct {
		name  string
		token string
		aud   string
		kind  Kind
		ok    bool
	}{
		{"valid", signed(t, key, kid, userClaims(AudienceAPI, future)), AudienceAPI, KindUser, true},
		{"expired", signed(t, key, kid, userClaims(AudienceAPI, time.Now().Add(-time.Hour))), AudienceAPI, KindUser, false},
		{"wrong audience", signed(t, key, kid, userClaims("job-service", future)), AudienceAPI, KindUser, false},
		{"wrong kind", signed(t, key, kid, userClaims(AudienceAPI, future)), AudienceAPI, KindService, false},
		{"signed by unknown key", signed(t, other, kid, userClaims(AudienceAPI, future)), AudienceAPI, KindUser, false},
		{"unknown kid", signed(t, key, "nope", userClaims(AudienceAPI, future)), AudienceAPI, KindUser, false},
		{"HS256 algorithm confusion", hsToken, AudienceAPI, KindUser, false},
		{"garbage", "not.a.jwt", AudienceAPI, KindUser, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := v.Verify(tc.token, tc.aud, tc.kind)
			if tc.ok {
				if err != nil || c.Subject != "u1" || c.Role != RoleRecruiter {
					t.Fatalf("want valid, got %v", err)
				}
				return
			}
			if !errors.Is(err, ErrInvalidToken) {
				t.Fatalf("want ErrInvalidToken, got %v", err)
			}
		})
	}
}

func TestJWKRoundTrip(t *testing.T) {
	key := newKey(t)
	kid := Thumbprint(&key.PublicKey)
	pub, err := PublicJWK(&key.PublicKey, kid).RSAPublicKey()
	if err != nil {
		t.Fatal(err)
	}
	if !pub.Equal(&key.PublicKey) {
		t.Fatal("round-tripped key differs")
	}
	if Thumbprint(pub) != kid {
		t.Fatal("thumbprint not stable")
	}
}

func TestScopes(t *testing.T) {
	c := Claims{Scope: "jobs:read candidates:read"}
	if !c.HasScope("jobs:read") || c.HasScope("jobs:write") {
		t.Fatal("scope check wrong")
	}
}
