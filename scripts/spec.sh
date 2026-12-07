#!/usr/bin/env bash
# Takes the API's OpenAPI file into the CLI (embedded at build time). Run before a release:
#   scripts/spec.sh                                   # from the live API
#   SOCIVAI_API_URL=<a local API's /v1> scripts/spec.sh  # from this Mac's API, before the switch
# The file always names the public API: an address it was read from (its servers and every sample) is replaced by
# https://api.socivai.com/v1, so a local address never reaches the public repo.
set -euo pipefail
public="https://api.socivai.com/v1"
api="${SOCIVAI_API_URL:-$public}"
api="${api%/}"
out="$(dirname "$0")/../internal/spec/openapi.json"
curl -fsS "$api/openapi.json" -o "$out"
if [ "$api" != "$public" ]; then
  API="$api" PUBLIC="$public" perl -pi -e 's/\Q$ENV{API}\E/$ENV{PUBLIC}/g' "$out"
fi
if grep -qE 'localhost|127\.0\.0\.1' "$out"; then
  echo "internal/spec/openapi.json still names a local address" >&2
  exit 1
fi
echo "internal/spec/openapi.json taken, naming $public"
