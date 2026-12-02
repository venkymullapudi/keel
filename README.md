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

Keel is a single binary that sits on top of git (no migration) and plugs into the tools you
already run — GitHub, GitLab, Bitbucket, Azure DevOps, Gitea; eight CI systems; Istio, Argo Rollouts,
Cloud Run, Lambda, LaunchDarkly, Unleash; Vault, 1Password and every major cloud secret manager. It adds:

| | |
|---|---|
| 🧭 **Intent** | Every change carries the prompt, context and agent that produced it — `keel why` on any line. |
| 📡 **Radar** | Live collision detection across every branch: *conflict* (same lines), *overlap* (same file), *claimed* (someone declared that path). |
| 🎯 **Test impact** | Runs only the tests a change can reach. Exact for Go (import graph), heuristic for JS/TS, Python, Ruby. |
| 🚦 **Staggered ship** | Scores risk 0–100 and turns it into a canary rollout: low risk goes 25% → 100%, high risk bakes at 1% and waits for a human. Auto-rollback on failed health checks. |
| 💡 **Advise** | Runs by itself after commits: hotspots, hidden coupling, CI/Docker/Kubernetes cost leaks — plus optional Claude-powered release and architecture advice. Each finding is posted to chat once. |
| 💬 **Chat** | Slack, Microsoft Teams, Discord, Google Chat, Mattermost: new advice, rollouts, approvals, rollbacks (with an AI explanation of what went wrong) and conflicts. |
| 🔌 **Integrations** | Opens PRs/MRs on 5 hosts, drops into 8 CI systems, drives 7 delivery systems, reads secrets from 11 backends. |
| 🧩 **Only what you use** | The installer asks which tools you run and compiles a binary with just those. |
| 🖥 **Dashboard** | `keel ui` — one clean page with all of the above, live. |

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/venkymullapudi/keel/main/install.sh | sh
```

<img src="docs/setup.gif" alt="keel-setup detects the repo's tools and builds a keel with only those integrations" width="820">

The installer asks where your code is hosted, which CI you run, how you deploy, where you keep
secrets, which chat app to notify and whether to use AI — pre-selecting what it finds in your repo —
then compiles a keel containing only those integrations and adds a starter `.keel/config.json`
(webhooks and keys as `env://` references, never values). Change your mind later with `keel setup`.

| Build | Size (stripped) |
|---|---|
| Core only, or a typical team (GitHub · Actions · Istio · Prometheus · Vault · Slack) | 7.5 MB |
| Everything | 13.9 MB |
| …of which the AI module | ~6.3 MB |

Unused integrations never run either way; the questionnaire just keeps them out of the binary.

```bash
# no questions: name the modules (keel-setup --list shows them all)
curl -fsSL …/install.sh | sh -s -- --modules github,ci-github,istio,prometheus,vault,slack
# everything
go install github.com/venkymullapudi/keel/cmd/keel@latest
```

Requires Go 1.25+ (keel is compiled for you) and git ≥ 2.38. `keel version` lists what your build contains;
`keel doctor` warns when your repo uses something it doesn't.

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

## Integrations

<img src="docs/integrations.gif" alt="keel doctor shows host, CI, delivery driver and secret backends; keel ci init writes a GitLab pipeline" width="820">

`keel doctor` shows what Keel detected and what's missing. Everything below is built in — no plugins
to install. Keel talks to vendor CLIs you're already logged in to, or to their HTTP APIs.

### Git hosting — `keel pr --open`

| Host | Detected from | Token (first found) |
|---|---|---|
| GitHub / GitHub Enterprise | `github.com`, `github.*` | `host.token`, `$GITHUB_TOKEN`, `$GH_TOKEN` |
| GitLab / self-managed | `gitlab.com`, `gitlab.*` | `host.token`, `$GITLAB_TOKEN` |
| Bitbucket Cloud | `bitbucket.org` | `host.token`, `$BITBUCKET_TOKEN` (access token or `user:app-password`) |
| Azure DevOps | `dev.azure.com`, `*.visualstudio.com` | `host.token`, `$AZURE_DEVOPS_EXT_PAT`, `$SYSTEM_ACCESSTOKEN` |
| Gitea / Forgejo / Codeberg | `codeberg.org`, `gitea.*`, `forgejo.*` | `host.token`, `$GITEA_TOKEN` |

```bash
keel pr --open            # opens a PR/MR whose description is the intent, prompts, radar, tests and risk
keel pr --open --draft
```

Self-hosted somewhere else? Set `"host": {"provider": "gitlab", "api": "https://git.acme.dev/api/v4"}`.

### CI — `keel ci init`

```bash
keel ci list              # which CI systems Keel sees here
keel ci init gitlab       # writes a pipeline that runs keel radar --strict + keel test --ci
keel ci show jenkins      # print the snippet instead
```

GitHub Actions · GitLab CI · CircleCI · Jenkins · Buildkite · Azure Pipelines · Bitbucket Pipelines ·
Drone / Woodpecker. Inside any of them `keel test --ci` finds the PR/MR target branch on its own
(`GITHUB_BASE_REF`, `CI_MERGE_REQUEST_TARGET_BRANCH_NAME`, `CHANGE_TARGET`, …; `KEEL_BASE` overrides).

GitHub Actions users can also use the action directly:

```yaml
      - uses: actions/checkout@v4
        with: { fetch-depth: 0 }      # keel needs history to diff against the base
      - uses: venkymullapudi/keel@main
        with: { command: test }       # test | radar | pr (pr writes to the job summary)
```

### Delivery — `keel ship --exec`

Keel decides *how far and how fast* (risk-scored stages, bake times, manual gates); a driver moves
the traffic and checks decide whether each stage is healthy. A failed check rolls back automatically.

| Driver | Moves traffic with | Needs |
|---|---|---|
| `istio` | VirtualService route weights | `kubectl` |
| `argo-rollouts` | `promote` per stage, `abort` on failure | `kubectl` + Argo Rollouts plugin |
| `cloudrun` | revision traffic split | `gcloud` |
| `lambda` | alias weighted routing | `aws` |
| `launchdarkly` | flag percentage rollout | API token |
| `unleash` | gradual-rollout strategy | API token |
| `exec` | your own scripts (`$KEEL_PERCENT`) — Spinnaker, Argo CD, Flux, Helm, Nomad, … | anything |

| Check | Unhealthy when |
|---|---|
| `prometheus` | an instant query is above `max` / below `min` (`{{percent}}` is substituted) |
| `http` | non-2xx/3xx, wrong `status`, or body lacks `contains` |
| `exec` | the command exits non-zero |

### Secrets

Any config value can be a secret reference instead of a literal. Keel resolves it at the moment it's
needed, keeps it in memory only, and masks it in every error message.

| Backend | Reference | Uses |
|---|---|---|
| HashiCorp Vault | `vault://secret/data/app#key` (KV v1 & v2, namespaces) | `$VAULT_ADDR` + `$VAULT_TOKEN` / `~/.vault-token` |
| 1Password | `op://vault/item/field` | `op` |
| AWS Secrets Manager | `aws-sm://secret-id#json.key` | `aws` |
| AWS SSM Parameter Store | `aws-ssm:///path/to/param` | `aws` |
| Google Secret Manager | `gcp-sm://project/secret[/version]` | `gcloud` |
| Azure Key Vault | `azure-kv://vault/secret` | `az` |
| Doppler | `doppler://project/config/NAME` | `doppler` |
| Bitwarden Secrets Manager | `bws://secret-id` | `bws` |
| Kubernetes Secret | `k8s://namespace/secret#key` | `kubectl` |
| Environment / file | `env://VAR`, `file://path#json.key` | — |

```bash
keel secret list                              # formats + which backends are ready
keel secret get op://Eng/GitHub/keel-token    # check a reference (masked; --reveal to print)
```

### Automatic advice, AI and chat

Advice runs on its own: after each commit, a background job checks for new conflicts with work in
flight and — at most once per `advise.interval` (default 24h) and only when there are new commits —
re-runs advice. Anything not reported before is posted to your chat targets. Nothing is posted twice.

```json
{
  "ai":     { "enabled": true, "api_key": "op://Engineering/Anthropic/keel" },
  "advise": { "auto": true, "interval": "24h" },
  "notify": [
    { "type": "slack", "url": "vault://secret/data/slack#webhook", "on": ["advice", "rollback", "conflict"] },
    { "type": "teams", "url": "env://TEAMS_WEBHOOK" }
  ]
}
```

With `ai.enabled`, Claude (`claude-opus-5-5` by default; `ai.model` and `ai.effort` override) reviews your
CI and deployment config, rollout history, hotspots and the rule-based findings, and adds suggestions
for your release process, CI, cost and architecture — marked **AI** in the terminal, the dashboard
and chat. When a rollout rolls back, it explains the likely cause in plain language, in the terminal
and in the rollback message.

What the AI sees: configuration, history and findings — **not your source code** unless you set
`ai.include_source: true`. Anything that looks like a credential is stripped before it's sent. If the
API is unreachable, Keel falls back to rule-based advice.

| Event | Sent when |
|---|---|
| `advice` | new suggestions (automatic run or `keel advise --notify`) |
| `ship` | a rollout starts and when it completes |
| `gate` | a high-risk rollout waits for approval |
| `rollback` | a health check fails and traffic is rolled back (with the AI's explanation) |
| `conflict` | someone's in-flight work conflicts with yours (automatic, or `keel radar --notify`) |

Chat: `slack`, `teams` (Workflows webhook), `discord`, `google-chat`, `mattermost`, or `webhook` (raw JSON).
Turn the background job off with `"advise": {"auto": false}` or `KEEL_NO_AUTO=1`.

### Not supported

Keel's core (intents in the branch, prompts in git notes, `git merge-tree` conflict detection) is
built on git, so Mercurial, Subversion and Perforce aren't supported. Teams on those usually mirror
to git (`git-p4`, `git-svn`, `git-cinnabar`), which works with Keel.


## For agents

Agents don't need anything special — tell them to run:

```bash
keel start "<task>" -p "<the prompt you were given>" --agent claude-code --scope <paths>
keel radar --strict     # before editing shared files
KEEL_PROMPT="<step prompt>" git commit -am "<msg>"
```

`keel pr` gives reviewers the agent's prompts. `--json` works on `status`, `radar`, `test`, `ship`, `why`, `log`, `intents` and `advise`.

## Configuration

`.keel/config.json` (created by `keel init`, all fields optional). Every value can be a secret reference.

```json
{
  "base": "main",
  "test": { "command": "pytest {files}", "all": "pytest" },
  "host": { "token": "op://Engineering/GitHub/keel-token" },
  "ship": {
    "driver": { "type": "istio", "with": { "namespace": "prod", "virtualservice": "shop" } },
    "checks": [
      { "type": "prometheus", "with": {
          "url": "https://prometheus.internal",
          "query": "sum(rate(http_requests_total{version=\"canary\",code=~\"5..\"}[5m]))",
          "max": "0.01",
          "bearer": "vault://secret/data/prometheus#token" } },
      { "type": "http", "with": { "url": "https://shop.example.com/healthz" } }
    ],
    "env": { "DEPLOY_KEY": "aws-sm://prod/deploy#key" },
    "critical": ["pricing/", "ledger"]
  }
}
```

Plain shell hooks still work: `"ship": {"deploy": "./deploy.sh $KEEL_PERCENT", "health": "…", "rollback": "…"}`.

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
pr        write (or --open) a PR/MR: intent, prompts, radar, tests, risk
ci        set up keel in your CI (8 systems)
secret    check secret references (Vault, 1Password, AWS, GCP, Azure, …)
doctor    check host, CI, delivery and secret integrations
advise    release, CI, cost and architecture suggestions (rules + AI; --notify)
setup     choose integrations and rebuild keel with only those
why       show the intent and prompt behind code
log       history with intents and prompts
intents   list intents here and on other branches
done      mark the active intent shipped (or --abandon)
sync      fetch teammates' branches and prompt notes
ui        open the local dashboard
```

## Development

```bash
go test ./...                                   # full build
go test -tags keel_lean,keel_slack ./...        # a lean build
node scripts/demo/record.mjs     # re-record the README GIFs from real runs (needs Playwright + ffmpeg)
```

Every GIF in this README is recorded from real `keel` output against a scripted demo repo
(`scripts/demo/setup.sh`). Nothing is mocked.

## License

Apache 2.0
