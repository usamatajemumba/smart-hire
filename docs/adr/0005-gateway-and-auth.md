# ADR 0005: API gateway, auth-service and service-to-service auth

**Status:** accepted · **Date:** 2026-12-01

## Context

Week 1 services trust an `X-User-ID` header from any caller and are reached directly on their own ports. Week 2 adds a third business service (application-service) that calls job-service and candidate-service. We need:

- one public entry point instead of one port per service,
- user identity and roles (recruiter, candidate) that services can trust,
- a way for one service to call another without letting any container on the network do the same.

## Decision

### 1. API gateway (north-south traffic)

A Go service, `api-gateway` (:8080), is the only component published to clients.

- Routes by path prefix: `/api/v1/auth/*` → auth-service, `/api/v1/jobs*` → job-service, `/api/v1/candidates*` → candidate-service, `/api/v1/applications*` → application-service.
- **Public allowlist:** `POST /auth/register`, `POST /auth/login`, `POST /auth/refresh`, `GET /jobs` and `GET /jobs/:id` (browsing published jobs). Everything else needs a valid access token.
- **Verifies the access token locally** (signature, `exp`, `iss`, `aud`) using auth-service's JWKS, cached and refreshed on unknown `kid`. No call to auth-service per request.
- Strips any client-sent `X-User-ID` / `X-User-Role`, then sets them from the verified token.
- Rate-limits public auth routes per client IP.
- Never routes `/internal/*`.

The gateway does **coarse** authorization (is there a valid user?). Services do **fine-grained** authorization (may this recruiter edit this job?).

### 2. auth-service (identity provider)

auth-service (:8083, DB `smarthire_auth`) issues tokens. It does not sit in the request path.

- **Access token:** JWT, RS256, 15 min. Claims: `sub` (user id), `role`, `iss`, `aud=smarthire-api`, `exp`, `jti`.
- **Refresh token:** opaque random value, 7 days, stored as a SHA-256 hash. Each refresh rotates it. Reusing an already-rotated token revokes the whole token family (theft detection).
- **Logout** revokes the refresh token. Access tokens expire on their own (15 min is the accepted exposure window).
- Publishes public keys at `/.well-known/jwks.json`. The private key comes from a file/env, never from the repo in non-local setups.
- Passwords hashed with bcrypt.

### 3. Service-to-service auth (east-west traffic)

- Internal endpoints live under `/internal/v1/*` and are not routed by the gateway.
- A calling service gets a **service token** from auth-service with the OAuth2 client-credentials flow (`POST /oauth/token`, `client_id` + `client_secret`). Claims: `sub=svc:<name>`, `aud=<target service>`, `scope` (e.g. `jobs:read`), 5 min. The caller caches it until shortly before expiry.
- The target service checks signature, `aud` and `scope` with the same JWKS.
- Shared code lives in `pkg/auth` with two policies: `RequireUser(roles...)` for `/api/v1` and `RequireService(scopes...)` for `/internal/v1`.

### 4. Defense in depth

Services also verify the user access token on `/api/v1` routes (cheap, local JWKS check) instead of trusting gateway headers alone. A request that bypasses the gateway on the Docker network is still rejected.

## Alternatives considered

- **Off-the-shelf gateway (Kong, Traefik, Envoy) + Keycloak.** Production-grade, but configuration-heavy and hides the mechanics this learning build wants to show. Swapping later is possible because services only depend on JWKS + standard claims.
- **HS256 shared secret.** Simpler, but every verifier could also forge tokens. RS256 lets only auth-service sign.
- **mTLS between services.** Strong identity at the transport layer, but needs a CA and certificate rotation. Service JWTs give per-call scopes with less setup. mTLS can be added under them later (or by a service mesh).
- **Gateway calls auth-service to introspect every token.** Instant revocation, but adds a network hop and a single point of failure on every request.

## Consequences

- Clients use one base URL (`:8080`) and must log in. Postman gets a login request that stores `auth_token`.
- A revoked user keeps access until their access token expires (≤ 15 min). A Redis `jti` denylist can close that gap if needed.
- Key rotation: publish the new key in JWKS first, then start signing with it, then remove the old key after the longest token lifetime.
- Direct service ports stay published in local Compose for debugging. They still require tokens.
