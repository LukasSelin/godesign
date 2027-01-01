#!/usr/bin/env bash
# SessionStart hook: in a module that keeps its specs in design/ or in the store
# outside the repository, say once when the godesign command the other hooks run
# is missing, rather than letting every check skip without a word. Quiet
# everywhere else.
set -u

root="${CLAUDE_PROJECT_DIR:-$PWD}"
# The store's directory for a module is its module path with each / escaped.
# This works it out itself, since there may be no godesign to ask.
module="$(sed -n 's/^module[[:space:]]*"\{0,1\}\([^"[:space:]]*\).*/\1/p' "$root/go.mod" 2>/dev/null | head -n1 | sed 's,/,%2F,g')"
[ -d "$root/design" ] || { [ -n "$module" ] && [ -d "${GODESIGN_STORE:-$HOME/.godesign}/$module" ]; } || exit 0
command -v godesign >/dev/null 2>&1 && exit 0
# godesign's own repository builds it from the working tree instead.
grep -qs '^module github.com/LukasSelin/godesign[[:space:]]*$' "$root/go.mod" && exit 0

printf '%s\n' '{"systemMessage": "godesign plugin: the godesign command is not on PATH, so its checks are skipped. Install it with: go install github.com/LukasSelin/godesign/cmd/godesign@latest"}'
