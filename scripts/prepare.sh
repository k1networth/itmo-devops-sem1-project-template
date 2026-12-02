#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
docker build --tag "${APP_IMAGE:-itmo-prices:worktree}" .
