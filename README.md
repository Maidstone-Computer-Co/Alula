# Alula

[![CI](https://github.com/Maidstone-Computer-Co/alula/actions/workflows/ci.yml/badge.svg)](https://github.com/Maidstone-Computer-Co/alula/actions/workflows/ci.yml)

**Alula** is a small, provider-independent delivery status CLI. Completed CI
evidence is stored as JSON in Git notes, while deployment intent is represented
by Git refs. CI systems and deployment controllers remain executors and live
views rather than the durable system of record.

The binary is named `git-alula`, so Git exposes it as `git alula`.

## Install

Requires Go 1.26+.

```sh
go install github.com/Maidstone-Computer-Co/alula/cmd/git-alula@latest
```

Or build from a clone of this repo:

```sh
git clone https://github.com/Maidstone-Computer-Co/alula.git
cd alula
make build   # outputs bin/git-alula
```

## Quick start

```sh
git alula init

git alula publish \
  --status passed \
  --provider github-actions \
  --run-id 12345 \
  --job lint=passed \
  --job unit-tests=passed \
  --artifact oci://registry.example/app@sha256:deadbeef

git alula status HEAD
git alula promote HEAD staging
git alula env
git alula watch HEAD
```

Use `--push origin` with `publish` or `promote` to send the relevant ref to a
remote. The remote must permit writes to `refs/notes/alula-ci` and
`refs/alula/environments/*`.

## CI JSON format

`git alula publish --file result.json --push origin` accepts:

```json
{
  "status": "passed",
  "provider": "buildkite",
  "run_id": "981273",
  "jobs": [
    {"name": "unit-tests", "status": "passed", "duration_seconds": 84}
  ],
  "artifacts": ["oci://registry.example/app@sha256:deadbeef"]
}
```

The command binds the result to the resolved commit SHA and supplies the schema
and timestamp. A promotion requires a passing note unless `--force` is given.

## Signing and verification

CI results can be signed with an SSH private key and verified with a trusted public key:

```sh
git alula publish --status passed --sign ~/.ssh/id_ed25519
git alula status --verify --public-key-file ~/.ssh/id_ed25519.pub HEAD
```

Signing uses a detached signature over a canonical serialization of the result
(excluding the signature field itself). Verification checks that the trusted
public key's fingerprint matches the key ID in the note, then verifies the
signature. The key ID is a truncated SHA-256 of the public key.

## MVP boundaries

- `watch` polls local Git refs. CI can fetch notes in another process, or rerun
  `git fetch origin refs/notes/alula-ci:refs/notes/alula-ci` periodically.
- Environment refs record intent; an Argo CD adapter is not included yet.
- Notes are overwritten per commit. A pipeline should use one final aggregation
  job to publish its completed result.
- Perch owns `refs/notes/perch-promotions` for promotion rationale; Alula
  manages only CI notes (`refs/notes/alula-ci`) and environment refs
  (`refs/alula/environments/*`).

## Releases

Every push to `main` that passes CI runs
[semantic-release](https://semantic-release.gitbook.io), which picks the next
version from the commit messages, updates `CHANGELOG.md`, and publishes a tag
and GitHub release:

| Commit message | Release |
| --- | --- |
| `fix: ...` or `perf: ...` | patch |
| `feat: ...` | minor |
| `feat!: ...`, or any type with a `BREAKING CHANGE: ...` footer | major |

Other types, such as `docs:` and `chore:`, don't trigger a release.

## Name
Alula - the small tuft of feathers on the leading edge of a bird's wing that acts like a slat, preventing stall during slow, precise flight; it's the part that lets a bird keep control right when it matters, which is a decent metaphor for a CI/evidence gate deciding whether something's cleared to fly. More whimsical alternative: Pinion - the flight feather that actually provides lift/thrust, i.e. the working part of the wing.
