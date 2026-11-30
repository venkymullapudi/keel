<div align="center">

# ⛵ keel

**Intent control for teams of humans and AI agents.**

Git tracks *what* changed. Keel tracks *why* — the prompt, the context, the agent —<br>
and warns you when someone else's agent is editing the same lines as yours, *before* the PR conflicts.

<img src="docs/radar.gif" alt="keel radar catching a conflict between a Cursor session and a teammate's Claude Code session" width="820">

</div>

---

## Why

Every engineer on your team now drives one or more AI agents, each with its own prompt and its own
private context. Git sees none of that. You find out two agents rewrote the same function when the PR
turns red, CI runs the whole suite for a one-line change, and nobody can answer *"what was this code
supposed to do?"* six weeks later.

Keel is a single binary that sits on top of git (no migration, works with GitHub today) and adds:

| | |
|---|---|
| 🧭 **Intent** | Every change carries the prompt, context and agent that produced it — `keel why` on any line. |
| 📡 **Radar** | Live collision detection across every branch: *conflict* (same lines), *overlap* (same file), *claimed* (someone declared that path). |
| 🎯 **Test impact** | Runs only the tests a change can reach. Exact for Go (import graph), heuristic for JS/TS, Python, Ruby. |
| 🚦 **Staggered ship** | Scores risk 0–100 and turns it into a canary rollout: low risk goes 25% → 100%, high risk bakes at 1% and waits for a human. Auto-rollback on failed health checks. |
| 💡 **Advise** | Hotspots, hidden coupling, Docker/CI/Kubernetes cost leaks — from your own history and config. |
| 🖥 **Dashboard** | `keel ui` — one clean page with all of the above, live. |

## Install

```bash
go install github.com/venkymullapudi/keel/cmd/keel@latest
```

Requires git ≥ 2.38. No other dependencies.

## 60-second tour

```bash
cd your-repo
keel init                       # config + git hooks (plain `git commit` now records intent)

keel start "Add Google SSO" \
  -p "Let auth.Login accept Google SSO users; keep passwords working" \
  --agent cursor --scope auth/  # declare what you (or your agent) are about to do

keel status                     # intent · radar · tests to run · rollout risk
```

### 📡 Radar — see collisions before the PR does

`keel radar` compares your working tree against every other branch. It runs a real virtual merge
(`git merge-tree`), so a **conflict** really is a conflict, and it reads teammates' intents, so you
know *who* and *why* — "Alice via claude-code — Rate-limit login attempts".

```bash
keel radar --fetch      # fetch first
keel radar --strict     # exit 1 on conflicts (CI / pre-push)
```

### 🎯 Test only what you touched · 🚦 Ship in stages

<img src="docs/test.gif" alt="keel test runs 2 of 4 packages; keel ship scores risk and plans a staggered rollout" width="820">

```bash
keel test               # run affected tests
keel test --ci          # in CI: diff against base, fail on failure
keel ship               # risk score + rollout plan
keel ship --exec        # actually roll out (see config below)
```

Risk is explained, not magic: size, spread, critical paths (auth, payments, migrations, infra),
dependency changes, missing tests, collisions with in-flight work, and whether the change has a
recorded intent.

| risk | rollout |
|---|---|
| low (< 30) | 25% → 100% (5 min bake) |
| medium (30–59) | 5% → 25% → 50% → 100% (40 min) |
| high (60+) | 1% → ⏸ 5% → 25% → ⏸ 50% → 100% (2 h, manual gates) |

### 📝 PR descriptions that explain themselves

```bash
keel pr | pbcopy        # or paste into your PR tool
```

`keel pr` writes the description for you: the intent and original prompt, every step's prompt, a
file table, radar findings, which tests matter and the rollout plan. Reviewers see *why*, not just
the diff.

### 🛑 Stop conflicting pushes

```bash
keel init --pre-push    # pushes that conflict with in-flight work are blocked (override: --no-verify)
```

### 🧭 Why is this code here?

<img src="docs/why.gif" alt="keel commit records the prompt; keel why shows intent, prompt and agent for a line" width="820">

`keel commit -p "<prompt>"` (or plain `git commit` with `KEEL_PROMPT` set) stores each step's prompt in
git notes (`refs/notes/keel`) and links the commit to its intent with a `Keel-Intent:` trailer.
Nothing proprietary: it's all plain git objects.

### 💡 Architecture & cost advice

<img src="docs/advise.gif" alt="keel advise suggests multi-stage Docker builds, CI caching, affected-test runs" width="820">

### 🖥 Dashboard

<img src="docs/dashboard.gif" alt="keel ui dashboard in light and dark mode" width="820">

```bash
keel ui                 # http://127.0.0.1:7878
```

## GitHub Action

```yaml
# .github/workflows/ci.yml
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with: { fetch-depth: 0 }      # keel needs history to diff against the base
      - uses: actions/setup-go@v5     # plus whatever your tests need
      - uses: venkymullapudi/keel@main
        with: { command: test }       # test | radar | pr (pr writes to the job summary)
```

## For agents

Agents don't need anything special — tell them to run:

```bash
keel start "<task>" -p "<the prompt you were given>" --agent claude-code --scope <paths>
keel radar --strict     # before editing shared files
KEEL_PROMPT="<step prompt>" git commit -am "<msg>"
```

`keel pr` gives reviewers the agent's prompts. `--json` works on `status`, `radar`, `test`, `ship`, `why`, `log`, `intents` and `advise`.

## Configuration

`.keel/config.json` (created by `keel init`, all fields optional):

```json
{
  "base": "main",
  "test": {
    "command": "pytest {files}",
    "all": "pytest"
  },
  "ship": {
    "deploy":   "./deploy.sh --canary $KEEL_PERCENT",
    "health":   "curl -fsS https://myapp/health",
    "rollback": "./deploy.sh --canary 0",
    "critical": ["pricing/", "ledger"]
  }
}
```

## How it's stored

| what | where | shared via |
|---|---|---|
| intents | `.keel/intents/<id>.json` | the branch itself |
| per-commit prompts | `refs/notes/keel` | `keel sync --push` |
| intent ↔ commit link | `Keel-Intent:` commit trailer | the commit |
| your active intent | `.git/keel/active` | local only |

## Commands

```
init      set up keel in this repo (config + git hooks)
start     declare what you're about to do and the prompt behind it
status    your intent, collisions, tests to run and rollout risk
commit    commit, linking the change to its intent and prompt
radar     who else is touching the files you're touching
test      run only the tests your change can affect
ship      score risk and run a staggered rollout
pr        write a PR description: intent, prompts, radar, tests, risk
advise    architecture and cost suggestions from history
why       show the intent and prompt behind code
log       history with intents and prompts
intents   list intents here and on other branches
done      mark the active intent shipped (or --abandon)
sync      fetch teammates' branches and prompt notes
ui        open the local dashboard
```

## Development

```bash
go test ./...
node scripts/demo/record.mjs     # re-record the README GIFs from real runs (needs Playwright + ffmpeg)
```

Every GIF in this README is recorded from real `keel` output against a scripted demo repo
(`scripts/demo/setup.sh`). Nothing is mocked.

## License

Apache 2.0
