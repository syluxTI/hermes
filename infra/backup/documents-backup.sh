#!/usr/bin/env bash
source "$(dirname "${BASH_SOURCE[0]}")/lib/documents-core.sh"

usage() {
  cat <<'TXT'
uso: documents-backup.sh [--documents <raiz>] [--dest <dir>] [--base <pacote|auto|nenhum>] [--full]

Gera um pacote verificável do acervo de documentos do driver de volume em
<dest>/hermes-documents-<UTC>/ e imprime o caminho em stdout.

  --documents  raiz do acervo (padrão: HERMES_STORAGE_ROOT ou infra/docker/data/documents)
  --dest       diretório onde o pacote é criado (padrão: infra/backup/out)
  --base       pacote anterior cujos objetos não precisam ser reenviados;
               "auto" (padrão) usa o pacote mais recente em <dest>; "nenhum" força pacote completo
  --full       o mesmo que --base nenhum
TXT
}

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
DOCUMENTS="${HERMES_STORAGE_ROOT:-$REPO_ROOT/infra/docker/data/documents}"
DEST="$REPO_ROOT/infra/backup/out"
BASE="auto"
while [ $# -gt 0 ]; do
  case "$1" in
    --documents) DOCUMENTS="$2"; shift 2 ;;
    --dest) DEST="$2"; shift 2 ;;
    --base) BASE="$2"; shift 2 ;;
    --full) BASE="nenhum"; shift ;;
    --help|-h) usage; exit 0 ;;
    *) usage >&2; die "argumento desconhecido: $1" ;;
  esac
done

[ -d "$DOCUMENTS" ] || die "raiz do acervo não encontrada: $DOCUMENTS"
DOCUMENTS="$(cd "$DOCUMENTS" && pwd)"
mkdir -p "$DEST"
DEST="$(cd "$DEST" && pwd)"

BASE_PKG=""
case "$BASE" in
  nenhum|none|"") BASE_PKG="" ;;
  auto)
    BASE_PKG="$(find "$DEST" -mindepth 1 -maxdepth 1 -type d -name 'hermes-documents-*' |
      LC_ALL=C sort | tail -n 1)"
    ;;
  *)
    BASE_PKG="$BASE"
    [ -d "$BASE_PKG" ] || BASE_PKG="$DEST/$BASE"
    [ -d "$BASE_PKG" ] || die "pacote base não encontrado: $BASE"
    ;;
esac

STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
OUT="$DEST/hermes-documents-$STAMP"
SEQ=1
while [ -e "$OUT" ]; do
  SEQ=$((SEQ + 1))
  [ "$SEQ" -le 99 ] || die "já existem 99 pacotes com o carimbo $STAMP em $DEST"
  STAMP="$(date -u +%Y%m%dT%H%M%SZ)-$(printf '%02d' "$SEQ")"
  OUT="$DEST/hermes-documents-$STAMP"
done
WORK="$(mktemp -d)"
FINISHED=0
cleanup() {
  local status=$?
  rm -rf "$WORK"
  if [ "$FINISHED" != 1 ] && [ -d "$OUT" ]; then
    rm -rf "$OUT"
    echo "pacote incompleto removido: $OUT" >&2
  fi
  exit "$status"
}
trap cleanup EXIT

mkdir -p "$OUT/objects"
chmod 700 "$OUT" 2> /dev/null || true
started="$(now_ms)"

log "inventariando o acervo em $DOCUMENTS"
docs_inventory "$DOCUMENTS" "$OUT/manifest.tsv"
docs_check_addressing "$OUT/manifest.tsv" > "$WORK/corrompidos.txt"
if [ -s "$WORK/corrompidos.txt" ]; then
  cp "$WORK/corrompidos.txt" "$DEST/hermes-documents-$STAMP.CORROMPIDOS.txt"
  die "documentos corrompidos NA ORIGEM (conteúdo não corresponde ao nome); lista em $DEST/hermes-documents-$STAMP.CORROMPIDOS.txt"
fi
inventoried="$(now_ms)"

awk -F'\t' '!seen[$2]++ { print $2 "\t" $3 "\t" $1 }' "$OUT/manifest.tsv" |
  LC_ALL=C sort -t "$DOCS_TAB" -k1,1 > "$WORK/objects-all.tsv"

: > "$WORK/have.tsv"
CHAIN_LENGTH=0
if [ -n "$BASE_PKG" ]; then
  log "reaproveitando objetos da cadeia que termina em $(basename "$BASE_PKG")"
  while IFS= read -r pkg; do
    docs_sums_verify "$pkg" || die "o pacote base $pkg está corrompido (SHA256SUMS não confere)"
    cut -f1 "$pkg/objects.tsv" >> "$WORK/have.tsv"
    CHAIN_LENGTH=$((CHAIN_LENGTH + 1))
  done < <(docs_chain "$BASE_PKG")
  LC_ALL=C sort -u "$WORK/have.tsv" -o "$WORK/have.tsv"
fi

LC_ALL=C join -t "$DOCS_TAB" -v 1 -j 1 "$WORK/objects-all.tsv" "$WORK/have.tsv" > "$WORK/objects-new.tsv"

log "copiando $(wc -l < "$WORK/objects-new.tsv" | tr -d ' ') objeto(s) novo(s)"
awk -F'	' -v direto="$WORK/direto.lst" -v avulso="$WORK/avulso.tsv" '
  { n = split($3, p, "/")
    if (p[n] == $1 && $3 ~ /^([A-Za-z0-9_.-]+\/)*sha256\/[0-9a-f][0-9a-f]\/[0-9a-f][0-9a-f]\/[0-9a-f]+$/)
      print $3 > direto
    else
      print > avulso }' "$WORK/objects-new.tsv"
if [ -s "$WORK/direto.lst" ]; then
  (cd "$DOCUMENTS" && tar --no-recursion -T "$WORK/direto.lst" -cf -) |
    tar -xf - -C "$OUT/objects" --transform 's#.*/##'
fi
if [ -s "$WORK/avulso.tsv" ]; then
  while IFS="$DOCS_TAB" read -r sum size key; do
    cp -- "$DOCUMENTS/$key" "$OUT/objects/$sum"
  done < "$WORK/avulso.tsv"
fi

cut -f1,2 "$WORK/objects-new.tsv" > "$OUT/objects.tsv"
awk -F'\t' '{ print $1 "  " $1 }' "$OUT/objects.tsv" > "$WORK/objects.check"
(cd "$OUT/objects" && sha256sum --check --quiet --strict "$WORK/objects.check") ||
  die "os objetos copiados para o pacote não correspondem ao próprio hash"

copied="$(now_ms)"
objects_all="$(wc -l < "$WORK/objects-all.tsv" | tr -d ' ')"
objects_new="$(wc -l < "$OUT/objects.tsv" | tr -d ' ')"
bytes_new="$(awk -F'\t' '{ s += $2 } END { print s + 0 }' "$OUT/objects.tsv")"
bytes_all="$(awk -F'\t' '{ s += $2 } END { print s + 0 }' "$WORK/objects-all.tsv")"

if [ "$objects_all" = "$objects_new" ]; then
  BASE_PKG=""
  CHAIN_LENGTH=0
fi

{
  echo "created_at_utc=$STAMP"
  echo "source_root=$DOCUMENTS"
  if [ -n "$BASE_PKG" ]; then echo "mode=incremental"; else echo "mode=full"; fi
  echo "base_package=$([ -n "$BASE_PKG" ] && basename "$BASE_PKG" || echo "")"
  echo "chain_length=$((CHAIN_LENGTH + 1))"
  echo "files_total=$(wc -l < "$OUT/manifest.tsv" | tr -d ' ')"
  echo "bytes_total=$(awk -F'\t' '{ s += $3 } END { print s + 0 }' "$OUT/manifest.tsv")"
  echo "objects_total=$objects_all"
  echo "objects_bytes_total=$bytes_all"
  echo "objects_in_package=$objects_new"
  echo "objects_bytes_in_package=$bytes_new"
  echo "objects_reused=$((objects_all - objects_new))"
  echo "objects_bytes_reused=$((bytes_all - bytes_new))"
  echo "manifest_sha256=$(sha256sum "$OUT/manifest.tsv" | awk '{print $1}')"
  echo "inventory_seconds=$(elapsed_s "$started" "$inventoried")"
  echo "copy_seconds=$(elapsed_s "$inventoried" "$copied")"
  echo "total_seconds=$(elapsed_s "$started" "$copied")"
} > "$OUT/package.meta"
docs_sums_write "$OUT"

FINISHED=1
log "pacote concluído em $(elapsed_s "$started" "$copied") s: $OUT"
echo "$OUT"
