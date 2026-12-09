# Source installation after the repository move

## Go module path

The module and executable build identity now use
`github.com/wingstack-dev/xwing`. When pointed at the new checkout, an older
binary reports an unknown comparison with the reason “source is not a xwing
checkout”. `xwing update --check` exits 2. `xwing version` exits 0 and reports
the source check as `unavailable` in JSON.

An older `xwing update` can still build and install from the new checkout.
Its linker flags target the old package path, so the native build identity
stamp is missing. After installation, the older updater reports “installed
artifact belongs to another command” in its JSON or pretty receipt and exits 0
if installation and output succeed. Rebuild once from the new checkout with
the steps below.

1. Obtain a checkout of the new repository.
2. From its root, run `go run ./cmd/build --install` once. Set `GOBIN` to
   the directory containing your current executable if you use a custom install
   directory.
3. If you keep the checkout outside `~/code/xwing`, point `XWING_SOURCE_DIR`
   at its new location.
4. Run `xwing version` to confirm the version on your PATH. Future updates use
   the new checkout and build identity.

Your existing Xwing state and environments stay in place.
