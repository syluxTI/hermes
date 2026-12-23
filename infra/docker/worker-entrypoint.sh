#!/bin/sh
set -e

raiz="${HERMES_STORAGE_ROOT:-/app/data/documents}"

if [ "$(id -u)" = "0" ]; then
    mkdir -p "$raiz"
    dono="$(stat -c '%u' "$raiz")"
    if [ "$dono" != "10001" ]; then
        chown -R 10001:10001 "$raiz"
    fi
    exec setpriv --reuid=10001 --regid=10001 --init-groups "$@"
fi

exec "$@"
