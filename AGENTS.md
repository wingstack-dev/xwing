# Agent guidance

This repository is public. Every commit is publication, so commit nothing private: no credentials, personal data, internal host names or working notes.

- Read [DELIVERY.md](DELIVERY.md) for build, test, and gate commands.
- Read [VERSIONING.md](VERSIONING.md) before changing commands, flags, covered
  environment variables, or documented state paths.
- Use the README for setup and the CLI's help and embedded docs for behavior.
  Update the affected help, docs, and tests when behavior changes.
- Exercise stateful commands with a temporary home or an isolated candidate.
  Keep your regular Xwing state and repositories outside test fixtures.

`CLAUDE.md` imports this file.
