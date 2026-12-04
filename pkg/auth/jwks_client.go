package auth

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// RemoteKeys is a KeySource backed by auth-service's JWKS endpoint.
//
//   - Keys are cached in memory, so verifying a token needs no network call.
//   - A token with an unknown kid triggers one refetch (auth-service rotated
//     its key). Refetches are throttled, so a flood of tokens with made-up kids
//     cannot turn the gateway into a DoS tool against auth-service.
//   - The cache is also refreshed every refreshEvery, so removed keys stop
//     being trusted.
//   - Startup does not need auth-service: the first fetch is lazy.
type RemoteKeys struct {
	url          string
	client       *http.Client
	refreshEvery time.Duration
	minInterval  time.Duration

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
	lastTry   time.Time
}

// NewRemoteKeys returns a KeySource for the JWKS at url.
func NewRemoteKeys(url string) *RemoteKeys {
	return &RemoteKeys{
		url:          url,
		client:       &http.Client{Timeout: 3 * time.Second},
		refreshEvery: 10 * time.Minute,
		minInterval:  10 * time.Second,
		keys:         map[string]*rsa.PublicKey{},
	}
}

// PublicKey returns the key for kid, fetching the JWKS if needed.
func (r *RemoteKeys) PublicKey(kid string) (*rsa.PublicKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	stale := time.Since(r.fetchedAt) > r.refreshEvery
	if k, ok := r.keys[kid]; ok && !stale {
		return k, nil
	}
	if time.Since(r.lastTry) >= r.minInterval {
		// Holding the lock during the fetch: concurrent requests wait for one
		// fetch instead of each sending their own.
		_ = r.fetchLocked(context.Background())
	}
	if k, ok := r.keys[kid]; ok {
		return k, nil // may be a slightly stale key if the refetch failed: fine
	}
	return nil, fmt.Errorf("unknown key id %q", kid)
}

// Refresh fetches the JWKS now. Used by readiness checks.
func (r *RemoteKeys) Refresh(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fetchLocked(ctx)
}

// Ready reports whether at least one key has been loaded.
func (r *RemoteKeys) Ready() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.keys) > 0
}

func (r *RemoteKeys) fetchLocked(ctx context.Context) error {
	r.lastTry = time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch jwks: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch jwks: status %d", resp.StatusCode)
	}
	var set JWKS
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<20)).Decode(&set); err != nil {
		return fmt.Errorf("decode jwks: %w", err)
	}
	keys := make(map[string]*rsa.PublicKey, len(set.Keys))
	for _, k := range set.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		pub, err := k.RSAPublicKey()
		if err != nil || k.Kid == "" {
			continue // skip keys we can't use instead of failing the whole set
		}
		keys[k.Kid] = pub
	}
	r.keys, r.fetchedAt = keys, time.Now()
	return nil
}
