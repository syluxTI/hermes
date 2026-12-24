#!/bin/sh
set -e

raiz="${HERMES_STORAGE_ROOT:-/app/data/documents}"

if [ "${HERMES_MIGRATE_ON_BOOT:-false}" = "true" ]; then
    echo "entrypoint: aplicando migracoes antes de iniciar a API"
    /app/hermesctl migrate up -dir "${HERMES_MIGRATIONS_DIR:-/app/db/migrations}"
    if [ -n "${HERMES_DB_APP_PASSWORD:-}" ]; then
        echo "entrypoint: definindo a senha do papel de aplicacao"
        /app/hermesctl set-app-password -password "$HERMES_DB_APP_PASSWORD"
    fi
fi

if [ "$(id -u)" = "0" ]; then
    mkdir -p "$raiz"
    dono="$(stat -c '%u' "$raiz")"
    if [ "$dono" != "10001" ]; then
        chown -R 10001:10001 "$raiz"
    fi
    exec su-exec hermes "$@"
fi

exec "$@"
