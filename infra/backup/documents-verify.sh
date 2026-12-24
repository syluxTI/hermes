#!/usr/bin/env bash
source "$(dirname "${BASH_SOURCE[0]}")/lib/documents-core.sh"

usage() {
  cat <<'TXT'
uso: documents-verify.sh --from <pacote> [--documents <dir>] [--chain-dir <dir>]

Confere um pacote de acervo sem restaurá-lo: integridade dos arquivos de controle, conteúdo de
cada objeto contra o próprio nome, resolução de todas as chaves do manifesto na cadeia e coerência
das contagens. Com --documents, confere também um acervo já restaurado contra o manifesto.
Sai com código 0 só se tudo conferir.
TXT
}

FROM=""; DOCS=""; CHAIN_DIR=""
while [ $# -gt 0 ]; do
  case "$1" in
    --from) FROM="$2"; shift 2 ;;
    --documents) DOCS="$2"; shift 2 ;;
    --chain-dir) CHAIN_DIR="$2"; shift 2 ;;
    --help|-h) usage; exit 0 ;;
    *) usage >&2; die "argumento desconhecido: $1" ;;
  esac
done
[ -n "$FROM" ] || { usage >&2; die "uso: documents-verify.sh --from <pacote> [--documents <dir>]"; }
[ -d "$FROM" ] || die "pacote não encontrado: $FROM"

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
failures=0
check() {
  local label="$1"; shift
  if "$@"; then echo "OK     $label"; else echo "FALHA  $label"; failures=$((failures + 1)); fi
}

: > "$WORK/map.raw"
chain=()
while IFS= read -r pkg; do
  chain+=("$pkg")
done < <(docs_chain "$FROM" "$CHAIN_DIR")

for pkg in "${chain[@]}"; do
  check "arquivos de controle íntegros ($(basename "$pkg"))" docs_sums_verify "$pkg"
  awk -F'\t' '{ print $1 "  " $1 }' "$pkg/objects.tsv" > "$WORK/objects.check"
  check "conteúdo dos $(wc -l < "$pkg/objects.tsv" | tr -d ' ') objeto(s) corresponde ao próprio nome ($(basename "$pkg"))" \
    bash -c 'cd "$1/objects" && sha256sum --check --quiet --strict "$2"' _ "$pkg" "$WORK/objects.check"
  (cd "$pkg/objects" && find . -maxdepth 1 -type f -printf '%P\n') |
    awk -v p="$pkg" '{ print $1 "\t" p "/objects/" $1 }' >> "$WORK/map.raw"
done

LC_ALL=C sort -t "$DOCS_TAB" -k1,1 -u "$WORK/map.raw" | awk -F'\t' '!seen[$1]++' > "$WORK/map.tsv"
awk -F'\t' '{ print $2 "\t" $1 }' "$FROM/manifest.tsv" | LC_ALL=C sort -t "$DOCS_TAB" -k1,1 > "$WORK/wanted.tsv"
LC_ALL=C join -t "$DOCS_TAB" -v 1 -j 1 "$WORK/wanted.tsv" "$WORK/map.tsv" | cut -f2 > "$WORK/ausentes.txt"
check "todas as $(wc -l < "$FROM/manifest.tsv" | tr -d ' ') chaves do manifesto resolvem na cadeia de ${#chain[@]} pacote(s)" \
  test ! -s "$WORK/ausentes.txt"
if [ -s "$WORK/ausentes.txt" ]; then head -n 20 "$WORK/ausentes.txt" >&2; fi

check "manifesto com o SHA-256 declarado em package.meta" \
  test "$(docs_meta "$FROM" manifest_sha256)" = "$(sha256sum "$FROM/manifest.tsv" | awk '{print $1}')"
check "contagem de arquivos igual à declarada em package.meta" \
  test "$(docs_meta "$FROM" files_total)" = "$(wc -l < "$FROM/manifest.tsv" | tr -d ' ')"
check "total de bytes igual ao declarado em package.meta" \
  test "$(docs_meta "$FROM" bytes_total)" = "$(awk -F'\t' '{ s += $3 } END { print s + 0 }' "$FROM/manifest.tsv")"
docs_check_addressing "$FROM/manifest.tsv" > "$WORK/enderecamento.txt"
check "chave de cada arquivo do manifesto corresponde ao seu SHA-256" test ! -s "$WORK/enderecamento.txt"

if [ -n "$DOCS" ]; then
  docs_inventory "$DOCS" "$WORK/restaurado.tsv"
  check "acervo em $DOCS idêntico ao manifesto (chave, SHA-256 e tamanho)" \
    cmp -s "$FROM/manifest.tsv" "$WORK/restaurado.tsv"
  cmp -s "$FROM/manifest.tsv" "$WORK/restaurado.tsv" ||
    diff "$FROM/manifest.tsv" "$WORK/restaurado.tsv" | head -n 20 >&2 || true
fi

if [ "$failures" -gt 0 ]; then
  echo "RESULTADO: $failures verificação(ões) falharam — pacote recusado" >&2
  exit 1
fi
echo "RESULTADO: todas as verificações passaram"
