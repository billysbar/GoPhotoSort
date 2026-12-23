# Contributing

Issues and pull requests are welcome.

## Build and test

Requirements: Go 1.27.5+ and `exiftool` (the end-to-end tests skip without it).

```bash
go build ./cmd/gophoto
go vet ./...
go test -race ./...
```

CI also runs `gofmt -l .`, `staticcheck` and `govulncheck`:

```bash
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
```

## Guidelines

- This tool moves and deletes people's photos. Changes to anything that moves,
  renames or removes files need a test, ideally in `safety_test.go` or one of
  the `*_integration_test.go` files.
- Keep it dependency-free (standard library only) unless there's a strong
  reason.
- Run `gofmt` and keep PRs focused: one change per PR.
- Add user-visible changes to `CHANGELOG.md` under *Unreleased*.
- **Never commit personal photos, paths or location data** in test fixtures
  or output samples. Generate fixtures in the test (see the existing tests for
  helpers).

## Releasing

1. Move the *Unreleased* notes in `CHANGELOG.md` under a new version heading.
2. Tag and push: `git tag v1.2.3 && git push origin v1.2.3`.
3. The `release` workflow runs GoReleaser, which builds the macOS and Linux
   binaries and creates a draft GitHub Release. It then signs a
   [build attestation](https://docs.github.com/en/actions/concepts/security/artifact-attestations)
   for the files, checks it and publishes the release. If a step fails, the
   release stays a draft: fix the cause and re-run the job.

A tag such as `v1.2.3-rc.1` makes a pre-release, for trying the workflow out.
Attestations need the repository to be public.

For a full release, the workflow then adds the new version to
[billysbar/homebrew-tap](https://github.com/billysbar/homebrew-tap). That needs a
`HOMEBREW_TAP_GITHUB_TOKEN` secret in this repository: a fine-grained token with
*Contents: Read and write* on the tap only. If the token has expired, replace it
and re-run the `homebrew` job.

## Demo recording

The README's `docs/demo/demo.gif` is recorded with [vhs](https://github.com/charmbracelet/vhs)
from generated photos (no real ones) and offline geocoding. To re-record it
after changing the output, run from the repo root:

```bash
vhs docs/demo/demo.tape
```
