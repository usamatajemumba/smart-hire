# SmartHire data model (ERD)

Three databases, one per service. Each table below lists every column and what it does in the user flows. "Flow N" refers to the Postman flow folders (see the README section "Postman collection"). Service layout and flows: [architecture.md](architecture.md).

## 1. How the databases relate

There are no foreign keys across databases: each service owns its data ([ADR 0002](adr/0002-database-per-service.md)). Rows in other services point to an account by copying its `users.id`, which every service reads from the token's `sub` claim.

```mermaid
erDiagram
    USERS ||--o{ REFRESH_TOKENS : "FK: sessions"
    USERS ||..o{ JOBS : "recruiter_id = sub (no FK, other DB)"
    USERS ||..o| CANDIDATES : "user_id = sub (no FK, other DB)"
    USERS ||..o{ JOB_AUDIT_LOGS : "actor_id = sub"
    USERS ||..o{ CANDIDATE_AUDIT_LOGS : "actor_id = sub"
    JOBS ||--o{ JOB_REQUIREMENTS : "FK"
    JOBS ||--o{ HIRING_STAGES : "FK"
    JOBS ||..o{ JOB_AUDIT_LOGS : "entity_id"
    CANDIDATES ||--o{ CANDIDATE_SKILLS : "FK"
    CANDIDATES ||--o{ WORK_EXPERIENCES : "FK"
    CANDIDATES ||--o{ EDUCATIONS : "FK"
    CANDIDATES ||--o{ RESUMES : "FK"
    CANDIDATES ||..o{ CANDIDATE_AUDIT_LOGS : "entity_id"
```

Solid lines are real foreign keys (`ON DELETE CASCADE`). Dotted lines are logical links the services keep themselves.

Conventions used in every table:

- `id` is a UUIDv7 made by the application. UUIDv7 is time-ordered, so new rows land at the end of the index.
- `created_at` / `updated_at` are set by GORM. `deleted_at` (where present) is a soft delete: the row stays for audit, every query filters it out.
- `version` is the optimistic lock. A writer sends the version it read; a mismatch returns 409 (Flow 2, Flow 5).

## 2. smarthire_auth (auth-service)

```mermaid
erDiagram
    users ||--o{ refresh_tokens : "has sessions"
    users {
        uuid id PK "UUIDv7, becomes JWT sub"
        varchar email UK "lower-cased, unique lower(email)"
        varchar password_hash "bcrypt"
        varchar full_name
        varchar role "recruiter | candidate"
        timestamptz last_login_at "nullable"
        timestamptz created_at
        timestamptz updated_at
    }
    refresh_tokens {
        uuid id PK
        uuid user_id FK "users.id, cascade"
        uuid family_id "one per login"
        char token_hash UK "hex SHA-256"
        timestamptz expires_at "now + 7 days"
        timestamptz revoked_at "nullable"
        uuid replaced_by "nullable, next token"
        varchar user_agent
        varchar ip
        timestamptz created_at
    }
```

**users**: one row per account. Created by `POST /auth/register`.

| Column | Type | Rules | What it does in the flows |
|--------|------|-------|---------------------------|
| `id` | uuid | PK | Becomes the `sub` claim of every access token. Other services copy it as `jobs.recruiter_id`, `candidates.user_id` and `audit_logs.actor_id`. |
| `email` | varchar(254) | stored lower-cased; unique on `lower(email)` | Login name. Registering `ADA@...` after `ada@...` returns 409 (Flow 8). |
| `password_hash` | varchar(100) | bcrypt, cost 12 | Compared at login. Never returned by the API (Flow 0 checks this). Passwords over 72 bytes are rejected, because bcrypt ignores the rest. |
| `full_name` | varchar(150) | required | Returned with the user by login and `GET /auth/me`. Not in the token. |
| `role` | varchar(20) | `recruiter` or `candidate` | Copied into the token's `role` claim. Route policies use it: candidates cannot create jobs (403), recruiters cannot create profiles (403) (Flow 7). |
| `last_login_at` | timestamptz | nullable | Set on every successful login. For support and future "inactive account" reports. |
| `created_at`, `updated_at` | timestamptz | | Bookkeeping. |

**refresh_tokens**: one row per refresh token ever issued. Drives the session lifecycle (Flow 6).

| Column | Type | Rules | What it does in the flows |
|--------|------|-------|---------------------------|
| `id` | uuid | PK | Referenced by `replaced_by` of the previous token. |
| `user_id` | uuid | FK `users.id`, cascade | Whose session it is. Refresh issues a new access token for this user. |
| `family_id` | uuid | indexed where not revoked | Shared by all tokens of one login. On reuse of an old token, every token with this `family_id` is revoked ("theft detected", Flow 6). |
| `token_hash` | char(64) | unique | SHA-256 of the raw token. `POST /auth/refresh` and `/logout` look up the row by hash. A DB leak gives no usable tokens. |
| `expires_at` | timestamptz | login + 7 days | After this, refresh returns 401 and the user logs in again. |
| `revoked_at` | timestamptz | nullable | Set on rotation (refresh), logout, or reuse detection. A revoked token presented again is treated as reuse (if rotated) or rejected (if logged out). |
| `replaced_by` | uuid | nullable | The token this one was rotated into. Distinguishes "rotated" (reuse = theft) from "logged out". |
| `user_agent`, `ip` | varchar | from the login request | Which device and address the session belongs to. For a future "active sessions" page and incident review. |
| `created_at` | timestamptz | | When the token was issued. |

Service clients (`POST /oauth/token`, Flow 9) are not in the database. They come from the `SERVICE_CLIENTS` env var.

## 3. smarthire_jobs (job-service)

```mermaid
erDiagram
    jobs ||--o{ job_requirements : "has"
    jobs ||--o{ hiring_stages : "pipeline of"
    jobs ||..o{ audit_logs : "history (entity_id)"
    jobs {
        uuid id PK "UUIDv7"
        uuid recruiter_id "owner = token sub"
        varchar title
        text description
        varchar department
        varchar location
        varchar employment_type "full_time | part_time | contract | internship | temporary"
        varchar work_mode "onsite | remote | hybrid"
        int experience_min "nullable"
        int experience_max "nullable, >= min"
        bigint salary_min "nullable"
        bigint salary_max "nullable, >= min"
        char currency "ISO 4217, nullable"
        varchar status "draft | published | closed | archived"
        int version "optimistic lock"
        timestamptz published_at "nullable"
        timestamptz closed_at "nullable"
        timestamptz created_at
        timestamptz updated_at
        timestamptz deleted_at "soft delete"
    }
    job_requirements {
        uuid id PK
        uuid job_id FK "jobs.id, cascade"
        varchar type "skill | qualification | experience | other"
        varchar value
        bool is_mandatory "default true"
        timestamptz created_at
    }
    hiring_stages {
        uuid id PK
        uuid job_id FK "jobs.id, cascade"
        varchar name "unique per job"
        varchar stage_type "screening | assessment | interview | offer"
        int position "1..n, unique per job"
        timestamptz created_at
    }
    audit_logs {
        uuid id PK
        varchar entity_type "job"
        uuid entity_id "jobs.id"
        varchar action "job.created, job.published, ..."
        varchar actor_id "token sub"
        jsonb changes
        varchar request_id "X-Request-ID"
        timestamptz created_at
    }
```

**jobs**: one row per job posting. Created by `POST /jobs` (Flow 1, Flow 5).

| Column | Type | Rules | What it does in the flows |
|--------|------|-------|---------------------------|
| `id` | uuid | PK | The `:id` in every `/jobs/:id` route. |
| `recruiter_id` | uuid | indexed | Owner, taken from the token `sub` (never from the body). Only the owner can edit, publish, close, archive, delete or read the audit trail; others get 403. Drafts are visible only to the owner; others get 404 (Flow 7). |
| `title` | varchar(200) | required to publish | Shown in listings. Searched by `?q=` (`ILIKE`). |
| `description` | text | at least 30 characters to publish | Job details. Also searched by `?q=`. |
| `department` | varchar(100) | optional | Display and future filtering. |
| `location` | varchar(150) | required to publish unless `work_mode = remote`; indexed on `lower(location)` | Filter `?location=` (Flow 1, Flow 4). |
| `employment_type` | varchar(20) | enum | Display and future filtering. Invalid value returns 400 (Flow 8). |
| `work_mode` | varchar(10) | enum | `remote` jobs may skip `location`. |
| `experience_min`, `experience_max` | int | ≥ 0, max ≥ min | Years wanted. Week 2: eligibility check against `candidates.years_experience`. |
| `salary_min`, `salary_max` | bigint | ≥ 0, max ≥ min | Pay range in whole currency units. |
| `currency` | char(3) | required to publish when a salary is set | e.g. `PKR`. |
| `status` | varchar(20) | state machine: draft → published → closed → archived; draft → archived | Drives visibility and allowed actions. Anonymous users and candidates only see `published` (Flow 4). A published job cannot be deleted (422) and an archived job cannot be published again (422) (Flow 5). Week 2 adds `processing` for the Temporal publish workflow. |
| `version` | int | starts at 1; every change bumps it, including stage and requirement edits | Stale `PATCH` returns 409 (Flow 5). Publish is `UPDATE … WHERE status='draft' AND version=?`, so it cannot race an edit. |
| `published_at` | timestamptz | set on publish | Shows when the job went live. Week 3 analytics: time to publish. |
| `closed_at` | timestamptz | set on close | When the job stopped accepting candidates. |
| `created_at`, `updated_at` | timestamptz | | Listing order (newest first). |
| `deleted_at` | timestamptz | soft delete | `DELETE /jobs/:id` sets it; the job then returns 404 (Flow 5). |

**job_requirements**: what a candidate needs. Replaced as a whole by `PUT /jobs/:id/requirements`.

| Column | Type | Rules | What it does in the flows |
|--------|------|-------|---------------------------|
| `id` | uuid | PK | New ids on every replace. |
| `job_id` | uuid | FK, cascade | Parent job. |
| `type` | varchar(20) | enum | Groups requirements in the UI. `skill` rows will be matched against `candidate_skills.name` in Week 2. |
| `value` | varchar(255) | unique per (job, type, value) | e.g. `Go`, `BS Computer Science`. |
| `is_mandatory` | bool | default true | Week 2 eligibility: missing a mandatory skill blocks or flags an application. |
| `created_at` | timestamptz | | |

A job needs at least one requirement to publish (Flow 1).

**hiring_stages**: the pipeline an application will move through. Replaced as a whole by `PUT /jobs/:id/stages`.

| Column | Type | Rules | What it does in the flows |
|--------|------|-------|---------------------------|
| `id` | uuid | PK | Week 2: applications will point at their current stage. |
| `job_id` | uuid | FK, cascade | Parent job. |
| `name` | varchar(100) | unique per job | e.g. `Coding Test`. |
| `stage_type` | varchar(20) | enum | What kind of step it is; drives future notifications and scheduling. |
| `position` | int | ≥ 1, unique per job | Order in the pipeline. |
| `created_at` | timestamptz | | |

A job needs at least one stage to publish; publishing without stages returns 422 with the list of problems (Flow 1).

**audit_logs**: append-only history, written in the same transaction as the change. Read with `GET /jobs/:id/audit` (owner only, Flow 1).

| Column | Type | Rules | What it does in the flows |
|--------|------|-------|---------------------------|
| `id` | uuid | PK | |
| `entity_type` | varchar(50) | `job` | Which kind of row changed. |
| `entity_id` | uuid | indexed with `created_at` | The job id. |
| `action` | varchar(50) | | `job.created`, `job.updated`, `job.requirements_replaced`, `job.stages_replaced`, `job.published`, `job.closed`, `job.archived`, `job.deleted`. |
| `actor_id` | varchar(100) | token `sub` | Who did it. Flow 1 checks it equals the recruiter's id. |
| `changes` | jsonb | | What changed (e.g. new status, `closed_at`). |
| `request_id` | varchar(100) | `X-Request-ID` | Links the row to the gateway and service log lines (`make logs`). |
| `created_at` | timestamptz | | When. Newest first. |

## 4. smarthire_candidates (candidate-service)

```mermaid
erDiagram
    candidates ||--o{ candidate_skills : "has"
    candidates ||--o{ work_experiences : "has"
    candidates ||--o{ educations : "has"
    candidates ||--o{ resumes : "uploaded"
    candidates ||..o{ audit_logs : "history (entity_id)"
    candidates {
        uuid id PK "UUIDv7"
        uuid user_id UK "owner = token sub, nullable"
        varchar email UK "unique lower(email) where not deleted"
        varchar full_name
        varchar phone
        varchar location
        varchar headline
        text summary
        int years_experience "0..60"
        int version "optimistic lock"
        timestamptz created_at
        timestamptz updated_at
        timestamptz deleted_at "soft delete"
    }
    candidate_skills {
        uuid id PK
        uuid candidate_id FK "cascade"
        varchar name "unique per candidate, case-insensitive"
        varchar level "beginner | intermediate | advanced | expert"
        int years "0..60"
        timestamptz created_at
    }
    work_experiences {
        uuid id PK
        uuid candidate_id FK "cascade"
        varchar company
        varchar title
        date start_date
        date end_date "null = current job"
        text description
        timestamptz created_at
    }
    educations {
        uuid id PK
        uuid candidate_id FK "cascade"
        varchar institution
        varchar degree
        varchar field_of_study
        int start_year
        int end_year "nullable, >= start_year"
        timestamptz created_at
    }
    resumes {
        uuid id PK
        uuid candidate_id FK "cascade"
        varchar file_name
        varchar content_type "application/pdf | DOCX"
        bigint size_bytes "> 0, <= 5 MiB"
        varchar storage_key "path in blob store"
        timestamptz uploaded_at
    }
    audit_logs {
        uuid id PK
        varchar entity_type "candidate"
        uuid entity_id "candidates.id"
        varchar action "candidate.registered, ..."
        varchar actor_id "token sub"
        jsonb changes
        varchar request_id "X-Request-ID"
        timestamptz created_at
    }
```

**candidates**: one profile per candidate account. Created by `POST /candidates` (Flow 2).

| Column | Type | Rules | What it does in the flows |
|--------|------|-------|---------------------------|
| `id` | uuid | PK | The `:id` in every `/candidates/:id` route. |
| `user_id` | uuid | nullable; unique where not deleted (migration 0002) | Owner, from the token `sub`. Only the owner can change the profile or upload a resume; recruiters can read but get 403 on edits (Flow 3). A second profile for the same account returns 409 (Flow 2). Week 1 rows have `NULL`: readable, not editable. |
| `email` | varchar(254) | unique on `lower(email)` among non-deleted rows | Contact email. Searched by `?q=`. After a soft delete the email can be used again. |
| `full_name` | varchar(150) | required | Shown to recruiters. Searched by `?q=`. |
| `phone` | varchar(30) | optional | Contact. |
| `location` | varchar(150) | indexed on `lower(location)` | Recruiter filter `?location=` (Flow 3). |
| `headline` | varchar(200) | optional | One-line pitch in search results. Searched by `?q=`. |
| `summary` | text | optional | Longer bio on the profile page. |
| `years_experience` | int | 0–60 | Week 2 eligibility: compared with `jobs.experience_min`. |
| `version` | int | bumps on every change, including section replaces | Stale `PATCH` returns 409 (Flow 2). |
| `created_at`, `updated_at` | timestamptz | | |
| `deleted_at` | timestamptz | soft delete | `DELETE /candidates/:id` sets it; the profile returns 404 and drops out of search (Flow 3). |

**candidate_skills**: replaced as a whole by `PUT /candidates/:id/skills`.

| Column | Type | Rules | What it does in the flows |
|--------|------|-------|---------------------------|
| `id` | uuid | PK | |
| `candidate_id` | uuid | FK, cascade | Parent profile. |
| `name` | varchar(100) | unique per candidate on `lower(name)`; indexed on `lower(name)` | Recruiter search `?skill=go` (Flow 3). Week 2: matched against `job_requirements` of type `skill`. |
| `level` | varchar(20) | enum, default `intermediate` | Self-assessed level. |
| `years` | int | 0–60 | Years with this skill. |
| `created_at` | timestamptz | | |

**work_experiences**: replaced as a whole by `PUT /candidates/:id/experiences`.

| Column | Type | Rules | What it does in the flows |
|--------|------|-------|---------------------------|
| `id` | uuid | PK | |
| `candidate_id` | uuid | FK, cascade | Parent profile. |
| `company`, `title` | varchar(150) | required | Employer and role. |
| `start_date` | date | required | |
| `end_date` | date | nullable; ≥ `start_date` | `NULL` means the current job. |
| `description` | text | optional | What the candidate did. |
| `created_at` | timestamptz | | |

**educations**: replaced as a whole by `PUT /candidates/:id/educations`.

| Column | Type | Rules | What it does in the flows |
|--------|------|-------|---------------------------|
| `id` | uuid | PK | |
| `candidate_id` | uuid | FK, cascade | Parent profile. |
| `institution`, `degree` | varchar(150) | required | e.g. `NUST`, `BS`. Week 2: can be matched against `qualification` requirements. |
| `field_of_study` | varchar(150) | optional | e.g. `Computer Science`. |
| `start_year` | int | required | |
| `end_year` | int | nullable; ≥ `start_year` | `NULL` means still studying. |
| `created_at` | timestamptz | | |

**resumes**: file metadata only; the bytes live in blob storage. Every upload is kept; the newest row is the current resume.

| Column | Type | Rules | What it does in the flows |
|--------|------|-------|---------------------------|
| `id` | uuid | PK | |
| `candidate_id` | uuid | FK, cascade; indexed with `uploaded_at DESC` | Parent profile. `GET /candidates/:id/resume` returns the newest row's file (Flow 3). |
| `file_name` | varchar(255) | | Original name, sent back in `Content-Disposition` on download. |
| `content_type` | varchar(100) | detected from the file bytes, not the extension | PDF or DOCX only. A text file renamed to `.pdf` returns 400 (Flow 2). Sent back as `Content-Type` on download. |
| `size_bytes` | bigint | > 0; upload capped at 5 MiB | Larger files return 400. |
| `storage_key` | varchar(500) | | Where the file is in the blob store (`/data/resumes` volume today, S3/MinIO later). |
| `uploaded_at` | timestamptz | | Picks the current resume. |

**audit_logs**: same shape and rules as in `smarthire_jobs`. `entity_type` is `candidate`. Actions: `candidate.registered`, `candidate.updated`, `candidate.skills_replaced`, `candidate.experiences_replaced`, `candidate.educations_replaced`, `candidate.resume_uploaded`, `candidate.deleted`.

## 5. Where the database enforces the rules

The database enforces the invariants that matter: CHECK constraints (enums, ranges, date order), UNIQUE constraints (email, stage position, skill name, one profile per account) and foreign keys with `ON DELETE CASCADE`. Application validation gives friendly messages. The database is the last line of defence when concurrent requests race.
