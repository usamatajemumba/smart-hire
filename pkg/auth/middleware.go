package auth

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/usamatajemumba/smart-hire/pkg/apperr"
	"github.com/usamatajemumba/smart-hire/pkg/httpx"
)

type ctxKey struct{}

const ginClaimsKey = "auth_claims"

// RequireUser is the policy for public /api/v1 routes: a valid user access
// token for AudienceAPI. If roles are given, the user must have one of them.
func RequireUser(v *Verifier, roles ...Role) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := authenticate(c, v, AudienceAPI, KindUser)
		if !ok {
			return
		}
		if len(roles) > 0 && !slices.Contains(roles, claims.Role) {
			httpx.Error(c, apperr.Forbidden("this action requires role: "+joinRoles(roles)))
			return
		}
		c.Next()
	}
}

// OptionalUser is for routes anonymous visitors may call (e.g. browsing
// published jobs). No Authorization header: the request continues without
// claims. A header that is present but invalid is still rejected with 401, so a
// client with an expired token learns it must refresh instead of silently
// getting the anonymous view.
func OptionalUser(v *Verifier) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader("Authorization") == "" {
			c.Next()
			return
		}
		if _, ok := authenticate(c, v, AudienceAPI, KindUser); ok {
			c.Next()
		}
	}
}

// RequireService is the policy for /internal/v1 routes: a valid service token
// whose audience is this service and that grants every listed scope.
func RequireService(v *Verifier, audience string, scopes ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := authenticate(c, v, audience, KindService)
		if !ok {
			return
		}
		for _, s := range scopes {
			if !claims.HasScope(s) {
				httpx.Error(c, apperr.Forbidden("service token lacks scope "+s))
				return
			}
		}
		c.Next()
	}
}

func authenticate(c *gin.Context, v *Verifier, audience string, kind Kind) (*Claims, bool) {
	raw, ok := bearerToken(c.GetHeader("Authorization"))
	if !ok {
		httpx.Error(c, apperr.Unauth("missing bearer token"))
		return nil, false
	}
	claims, err := v.Verify(raw, audience, kind)
	if err != nil {
		slog.WarnContext(c.Request.Context(), "token rejected",
			"reason", err.Error(), "request_id", c.GetString(httpx.RequestIDKey))
		httpx.Error(c, apperr.Unauth("invalid or expired token"))
		return nil, false
	}
	c.Set(ginClaimsKey, claims)
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxKey{}, claims))
	return claims, true
}

// bearerToken extracts the token from "Authorization: Bearer <token>".
func bearerToken(h string) (string, bool) {
	scheme, token, found := strings.Cut(h, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		return "", false
	}
	return strings.TrimSpace(token), true
}

// ClaimsFromGin returns the verified claims stored by the middleware.
func ClaimsFromGin(c *gin.Context) (*Claims, bool) {
	v, ok := c.Get(ginClaimsKey)
	if !ok {
		return nil, false
	}
	cl, ok := v.(*Claims)
	return cl, ok
}

// ClaimsFromContext returns the verified claims from a request context, for
// code below the handler layer.
func ClaimsFromContext(ctx context.Context) (*Claims, bool) {
	cl, ok := ctx.Value(ctxKey{}).(*Claims)
	return cl, ok
}

func joinRoles(roles []Role) string {
	s := make([]string, len(roles))
	for i, r := range roles {
		s[i] = string(r)
	}
	return strings.Join(s, " or ")
}
