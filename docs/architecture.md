# SmartHire architecture

Current state: Week 1 complete, Week 2 in progress (gateway and auth built; Temporal, application-service and Asynq still planned).

## 1. Services and responsibilities

| Service | Owns | Database | Port |
|---------|------|----------|------|
| api-gateway | public entry point: routing, access-token check, per-IP rate limits | none | 8080 |
| auth-service | user accounts, passwords, refresh-token sessions, signing key, service clients | `smarthire_auth` | 8083 |
| job-service | jobs, requirements, hiring stages, job lifecycle, job audit | `smarthire_jobs` | 8081 |
| candidate-service | candidate profile, skills, experience, education, resumes, candidate audit | `smarthire_candidates` | 8082 |

### 1.1 Service layout (current, as deployed by `docker-compose.yml`)

```mermaid
flowchart TB
    subgraph clients["Clients"]
        REC["Recruiter<br/>(REST client / future UI)"]
        CAN["Candidate<br/>(REST client / future UI)"]
        ANON["Anonymous visitor"]
    end

    subgraph net["Docker network: smarthire_default"]
        direction TB

        subgraph gw["api-gateway container :8080"]
            GWP["path check → route → strip X-User-*<br/>→ rate limit → verify JWT → proxy"]
        end

        subgraph as["auth-service container :8083"]
            ASH["/api/v1/auth/*<br/>/.well-known/jwks.json<br/>/oauth/token"] --> ASS["service<br/>bcrypt, tokens, rotation"] --> ASR["repository<br/>GORM"]
        end

        subgraph js["job-service container :8081"]
            JSH["handler (Gin)<br/>/api/v1/jobs<br/>+ JWT check"] --> JSS["service<br/>lifecycle, ownership, audit"] --> JSR["repository<br/>GORM"]
        end

        subgraph cs["candidate-service container :8082"]
            CSH["handler (Gin)<br/>/api/v1/candidates<br/>+ JWT check"] --> CSS["service<br/>profile, ownership, resume"] --> CSR["repository<br/>GORM"]
            CSS --> CSB["storage<br/>BlobStore"]
        end

        subgraph pg["postgres container :5432 (postgres:17)"]
            ADB[("smarthire_auth<br/>users · refresh_tokens")]
            JDB[("smarthire_jobs<br/>jobs · job_requirements<br/>hiring_stages · audit_logs")]
            CDB[("smarthire_candidates<br/>candidates · candidate_skills<br/>work_experiences · educations<br/>resumes · audit_logs")]
        end

        INIT["postgres-init (one-shot)<br/>creates missing DBs"]
        VOL[["volume: resumes<br/>/data/resumes"]]
        KEYS[["volume: authkeys<br/>/data/keys (dev signing key)"]]
        PGV[["volume: pgdata"]]
    end

    REC -->|"HTTP :8080 + Bearer token"| GWP
    CAN -->|"HTTP :8080 + Bearer token"| GWP
    ANON -->|"login, register,<br/>browse published jobs"| GWP
    GWP -->|"/api/v1/auth"| ASH
    GWP -->|"/api/v1/jobs"| JSH
    GWP -->|"/api/v1/candidates"| CSH

    GWP -.->|"fetch + cache JWKS"| ASH
    JSH -.->|"fetch + cache JWKS"| ASH
    CSH -.->|"fetch + cache JWKS"| ASH

    ASR -->|"owns"| ADB
    JSR -->|"owns"| JDB
    CSR -->|"owns"| CDB
    INIT --> pg
    CSB --> VOL
    ASS --> KEYS
    pg --- PGV
```

Rules shown above:

- Clients talk to the **gateway only**. Service ports stay published locally for debugging, but they require tokens too.
- Each service reads and writes **only its own database** (ADR 0002).
- The only service-to-service traffic so far is the **JWKS fetch** (dotted lines): the gateway and the services download auth-service's public keys once and cache them. Verifying a token needs no call to auth-service.
- One Postgres container hosts all databases to save local resources. The databases are still separate. Production would run one instance per service. `postgres-init` runs an idempotent `init.sql` on every `make up`, so a database added in a later week also appears on an existing volume.

### 1.2 Target layout (end of Week 3, planned)

```mermaid
flowchart TB
    CL["Clients"] --> GW["api-gateway :8080<br/>routing · JWT check (JWKS)<br/>rate limit"]

    GW --> AUTH["auth-service"]
    GW --> JS["job-service"]
    GW --> CS["candidate-service"]
    GW --> AS["application-service"]

    GW -.->|"fetch + cache JWKS"| AUTH
    AUTH --> ADB[("auth DB<br/>Postgres")]
    JS --> JDB[("jobs DB<br/>Postgres")]
    CS --> CDB[("candidates DB<br/>Postgres")]
    AS --> APDB[("applications DB<br/>Postgres")]
    CS --> BLOB[["Blob storage<br/>local → S3/MinIO"]]

    AS -->|"sync REST: job open?"| JS
    AS -->|"sync REST: candidate profile"| CS

    JS -->|"start workflow"| TMP["Temporal"]
    TMP --> PW["publishing worker"]
    PW --> REDIS[("Redis<br/>cache · Asynq")]

    JS -->|"job.published / job.updated"| K{{"Kafka + Schema Registry"}}
    AS -->|"application.*"| K
    K --> NW["notification worker"]
    K --> AW["analytics worker"]
    AW --> MDB[("MongoDB<br/>analytics read models")]

    subgraph obs["Observability"]
        OTEL["OpenTelemetry"] --> JAE["Jaeger"]
        PROM["Prometheus"] --> GRAF["Grafana"]
    end
```

Every service keeps its own database. Data from other services arrives only through REST calls or events, never by querying another service's tables.

Planned additions:

- ✅ **api-gateway** (Week 2, built): see §1.1 and §6.1.
- ✅ **auth-service** (Week 2, built): see §1.1, §3 and §4.3.
- **application-service** (Week 2): candidate applications, duplicate and eligibility rules, application tracking. It needs data from both services above. It will get that data through APIs or events, never through their databases.
- **publishing worker** (Week 2): Temporal worker that runs the job publishing workflow.
- **notification and analytics workers** (Week 3): Kafka consumers.

## 2. Inside a service

```
HTTP request
   │
   ▼
middleware: RequestID → Logger → Recovery
   │
   ▼
route policy (pkg/auth): RequireUser(role) | OptionalUser
          verify JWT (RS256, iss, aud, exp, kind) with cached JWKS,
          check role (403), store claims in the context
   │
   ▼
handler   (Gin) parse path/query, bind + validate JSON DTO,
          build Actor{ID, Role} from the claims, map to service input
   │
   ▼
service   authorization (ownership, visibility), business rules,
          state machine, cross-field validation,
          opens a DB transaction, writes the change + audit row together
   │
   ▼
repository (GORM) SQL, optimistic locking, preloads, error mapping
   │
   ▼
PostgreSQL
```

Rules:

- `handler` never touches GORM. `repository` never knows about HTTP.
- `service` depends on the `repository.Repository` **interface**. Unit tests swap in an in-memory fake.
- Errors move up as `pkg/apperr.Error{Kind}`. Only `pkg/httpx` maps a `Kind` to an HTTP status. The same errors can later be reused by Temporal activities and Kafka consumers.
- `internal/` packages cannot be imported from outside their service, so the compiler enforces the service boundary.
- Identity comes **only** from the verified token. Headers such as `X-User-ID` are never trusted, and request bodies cannot set the owner (`recruiter_id`, `user_id`).
- Role checks (coarse) sit in the route policy. Ownership checks (fine-grained) sit in the service, inside the same transaction as the write, because they need the data.

## 3. Data model

### smarthire_auth

```mermaid
erDiagram
    users ||--o{ refresh_tokens : "sessions"
    users {
        uuid id PK "JWT sub"
        varchar email "unique lower(email)"
        varchar password_hash "bcrypt"
        varchar full_name
        varchar role "recruiter|candidate"
        timestamptz last_login_at
    }
    refresh_tokens {
        uuid id PK
        uuid user_id FK
        uuid family_id "all tokens of one login"
        char token_hash "SHA-256, unique"
        timestamptz expires_at
        timestamptz revoked_at "rotation, logout, reuse"
        uuid replaced_by "next token after rotation"
    }
```

Raw refresh tokens are never stored, only their hash. Service clients (for client credentials) come from the `SERVICE_CLIENTS` config, not from a table.

### smarthire_jobs

```mermaid
erDiagram
    jobs ||--o{ job_requirements : has
    jobs ||--o{ hiring_stages : "pipeline of"
    jobs {
        uuid id PK
        uuid recruiter_id "owner = token sub of creator"
        varchar title
        text description
        varchar status "draft|published|closed|archived"
        int version "optimistic lock"
        timestamptz published_at
        timestamptz deleted_at "soft delete"
    }
    job_requirements {
        uuid id PK
        uuid job_id FK
        varchar type "skill|qualification|experience|other"
        varchar value
        bool is_mandatory
    }
    hiring_stages {
        uuid id PK
        uuid job_id FK
        varchar name
        varchar stage_type "screening|assessment|interview|offer"
        int position "unique per job, 1..n"
    }
    audit_logs {
        uuid id PK
        varchar entity_type
        uuid entity_id
        varchar action
        varchar actor_id "token sub"
        jsonb changes
        varchar request_id
    }
```

### smarthire_candidates

```mermaid
erDiagram
    candidates ||--o{ candidate_skills : has
    candidates ||--o{ work_experiences : has
    candidates ||--o{ educations : has
    candidates ||--o{ resumes : uploaded
    candidates {
        uuid id PK
        uuid user_id "owning account; unique where not deleted"
        varchar email "unique lower(email) where not deleted"
        varchar full_name
        int years_experience
        int version
        timestamptz deleted_at
    }
    candidate_skills {
        uuid id PK
        uuid candidate_id FK
        varchar name "unique per candidate, case-insensitive"
        varchar level
        int years
    }
    work_experiences {
        uuid id PK
        uuid candidate_id FK
        date start_date
        date end_date "null = current"
    }
    educations {
        uuid id PK
        uuid candidate_id FK
        int start_year
        int end_year
    }
    resumes {
        uuid id PK
        uuid candidate_id FK
        varchar storage_key "path in blob store"
        bigint size_bytes
    }
```

The database enforces the invariants that matter: CHECK constraints (enums, ranges, date order), UNIQUE constraints (email, stage position, skill name) and foreign keys with `ON DELETE CASCADE`. Application validation gives friendly messages. The database is the last line of defence when concurrent requests race.

## 4. Key flows

### 4.1 Create and publish a job

```mermaid
sequenceDiagram
    participant R as Recruiter
    participant H as handler
    participant S as service
    participant DB as Postgres
    Note over R,H: via the gateway; RequireUser(recruiter) has verified the token
    R->>H: POST /jobs
    H->>S: CreateJob(actor, input)
    S->>S: owner = actor.ID (token sub)
    S->>DB: BEGIN; INSERT jobs, requirements, stages; INSERT audit_logs; COMMIT
    H-->>R: 201 {status: draft, version: 1}
    R->>H: PUT /jobs/:id/stages
    S->>DB: BEGIN; DELETE+INSERT stages; version++ ; audit; COMMIT
    R->>H: POST /jobs/:id/publish
    S->>DB: SELECT job + children
    S->>S: requireOwner(actor, job)? else 403
    S->>S: CanTransition(draft→published)? PublishProblems() empty?
    S->>DB: UPDATE jobs SET status='published', version=version+1<br/>WHERE id=? AND status='draft' AND version=?
    alt 1 row updated
        S->>DB: INSERT audit_logs; COMMIT
        H-->>R: 200 published
    else 0 rows (someone changed it)
        S->>DB: ROLLBACK
        H-->>R: 409 CONFLICT
    end
```

**Week 2 change:** `publish` sets `processing` and starts a Temporal workflow. The workflow runs these activities in parallel: validate, index, refresh cache, init analytics. Then it sets `published`. If any step fails, the job never reaches `published`, so partial failures cannot corrupt state (PRD §2).

### 4.2 Upload a resume

1. Check that the candidate exists (404 otherwise) and that the caller owns the profile (403 otherwise).
2. Read the first 512 bytes and detect the MIME type from the file bytes (`http.DetectContentType`). Accept only PDF and DOCX (DOCX is detected as ZIP).
3. Stream the file to blob storage through `LimitReader(5 MiB + 1)`, using a temp file and an atomic rename.
4. If the file is over 5 MiB, delete the blob and return 400.
5. In one DB transaction, insert the `resumes` row and an audit row.
6. If the DB step fails, delete the blob. This compensating action means no row ever points to a missing file.

### 4.3 Login, refresh and reuse detection

```mermaid
sequenceDiagram
    participant C as Client
    participant G as api-gateway
    participant A as auth-service
    participant DB as smarthire_auth
    C->>G: POST /api/v1/auth/login (public, rate-limited)
    G->>A: forward
    A->>DB: SELECT user; bcrypt compare (dummy compare if no user)
    A->>DB: INSERT refresh_tokens (new family_id, hash only)
    A-->>C: access_token (RS256, 15 min) + refresh_token (7 days)
    Note over C: later, access token expired
    C->>G: POST /api/v1/auth/refresh {refresh_token}
    G->>A: forward
    A->>DB: BEGIN; SELECT … WHERE token_hash=? FOR UPDATE
    alt token active
        A->>DB: INSERT new token (same family); old.revoked_at, replaced_by; COMMIT
        A-->>C: new pair
    else token already rotated (copied/stolen)
        A->>DB: UPDATE refresh_tokens SET revoked_at WHERE family_id=?; COMMIT
        A-->>C: 401, whole session revoked
    else expired or logged out
        A-->>C: 401
    end
```

### 4.4 An authenticated request end to end

1. **Gateway:** reject non-canonical paths → pick upstream by prefix → delete client-sent `X-User-*` → per-IP rate limit → if the route is not public, verify the JWT with the cached JWKS (401 otherwise) → proxy with `X-Forwarded-For` (real client IP only) and `X-Request-ID`.
2. **Service route policy:** verifies the same JWT again (defense in depth) and checks the role (403).
3. **Service layer:** checks ownership or visibility, then runs the use case. The audit row's `actor_id` is the token subject.

## 5. Consistency and concurrency

| Concern | Mechanism |
|---------|-----------|
| Lost updates (two recruiters edit the same job) | `version` column. `UPDATE … WHERE version = ?`. A mismatch returns 409. |
| Double publish / publish racing an edit | Conditional transition `WHERE status = 'draft' AND version = ?`. Child edits bump `version`. |
| Duplicate candidate emails under concurrent sign-up | Partial unique index on `lower(email)`. No check-then-insert race. |
| Audit trail drifting from data | Audit row is written in the **same transaction** as the change. |
| Two refreshes with the same token at once | `SELECT … FOR UPDATE` on the token row: the second waits, then sees a rotated token and is treated as reuse. |
| Reuse-detection revocation lost on rollback | The transaction returns success after revoking the family; the 401 is reported after commit. |
| Two profiles for one account | Partial unique index on `candidates.user_id`. |
| Ownership checked against stale data | `requireOwner` runs inside the write transaction, on the row being changed. |
| Half-written uploads | Temp file plus `rename`, which is atomic on POSIX. |
| Slow or hung clients | `ReadHeaderTimeout`, read and write timeouts on `http.Server`. Request body size cap. |
| Deploy / restart | `signal.NotifyContext` plus `Server.Shutdown`: stop accepting new requests, drain in-flight requests, close the DB pool. |

## 6. Cross-cutting

- **Request ID:** `X-Request-ID` is accepted or generated, echoed in the response, written to every log line and audit row. Week 3 adds OpenTelemetry trace context next to it.
- **Logging:** `log/slog` JSON, one line per request (method, route, status, latency, request_id).
- **Health:** `/healthz` reports whether the process is alive (used by the Docker healthcheck). `/readyz` reports whether the DB is reachable (for a load balancer).
- **Config:** env vars only (12-factor). Defaults are set for local dev.

### 6.1 Authentication and authorization

Full decision: ADR 0005.

| Layer | Checks |
|-------|--------|
| api-gateway | canonical path; route exists; strips `X-User-*`; per-IP rate limit (strict on `/api/v1/auth/*`); valid user access token unless the route is public |
| service route policy (`pkg/auth`) | token valid again; role (`RequireUser(recruiter)`, `RequireUser(candidate)`); `OptionalUser` for public reads |
| service layer | ownership and visibility |

Public routes (no token): `POST /auth/register|login|refresh|logout`, `GET /jobs`, `GET /jobs/:id`.

| Who | Jobs | Candidate profiles |
|-----|------|--------------------|
| anonymous | read published | none |
| candidate | read published | create one (linked to the account), read and change own, upload resumes |
| recruiter | create; change, publish, delete and audit **own**; read published + own drafts | read any, search, download resumes; never change |

Tokens: access JWT RS256, 15 min, `kind=user`, `aud=smarthire-api`; refresh token opaque, 7 days, rotated; service tokens `kind=service`, `aud=<service>`, `scope`, 5 min. The verifier pins the algorithm to RS256, so `alg: none` and HS256-with-public-key tokens are rejected.

## 7. Assumptions and tradeoffs

- **Self sign-up as recruiter.** Anyone can register with `role: recruiter`. Production would create recruiter accounts by admin invite.
- **Access tokens can't be revoked early.** Logout kills the refresh token; the access token stays valid up to 15 min. A Redis `jti` denylist would close that gap.
- **In-memory rate limits.** Each gateway replica counts separately. A shared limit needs Redis. Behind Docker Desktop all local clients share one IP, so they share one bucket; Compose sets looser local limits.
- **Dev signing key.** auth-service generates a key on first start into a volume. Production must load the key from a secrets manager with `JWT_GENERATE_KEY=false`, and every replica must use the same key.
- **Week 1 profiles have no owner.** Rows created before migration `0002` have `user_id = NULL`: recruiters can read them, nobody can edit them.
- **Offset pagination.** Simple, but slow on deep pages and can skip or duplicate rows while data changes. Cursor (keyset) pagination on `(created_at, id)` is the upgrade path.
- **`ILIKE` search.** Fine for small data. Large data needs `pg_trgm` GIN indexes or a search engine (the PRD's "search index updates" step in Week 2).
- **Replace-all child endpoints (PUT).** Simple and idempotent. The cost is churn of child IDs. Per-item endpoints can be added if the UI needs them.
- **Single Go module for both services.** Faster to build and share code. The downside is that services cannot pin different dependency versions. See ADR 0001.
- **Local-volume resume storage.** It does not work if the candidate-service runs more than one replica. Swap `storage.BlobStore` for S3/MinIO before scaling out.

## 8. Service-to-service communication (plan)

So far the only cross-service call is the JWKS fetch (§1.1). From Week 2 step 6, the application flow needs to know whether the job is published and what its requirements are (job-service), and the candidate's profile and skills (candidate-service).

| Style | Use for | Safeguards |
|-------|---------|------------|
| Sync REST (internal client in `pkg/`) | reads that must be current, e.g. "is the job still open?" | timeout from the incoming request `context`, retries with backoff for GET only, `X-Request-ID` forwarded, circuit breaker |
| Kafka events (Week 3) | anything that can lag: analytics, notifications, cache, search index | idempotent consumers, Schema Registry for contracts |
| Temporal activities (Week 2) | multi-step flows such as publishing and the application pipeline | automatic retries, durable state |

Internal calls go to `/internal/v1/*` routes, which the gateway never exposes. The caller attaches a service JWT from the client-credentials flow (`sub=svc:<name>`, `aud`, `scope`), and the target checks it with `pkg/auth`'s `RequireService` policy. Not every container on the network can call internal endpoints. Details: ADR 0005.
