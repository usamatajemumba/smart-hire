#!/usr/bin/env bash
# Claude Code Stop hook: if the HTTP layer changed but the Postman collection
# did not, block the end of the turn and ask Claude to update it (CLAUDE.md).
# Only uncommitted changes are checked.
input=$(cat)

# Already blocked once this turn: let Claude stop (avoids an endless loop).
echo "$input" | grep -q '"stop_hook_active": *true' && exit 0

cd "${CLAUDE_PROJECT_DIR:-.}" || exit 0
git rev-parse --is-inside-work-tree >/dev/null 2>&1 || exit 0

api=$(git status --porcelain -- ':(glob)services/*/internal/handler/**' ':(glob)services/api-gateway/**' ':(glob)pkg/auth/**' | wc -l)
pm=$(git status --porcelain -- api/postman tools/postman | wc -l)

if [ "$api" -gt 0 ] && [ "$pm" -eq 0 ]; then
  cat <<'JSON'
{"decision":"block","reason":"HTTP handlers, gateway or pkg/auth changed but the Postman collection did not. Update tools/postman/gen_postman.py, run `make postman` and `make postman-test` (stack up), or state why the API did not change."}
JSON
fi
exit 0
