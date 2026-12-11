// Package auth holds the JWT contract shared by every SmartHire service:
// the claims auth-service puts into tokens, the JWKS format it publishes,
// and the verification + Gin middleware other services use (see ADR 0005).
//
// Only auth-service signs tokens. Everyone else only verifies them with
// public keys, so a compromised job-service cannot mint tokens.
package auth

import (
	"slices"
	"strings"

	"github.com/golang-jwt/jwt/v5"
)

// Issuer is the `iss` claim of every token signed by auth-service.
const Issuer = "smarthire-auth"

// AudienceAPI is the `aud` of user access tokens: the public /api/v1 surface.
const AudienceAPI = "smarthire-api"

// Kind tells user tokens and service tokens apart, so a service token can
// never be used on a user route and the other way round.
type Kind string

const (
	KindUser    Kind = "user"
	KindService Kind = "service"
)

// Role is a user's role. Services do fine-grained checks on top of it.
type Role string

const (
	RoleRecruiter Role = "recruiter"
	RoleCandidate Role = "candidate"
)

// ServiceSubjectPrefix marks the `sub` of service tokens, e.g. "svc:application-service".
const ServiceSubjectPrefix = "svc:"

// Claims is the payload of every SmartHire JWT.
//
//	user token:    {"sub":"<user uuid>","kind":"user","role":"recruiter","aud":["smarthire-api"],...}
//	service token: {"sub":"svc:application-service","kind":"service","scope":"jobs:read","aud":["job-service"],...}
type Claims struct {
	jwt.RegisteredClaims
	Kind  Kind   `json:"kind"`
	Role  Role   `json:"role,omitempty"`  // user tokens only
	Email string `json:"email,omitempty"` // user tokens only, for display and logs
	Scope string `json:"scope,omitempty"` // service tokens only, space-separated (OAuth2 style)
}

// Scopes splits the space-separated scope claim.
func (c *Claims) Scopes() []string { return strings.Fields(c.Scope) }

// HasScope reports whether the token grants scope s.
func (c *Claims) HasScope(s string) bool { return slices.Contains(c.Scopes(), s) }
