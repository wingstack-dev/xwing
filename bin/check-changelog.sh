#!/usr/bin/env bash
# Fail when a commit touches a covered stability surface without adding an entry
# under CHANGELOG.md's [Unreleased] section. See VERSIONING.md for the policy.
#
# Comparison base (first that resolves): BASE_REF, origin/main, main, HEAD~1.

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

base="${BASE_REF:-}"
if [[ -z "$base" ]]; then
  if git rev-parse --verify --quiet origin/main >/dev/null; then
    base="origin/main"
  elif git rev-parse --verify --quiet main >/dev/null; then
    base="main"
  elif git rev-parse --verify --quiet HEAD~1 >/dev/null; then
    base="HEAD~1"
  else
    echo "check-changelog: no comparison base; skipping"
    exit 0
  fi
fi

# Untracked files are unioned in too: a whole new covered file is invisible to
# every git diff until it is added.
changed=()
while IFS= read -r -d '' f; do
  changed+=("$f")
done < <(
  {
    git diff --name-only -z "$base"...HEAD
    git diff --name-only -z HEAD
    git diff --name-only -z --cached
    git ls-files --others --exclude-standard -z
  } | sort -zu
)

is_covered() {
  case "$1" in
    *_test.go)            return 1 ;;
    cmd/xwing/*)       return 0 ;;
    internal/env/*)    return 0 ;;
  esac
  return 1
}

covered_changes=()
changelog_touched=false
if (( ${#changed[@]} > 0 )); then
  for f in "${changed[@]}"; do
    [[ -z "$f" ]] && continue
    if [[ "$f" == "CHANGELOG.md" ]]; then
      changelog_touched=true
      continue
    fi
    if is_covered "$f"; then
      covered_changes+=("$f")
    fi
  done
fi

if [[ ${#covered_changes[@]} -eq 0 ]]; then
  exit 0
fi

if [[ "$changelog_touched" == "true" ]]; then
  # [Unreleased] must have gained a non-blank line, not merely been touched.
  added=$(
    {
      git diff "$base"...HEAD -- CHANGELOG.md
      git diff HEAD -- CHANGELOG.md
      git diff --cached -- CHANGELOG.md
    } | awk '
      /^@@/ { in_hunk=1; next }
      in_hunk && /^\+[^+]/ { print substr($0, 2) }
    ' | grep -v '^[[:space:]]*$' || true
  )
  if [[ -n "$added" ]]; then
    exit 0
  fi
fi

echo "check-changelog: CHANGELOG.md [Unreleased] entry required" >&2
echo "" >&2
echo "Covered surfaces changed (see VERSIONING.md):" >&2
for f in "${covered_changes[@]}"; do
  echo "  $f" >&2
done
echo "" >&2
echo "Add an entry under ## [Unreleased] in CHANGELOG.md, then re-run." >&2
exit 1
