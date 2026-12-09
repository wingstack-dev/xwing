# Candidate process ownership

Candidate execution now uses a protected native owner. Existing artifacts and
runtime data are retained, but older manager launchers must be fenced and their
candidates refreshed. Protected candidate execution initially requires Linux.

## Protected owner and record format

**Before:** Candidate foreground commands, installer hooks and services could
signal a saved numeric process group. A group could disappear and its number
could be reused between inspection and signaling.

**After:** A private Linux owner creates a session and becomes a child subreaper
before spawning. It uses authenticated control and captured process handles for
termination, then reaps children before acknowledging cleanup. Payload identity
and exit status remain distinct from the owner. Candidate record format 2 and
the runtime contract distinguish protected ownership from legacy state.

**Steps:**

1. Update Xwing and run `xwing init`. This fences exact managed global and private
   launchers while preserving their artifacts and runtime data. Inspect any
   reported busy or unverified entries.
2. Run `xwing tool list --session <environment>` to inspect the candidate and its
   runtime paths. Legacy candidates are marked `refresh_required`.
3. Finish active work, then run
   `xwing tool install --session <environment> --repo <repository>`.
   Reinstallation requires evidence that legacy runtime activity has stopped.
   An unverified runtime is retained for operator inspection; deleting its
   records does not establish inactivity.
4. Use the refreshed namespaced launcher. The updated CLI rejects legacy
   execution before runtime preparation or nested launcher activation.

**Gotchas:** Manually copied launchers and direct invocation of retained old
manager binaries still run old software. Edited launchers are not overwritten.
Older Xwing versions reject format 2 records. A killed owner or missing cleanup
acknowledgement is an incomplete result, even if the primary command exited.

Legacy retirement checks exclusive locks, retained leases and the absence of
recorded process groups. Missing ownership metadata permits refresh without
signaling. This does not retrospectively certify cleanup of untracked children
from old software. Actual live, unreadable or malformed ownership evidence
remains a refusal. New protected runs use child reaping as their completion
proof instead of this legacy migration baseline.

## Linux execution support

**Before:** Candidate execution and native installer hooks ran on Linux and
macOS using Unix process-group signaling.

**After:** Protected candidate execution and installer hooks require Linux
process handles and subreaping. This includes invoking an installer for a
build-only candidate. macOS execution refuses before spawning until its native
ownership implementation is available and verified.

**Steps:** Existing artifact inspection, environment management and ordinary
project/stable-store builds remain available. Use Linux for protected candidate
installation and execution. macOS candidate execution must be verified before
adopting it on the laptop.

**Why:** A weaker cancellation path would restore the ownership race. This
change does not introduce a systemd or delegated-cgroup prerequisite and does
not claim a sandbox around shared host files, credentials or network access.
It verifies local child-process cleanup, not work delegated to external daemons
or remote hosts. Use current Xwing for pending-install recovery; old binaries may
not understand a first installation that never published its candidate record.

## Ownership references

- [Linux child subreapers](https://man7.org/linux/man-pages/man2/PR_SET_CHILD_SUBREAPER.2const.html)
- [Child wait and reap semantics](https://man7.org/linux/man-pages/man2/waitpid.2.html)
- [Linux process-handle signals](https://man7.org/linux/man-pages/man2/pidfd_send_signal.2.html)
