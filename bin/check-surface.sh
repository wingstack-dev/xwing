#!/usr/bin/env bash
# Fail when xwing's covered surface (the XWING_* environment contract or the
# top-level command list) changes without the checked-in snapshot being
# regenerated and the change recorded in CHANGELOG.md. A STRUCTURAL break — a
# field or command removed/renamed, or a field's type changed — additionally
# requires a `(Breaking)` marker in [Unreleased] and a docs/migrations section.
# See VERSIONING.md for the policy and bin/gen-surface.sh to regenerate.
#
# Comparison base (first that resolves): BASE_REF, origin/main, main, HEAD~1.

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

SNAP=.apisnapshot
FILES=(env.txt cli.txt)

# Freshness is skipped when `go` or cmd/surface is unavailable, as in a
# synthetic test repo.
if command -v go >/dev/null 2>&1 && [[ -d cmd/surface ]]; then
  if [[ ! -d "$SNAP" ]]; then
    echo "check-surface: $SNAP/ is missing; run bash bin/gen-surface.sh and commit it" >&2
    exit 1
  fi
  tmp=$(mktemp -d "${TMPDIR:-/tmp}/xwing-surface.XXXXXX")
  trap 'rm -rf "$tmp"' EXIT
  go run ./cmd/surface "$tmp" >/dev/null
  if ! diff -rq "$SNAP" "$tmp" >/dev/null 2>&1; then
    echo "check-surface: the surface changed but $SNAP/ is stale." >&2
    echo "" >&2
    diff -ru "$SNAP" "$tmp" >&2 || true
    echo "" >&2
    echo "Regenerate and commit it:  bash bin/gen-surface.sh && git add $SNAP" >&2
    exit 1
  fi
fi

base="${BASE_REF:-}"
if [[ -z "$base" ]]; then
  if git rev-parse --verify --quiet origin/main >/dev/null; then
    base="origin/main"
  elif git rev-parse --verify --quiet main >/dev/null; then
    base="main"
  elif git rev-parse --verify --quiet HEAD~1 >/dev/null; then
    base="HEAD~1"
  else
    echo "check-surface: no comparison base; skipping range classification" >&2
    exit 0
  fi
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/xwing-surface-work.XXXXXX")
old=$(mktemp -d "${TMPDIR:-/tmp}/xwing-surface-old.XXXXXX")
trap 'rm -rf "${tmp:-}" "$work" "$old"' EXIT

# keytype normalizes a snapshot into sorted "key<TAB>type" lines. C locale keeps
# the collation matching the generator's byte-order sort so join/comm line up.
keytype() {
  LC_ALL=C awk '
    substr($0,1,1)=="#" || !NF { next }
    { p=index($0,": ");
      if (p>0) print substr($0,1,p-1) "\t" substr($0,p+2);
      else     print $0 "\t" }
  ' "$1" | LC_ALL=C sort
}

surface_changed=false
breaks=""
for f in "${FILES[@]}"; do
  if [[ -f "$SNAP/$f" ]]; then
    cp "$SNAP/$f" "$work/$f"
  else
    : >"$work/$f"
  fi
  git show "$base:$SNAP/$f" >"$old/$f" 2>/dev/null || : >"$old/$f"

  if ! diff -q "$old/$f" "$work/$f" >/dev/null 2>&1; then
    surface_changed=true
  fi

  # Computed over files rather than a two-file awk, so an empty base snapshot
  # cannot be misread as the new one.
  keytype "$old/$f" >"$old/$f.kt"
  keytype "$work/$f" >"$work/$f.kt"
  LC_ALL=C cut -f1 "$old/$f.kt" >"$old/$f.k"
  LC_ALL=C cut -f1 "$work/$f.kt" >"$work/$f.k"

  file_breaks=""
  while IFS= read -r k; do
    [[ -n "$k" ]] && file_breaks+="  removed:      $k"$'\n'
  done < <(LC_ALL=C comm -23 "$old/$f.k" "$work/$f.k")
  while IFS=$'\t' read -r k ov nv; do
    [[ -n "$k" && "$ov" != "$nv" ]] && file_breaks+="  type-changed: $k ($ov -> $nv)"$'\n'
  done < <(LC_ALL=C join -t$'\t' "$old/$f.kt" "$work/$f.kt")

  if [[ -n "$file_breaks" ]]; then
    breaks+="$f:"$'\n'"$file_breaks"
  fi
done

if [[ "$surface_changed" != "true" ]]; then
  exit 0
fi

unreleased() {
  awk '
    /^## / { if (inrel) exit; if (tolower($0) ~ /\[unreleased\]/) { inrel=1; next } }
    inrel { print }
  ' "$1"
}
work_rel=$(unreleased CHANGELOG.md 2>/dev/null || true)
base_rel=$(git show "$base:CHANGELOG.md" 2>/dev/null | awk '
  /^## / { if (inrel) exit; if (tolower($0) ~ /\[unreleased\]/) { inrel=1; next } }
  inrel { print }' || true)
new_bullets=$(comm -13 \
  <(printf '%s\n' "$base_rel" | grep '^- ' | sort -u) \
  <(printf '%s\n' "$work_rel" | grep '^- ' | sort -u) || true)

if [[ -z "$new_bullets" ]]; then
  echo "check-surface: the covered surface changed without a CHANGELOG entry." >&2
  echo "" >&2
  echo "Add a bullet under ## [Unreleased] in CHANGELOG.md describing the change." >&2
  exit 1
fi

if [[ -n "$breaks" ]]; then
  # Only a list item counts as the marker; prose that merely mentions
  # "(Breaking)" must not satisfy the gate.
  has_breaking=false
  if printf '%s\n' "$work_rel" | grep -qE '^[[:space:]]*[-*] .*\(Breaking\)'; then
    has_breaking=true
  fi
  has_migration=false
  for m in docs/migrations/*.md; do
    [[ -e "$m" && "$(basename "$m")" != "README.md" ]] && has_migration=true
  done
  if [[ "$has_breaking" != "true" || "$has_migration" != "true" ]]; then
    echo "check-surface: STRUCTURAL breaking change to the covered surface:" >&2
    echo "" >&2
    printf '%s' "$breaks" >&2
    echo "" >&2
    [[ "$has_breaking" != "true" ]] && echo "  - add a '(Breaking)' marker to the CHANGELOG [Unreleased] entry" >&2
    [[ "$has_migration" != "true" ]] && echo "  - add a docs/migrations/<surface>.md section with before/after + steps" >&2
    echo "" >&2
    echo "See VERSIONING.md. If this was not meant to break, restore the field/command." >&2
    exit 1
  fi
fi

exit 0
