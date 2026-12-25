#!/usr/bin/env bash
source "$(dirname "${BASH_SOURCE[0]}")/lib/documents-core.sh"

usage() {
  cat <<'TXT'
uso: documents-restore.sh --from <pacote> --to <dir novo ou vazio> [--chain-dir <dir>]

Restaura o acervo de documentos de um pacote (e, se ele for incremental, da sua cadeia de
pacotes base) em um diretório novo. Cada arquivo restaurado é conferido contra o manifesto
(chave, SHA-256 e tamanho); qualquer divergência recusa o pacote e remove o que foi escrito.

  --from       pacote hermes-documents-<UTC>
  --to         diretório de destino, que precisa não existir ou estar vazio
  --chain-dir  onde procurar os pacotes base (padrão: o diretório que contém --from)
TXT
}

FROM=""; TO=""; CHAIN_DIR=""
while [ $# -gt 0 ]; do
  case "$1" in
    --from) FROM="$2"; shift 2 ;;
    --to) TO="$2"; shift 2 ;;
    --chain-dir) CHAIN_DIR="$2"; shift 2 ;;
    --help|-h) usage; exit 0 ;;
    *) usage >&2; die "argumento desconhecido: $1" ;;
  esac
done
[ -n "$FROM" ] && [ -n "$TO" ] || { usage >&2; die "uso: documents-restore.sh --from <pacote> --to <dir novo>"; }
[ -d "$FROM" ] || die "pacote não encontrado: $FROM"
if [ -e "$TO" ] && [ -n "$(ls -A "$TO" 2> /dev/null)" ]; then
  die "o diretório $TO não está vazio; o acervo só é restaurado em diretório novo ou vazio"
fi

WORK="$(mktemp -d)"
RESTORED=0
cleanup() {
  local status=$?
  rm -rf "$WORK"
  if [ "$RESTORED" != 1 ] && [ -d "$TO" ]; then
    rm -rf "$TO"
    echo "restauração incompleta removida: $TO" >&2
  fi
  exit "$status"
}
trap cleanup EXIT

started="$(now_ms)"
log "conferindo a integridade da cadeia de pacotes"
: > "$WORK/map.raw"
chain=()
while IFS= read -r pkg; do
  docs_sums_verify "$pkg" || die "pacote corrompido (SHA256SUMS não confere): $pkg"
  chain+=("$pkg")
  (cd "$pkg/objects" && find . -maxdepth 1 -type f -printf '%P\n') |
    awk -v p="$pkg" '{ print $1 "\t" p "/objects/" $1 }' >> "$WORK/map.raw"
done < <(docs_chain "$FROM" "$CHAIN_DIR")
log "cadeia com ${#chain[@]} pacote(s)"

LC_ALL=C sort -t "$DOCS_TAB" -k1,1 "$WORK/map.raw" | awk -F'\t' '!seen[$1]++' > "$WORK/map.tsv"
awk -F'\t' '{ print $2 "\t" $1 }' "$FROM/manifest.tsv" | LC_ALL=C sort -t "$DOCS_TAB" -k1,1 > "$WORK/wanted.tsv"
LC_ALL=C join -t "$DOCS_TAB" -v 1 -j 1 "$WORK/wanted.tsv" "$WORK/map.tsv" | cut -f2 > "$WORK/ausentes.txt"
if [ -s "$WORK/ausentes.txt" ]; then
  head -n 20 "$WORK/ausentes.txt" >&2
  die "$(wc -l < "$WORK/ausentes.txt" | tr -d ' ') arquivo(s) do manifesto não têm objeto na cadeia: pacote recusado"
fi

LC_ALL=C join -t "$DOCS_TAB" -j 1 "$WORK/wanted.tsv" "$WORK/map.tsv" | cut -f2,3 > "$WORK/plano.tsv"
mkdir -p "$TO"
TO="$(cd "$TO" && pwd)"
awk -F'\t' '{ n = split($1, p, "/"); if (n > 1) { sub(/\/[^\/]*$/, "", $1); print $1 } }' "$WORK/plano.tsv" |
  LC_ALL=C sort -u | (cd "$TO" && xargs -r -d '\n' mkdir -p)

log "restaurando $(wc -l < "$WORK/plano.tsv" | tr -d ' ') arquivo(s) em $TO"
while IFS="$DOCS_TAB" read -r key src; do
  cp -- "$src" "$TO/$key"
done < "$WORK/plano.tsv"
copied="$(now_ms)"

log "conferindo cada arquivo restaurado contra o manifesto"
docs_inventory "$TO" "$WORK/restaurado.tsv"
if ! cmp -s "$FROM/manifest.tsv" "$WORK/restaurado.tsv"; then
  diff "$FROM/manifest.tsv" "$WORK/restaurado.tsv" | head -n 20 >&2 || true
  die "o acervo restaurado não corresponde ao manifesto (chave, SHA-256 ou tamanho): pacote recusado"
fi
docs_check_addressing "$WORK/restaurado.tsv" > "$WORK/corrompidos.txt"
if [ -s "$WORK/corrompidos.txt" ]; then
  head -n 20 "$WORK/corrompidos.txt" >&2
  die "arquivo restaurado cujo conteúdo não corresponde ao próprio nome: pacote recusado"
fi
verified="$(now_ms)"

RESTORED=1
echo "restore_files=$(wc -l < "$FROM/manifest.tsv" | tr -d ' ')"
echo "restore_bytes=$(awk -F'\t' '{ s += $3 } END { print s + 0 }' "$FROM/manifest.tsv")"
echo "restore_chain_length=${#chain[@]}"
echo "restore_copy_seconds=$(elapsed_s "$started" "$copied")"
echo "restore_verify_seconds=$(elapsed_s "$copied" "$verified")"
echo "restore_total_seconds=$(elapsed_s "$started" "$verified")"
echo "RESULTADO: acervo restaurado em $TO e conferido contra o manifesto"
