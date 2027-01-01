#!/usr/bin/env bash
# Claude Code Stop hook: before the agent finishes a turn that changed Go code
# or the invariants themselves, check the code against the module's invariants
# with "godesign invariants", and hand anything it finds back to the agent - once.
# Every finding reported is recorded for the session, so none is repeated and
# the hook cannot keep the agent going round in a loop.
#
# Unlike a plan, the invariants are never retired, so a change to them alone is
# checked too: change the rule first, and see at once what the code says. That
# goes for design/invariants.ofn, which git knows the last version of. Changing
# the stored ones alone is checked by save_invariants, which saves them, or by
# the next change to the code.
#
# The base is where this branch left the default branch, as for conform-check.
# Set GODESIGN_DESIGN_BASE to compare with another commit.
set -u

input="$(cat)"
here="$(cd "$(dirname "$0")" && pwd)"
root="${CLAUDE_PROJECT_DIR:-$PWD}"

# The invariants are in design/, in the store outside the repository, or in
# both. A module with neither has nothing to check.
specs="$(cd "$root" && bash "$here/godesign.sh" spec dir 2>/dev/null)"
stored="$specs/invariants.ofn"
[ -n "$specs" ] && [ -f "$stored" ] || stored=""
[ -f "$root/design/invariants.ofn" ] || [ -n "$stored" ] || exit 0

base="${GODESIGN_DESIGN_BASE:-}"
if [ -z "$base" ]; then
	for ref in origin/HEAD origin/main origin/master main master; do
		base="$(git -C "$root" merge-base HEAD "$ref" 2>/dev/null)" && [ -n "$base" ] && break
		base=""
	done
fi
[ -n "$base" ] || base=HEAD
if ! git -C "$root" rev-parse --verify --quiet "$base^{commit}" >/dev/null 2>&1; then
	echo "invariants-check: $base is not a commit; skipping" >&2
	exit 0
fi

session="$(printf '%s' "$input" | tr -d '\r\n' |
	sed -n 's/.*"session_id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | tr -cd 'A-Za-z0-9._-')"
state="${TMPDIR:-/tmp}/godesign-invariants"
mkdir -p "$state"
seen="$state/${session:-nosession}.seen"
last="$state/${session:-nosession}.tree"

# The code gocode describes, and the invariants. Tests and .claude/ are not
# part of what gocode describes.
paths=('*.go' 'go.mod' 'design/invariants.ofn' ':(exclude)*_test.go' ':(exclude).claude')
fingerprint() {
	git -C "$root" diff "$base" -- "${paths[@]}"
	git -C "$root" ls-files -z --others --exclude-standard -- "${paths[@]}" |
		while IFS= read -r -d '' f; do
			printf '%s\n' "$f"
			cat "$root/$f"
		done
}
# Leave at once when neither changed (git's id for empty content), or when
# these exact changes were checked already against these stored invariants.
sum="$(fingerprint | git hash-object --stdin)"
[ "$sum" = e69de29bb2d1d6434b8b29ae775ad8c2e48c5391 ] && exit 0
[ -n "$stored" ] && sum="$sum $(git hash-object --no-filters "$stored")"
[ -f "$last" ] && [ "$(cat "$last")" = "$sum" ] && exit 0

report="$(cd "$root" && bash "$here/godesign.sh" invariants -fail-on warning -seen "$seen" 2>&1)"
status=$?
if [ "$status" -gt 1 ]; then
	echo "invariants-check: skipping: $(printf '%s' "$report" | head -n 3)" >&2
	exit 0
fi
printf '%s\n' "$sum" >"$last"
[ "$status" -eq 0 ] && exit 0

# Exit status 2 keeps the agent working, with this as its next instruction.
cat >&2 <<EOF
Before you finish: godesign invariants checked the code against the module's
invariants, the rules it keeps on every change, and some do not hold.

$report

For each finding, change the code so the rule holds. If the rule itself is
wrong, change it, in design/invariants.ofn or in the store (save_invariants, or
godesign spec save invariants), and tell the user which rule changed and why:
do not weaken a rule just to silence a finding. These findings will not be
repeated in this session.
EOF
exit 2
