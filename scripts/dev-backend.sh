#!/bin/sh
# Builds and runs the server for development behind the Vite dev server, with
# every module on. DEV_PUBLIC is the origin browsers use: the Vite server's.
set -eu
cd "$(dirname "$0")/.."
go build -o bin/starter ./cmd/starter
export STARTER_HTTP_LISTEN="${STARTER_HTTP_LISTEN:-127.0.0.1:8097}"
export STARTER_HTTP_EXTERNAL_URL="${DEV_PUBLIC:-http://127.0.0.1:5173}"
export STARTER_HTTP_TRUSTED_PROXIES="${STARTER_HTTP_TRUSTED_PROXIES:-127.0.0.1/32}"
export STARTER_DATA_DIR="${STARTER_DATA_DIR:-.data/dev}"
export STARTER_LOG_FORMAT="${STARTER_LOG_FORMAT:-text}"
export STARTER_BOOTSTRAP_PASSWORD="${STARTER_BOOTSTRAP_PASSWORD:-development-only}"
export STARTER_FEATURES_MCP="${STARTER_FEATURES_MCP:-true}"
export STARTER_FEATURES_PULSE="${STARTER_FEATURES_PULSE:-true}"
export STARTER_FEATURES_WEBHOOKS="${STARTER_FEATURES_WEBHOOKS:-true}"
exec ./bin/starter serve
