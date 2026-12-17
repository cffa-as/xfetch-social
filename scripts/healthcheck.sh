#!/usr/bin/env bash
set -euo pipefail
curl -fsS "${XFECTH_URL:-http://127.0.0.1}/healthz"
