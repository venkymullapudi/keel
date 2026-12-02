# Keel — notes for agents

## Permanent user rule
- **Never `git push` (or publish commits any other way) before 10:00 PM IST (Asia/Kolkata).**
  Commit locally; push only at/after 22:00 IST.

## Project
- Go, stdlib only. `go test ./...` must pass; `gofmt -l .` must be empty.
- Layout: `cmd/keel` (entry), `internal/{gitx,intent,radar,impact,ship,advise,core,cli,ui,term,config}` plus integrations `internal/{hosts,ci,deploy,secrets,xexec}`.
- Integrations call vendor CLIs via `xexec` (no shell) or HTTP; tests use `testutil.FakeCLI` and httptest, never real services.
- Tests build throwaway repos with `internal/testutil`.
- README GIFs are recorded from real runs: `node scripts/demo/record.mjs` (needs keel on PATH, Playwright, ffmpeg).
- Keep the UI quiet: muted colors, one accent, no decoration that doesn't carry information.
