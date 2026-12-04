// Package clients is the registry of services allowed to get service tokens
// (OAuth2 client-credentials flow).
//
// Clients come from config (SERVICE_CLIENTS env var, JSON), not from the
// database: the set is small, changes only with deployments, and secrets then
// live in the same secret store as every other credential.
package clients

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"slices"
)

// Client is one registered service.
type Client struct {
	ID        string
	Audiences []string // services this client may call
	Scopes    []string // scopes it may request
	secretSum [32]byte
}

// Config is the JSON shape of one entry in SERVICE_CLIENTS:
//
//	[{"id":"application-service","secret":"...","audiences":["job-service"],"scopes":["jobs:read"]}]
type Config struct {
	ID        string   `json:"id"`
	Secret    string   `json:"secret"`
	Audiences []string `json:"audiences"`
	Scopes    []string `json:"scopes"`
}

// Registry looks clients up by id.
type Registry struct{ byID map[string]*Client }

// Parse builds a Registry from the SERVICE_CLIENTS JSON. Empty input means no clients.
func Parse(raw string) (*Registry, error) {
	r := &Registry{byID: map[string]*Client{}}
	if raw == "" {
		return r, nil
	}
	var cfgs []Config
	if err := json.Unmarshal([]byte(raw), &cfgs); err != nil {
		return nil, fmt.Errorf("SERVICE_CLIENTS: %w", err)
	}
	for _, c := range cfgs {
		switch {
		case c.ID == "":
			return nil, fmt.Errorf("SERVICE_CLIENTS: client without id")
		case len(c.Secret) < 16:
			return nil, fmt.Errorf("SERVICE_CLIENTS: secret of %q must be at least 16 characters", c.ID)
		case len(c.Audiences) == 0:
			return nil, fmt.Errorf("SERVICE_CLIENTS: %q has no audiences", c.ID)
		}
		if _, dup := r.byID[c.ID]; dup {
			return nil, fmt.Errorf("SERVICE_CLIENTS: duplicate client %q", c.ID)
		}
		r.byID[c.ID] = &Client{ID: c.ID, Audiences: c.Audiences, Scopes: c.Scopes, secretSum: sha256.Sum256([]byte(c.Secret))}
	}
	return r, nil
}

// Authenticate returns the client if id and secret match. The comparison is
// constant-time so response timing does not reveal how much of a guess was right.
func (r *Registry) Authenticate(id, secret string) (*Client, bool) {
	c, ok := r.byID[id]
	sum := sha256.Sum256([]byte(secret))
	if !ok {
		return nil, false
	}
	if subtle.ConstantTimeCompare(sum[:], c.secretSum[:]) != 1 {
		return nil, false
	}
	return c, true
}

// Len is the number of registered clients.
func (r *Registry) Len() int { return len(r.byID) }

// AllowsAudience reports whether the client may call audience.
func (c *Client) AllowsAudience(aud string) bool { return slices.Contains(c.Audiences, aud) }

// Grant returns the scopes to put in the token. An empty request gets every
// allowed scope; otherwise each requested scope must be allowed.
func (c *Client) Grant(requested []string) ([]string, bool) {
	if len(requested) == 0 {
		return c.Scopes, true
	}
	for _, s := range requested {
		if !slices.Contains(c.Scopes, s) {
			return nil, false
		}
	}
	return requested, true
}
