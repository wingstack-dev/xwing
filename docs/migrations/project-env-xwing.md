# Project environment ownership moves to Xwing

`bitwing config env` is removed. Use `xwing config env init|list|inspect|link|adopt|exec|shell|audit`. No alias or forwarding shim remains.

Keep existing `~/.config/<project>/.env-local` and profile override files. Install the matching Xwing build before sourcing a migrated loader. Review `xwing config env init --path /absolute/checkout --profiles local,prod --dry-run`, then use `--force` to replace an old generated loader. Track `.xwing-env.yaml` and `.env-load`; never track profile files. Existing declarations are preserved. Edit the manifest to change profiles later.

New loading parses literal assignments and gives the ambient environment precedence, including empty values. Legacy shell substitutions must be replaced by literal values. Bash and zsh now use the same resolver. Profile switches clear previously managed exports while retaining manual overrides. Read `xwing docs project-config` for the complete contract.

`xwing config env audit` is read-only. Its source and fingerprints remain `config-perms`. Existing scheduled callers must record its complete report through the Bitwing finding/run API outside Xwing. Record failed walks as could-not-run, never as an empty successful report. This cut does not alter or clear existing findings.
