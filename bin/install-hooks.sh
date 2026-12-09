#!/usr/bin/env bash
# Wire the sparkwing pre-commit gate into the hooks path git actually reads.
#
# A global core.hooksPath makes git ignore .git/hooks entirely, so the hooks
# `sparkwing pipeline hooks install` writes there never fire. Setting a
# repo-local core.hooksPath plus a forwarder per global hook makes both layers
# work for this repo alone.
#
# Idempotent. Works from a linked worktree: hooks and config land in the shared
# .git, so wiring once covers the main checkout and every worktree.

set -euo pipefail

MARKER="Installed by bin/install-hooks.sh"

common="$(git rev-parse --path-format=absolute --git-common-dir)"
hooksdir="$common/hooks"
mkdir -p "$hooksdir"

# Target the main checkout explicitly: sparkwing's installer writes through
# <repo>/.git/hooks, and in a linked worktree .git is a file it cannot traverse.
main_root="$(dirname "$common")"
if command -v sparkwing >/dev/null 2>&1 && [[ -d "$main_root/.sparkwing" ]]; then
  sparkwing pipeline hooks install --repo "$main_root"
else
  echo "install-hooks: sparkwing or $main_root/.sparkwing missing; skipped gate hook install" >&2
fi

git config core.hooksPath "$hooksdir"
echo "core.hooksPath -> $hooksdir"

# Only files this script wrote (identified by MARKER) are ever overwritten; a
# hand-written or sparkwing-managed hook of the same name wins, and the global
# hook stays shadowed.
global="$(git config --global --type=path core.hooksPath 2>/dev/null || true)"
if [[ -n "$global" && -d "$global" ]]; then
  for src in "$global"/*; do
    [[ -f "$src" && -x "$src" ]] || continue
    name="$(basename "$src")"
    dst="$hooksdir/$name"
    if [[ -e "$dst" ]] && ! grep -q "$MARKER" "$dst"; then
      echo "skipped forwarder $name: $dst is not managed by this script; the global $name is shadowed" >&2
      continue
    fi
    cat >"$dst" <<EOF
#!/bin/sh
# $MARKER -- do not edit; re-run \`bash bin/install-hooks.sh\` to refresh.
# Forwards to the same-named hook in the global core.hooksPath, which this
# repo's local core.hooksPath override would otherwise shadow.
global="\$(git config --global --type=path core.hooksPath 2>/dev/null)" || exit 0
hook="\$global/\$(basename "\$0")"
[ -x "\$hook" ] || exit 0
exec "\$hook" "\$@"
EOF
    chmod 0755 "$dst"
    echo "forwarder $name -> $global/$name"
  done
fi
