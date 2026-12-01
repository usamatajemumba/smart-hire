package gateway

import (
	"net/http"
	"strings"
)

// isPublic is the allowlist of routes that need no access token (ADR 0005).
// Everything not listed here needs a valid user token at the gateway.
// Keep it small and exact: a too-broad rule (e.g. "GET /jobs/*") would also
// open /jobs/:id/audit.
func isPublic(method, path string) bool {
	seg := segments(path) // "/api/v1/jobs/42" -> [api v1 jobs 42]
	if len(seg) < 3 || seg[0] != "api" || seg[1] != "v1" {
		return false
	}
	rest := seg[2:]

	switch {
	// Sign-up and session endpoints: the caller has no access token yet
	// (or it expired, which is why they refresh).
	case method == http.MethodPost && len(rest) == 2 && rest[0] == "auth":
		switch rest[1] {
		case "register", "login", "refresh", "logout":
			return true
		}
	// Anyone may browse jobs. job-service decides what an anonymous visitor
	// sees (published jobs only).
	case method == http.MethodGet && rest[0] == "jobs" && len(rest) <= 2:
		return true
	}
	return false
}

// isAuthEndpoint reports whether the route gets the strict login rate limit.
func isAuthEndpoint(path string) bool {
	return strings.HasPrefix(path, "/api/v1/auth/")
}

func segments(path string) []string {
	return strings.FieldsFunc(path, func(r rune) bool { return r == '/' })
}
