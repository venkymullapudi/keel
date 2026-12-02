# Keel — notes for agents

## Permanent user rule
- **Never `git push` (or publish commits any other way) before 10:00 PM IST (Asia/Kolkata).**
  Commit locally; push only at/after 22:00 IST.

## Project
- Go, stdlib only — except the official Anthropic Go SDK, used only by `internal/llm` (the AI module).
  `go test ./...` and `go test -tags keel_lean,keel_slack ./...` must pass; `gofmt -l .` must be empty.
- Every integration is a module: its file starts with `//go:build !keel_lean || keel_<id>` and registers
  itself in `init` (see `internal/modules`). New integrations must be added to `modules.Catalog`;
  `TestFullBuildRegistersEveryCatalogModule` fails otherwise. Core code must not import `internal/llm`.
- Layout: `cmd/keel` (entry), `internal/{gitx,intent,radar,impact,ship,advise,core,cli,ui,term,config}` plus integrations `internal/{hosts,ci,deploy,secrets,notify,xexec}`, AI `internal/{ai,llm}`, automation `internal/auto`, installer `internal/setup` + `cmd/keel-setup`.
- Integrations call vendor CLIs via `xexec` (no shell) or HTTP; tests use `testutil.FakeCLI` and httptest, never real services.
- Tests build throwaway repos with `internal/testutil`.
- README GIFs are recorded from real runs: `node scripts/demo/record.mjs` (needs keel on PATH, Playwright, ffmpeg).
- Keep the UI quiet: muted colors, one accent, no decoration that doesn't carry information.
