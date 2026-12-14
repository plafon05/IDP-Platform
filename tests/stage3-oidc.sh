#!/usr/bin/env bash
# Run from the repository root after activating the test HR account in idp-stage3-verify.
set -euo pipefail
umask 077
project=${STAGE3_PROJECT:-idp-stage3-verify}
[[ "$project" == idp-stage3-* ]]
fixture_dir=$(mktemp -d)
compose=(docker compose --env-file "${BOOTSTRAP_ENV_FILE:-.env.bootstrap}" -p "$project" -f docker-compose.yml)
fixture_pid=
reconfigured=
cleanup() {
    if [[ -n "$reconfigured" ]]; then
        AUTH_MODE=LOCAL OIDC_ISSUER= OIDC_CLIENT_ID= OIDC_AUDIENCE= OIDC_JWKS_URL= HRIS_URL= \
            "${compose[@]}" up -d --no-deps --force-recreate employee api-gateway
    fi
    if [[ -n "$fixture_pid" ]]; then
        kill "$fixture_pid" 2>/dev/null || true
        wait "$fixture_pid" 2>/dev/null || true
    fi
    rm -f "$fixture_dir"/{fixture.key,fixture.crt,openssl.cnf,compose.yaml}
    rmdir "$fixture_dir"
}
trap cleanup EXIT

cat > "$fixture_dir/openssl.cnf" <<'CONFIG'
[req]
distinguished_name=dn
x509_extensions=extensions
prompt=no
[dn]
CN=localhost
[extensions]
subjectAltName=DNS:localhost,DNS:host.docker.internal
basicConstraints=critical,CA:TRUE
CONFIG
openssl req -new -x509 -newkey rsa:2048 -nodes -days 1 -config "$fixture_dir/openssl.cnf" \
    -keyout "$fixture_dir/fixture.key" -out "$fixture_dir/fixture.crt" 2>/dev/null
chmod 644 "$fixture_dir/fixture.crt"
cat > "$fixture_dir/compose.yaml" <<YAML
services:
  employee:
    environment:
      SSL_CERT_FILE: /oidc-fixture/fixture.crt
    volumes:
      - "$fixture_dir/fixture.crt:/oidc-fixture/fixture.crt:ro"
  api-gateway:
    environment:
      SSL_CERT_FILE: /oidc-fixture/fixture.crt
    volumes:
      - "$fixture_dir/fixture.crt:/oidc-fixture/fixture.crt:ro"
YAML
export STAGE3_FIXTURE_DIR="$fixture_dir"
export STAGE3_FIXTURE_SPKI
STAGE3_FIXTURE_SPKI=$(openssl x509 -in "$fixture_dir/fixture.crt" -pubkey -noout |
    openssl pkey -pubin -outform DER | openssl dgst -sha256 -binary | openssl base64)
node tests/oidc-fixture.cjs &
fixture_pid=$!
for attempt in {1..30}; do
    if curl -fsS --cacert "$fixture_dir/fixture.crt" https://localhost:18443/jwks >/dev/null 2>&1; then break; fi
    kill -0 "$fixture_pid"
    sleep 1
done
curl -fsS --cacert "$fixture_dir/fixture.crt" https://localhost:18443/jwks >/dev/null

export OIDC_ISSUER=https://localhost:18443
export OIDC_JWKS_URL=https://host.docker.internal:18443/jwks
export OIDC_CLIENT_ID=stage3-spa OIDC_AUDIENCE=stage3-api OIDC_SCOPE=openid
export HRIS_URL=https://host.docker.internal:18443/hris/changes
export HRIS_SOURCE=stage3-fixture HRIS_TOKEN=fixture-hris-token HRIS_INTERVAL=2s
reconfigured=yes
AUTH_MODE=LOCAL "${compose[@]}" -f "$fixture_dir/compose.yaml" up -d --no-deps --force-recreate employee api-gateway
wait_for_gateway() {
    for attempt in {1..30}; do
        if curl -fsS http://localhost:8081/health/ready >/dev/null; then return; fi
        sleep 1
    done
    return 1
}
wait_for_gateway
node tests/stage3-browser.cjs bind
AUTH_MODE=OIDC "${compose[@]}" -f "$fixture_dir/compose.yaml" up -d --no-deps --force-recreate employee api-gateway
wait_for_gateway
node tests/stage3-browser.cjs
