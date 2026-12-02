#!/usr/bin/env bash
# Builds a small demo repo with two teammates' work in flight.
# usage: setup.sh <dir>   (keel must be on PATH)
set -euo pipefail
D=${1:?dir}
rm -rf "$D"; mkdir -p "$D"; cd "$D"
export GIT_CONFIG_GLOBAL=/dev/null KEEL_SKIP_HOOK=1
git init -q -b main
git config user.name "Venky"; git config user.email "venky@example.com"
git config commit.gpgsign false

mkdir -p auth billing api web .github/workflows
cat > go.mod <<'G'
module example.com/shop

go 1.22
G
cat > auth/login.go <<'G'
package auth

import "errors"

var ErrBadCreds = errors.New("bad credentials")

// Login checks a username and password.
func Login(user, pass string) error {
	if user == "" || pass == "" {
		return ErrBadCreds
	}
	return nil
}
G
cat > auth/login_test.go <<'G'
package auth

import "testing"

func TestLogin(t *testing.T) {
	if Login("a", "b") != nil {
		t.Fatal("want ok")
	}
}
G
cat > billing/charge.go <<'G'
package billing

func Charge(cents int) bool { return cents > 0 }
G
cat > billing/charge_test.go <<'G'
package billing

import "testing"

func TestCharge(t *testing.T) { _ = Charge(1) }
G
cat > api/routes.go <<'G'
package api

import "example.com/shop/auth"

func HandleLogin(u, p string) error { return auth.Login(u, p) }
G
cat > api/routes_test.go <<'G'
package api

import "testing"

func TestHandleLogin(t *testing.T) { _ = HandleLogin("a", "b") }
G
cat > web/page.go <<'G'
package web

func Title() string { return "Shop" }
G
cat > web/page_test.go <<'G'
package web

import "testing"

func TestTitle(t *testing.T) { _ = Title() }
G
cat > Dockerfile <<'G'
FROM golang:1.22
WORKDIR /app
COPY . .
RUN go build -o /shop ./...
CMD ["/shop"]
G
cat > .github/workflows/ci.yml <<'G'
on: [push, pull_request]
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
      - run: go test ./...
G
git add -A; git commit -qm "shop: initial"
keel init --no-hooks >/dev/null
git remote add origin git@github.com:acme/shop.git
cat > .keel/config.json <<'J'
{
  "host": { "token": "op://Engineering/GitHub/keel-token" },
  "ship": {
    "driver": { "type": "istio", "with": { "namespace": "prod", "virtualservice": "shop" } },
    "checks": [
      { "type": "prometheus", "with": {
          "url": "https://prometheus.internal",
          "query": "sum(rate(http_requests_total{version=\"canary\",code=~\"5..\"}[5m]))",
          "max": "0.01",
          "bearer": "vault://secret/data/prometheus#token" } }
    ]
  }
}
J
git add -A; git commit -qm "keel init"

# Alice's Claude Code agent is rate-limiting login
git checkout -q -b alice/rate-limit
git config user.name "Alice"
keel start "Rate-limit login attempts" -p "Add a per-user limiter to auth.Login: 5 attempts per minute, return ErrRateLimited" --agent claude-code --scope auth/ >/dev/null
python3 - <<'P'
p='auth/login.go'; s=open(p).read()
s=s.replace('	if user == "" || pass == "" {','	if limited(user) {\n\t\treturn ErrRateLimited\n\t}\n	if user == "" || pass == "" {')
s=s.replace('var ErrBadCreds = errors.New("bad credentials")','var (\n\tErrBadCreds    = errors.New("bad credentials")\n\tErrRateLimited = errors.New("too many attempts")\n)')
s+='\nfunc limited(user string) bool { return false }\n'
open(p,'w').write(s)
P
keel commit -a -m "auth: rate-limit login" -p "Add a per-user limiter to auth.Login" >/dev/null

# Bob is restyling the web page (no overlap)
git checkout -q main
git checkout -q -b bob/new-header
git config user.name "Bob"
keel start "New header design" -p "Make the header title configurable" --agent human --scope web/ >/dev/null
printf 'package web\n\nvar Name = "Shop"\n\nfunc Title() string { return Name }\n' > web/page.go
keel commit -a -m "web: configurable title" >/dev/null

git checkout -q main
git config user.name "Venky"
git checkout -q -b venky/sso
