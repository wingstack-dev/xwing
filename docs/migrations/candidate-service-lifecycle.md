# Candidate service lifecycle

## Serve lifecycle

**Before:** Candidate Sparkwing launchers accepted `dashboard start`, `dashboard status` and `dashboard kill`.

**After:** Use `serve start`, `serve status`, `serve stop`, `serve restart` and `serve logs`. The retired command group and kill verb are removed. Start preserves a running service and its effective options; restart replaces it explicitly. Plain prints the state word. Stopped status exits 1 and uncertain ownership or failed readiness exits 2.

**Steps:**

1. Reinstall the candidate with `xwing tool install --session <environment> --repo sparkwing` so its launcher selects a manager with the new service contract.
2. Update scripts to use `serve stop`; use `serve restart` when options or the running process must change.
3. Use `serve logs --limit 40` for a finite tail or `--limit 0 --follow` for new records only.

**Gotchas:** Candidate ownership guards still precede numeric Unix process-group signals. A check-to-signal reuse race remains; the change does not replace those guards with race-free group handles or drop descendant cleanup. Artifact comparison is unknown when the running executable cannot be read independently of its install path. Read `xwing docs pinned-tools` for runtime boundaries and log limits.
