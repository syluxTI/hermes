#!/usr/bin/env bash
# Backup do Hermes: despejo consistente do PostgreSQL (formato custom) + cópia do diretório de
# documentos, com manifesto e somas de verificação por conteúdo.
#
#   infra/backup/backup.sh [--dest <dir>] [--documents <raiz do storage>] [--no-documents]
#
# Padrões: --dest infra/backup/out (ignorado pelo git) e --documents $HERMES_STORAGE_ROOT ou
# infra/docker/data/documents. Imprime em stdout o caminho do backup criado.
# O backup contém dado de cliente: guarde-o cifrado e fora da máquina de origem.
source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

REPO_ROOT="$(cd "$LIB_DIR/../../.." && pwd)"
DEST="$REPO_ROOT/infra/backup/out"
DOCUMENTS="${HERMES_STORAGE_ROOT:-$REPO_ROOT/infra/docker/data/documents}"
WITH_DOCUMENTS=1
while [ $# -gt 0 ]; do
  case "$1" in
    --dest) DEST="$2"; shift 2 ;;
    --documents) DOCUMENTS="$2"; shift 2 ;;
    --no-documents) WITH_DOCUMENTS=0; shift ;;
    *) die "argumento desconhecido: $1" ;;
  esac
done

trap remote_cleanup EXIT
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
OUT="$DEST/hermes-backup-$STAMP"
[ ! -e "$OUT" ] || die "o destino já existe: $OUT"
mkdir -p "$OUT/db"
chmod 700 "$OUT" 2> /dev/null || true

started="$(now_ms)"
log "despejando o banco $SOURCE_DATABASE (instantâneo único para despejo e manifesto)"
core_dir dump "$OUT/db"
db_done="$(now_ms)"
[ -s "$OUT/db/db.dump" ] || die "despejo vazio"
[ -s "$OUT/db/tables.tsv" ] || die "manifesto de tabelas vazio"
# O despejo atravessou um fluxo: confere que chegou íntegro.
expected_sha="$(sed -n 's/^dump_sha256=//p' "$OUT/db/db.meta")"
actual_sha="$(sha256sum "$OUT/db/db.dump" | awk '{print $1}')"
[ "$expected_sha" = "$actual_sha" ] || die "o despejo chegou corrompido (SHA-256 difere do calculado na origem)"

doc_files=0; doc_bytes=0; doc_status="não incluídos (--no-documents)"
if [ "$WITH_DOCUMENTS" = 1 ]; then
  log "copiando documentos de $DOCUMENTS"
  documents_manifest "$DOCUMENTS" > "$OUT/documents.source.sha256"
  corrupted="$(documents_check_content "$OUT/documents.source.sha256")"
  if [ -n "$corrupted" ]; then
    printf '%s\n' "$corrupted" > "$OUT/documents.CORROMPIDOS.txt"
    die "documentos corrompidos NA ORIGEM (conteúdo não corresponde ao nome); lista em $OUT/documents.CORROMPIDOS.txt"
  fi
  mkdir -p "$OUT/documents"
  (cd "$DOCUMENTS" && tar --exclude='./tmp' --exclude='./documents/tmp' -cf - .) | tar -xf - -C "$OUT/documents"
  documents_manifest "$OUT/documents" > "$OUT/documents.sha256"
  if ! cmp -s "$OUT/documents.source.sha256" "$OUT/documents.sha256"; then
    die "a cópia dos documentos difere da origem (compare documents.source.sha256 e documents.sha256 em $OUT)"
  fi
  rm -f "$OUT/documents.source.sha256"
  doc_files="$(wc -l < "$OUT/documents.sha256" | tr -d ' ')"
  doc_bytes="$(du -sb "$OUT/documents" 2> /dev/null | awk '{print $1}')"
  doc_status="copiados e conferidos por conteúdo"
fi
finished="$(now_ms)"

{
  echo "created_at_utc=$STAMP"
  echo "mode=$HERMES_BACKUP_MODE"
  cat "$OUT/db/db.meta"
  echo "tables=$(wc -l < "$OUT/db/tables.tsv" | tr -d ' ')"
  echo "rows_total=$(awk -F'\t' '{ s += $2 } END { print s + 0 }' "$OUT/db/tables.tsv")"
  echo "schema_version=$(tail -n 1 "$OUT/db/schema_migrations.tsv" | cut -f1)"
  echo "documents=$doc_status"
  echo "document_files=$doc_files"
  echo "document_bytes=$doc_bytes"
  echo "db_seconds=$(elapsed_s "$started" "$db_done")"
  echo "documents_seconds=$(elapsed_s "$db_done" "$finished")"
  echo "total_seconds=$(elapsed_s "$started" "$finished")"
} > "$OUT/backup.meta"
checksums_write "$OUT"

log "backup concluído em $(elapsed_s "$started" "$finished") s: $OUT"
echo "$OUT"
