# SmartHire: notes for Claude Code

Go microservices for a recruitment platform (learning build). Start with README.md,
docs/architecture.md and docs/adr/.

## Commands
- `make up` / `make down`: full stack in Docker (gateway :8080, auth :8083, jobs :8081, candidates :8082)
- `make test`: unit tests with -race. `make lint`: go vet + gofmt.
- `make postman`: regenerate the Postman collection. `make postman-test`: run it against the stack.

## API changes keep the Postman collection in sync
Any change to routes, request/response DTOs, auth rules or status codes in
`services/*/internal/handler`, `services/api-gateway` or `pkg/auth` must update the
Postman collection in the same change:
1. Edit `tools/postman/gen_postman.py` (the source of truth). Never hand-edit `api/postman/*.json`.
2. Run `make postman`, then `make postman-test` with the stack up: 0 failures.
3. Keep `api/*.http` and the README "Postman collection" section in sync.

The collection is organised **by user flow**, not by entity. Add new endpoints to the
flow that uses them, or add a new flow folder.

A Stop hook (`.claude/hooks/postman-check.sh`) blocks finishing a turn when handler
code changed but the collection did not.

## Conventions
- Layers: handler (HTTP only) -> service (rules, auth checks, transactions, audit) -> repository (GORM).
- Identity comes only from the verified JWT (`pkg/auth`), never from headers or request bodies.
- Errors: return `pkg/apperr` kinds from services; only `pkg/httpx` maps them to HTTP.
- Schema changes are new numbered SQL migrations; never edit an applied one.
- Commit or push only when asked.
