"""Generate the SmartHire Postman collection and environment.

This script is the source of truth for api/postman/*.json. Do not hand-edit
the JSON: change this file, then run `make postman` and `make postman-test`.

Usage: python3 tools/postman/gen_postman.py api/postman
"""
import json
import os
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

SAVE_JOB_VERSION = save("job_version", "version")
SAVE_CAND_VERSION = save("candidate_version", "version")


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
        for num in ("job_version", "candidate_version"):  # numbers, not strings
            raw = raw.replace('"{{%s}}"' % num, "{{%s}}" % num)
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
A = "/api/v1/auth"

# ---------- 0. Health ----------

health = {
    "name": "0. Health",
    "auth": NOAUTH,
    "item": [
        req("Gateway healthz", "GET", "/healthz", events=[tests(status(200))]),
        req("Gateway readyz (JWKS loaded)", "GET", "/readyz", events=[tests(status(200))]),
    ],
}

# ---------- 1. Auth ----------

auth = {
    "name": "1. Auth (sign-up, login, tokens)",
    "description": "Creates a recruiter and a candidate account (new emails each run) and saves their access tokens "
                   "into recruiter_token / candidate_token. Run this folder first.",
    "auth": NOAUTH,
    "item": [
        req("Register recruiter", "POST", A + "/register",
            body={"email": "{{recruiter_email}}", "password": "{{password}}", "full_name": "Alice Recruiter", "role": "recruiter"},
            events=[prereq('pm.collectionVariables.set("recruiter_email", `alice+${Date.now()}@example.com`);'),
                    tests(status(201),
                          'pm.test("password hash never returned", () => pm.expect(pm.response.json()).to.not.have.property("password_hash"));')]),
        req("Register candidate", "POST", A + "/register",
            body={"email": "{{candidate_email}}", "password": "{{password}}", "full_name": "Ada Lovelace", "role": "candidate"},
            events=[prereq('pm.collectionVariables.set("candidate_email", `ada+${Date.now()}@example.com`);'),
                    tests(status(201))]),
        req("Register same email (upper case) -> 409", "POST", A + "/register",
            body={"email": "{{candidate_email_upper}}", "password": "{{password}}", "full_name": "Someone Else", "role": "candidate"},
            events=[prereq('pm.collectionVariables.set("candidate_email_upper", pm.collectionVariables.get("candidate_email").toUpperCase());'),
                    tests(status(409))]),
        req("Login with wrong password -> 401", "POST", A + "/login",
            body={"email": "{{recruiter_email}}", "password": "wrong-password"},
            desc="Same message as for an unknown email, so nobody can probe which emails exist.",
            events=[tests(status(401))]),
        req("Login recruiter", "POST", A + "/login",
            body={"email": "{{recruiter_email}}", "password": "{{password}}"},
            events=[tests(status(200),
                          save("recruiter_token", "access_token"),
                          save("recruiter_refresh_token", "refresh_token"),
                          save("recruiter_id", "user.id"),
                          'pm.test("15 min access token", () => pm.expect(pm.response.json().expires_in).to.eql(900));')]),
        req("Login candidate", "POST", A + "/login",
            body={"email": "{{candidate_email}}", "password": "{{password}}"},
            events=[tests(status(200),
                          save("candidate_token", "access_token"),
                          save("candidate_refresh_token", "refresh_token"))]),
        req("Who am I (recruiter)", "GET", A + "/me", auth=AS_RECRUITER,
            events=[tests(status(200),
                          'pm.test("role is recruiter", () => pm.expect(pm.response.json().role).to.eql("recruiter"));')]),
        req("Who am I without token -> 401", "GET", A + "/me", events=[tests(status(401))]),
        req("Refresh recruiter session (rotation)", "POST", A + "/refresh",
            body={"refresh_token": "{{recruiter_refresh_token}}"},
            desc="Returns a new pair. The old refresh token is now used up.",
            events=[prereq('pm.collectionVariables.set("old_refresh_token", pm.collectionVariables.get("recruiter_refresh_token"));'),
                    tests(status(200),
                          save("recruiter_token", "access_token"),
                          save("recruiter_refresh_token", "refresh_token"))]),
        req("Reuse old refresh token -> 401 (session revoked)", "POST", A + "/refresh",
            body={"refresh_token": "{{old_refresh_token}}"},
            desc="Reusing a rotated token looks like theft, so the whole session (token family) is revoked.",
            events=[tests(status(401))]),
        req("Newest refresh token is revoked too -> 401", "POST", A + "/refresh",
            body={"refresh_token": "{{recruiter_refresh_token}}"},
            desc="The recruiter's ACCESS token still works until it expires (15 min), so the next folders still run.",
            events=[tests(status(401))]),
        req("Logout candidate session", "POST", A + "/logout",
            body={"refresh_token": "{{candidate_refresh_token}}"}, events=[tests(status(204))]),
        req("Refresh after logout -> 401", "POST", A + "/refresh",
            body={"refresh_token": "{{candidate_refresh_token}}"}, events=[tests(status(401))]),
    ],
}

# ---------- 2. Jobs ----------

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

jobs = {
    "name": "2. Job flow (recruiter)",
    "description": "Requests run as the recruiter (folder auth: recruiter_token) unless the name says otherwise.",
    "auth": AS_RECRUITER,
    "item": [
        req("Create job without token -> 401", "POST", "/api/v1/jobs", body=job_body, auth=NOAUTH,
            desc="Rejected by the gateway before it reaches job-service.", events=[tests(status(401))]),
        req("Create job as candidate -> 403", "POST", "/api/v1/jobs", body=job_body, auth=AS_CANDIDATE,
            desc="Valid token, wrong role.", events=[tests(status(403))]),
        req("Create draft job", "POST", "/api/v1/jobs", body=job_body, events=[tests(
            status(201),
            "const j = pm.response.json();",
            'pm.test("status is draft", () => pm.expect(j.status).to.eql("draft"));',
            'pm.test("owner is the caller", () => pm.expect(j.recruiter_id).to.eql(pm.collectionVariables.get("recruiter_id")));',
            save("job_id", "id"),
            SAVE_JOB_VERSION,
        )]),
        req("Get draft anonymously -> 404", "GET", JOB, auth=NOAUTH,
            desc="Drafts are visible to their owner only.", events=[tests(status(404))]),
        req("Publish without stages -> 422", "POST", JOB + "/publish",
            desc="Publish rules fail: no hiring stages yet.",
            events=[tests(status(422),
                          'pm.test("error envelope", () => pm.expect(pm.response.json().error.code).to.be.a("string"));')]),
        req("Set hiring stages", "PUT", JOB + "/stages", body={"stages": [
            {"name": "CV Screening", "stage_type": "screening", "position": 1},
            {"name": "Coding Test", "stage_type": "assessment", "position": 2},
            {"name": "Tech Interview", "stage_type": "interview", "position": 3},
            {"name": "Offer", "stage_type": "offer", "position": 4},
        ]}, events=[tests(status(200), SAVE_JOB_VERSION)]),
        req("Replace requirements", "PUT", JOB + "/requirements", body={"requirements": [
            {"type": "skill", "value": "Go"},
            {"type": "skill", "value": "Kafka", "is_mandatory": False},
            {"type": "experience", "value": "4+ years backend"},
        ]}, events=[tests(status(200), SAVE_JOB_VERSION)]),
        req("Get job", "GET", JOB, events=[tests(status(200), SAVE_JOB_VERSION)]),
        req("Patch job (current version)", "PATCH", JOB,
            body={"version": "{{job_version}}", "title": "Staff Go Engineer"},
            events=[tests(status(200),
                          'pm.test("title updated", () => pm.expect(pm.response.json().title).to.eql("Staff Go Engineer"));',
                          SAVE_JOB_VERSION)]),
        req("Patch job (stale version) -> 409", "PATCH", JOB, body={"version": 1, "title": "Lost update"},
            desc="Optimistic locking: version 1 is old, so the update is rejected.",
            events=[tests(status(409))]),
        req("Publish job", "POST", JOB + "/publish", events=[tests(
            status(200),
            'pm.test("status is published", () => pm.expect(pm.response.json().status).to.eql("published"));',
            SAVE_JOB_VERSION,
        )]),
        req("Browse published jobs anonymously", "GET", "/api/v1/jobs", auth=NOAUTH,
            query=[("q", "go"), ("location", "islamabad"), ("limit", "10"), ("offset", "0")],
            desc="Public route: no token. Anonymous visitors only ever see published jobs.",
            events=[tests(status(200),
                          'pm.test("contains our job", () => pm.expect(pm.response.json().items.map(i => i.id)).to.include(pm.collectionVariables.get("job_id")));',
                          'pm.test("only published", () => pm.response.json().items.forEach(i => pm.expect(i.status).to.eql("published")));')]),
        req("Job audit trail", "GET", JOB + "/audit", events=[tests(
            status(200),
            'pm.test("has audit rows", () => pm.expect(pm.response.json().items.length).to.be.above(0));',
            'pm.test("actor is the recruiter", () => pm.expect(pm.response.json().items[0].actor_id).to.eql(pm.collectionVariables.get("recruiter_id")));')]),
        req("Audit trail as candidate -> 403", "GET", JOB + "/audit", auth=AS_CANDIDATE, events=[tests(status(403))]),
        req("Close job", "POST", JOB + "/close", events=[tests(
            status(200),
            'pm.test("status is closed", () => pm.expect(pm.response.json().status).to.eql("closed"));')]),
        req("Archive job", "POST", JOB + "/archive", events=[tests(
            status(200),
            'pm.test("status is archived", () => pm.expect(pm.response.json().status).to.eql("archived"));')]),
        req("Create job with invalid fields -> 400", "POST", "/api/v1/jobs",
            body={"title": "x", "employment_type": "gig"},
            events=[tests(status(400),
                          'pm.test("per-field details", () => pm.expect(pm.response.json().error.details).to.be.an("object"));')]),
        req("Create throwaway draft", "POST", "/api/v1/jobs", body={**job_body, "title": "Throwaway job"},
            events=[tests(status(201), save("tmp_job_id", "id"))]),
        req("Delete job (soft delete)", "DELETE", "/api/v1/jobs/{{tmp_job_id}}", events=[tests(status(204))]),
        req("Get deleted job -> 404", "GET", "/api/v1/jobs/{{tmp_job_id}}", events=[tests(status(404))]),
    ],
}

# ---------- 3. Candidates ----------

cands = {
    "name": "3. Candidate flow",
    "description": "Requests run as the candidate (folder auth: candidate_token) unless the name says recruiter.",
    "auth": AS_CANDIDATE,
    "item": [
        req("Create profile as recruiter -> 403", "POST", "/api/v1/candidates", auth=AS_RECRUITER,
            body={"email": "{{recruiter_email}}", "full_name": "Alice Recruiter"}, events=[tests(status(403))]),
        req("Create candidate profile", "POST", "/api/v1/candidates", body={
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
        }, events=[tests(status(201),
                         save("candidate_id", "id"),
                         SAVE_CAND_VERSION,
                         'pm.test("linked to the account", () => pm.expect(pm.response.json().user_id).to.be.a("string"));')]),
        req("Second profile for same account -> 409", "POST", "/api/v1/candidates",
            body={"email": "other-{{candidate_email}}", "full_name": "Ada Again"},
            desc="One profile per account (unique index on user_id).", events=[tests(status(409))]),
        req("Set work experience", "PUT", CAND + "/experiences", body={"experiences": [
            {"company": "Acme", "title": "Senior Go Developer", "start_date": "2022-03-01", "end_date": None,
             "description": "Owns the hiring pipeline services."},
            {"company": "Initech", "title": "Backend Developer", "start_date": "2019-07-01", "end_date": "2022-02-28"},
        ]}, events=[tests(status(200), SAVE_CAND_VERSION)]),
        req("Set education", "PUT", CAND + "/educations", body={"educations": [
            {"institution": "NUST", "degree": "BS", "field_of_study": "Computer Science",
             "start_year": 2015, "end_year": 2019},
        ]}, events=[tests(status(200), SAVE_CAND_VERSION)]),
        req("Replace skills", "PUT", CAND + "/skills", body={"skills": [
            {"name": "Go", "level": "expert", "years": 5},
            {"name": "Kafka"},
        ]}, events=[tests(status(200), SAVE_CAND_VERSION)]),
        req("Recruiter edits the profile -> 403", "PUT", CAND + "/skills", auth=AS_RECRUITER,
            body={"skills": [{"name": "Cobol"}]}, desc="Recruiters can read profiles, never change them.",
            events=[tests(status(403))]),
        req("Get candidate (owner)", "GET", CAND, events=[tests(status(200), SAVE_CAND_VERSION)]),
        req("Patch candidate (current version)", "PATCH", CAND,
            body={"version": "{{candidate_version}}", "headline": "Senior Backend Engineer"},
            events=[tests(status(200), SAVE_CAND_VERSION)]),
        req("Patch candidate (stale version) -> 409", "PATCH", CAND, body={"version": 1, "headline": "Lost update"},
            events=[tests(status(409))]),
        req("Upload resume (PDF)", "POST", CAND + "/resume",
            desc="Postman app: if the file shows as missing, set Settings > General > Working directory to the repo root, or pick any PDF/DOCX under 5 MiB.",
            form=[{"key": "file", "type": "file", "src": "api/postman/files/sample-cv.pdf"}],
            events=[tests(status(201),
                          'pm.test("stored as pdf", () => pm.expect(pm.response.json().content_type).to.eql("application/pdf"));')]),
        req("Upload fake PDF (text file) -> 400", "POST", CAND + "/resume",
            desc="Type is detected from the file bytes, not the .pdf extension.",
            form=[{"key": "file", "type": "file", "src": "api/postman/files/fake-cv.pdf"}],
            events=[tests(status(400))]),
        req("Search candidates as candidate -> 403", "GET", "/api/v1/candidates",
            query=[("skill", "go")], events=[tests(status(403))]),
        req("Search candidates (recruiter)", "GET", "/api/v1/candidates", auth=AS_RECRUITER,
            query=[("skill", "go"), ("location", "lahore"), ("q", "backend"), ("limit", "20")],
            events=[tests(status(200),
                          'pm.test("contains our candidate", () => pm.expect(pm.response.json().items.map(i => i.id)).to.include(pm.collectionVariables.get("candidate_id")));')]),
        req("Get candidate (recruiter)", "GET", CAND, auth=AS_RECRUITER, events=[tests(status(200))]),
        req("Download resume (recruiter)", "GET", CAND + "/resume", auth=AS_RECRUITER, events=[tests(
            status(200),
            'pm.test("pdf content type", () => pm.response.to.have.header("Content-Type", "application/pdf"));')]),
        req("Delete candidate (soft delete)", "DELETE", CAND, events=[tests(status(204))]),
        req("Get deleted candidate -> 404", "GET", CAND, events=[tests(status(404))]),
    ],
}

# ---------- 4. Internal ----------

internal = {
    "name": "4. Internal: keys, service tokens, gateway bypass",
    "description": "These requests go straight to the services (auth_service_url, job_service_url), not through the gateway, "
                   "because the gateway never routes /oauth or /.well-known. In production these ports are not reachable "
                   "from outside the cluster.",
    "auth": NOAUTH,
    "item": [
        req("JWKS: public signing keys", "GET", "/.well-known/jwks.json", base="auth_service_url",
            desc="The gateway and services fetch this to verify tokens. Public keys only: safe to share.",
            events=[tests(status(200),
                          'const k = pm.response.json().keys[0];',
                          'pm.test("RS256 signing key", () => { pm.expect(k.alg).to.eql("RS256"); pm.expect(k.kty).to.eql("RSA"); });',
                          'pm.test("kid matches the recruiter token header", () => {',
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
        req("Service token with wrong secret -> 401", "POST", "/oauth/token", base="auth_service_url",
            auth=basic("service_client_id", "wrong_secret"),
            urlencoded=[("grant_type", "client_credentials"), ("audience", "job-service")],
            events=[tests(status(401))]),
        req("Service token for a service it may not call -> 403", "POST", "/oauth/token", base="auth_service_url",
            auth=SVC_CLIENT, urlencoded=[("grant_type", "client_credentials"), ("audience", "auth-service")],
            events=[tests(status(403))]),
        req("Service token used as a user token -> 401", "GET", "/api/v1/candidates", auth=bearer("service_token"),
            desc="Through the gateway: service tokens have kind=service and the wrong audience, so user routes reject them.",
            events=[tests(status(401))]),
        req("Bypass the gateway without a token -> 401", "POST", "/api/v1/jobs", base="job_service_url", body=job_body,
            desc="Straight to job-service on :8081. The service verifies tokens itself (defense in depth).",
            events=[tests(status(401))]),
        req("Bypass the gateway with a forged X-User-ID -> 401", "GET", "/api/v1/jobs/{{job_id}}/audit",
            base="job_service_url",
            desc="Headers prove nothing; only a signed token does.",
            events=[prereq('pm.request.headers.upsert({ key: "X-User-ID", value: pm.collectionVariables.get("recruiter_id") });'),
                    tests(status(401))]),
        req("/oauth/token through the gateway -> 404", "POST", "/oauth/token",
            desc="Internal endpoints are not routed by the gateway.", events=[tests(status(404))]),
    ],
}

# ---------- collection + environment ----------

RUNTIME = ("recruiter_email", "candidate_email", "candidate_email_upper",
           "recruiter_token", "recruiter_refresh_token", "old_refresh_token", "recruiter_id",
           "candidate_token", "candidate_refresh_token",
           "job_id", "job_version", "tmp_job_id", "candidate_id", "candidate_version", "service_token")

collection = {
    "info": {
        "name": "SmartHire",
        "description": (
            "Dev-testing collection. Every request goes through the API gateway (`{{base_url}}`, default http://localhost:8080).\n\n"
            "1. Import this collection and `smarthire-local.postman_environment.json`, then select the environment.\n"
            "2. Start the stack: `make up`.\n"
            "3. Run the collection (Runner) or click through the folders top to bottom. Folder 1 must run first: "
            "it creates a recruiter and a candidate and saves their access tokens.\n\n"
            "Auth: each folder sets bearer auth to `{{recruiter_token}}` or `{{candidate_token}}`; single requests "
            "override it (No Auth, or the other role) to show 401/403 cases. To test by hand with your own account, "
            "log in and paste the access_token into recruiter_token or candidate_token.\n\n"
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
        {"key": "password", "value": "correct-horse", "description": "Password for the accounts folder 1 creates."},
        {"key": "auth_service_url", "value": "http://localhost:8083", "description": "auth-service, direct (folder 4 only)."},
        {"key": "job_service_url", "value": "http://localhost:8081", "description": "job-service, direct (folder 4 only)."},
        {"key": "service_client_id", "value": "application-service", "description": "Client-credentials id (folder 4)."},
        {"key": "service_client_secret", "value": "dev-application-service-secret", "description": "Local dev secret from docker-compose.yml."},
        {"key": "wrong_secret", "value": "not-the-secret", "description": "Used to show a 401."},
    ] + [{"key": k, "value": "", "description": "Set by test scripts at runtime."} for k in RUNTIME],
    "item": [health, auth, jobs, cands, internal],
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
