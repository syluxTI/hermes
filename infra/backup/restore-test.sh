#!/usr/bin/env bash
# Ensaio completo de restauração: backup → restauração em banco temporário novo
# (hermes_restore_test_<data>) → verificação → remoção do banco temporário.
# Não toca no banco em uso além de lê-lo. É o que deve rodar periodicamente para que o backup seja
# um backup testado, e não uma esperança.
#
#   infra/backup/restore-test.sh [--dest <dir>] [--documents <raiz do storage>] [--keep-backup]
source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEST="$(mktemp -d)"; KEEP=0; DOC_ARGS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --dest) DEST="$2"; KEEP=1; shift 2 ;;
    --documents) DOC_ARGS=(--documents "$2"); shift 2 ;;
    --keep-backup) KEEP=1; shift ;;
    *) die "argumento desconhecido: $1" ;;
  esac
done

TARGET="hermes_restore_test_$(date -u +%Y%m%d_%H%M%S)"
RESTORED_DOCS="$(mktemp -d)/documents"
CREATED=0
cleanup() {
  status=$?
  if [ "$CREATED" = 1 ]; then
    log "removendo o banco temporário $TARGET"
    core drop "$TARGET" || echo "ATENÇÃO: não foi possível remover $TARGET; remova à mão" >&2
  fi
  rm -rf "$(dirname "$RESTORED_DOCS")"
  [ "$KEEP" = 1 ] || rm -rf "$DEST"
  remote_cleanup
  exit "$status"
}
trap cleanup EXIT

# Prepara o contêiner aqui, e não dentro da substituição de comando abaixo: ela roda em subshell e
# o diretório de trabalho remoto ficaria sem dono para a limpeza.
remote_prepare
[ "$(core exists "$TARGET")" = no ] || die "o banco $TARGET já existe"

t0="$(now_ms)"
BACKUP="$(bash "$HERE/backup.sh" --dest "$DEST" "${DOC_ARGS[@]}")"
t1="$(now_ms)"
CREATED=1
bash "$HERE/restore.sh" --from "$BACKUP" --database "$TARGET" --documents-to "$RESTORED_DOCS"
t2="$(now_ms)"
bash "$HERE/verify.sh" --from "$BACKUP" --database "$TARGET" --documents "$RESTORED_DOCS"
t3="$(now_ms)"

echo
echo "=== Ensaio de restauração ==="
cat "$BACKUP/backup.meta"
echo "restore_database=$TARGET"
echo "backup_seconds=$(elapsed_s "$t0" "$t1")"
echo "restore_seconds=$(elapsed_s "$t1" "$t2")"
echo "verify_seconds=$(elapsed_s "$t2" "$t3")"
echo "total_seconds_cycle=$(elapsed_s "$t0" "$t3")"
