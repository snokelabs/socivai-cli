# socivai-cli: working notes for AI sessions

SociVai's CLI (stage 6.7, SV-110, SV-115, SV-118), a public repo in Snoke Labs' GitHub organisation: `github.com/snokelabs/socivai-cli` (also the Go module). Go,
stdlib plus golang.org/x/term. Every command is an operation of the embedded `internal/spec/openapi.json` (the API's
`/v1/openapi.json`, taken by `scripts/spec.sh`): `internal/spec` reads it, `internal/cli` runs it (flags typed by the
schema, `--json` for the body, an `Idempotency-Key` on every write); its own commands are login/logout, media upload
(a single PUT or parts) and webhooks verify (the API's pinned signature vector). Tests: `go test -race ./...` run every
command against a stand-in API and check each request against the file. Releases: a tag runs
`.github/workflows/release.yml` (GoReleaser: binaries, the GitHub release, the Homebrew cask in snokelabs/homebrew-tap;
then npm with trusted publishing, no token). Copy lives in the code here (an English CLI). Never print a key.
