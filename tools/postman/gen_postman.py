"""Generate the SmartHire Postman collection and environment.

This script is the source of truth for api/postman/*.json. Do not hand-edit
the JSON: change this file, then run `make postman` and `make postman-test`.

Usage: python3 tools/postman/gen_postman.py api/postman
"""
import json
import os
import re
import sys

OUT = sys.argv[1] if len(sys.argv) > 1 else "api/postman"


# ---------- builders ----------

def tests(*lines):
    return {"listen": "test", "script": {"type": "text/javascript", "exec": list(lines)}}


def prereq(*lines):
    return {"listen": "prerequest", "script": {"type": "text/javascript", "exec": list(lines)}}


def status(code):
    return f'pm.test("status {code}", () => pm.response.to.have.status({code}));'


def save(var, path):
    return f'pm.collectionVariables.set("{var}", pm.response.json().{path});'


def bearer(var):
    return {"type": "bearer", "bearer": [{"key": "token", "value": "{{" + var + "}}", "type": "string"}]}


def basic(user_var, pass_var):
    return {"type": "basic", "basic": [
        {"key": "username", "value": "{{" + user_var + "}}", "type": "string"},
        {"key": "password", "value": "{{" + pass_var + "}}", "type": "string"},
    ]}


NOAUTH = {"type": "noauth"}
AS_RECRUITER = bearer("recruiter_token")
AS_CANDIDATE = bearer("candidate_token")
SVC_CLIENT = basic("service_client_id", "service_client_secret")

def url(path, query=None, base="base_url"):
    raw = "{{" + base + "}}" + path
    u = {"raw": raw, "host": ["{{" + base + "}}"], "path": [p for p in path.strip("/").split("/") if p]}
    if query:
        u["query"] = [{"key": k, "value": v} for k, v in query]
        u["raw"] += "?" + "&".join(f"{k}={v}" for k, v in query)
    return u


def req(name, method, path, body=None, events=None, query=None, desc=None, form=None, auth=None,
        base="base_url", urlencoded=None):
    r = {"method": method, "header": [], "url": url(path, query, base)}
    if urlencoded is not None:
        r["body"] = {"mode": "urlencoded", "urlencoded": [{"key": k, "value": v, "type": "text"} for k, v in urlencoded]}
    if body is not None:
        r["header"].append({"key": "Content-Type", "value": "application/json"})
        raw = json.dumps(body, indent=2)
        raw = re.sub(r'"(\{\{\w*version\}\})"', r"\1", raw)  # versions are numbers, not strings
        r["body"] = {"mode": "raw", "raw": raw, "options": {"raw": {"language": "json"}}}
    if form is not None:
        r["body"] = {"mode": "formdata", "formdata": form}
    if auth is not None:
        r["auth"] = auth
    if desc:
        r["description"] = desc
    item = {"name": name, "request": r}
    if events:
        item["event"] = events
    return item


JOB = "/api/v1/jobs/{{job_id}}"
CAND = "/api/v1/candidates/{{candidate_id}}"
LJOB = "/api/v1/jobs/{{lifecycle_job_id}}"
AJOB = "/api/v1/jobs/{{acl_job_id}}"
A = "/api/v1/auth"

# ---------- shared request bodies ----------

job_body = {
    "title": "Senior Go Engineer",
    "description": "Build scalable recruitment workflows in Go with Postgres, Kafka and Temporal.",
    "department": "Engineering",
    "location": "Islamabad",
    "employment_type": "full_time",
    "work_mode": "hybrid",
    "experience_min": 4,
    "experience_max": 8,
    "salary_min": 300000,
    "salary_max": 500000,
    "currency": "PKR",
    "requirements": [
        {"type": "skill", "value": "Go"},
        {"type": "skill", "value": "PostgreSQL"},
        {"type": "qualification", "value": "BS Computer Science", "is_mandatory": False},
    ],
}

stages = [
    {"name": "CV Screening", "stage_type": "screening", "position": 1},
    {"name": "Coding Test", "stage_type": "assessment", "position": 2},
    {"name": "Tech Interview", "stage_type": "interview", "position": 3},
    {"name": "Offer", "stage_type": "offer", "position": 4},
]

profile_body = {
    "email": "{{candidate_email}}",
    "full_name": "Ada Lovelace",
    "phone": "+923001234567",
    "location": "Lahore",
    "headline": "Backend Engineer, Go & Postgres",
    "summary": "5 years building distributed systems.",
    "years_experience": 5,
    "skills": [
        {"name": "Go", "level": "advanced", "years": 4},
        {"name": "PostgreSQL", "level": "intermediate", "years": 3},
    ],
}


def register(name, email_var, prefix, full_name, role):
    return req(name, "POST", A + "/register",
               body={"email": "{{" + email_var + "}}", "password": "{{password}}", "full_name": full_name, "role": role},
               events=[prereq(f'pm.collectionVariables.set("{email_var}", `{prefix}+${{Date.now()}}@example.com`);'),
                       tests(status(201),
                             'pm.test("password hash never returned", () => pm.expect(pm.response.json()).to.not.have.property("password_hash"));')])


def login(name, email_var, *saves):
    return req(name, "POST", A + "/login", body={"email": "{{" + email_var + "}}", "password": "{{password}}"},
               events=[tests(status(200), *saves)])


# ---------- Flow 0: setup ----------

flow0 = {
    "name": "Flow 0. Setup: health and accounts (run first)",
    "description": "Checks the stack is up and creates three fresh accounts (two recruiters and a candidate), saving "
                   "their access tokens. Every other flow needs this. Re-run it when tokens expire (15 min) or before "
                   "re-running Flow 2 (one profile per candidate account).",
    "auth": NOAUTH,
    "item": [
        req("Gateway is alive", "GET", "/healthz", events=[tests(status(200))]),
        req("Gateway is ready (signing keys loaded)", "GET", "/readyz", events=[tests(status(200))]),
        register("Register recruiter Alice", "recruiter_email", "alice", "Alice Recruiter", "recruiter"),
        register("Register recruiter Bob (for access-control checks)", "recruiter2_email", "bob", "Bob Recruiter", "recruiter"),
        register("Register candidate Ada", "candidate_email", "ada", "Ada Lovelace", "candidate"),
        login("Login Alice -> recruiter_token", "recruiter_email",
              save("recruiter_token", "access_token"), save("recruiter_id", "user.id"),
              'pm.test("15 min access token", () => pm.expect(pm.response.json().expires_in).to.eql(900));'),
        login("Login Bob -> recruiter2_token", "recruiter2_email", save("recruiter2_token", "access_token")),
        login("Login Ada -> candidate_token", "candidate_email", save("candidate_token", "access_token")),
    ],
}

# ---------- Flow 1: recruiter posts a job ----------

flow1 = {
    "name": "Flow 1. Recruiter posts a job",
    "description": "Alice drafts a job, learns what is missing, completes it and publishes it. Needs: Flow 0.",
    "auth": AS_RECRUITER,
    "item": [
        req("Create draft job", "POST", "/api/v1/jobs", body=job_body, events=[tests(
            status(201),
            "const j = pm.response.json();",
            'pm.test("status is draft", () => pm.expect(j.status).to.eql("draft"));',
            'pm.test("owner is the caller", () => pm.expect(j.recruiter_id).to.eql(pm.collectionVariables.get("recruiter_id")));',
            save("job_id", "id"),
            save("job_version", "version"),
        )]),
        req("Try to publish -> 422 (no hiring stages yet)", "POST", JOB + "/publish",
            desc="Publish rules return every problem at once in error.details.problems.",
            events=[tests(status(422),
                          'pm.test("lists the problems", () => pm.expect(pm.response.json().error.details.problems).to.be.an("array"));')]),
        req("Add hiring stages", "PUT", JOB + "/stages", body={"stages": stages},
            events=[tests(status(200), save("job_version", "version"))]),
        req("Refine requirements", "PUT", JOB + "/requirements", body={"requirements": [
            {"type": "skill", "value": "Go"},
            {"type": "skill", "value": "Kafka", "is_mandatory": False},
            {"type": "experience", "value": "4+ years backend"},
        ]}, events=[tests(status(200), save("job_version", "version"))]),
        req("Review the job", "GET", JOB, events=[tests(status(200), save("job_version", "version"))]),
        req("Publish", "POST", JOB + "/publish", events=[tests(
            status(200),
            'pm.test("status is published", () => pm.expect(pm.response.json().status).to.eql("published"));',
            save("job_version", "version"))]),
        req("Job is now public (anonymous browse)", "GET", "/api/v1/jobs", auth=NOAUTH,
            query=[("q", "go"), ("location", "islamabad"), ("limit", "50")],
            events=[tests(status(200),
                          'pm.test("contains our job", () => pm.expect(pm.response.json().items.map(i => i.id)).to.include(pm.collectionVariables.get("job_id")));')]),
        req("Audit trail shows every step", "GET", JOB + "/audit", events=[tests(
            status(200),
            'pm.test("one row per change", () => pm.expect(pm.response.json().items.length).to.be.at.least(4));',
            'pm.test("actor is Alice", () => pm.expect(pm.response.json().items[0].actor_id).to.eql(pm.collectionVariables.get("recruiter_id")));')]),
    ],
}

# ---------- Flow 2: candidate builds a profile ----------

flow2 = {
    "name": "Flow 2. Candidate builds a profile",
    "description": "Ada creates her profile, fills every section and uploads a resume. Needs: Flow 0 "
                   "(fresh run of Flow 0 before repeating this flow: one profile per account).",
    "auth": AS_CANDIDATE,
    "item": [
        req("Create profile", "POST", "/api/v1/candidates", body=profile_body, events=[tests(
            status(201),
            save("candidate_id", "id"),
            save("candidate_version", "version"),
            'pm.test("linked to Ada\'s account", () => pm.expect(pm.response.json().user_id).to.be.a("string"));')]),
        req("Second profile for the same account -> 409", "POST", "/api/v1/candidates",
            body={"email": "other-{{candidate_email}}", "full_name": "Ada Again"},
            desc="One profile per account (unique index on user_id).", events=[tests(status(409))]),
        req("Add work experience", "PUT", CAND + "/experiences", body={"experiences": [
            {"company": "Acme", "title": "Senior Go Developer", "start_date": "2022-03-01", "end_date": None,
             "description": "Owns the hiring pipeline services."},
            {"company": "Initech", "title": "Backend Developer", "start_date": "2019-07-01", "end_date": "2022-02-28"},
        ]}, events=[tests(status(200), save("candidate_version", "version"))]),
        req("Add education", "PUT", CAND + "/educations", body={"educations": [
            {"institution": "NUST", "degree": "BS", "field_of_study": "Computer Science", "start_year": 2015, "end_year": 2019},
        ]}, events=[tests(status(200), save("candidate_version", "version"))]),
        req("Update skills", "PUT", CAND + "/skills", body={"skills": [
            {"name": "Go", "level": "expert", "years": 5},
            {"name": "Kafka"},
        ]}, events=[tests(status(200), save("candidate_version", "version"))]),
        req("Edit headline (current version)", "PATCH", CAND,
            body={"version": "{{candidate_version}}", "headline": "Senior Backend Engineer"},
            events=[tests(status(200), save("candidate_version", "version"))]),
        req("Edit with a stale version -> 409", "PATCH", CAND, body={"version": 1, "headline": "Lost update"},
            desc="Optimistic locking: another tab already changed the profile.", events=[tests(status(409))]),
        req("Upload resume (PDF)", "POST", CAND + "/resume",
            desc="Postman app: if the file shows as missing, set Settings > General > Working directory to the repo root, or pick any PDF/DOCX under 5 MiB.",
            form=[{"key": "file", "type": "file", "src": "api/postman/files/sample-cv.pdf"}],
            events=[tests(status(201),
                          'pm.test("stored as pdf", () => pm.expect(pm.response.json().content_type).to.eql("application/pdf"));')]),
        req("Upload a fake PDF -> 400", "POST", CAND + "/resume",
            desc="Type is detected from the file bytes, not the .pdf extension.",
            form=[{"key": "file", "type": "file", "src": "api/postman/files/fake-cv.pdf"}],
            events=[tests(status(400))]),
        req("View my complete profile", "GET", CAND, events=[tests(
            status(200),
            'pm.test("resume attached", () => pm.expect(pm.response.json().resume).to.be.an("object"));')]),
    ],
}

# ---------- Flow 3: recruiter finds a candidate ----------

flow3 = {
    "name": "Flow 3. Recruiter finds and reviews a candidate",
    "description": "Alice searches, opens Ada's profile and downloads her resume. At the end Ada deletes her profile "
                   "and it disappears from search. Needs: Flow 0, Flow 2.",
    "auth": AS_RECRUITER,
    "item": [
        req("Search by skill, location and keyword", "GET", "/api/v1/candidates",
            query=[("skill", "go"), ("location", "lahore"), ("q", "backend"), ("limit", "50")],
            events=[tests(status(200),
                          'pm.test("finds Ada", () => pm.expect(pm.response.json().items.map(i => i.id)).to.include(pm.collectionVariables.get("candidate_id")));')]),
        req("Open the profile", "GET", CAND, events=[tests(status(200))]),
        req("Download the resume", "GET", CAND + "/resume", events=[tests(
            status(200),
            'pm.test("pdf content type", () => pm.response.to.have.header("Content-Type", "application/pdf"));')]),
        req("Try to edit the profile -> 403", "PUT", CAND + "/skills", body={"skills": [{"name": "Cobol"}]},
            desc="Recruiters read profiles; only the owner changes them.", events=[tests(status(403))]),
        req("Ada deletes her profile (soft delete)", "DELETE", CAND, auth=AS_CANDIDATE, events=[tests(status(204))]),
        req("Profile is gone -> 404", "GET", CAND, events=[tests(status(404))]),
        req("And no longer in search", "GET", "/api/v1/candidates", query=[("skill", "go"), ("limit", "100")],
            events=[tests(status(200),
                          'pm.test("Ada not listed", () => pm.expect(pm.response.json().items.map(i => i.id)).to.not.include(pm.collectionVariables.get("candidate_id")));')]),
    ],
}

# ---------- Flow 4: candidate browses jobs ----------

flow4 = {
    "name": "Flow 4. Candidate browses jobs",
    "description": "Browsing is public: anonymous visitors and candidates see published jobs only. Applying to a job "
                   "arrives with application-service (Week 2, step 6). Needs: Flow 0, Flow 1.",
    "auth": AS_CANDIDATE,
    "item": [
        req("Browse anonymously", "GET", "/api/v1/jobs", auth=NOAUTH, query=[("limit", "50")],
            events=[tests(status(200),
                          'pm.test("only published", () => pm.response.json().items.forEach(i => pm.expect(i.status).to.eql("published")));')]),
        req("Search as Ada", "GET", "/api/v1/jobs", query=[("q", "go"), ("location", "islamabad"), ("limit", "50")],
            events=[tests(status(200),
                          'pm.test("finds Alice\'s job", () => pm.expect(pm.response.json().items.map(i => i.id)).to.include(pm.collectionVariables.get("job_id")));',
                          'pm.test("only published", () => pm.response.json().items.forEach(i => pm.expect(i.status).to.eql("published")));')]),
        req("Asking for drafts still returns published only", "GET", "/api/v1/jobs", query=[("status", "draft")],
            desc="Visibility comes from the token, not from query parameters.",
            events=[tests(status(200),
                          'pm.test("only published", () => pm.response.json().items.forEach(i => pm.expect(i.status).to.eql("published")));',
                          'pm.test("no drafts leak", () => pm.expect(pm.response.json().total).to.eql(0));')]),
        req("Open job details", "GET", JOB, events=[tests(
            status(200),
            'pm.test("has hiring stages", () => pm.expect(pm.response.json().stages.length).to.be.above(0));')]),
    ],
}

# ---------- Flow 5: job lifecycle ----------

flow5 = {
    "name": "Flow 5. Recruiter manages a job's lifecycle",
    "description": "draft -> published -> closed -> archived, with concurrent edits and deletion rules. "
                   "Uses its own job, so it does not touch Flow 1's. Needs: Flow 0.",
    "auth": AS_RECRUITER,
    "item": [
        req("Create a complete draft (stages inline)", "POST", "/api/v1/jobs",
            body={**job_body, "title": "Platform Engineer", "stages": stages}, events=[tests(
                status(201), save("lifecycle_job_id", "id"), save("lifecycle_job_version", "version"))]),
        req("Edit title (current version)", "PATCH", LJOB,
            body={"version": "{{lifecycle_job_version}}", "title": "Senior Platform Engineer"},
            events=[tests(status(200),
                          'pm.test("title updated", () => pm.expect(pm.response.json().title).to.eql("Senior Platform Engineer"));',
                          save("lifecycle_job_version", "version"))]),
        req("Edit with a stale version -> 409", "PATCH", LJOB, body={"version": 1, "title": "Lost update"},
            desc="Optimistic locking: someone else changed the job since version 1.", events=[tests(status(409))]),
        req("Publish", "POST", LJOB + "/publish", events=[tests(
            status(200), 'pm.test("published", () => pm.expect(pm.response.json().status).to.eql("published"));')]),
        req("Delete while published -> 422", "DELETE", LJOB,
            desc="A published job must be closed first, so candidates never see it vanish mid-application.",
            events=[tests(status(422))]),
        req("Close (stop accepting candidates)", "POST", LJOB + "/close", events=[tests(
            status(200), 'pm.test("closed", () => pm.expect(pm.response.json().status).to.eql("closed"));')]),
        req("Archive", "POST", LJOB + "/archive", events=[tests(
            status(200), 'pm.test("archived", () => pm.expect(pm.response.json().status).to.eql("archived"));')]),
        req("Re-publish an archived job -> 422", "POST", LJOB + "/publish",
            desc="The state machine has no archived -> published transition.", events=[tests(status(422))]),
        req("Create a throwaway draft", "POST", "/api/v1/jobs", body={**job_body, "title": "Throwaway job"},
            events=[tests(status(201), save("tmp_job_id", "id"))]),
        req("Delete the draft (soft delete)", "DELETE", "/api/v1/jobs/{{tmp_job_id}}", events=[tests(status(204))]),
        req("Deleted job -> 404", "GET", "/api/v1/jobs/{{tmp_job_id}}", events=[tests(status(404))]),
    ],
}

# ---------- Flow 6: session lifecycle ----------

flow6 = {
    "name": "Flow 6. Session lifecycle: refresh, theft detection, logout",
    "description": "Uses its own login sessions for Alice, so the tokens saved in Flow 0 keep working. Needs: Flow 0.",
    "auth": NOAUTH,
    "item": [
        login("Log in (new session)", "recruiter_email",
              save("session_access_token", "access_token"), save("session_refresh_token", "refresh_token")),
        req("Who am I", "GET", A + "/me", auth=bearer("session_access_token"), events=[tests(
            status(200), 'pm.test("role is recruiter", () => pm.expect(pm.response.json().role).to.eql("recruiter"));')]),
        req("Who am I without a token -> 401", "GET", A + "/me", events=[tests(status(401))]),
        req("Refresh: get a new pair (rotation)", "POST", A + "/refresh",
            body={"refresh_token": "{{session_refresh_token}}"},
            desc="The old refresh token is used up the moment this succeeds.",
            events=[prereq('pm.collectionVariables.set("old_refresh_token", pm.collectionVariables.get("session_refresh_token"));'),
                    tests(status(200), save("session_access_token", "access_token"),
                          save("session_refresh_token", "refresh_token"))]),
        req("Replay the old refresh token -> 401 (theft detected)", "POST", A + "/refresh",
            body={"refresh_token": "{{old_refresh_token}}"},
            desc="A used token showing up again means it was copied. The whole session is revoked.",
            events=[tests(status(401))]),
        req("Even the newest refresh token is dead now -> 401", "POST", A + "/refresh",
            body={"refresh_token": "{{session_refresh_token}}"}, events=[tests(status(401))]),
        login("Log in again (another session)", "recruiter_email",
              save("session_access_token", "access_token"), save("session_refresh_token", "refresh_token")),
        req("Log out", "POST", A + "/logout", body={"refresh_token": "{{session_refresh_token}}"},
            events=[tests(status(204))]),
        req("Log out again -> 204 (idempotent)", "POST", A + "/logout",
            body={"refresh_token": "{{session_refresh_token}}"}, events=[tests(status(204))]),
        req("Refresh after logout -> 401", "POST", A + "/refresh",
            body={"refresh_token": "{{session_refresh_token}}"}, events=[tests(status(401))]),
        req("Access token still works until it expires", "GET", A + "/me", auth=bearer("session_access_token"),
            desc="Known tradeoff: logout kills the refresh token; the access token lives up to 15 min (ADR 0005).",
            events=[tests(status(200))]),
    ],
}

# ---------- Flow 7: access control ----------

flow7 = {
    "name": "Flow 7. Access control: who may do what",
    "description": "Alice owns a draft; Bob (another recruiter), Ada (a candidate) and anonymous callers try things "
                   "they are not allowed to do. Needs: Flow 0.",
    "auth": AS_RECRUITER,
    "item": [
        req("Alice creates a draft", "POST", "/api/v1/jobs", body={**job_body, "title": "Confidential role"},
            events=[tests(status(201), save("acl_job_id", "id"), save("acl_job_version", "version"))]),
        req("Anonymous creates a job -> 401", "POST", "/api/v1/jobs", body=job_body, auth=NOAUTH,
            desc="Stopped at the gateway.", events=[tests(status(401))]),
        req("Ada (candidate) creates a job -> 403", "POST", "/api/v1/jobs", body=job_body, auth=AS_CANDIDATE,
            desc="Valid token, wrong role.", events=[tests(status(403))]),
        req("Anonymous opens Alice's draft -> 404", "GET", AJOB, auth=NOAUTH,
            desc="Drafts are invisible to everyone but the owner (404, not 403, so they don't leak).",
            events=[tests(status(404))]),
        req("Bob opens Alice's draft -> 404", "GET", AJOB, auth=bearer("recruiter2_token"), events=[tests(status(404))]),
        req("Bob edits Alice's job -> 403", "PATCH", AJOB, auth=bearer("recruiter2_token"),
            body={"version": "{{acl_job_version}}", "title": "Hijacked"}, events=[tests(status(403))]),
        req("Bob publishes Alice's job -> 403", "POST", AJOB + "/publish", auth=bearer("recruiter2_token"),
            events=[tests(status(403))]),
        req("Bob reads Alice's audit trail -> 403", "GET", AJOB + "/audit", auth=bearer("recruiter2_token"),
            events=[tests(status(403))]),
        req("Ada reads the audit trail -> 403", "GET", AJOB + "/audit", auth=AS_CANDIDATE, events=[tests(status(403))]),
        req("Ada searches candidates -> 403", "GET", "/api/v1/candidates", auth=AS_CANDIDATE,
            query=[("skill", "go")], desc="Candidates cannot browse each other's profiles.", events=[tests(status(403))]),
        req("Alice creates a candidate profile -> 403", "POST", "/api/v1/candidates",
            body={"email": "{{recruiter_email}}", "full_name": "Alice Recruiter"},
            desc="Only candidate accounts have profiles.", events=[tests(status(403))]),
        req("Alice still owns and sees her draft", "GET", AJOB, events=[tests(status(200))]),
    ],
}

# ---------- Flow 8: input validation and errors ----------

flow8 = {
    "name": "Flow 8. Bad input and error responses",
    "description": "Every error uses the same envelope {error: {code, message, details, request_id}}. Needs: Flow 0.",
    "auth": NOAUTH,
    "item": [
        req("Register with invalid fields -> 400", "POST", A + "/register",
            body={"email": "not-an-email", "password": "short", "full_name": "X", "role": "admin"},
            events=[tests(status(400),
                          'pm.test("per-field details", () => pm.expect(pm.response.json().error.details.fields).to.be.an("object"));')]),
        req("Register an existing email in upper case -> 409", "POST", A + "/register",
            body={"email": "{{candidate_email_upper}}", "password": "{{password}}", "full_name": "Someone Else", "role": "candidate"},
            events=[prereq('pm.collectionVariables.set("candidate_email_upper", pm.collectionVariables.get("candidate_email").toUpperCase());'),
                    tests(status(409))]),
        req("Log in with a wrong password -> 401", "POST", A + "/login",
            body={"email": "{{recruiter_email}}", "password": "wrong-password"},
            desc="Same message as for an unknown email, so nobody can probe which emails exist.",
            events=[tests(status(401),
                          'pm.test("generic message", () => pm.expect(pm.response.json().error.message).to.eql("invalid email or password"));')]),
        req("Log in with an unknown email -> 401", "POST", A + "/login",
            body={"email": "nobody@example.com", "password": "whatever-123"},
            events=[tests(status(401),
                          'pm.test("generic message", () => pm.expect(pm.response.json().error.message).to.eql("invalid email or password"));')]),
        req("Create a job with invalid fields -> 400", "POST", "/api/v1/jobs", auth=AS_RECRUITER,
            body={"title": "x", "employment_type": "gig"},
            events=[tests(status(400),
                          'pm.test("per-field details", () => pm.expect(pm.response.json().error.details.fields).to.be.an("object"));')]),
        req("Malformed id -> 400", "GET", "/api/v1/jobs/not-a-uuid", events=[tests(status(400))]),
        req("Unknown route -> 404", "GET", "/api/v1/nothing-here", events=[tests(status(404))]),
    ],
}

# ---------- Flow 9: internal side ----------

flow9 = {
    "name": "Flow 9. Internal: signing keys, service tokens, gateway bypass",
    "description": "Goes straight to the services (auth_service_url, job_service_url), because the gateway never routes "
                   "/oauth or /.well-known. In production these ports are not reachable from outside. Needs: Flow 0.",
    "auth": NOAUTH,
    "item": [
        req("Public signing keys (JWKS)", "GET", "/.well-known/jwks.json", base="auth_service_url",
            desc="The gateway and services fetch this to verify tokens. Public keys only: safe to share.",
            events=[tests(status(200),
                          'const k = pm.response.json().keys[0];',
                          'pm.test("RS256 signing key", () => { pm.expect(k.alg).to.eql("RS256"); pm.expect(k.kty).to.eql("RSA"); });',
                          'pm.test("kid matches Alice\'s token header", () => {',
                          '  const header = JSON.parse(atob(pm.collectionVariables.get("recruiter_token").split(".")[0].replace(/-/g, "+").replace(/_/g, "/")));',
                          '  pm.expect(header.kid).to.eql(k.kid);',
                          '});')]),
        req("Service token (client credentials)", "POST", "/oauth/token", base="auth_service_url", auth=SVC_CLIENT,
            urlencoded=[("grant_type", "client_credentials"), ("audience", "job-service"), ("scope", "jobs:read")],
            desc="application-service will call job-service with a token like this (Week 2, step 6).",
            events=[tests(status(200),
                          save("service_token", "access_token"),
                          'pm.test("scope granted", () => pm.expect(pm.response.json().scope).to.eql("jobs:read"));',
                          'pm.test("token responses are not cached", () => pm.response.to.have.header("Cache-Control", "no-store"));')]),
        req("Wrong client secret -> 401", "POST", "/oauth/token", base="auth_service_url",
            auth=basic("service_client_id", "wrong_secret"),
            urlencoded=[("grant_type", "client_credentials"), ("audience", "job-service")], events=[tests(status(401))]),
        req("Audience the client may not call -> 403", "POST", "/oauth/token", base="auth_service_url",
            auth=SVC_CLIENT, urlencoded=[("grant_type", "client_credentials"), ("audience", "auth-service")],
            events=[tests(status(403))]),
        req("Service token on a user route -> 401", "GET", "/api/v1/candidates", auth=bearer("service_token"),
            desc="Service tokens have kind=service and another audience, so user routes reject them.",
            events=[tests(status(401))]),
        req("Bypass the gateway without a token -> 401", "POST", "/api/v1/jobs", base="job_service_url", body=job_body,
            desc="Straight to job-service on :8081. The service verifies tokens itself (defense in depth).",
            events=[tests(status(401))]),
        req("Bypass the gateway with a forged X-User-ID -> 401", "POST", "/api/v1/jobs", base="job_service_url",
            body=job_body, desc="Headers prove nothing; only a signed token does.",
            events=[prereq('pm.request.headers.upsert({ key: "X-User-ID", value: pm.collectionVariables.get("recruiter_id") });'),
                    tests(status(401))]),
        req("/oauth/token through the gateway -> 404", "POST", "/oauth/token",
            desc="Internal endpoints are not routed by the gateway.", events=[tests(status(404))]),
    ],
}

FLOWS = [flow0, flow1, flow2, flow3, flow4, flow5, flow6, flow7, flow8, flow9]


# ---------- collection + environment ----------

RUNTIME = ("recruiter_email", "recruiter2_email", "candidate_email", "candidate_email_upper",
           "recruiter_token", "recruiter_id", "recruiter2_token", "candidate_token",
           "session_access_token", "session_refresh_token", "old_refresh_token",
           "job_id", "job_version", "lifecycle_job_id", "lifecycle_job_version", "tmp_job_id",
           "acl_job_id", "acl_job_version", "candidate_id", "candidate_version", "service_token")

collection = {
    "info": {
        "name": "SmartHire",
        "description": (
            "Dev-testing collection, organised by user flow. Requests go through the API gateway "
            "(`{{base_url}}`, default http://localhost:8080), except Flow 9.\n\n"
            "1. Import this collection and `smarthire-local.postman_environment.json`, then select the environment.\n"
            "2. Start the stack: `make up`.\n"
            "3. Run **Flow 0** first: it creates two recruiters (Alice, Bob) and a candidate (Ada) and saves their tokens. "
            "Re-run it when tokens expire (15 min).\n"
            "4. Run any other flow on its own (each folder says what it needs), or run the whole collection in order.\n\n"
            "Flows: 1 recruiter posts a job, 2 candidate builds a profile, 3 recruiter finds a candidate, "
            "4 candidate browses jobs, 5 job lifecycle, 6 session refresh/logout, 7 access control, "
            "8 bad input, 9 internal (keys, service tokens, gateway bypass).\n\n"
            "Auth: each folder sets bearer auth to the actor of that flow; single requests override it to show "
            "another actor or 401/403 cases. To test by hand with your own account, log in and paste the "
            "access_token into recruiter_token or candidate_token.\n\n"
            "Each request gets a fresh `X-Request-ID`; search for it with `make logs` to follow one request through "
            "the gateway and the service."
        ),
        "schema": "https://schema.getpostman.com/json/collection/v2.1.0/collection.json",
    },
    "auth": NOAUTH,
    "event": [prereq(
        "// Fresh request id on every request: trace it in `make logs` and in audit rows.",
        'pm.request.headers.upsert({ key: "X-Request-ID", value: pm.variables.replaceIn("{{$guid}}") });',
    )],
    "variable": [
        {"key": "base_url", "value": "http://localhost:8080", "description": "API gateway. Overridden by the environment."},
        {"key": "password", "value": "correct-horse", "description": "Password for the accounts Flow 0 creates."},
        {"key": "auth_service_url", "value": "http://localhost:8083", "description": "auth-service, direct (Flow 9 only)."},
        {"key": "job_service_url", "value": "http://localhost:8081", "description": "job-service, direct (Flow 9 only)."},
        {"key": "service_client_id", "value": "application-service", "description": "Client-credentials id (Flow 9)."},
        {"key": "service_client_secret", "value": "dev-application-service-secret", "description": "Local dev secret from docker-compose.yml."},
        {"key": "wrong_secret", "value": "not-the-secret", "description": "Used to show a 401."},
    ] + [{"key": k, "value": "", "description": "Set by test scripts at runtime."} for k in RUNTIME],
    "item": FLOWS,
}

environment = {
    "name": "SmartHire Local",
    "values": [
        {"key": "base_url", "value": "http://localhost:8080", "type": "default", "enabled": True},
        {"key": "password", "value": "correct-horse", "type": "secret", "enabled": True},
        {"key": "auth_service_url", "value": "http://localhost:8083", "type": "default", "enabled": True},
        {"key": "job_service_url", "value": "http://localhost:8081", "type": "default", "enabled": True},
        {"key": "service_client_id", "value": "application-service", "type": "default", "enabled": True},
        {"key": "service_client_secret", "value": "dev-application-service-secret", "type": "secret", "enabled": True},
    ],
    "_postman_variable_scope": "environment",
}

with open(os.path.join(OUT, "smarthire.postman_collection.json"), "w") as f:
    json.dump(collection, f, indent=2)
    f.write("\n")
with open(os.path.join(OUT, "smarthire-local.postman_environment.json"), "w") as f:
    json.dump(environment, f, indent=2)
    f.write("\n")
print("wrote", OUT)
