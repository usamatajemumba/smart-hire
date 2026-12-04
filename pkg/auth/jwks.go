package auth

import (
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
)

// JWK is one RSA public key in JSON Web Key format (RFC 7517).
type JWK struct {
	Kty string `json:"kty"` // key type: "RSA"
	Kid string `json:"kid"` // key id, matches the `kid` header of tokens signed with it
	Use string `json:"use"` // "sig": used for signatures
	Alg string `json:"alg"` // "RS256"
	N   string `json:"n"`   // modulus, base64url
	E   string `json:"e"`   // public exponent, base64url
}

// JWKS is the document served at /.well-known/jwks.json. It can hold several
// keys so a new key can be published before it is used (key rotation).
type JWKS struct {
	Keys []JWK `json:"keys"`
}

var b64 = base64.RawURLEncoding

// PublicJWK converts an RSA public key to a JWK with the given kid.
func PublicJWK(pub *rsa.PublicKey, kid string) JWK {
	return JWK{
		Kty: "RSA", Kid: kid, Use: "sig", Alg: "RS256",
		N: b64.EncodeToString(pub.N.Bytes()),
		E: b64.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
	}
}

// RSAPublicKey converts a JWK back to an RSA public key.
func (k JWK) RSAPublicKey() (*rsa.PublicKey, error) {
	if k.Kty != "RSA" {
		return nil, fmt.Errorf("unsupported key type %q", k.Kty)
	}
	n, err := b64.DecodeString(k.N)
	if err != nil {
		return nil, fmt.Errorf("decode n: %w", err)
	}
	e, err := b64.DecodeString(k.E)
	if err != nil {
		return nil, fmt.Errorf("decode e: %w", err)
	}
	pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	if pub.N.BitLen() < 2048 {
		return nil, errors.New("rsa key shorter than 2048 bits")
	}
	return pub, nil
}

// Thumbprint returns the RFC 7638 SHA-256 thumbprint of an RSA public key.
// It is a stable, content-derived key id: the same key always gets the same kid.
func Thumbprint(pub *rsa.PublicKey) string {
	j := PublicJWK(pub, "")
	// RFC 7638: required members only, lexicographic order, no whitespace.
	canonical := fmt.Sprintf(`{"e":"%s","kty":"RSA","n":"%s"}`, j.E, j.N)
	sum := sha256.Sum256([]byte(canonical))
	return b64.EncodeToString(sum[:])
}
