#!/bin/sh
# Installs keel with only the integrations your team uses.
#
#   curl -fsSL https://raw.githubusercontent.com/venkymullapudi/keel/main/install.sh | sh
#   curl -fsSL …/install.sh | sh -s -- --modules github,ci-github,slack   # no questions
#   curl -fsSL …/install.sh | sh -s -- --all                              # everything
#
# It asks a few questions, then compiles keel from source with only your
# picks, so Go 1.25+ is required (https://go.dev/dl).
set -eu

if ! command -v go >/dev/null 2>&1; then
  echo "keel compiles a binary tailored to your tools, which needs Go 1.25 or newer." >&2
  echo "Install Go from https://go.dev/dl and run this again." >&2
  exit 1
fi

# read answers from the terminal even when this script arrives through a pipe
if [ -t 0 ] || [ ! -r /dev/tty ]; then
  exec go run github.com/venkymullapudi/keel/cmd/keel-setup@latest "$@"
else
  exec go run github.com/venkymullapudi/keel/cmd/keel-setup@latest "$@" < /dev/tty
fi
