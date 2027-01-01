#!/usr/bin/env bash
# Claude Code Stop hook: before the agent finishes a turn that changed Go code,
# compare the code with the plan for the change using "godesign conform", and hand
# anything it finds back to the agent - once. Every finding reported is recorded
# for the session, so none is repeated and the hook cannot keep the agent going
# round in a loop.
#
# The base is where this branch left the default branch, so a plan and code
# committed partway through a branch still count. Set GODESIGN_DESIGN_BASE to compare
# with another commit.
set -u

input="$(cat)"
here="$(cd "$(dirname "$0")" && pwd)"
root="${CLAUDE_PROJECT_DIR:-$PWD}"

# A module opts in to these checks by keeping its specs in design/, or in the
# store outside the repository, whose directory for it this finds.
specs="$(cd "$root" && bash "$here/godesign.sh" spec dir 2>/dev/null)"
[ -d "$root/design" ] || [ -d "$specs" ] || exit 0

base="${GODESIGN_DESIGN_BASE:-}"
if [ -z "$base" ]; then
	for ref in origin/HEAD origin/main origin/master main master; do
		base="$(git -C "$root" merge-base HEAD "$ref" 2>/dev/null)" && [ -n "$base" ] && break
		base=""
	done
fi
[ -n "$base" ] || base=HEAD
if ! git -C "$root" rev-parse --verify --quiet "$base^{commit}" >/dev/null 2>&1; then
	echo "conform-check: $base is not a commit; skipping" >&2
	exit 0
fi

session="$(printf '%s' "$input" | tr -d '\r\n' |
	sed -n 's/.*"session_id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | tr -cd 'A-Za-z0-9._-')"
state="${TMPDIR:-/tmp}/godesign-conform"
mkdir -p "$state"
seen="$state/${session:-nosession}.seen"
last="$state/${session:-nosession}.tree"

# Tests and .claude/ are not part of what gocode describes.
code=('*.go' 'go.mod' ':(exclude)*_test.go' ':(exclude).claude')
fingerprint() {
	git -C "$root" diff "$base" -- "$@"
	git -C "$root" ls-files -z --others --exclude-standard -- "$@" |
		while IFS= read -r -d '' f; do
			printf '%s\n' "$f"
			cat "$root/$f"
		done
}
# A turn that only wrote a plan has nothing to compare yet.
if [ "$(fingerprint "${code[@]}" | git hash-object --stdin)" = e69de29bb2d1d6434b8b29ae775ad8c2e48c5391 ]; then
	exit 0
fi
# Leave at once when this code and these plans were checked already.
# Which stored plans count depends on the branch.
sum="$({
	fingerprint "${code[@]}" design
	git -C "$root" branch --show-current
	[ -d "$specs" ] && cat "$specs"/*
} 2>/dev/null | git hash-object --stdin)"
if [ -f "$last" ] && [ "$(cat "$last")" = "$sum" ]; then
	exit 0
fi

# From the module root and with no -base unless one was asked for, so that the
# report names the plans and the base the way a person would. The flag is not
# kept in an array: macOS has bash 3.2, where expanding an empty one is an error
# under set -u.
report="$(cd "$root" && bash "$here/godesign.sh" conform ${GODESIGN_DESIGN_BASE:+-base "$GODESIGN_DESIGN_BASE"} -fail-on warning -seen "$seen" 2>&1)"
status=$?
if [ "$status" -gt 1 ]; then
	echo "conform-check: skipping: $(printf '%s' "$report" | head -n 3)" >&2
	exit 0
fi
printf '%s\n' "$sum" >"$last"
[ "$status" -eq 0 ] && exit 0

# Exit status 2 keeps the agent working, with this as its next instruction.
cat >&2 <<EOF
Before you finish: godesign conform compared the code with the plan for this
change, and the two differ.

$report

For each finding, change the code to match the plan. If the plan turned out to
be wrong, change it instead, in design/ or in the store (save_plan, or godesign
spec save), and tell the user what changed and why: do not edit a plan just to
silence a finding. A stored plan for a change that was given up can be retired.
If you stopped partway on purpose, tell the user what is left. These findings
will not be repeated in this session.
EOF
exit 2
