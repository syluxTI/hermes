#!/usr/bin/env bash
set -euo pipefail

export MSYS_NO_PATHCONV=1
export MSYS2_ARG_CONV_EXCL='*'

DOCS_TAB="$(printf '\t')"

die() { echo "ERRO: $*" >&2; exit 1; }
log() { echo "[$(date -u +%H:%M:%S)] $*" >&2; }
now_ms() { date +%s%3N; }
elapsed_s() { awk -v a="$1" -v b="$2" 'BEGIN { printf "%.1f", (b - a) / 1000 }'; }

docs_find() {
  find . -type f -not -path './tmp/*' -not -path './documents/tmp/*' "$@"
}

docs_inventory() {
  local root="$1" out="$2" work
  [ -d "$root" ] || die "diretório de documentos não encontrado: $root"
  work="$(mktemp -d)"
  (cd "$root" && docs_find -printf '%P\t%s\n') | LC_ALL=C sort -t "$DOCS_TAB" -k1,1 > "$work/sizes.tsv"
  (cd "$root" && docs_find -print0 | LC_ALL=C sort -z | xargs -0 -r sha256sum) |
    sed 's#^\([0-9a-f]\{64\}\) [ *]\./#\1\t#' |
    awk -F'\t' '{ print $2 "\t" $1 }' | LC_ALL=C sort -t "$DOCS_TAB" -k1,1 > "$work/hashes.tsv"
  LC_ALL=C join -t "$DOCS_TAB" -j 1 "$work/hashes.tsv" "$work/sizes.tsv" > "$out"
  local files sums joined
  files="$(wc -l < "$work/sizes.tsv" | tr -d ' ')"
  sums="$(wc -l < "$work/hashes.tsv" | tr -d ' ')"
  joined="$(wc -l < "$out" | tr -d ' ')"
  rm -rf "$work"
  [ "$files" = "$sums" ] && [ "$sums" = "$joined" ] ||
    die "inventário inconsistente em $root: $files arquivos, $sums somas, $joined linhas no manifesto"
}

docs_check_addressing() {
  awk -F'\t' '{ n = split($1, p, "/"); name = p[n]
                if ($1 ~ /(^|\/)sha256\/[0-9a-f][0-9a-f]\/[0-9a-f][0-9a-f]\/[0-9a-f]+$/ && name != $2) print $1 }' "$1"
}

docs_meta() {
  local pkg="$1" key="$2"
  [ -f "$pkg/package.meta" ] || die "pacote inválido (sem package.meta): $pkg"
  awk -F= -v k="$key" '$1 == k { print substr($0, length(k) + 2); exit }' "$pkg/package.meta"
}

docs_sums_write() {
  (cd "$1" && find . -maxdepth 1 -type f -not -name SHA256SUMS -print0 |
    LC_ALL=C sort -z | xargs -0 -r sha256sum | sed 's#  \./#  #; s# \*\./#  #' > SHA256SUMS)
}

docs_sums_verify() {
  [ -f "$1/SHA256SUMS" ] || die "pacote sem SHA256SUMS: $1"
  (cd "$1" && sha256sum --check --quiet --strict SHA256SUMS)
}

docs_chain() {
  local pkg="$1"
  local chain_dir="${2:-}"
  local cur="$pkg"
  local hops=0 base parent
  while [ -n "$cur" ]; do
    [ -d "$cur" ] || die "pacote ausente: $cur"
    [ -f "$cur/manifest.tsv" ] || die "pacote inválido (sem manifest.tsv): $cur"
    echo "$cur"
    hops=$((hops + 1))
    [ "$hops" -le 64 ] || die "cadeia de pacotes com mais de 64 elos: interrompida"
    base="$(docs_meta "$cur" base_package)"
    if [ -z "$base" ]; then
      cur=""
    else
      parent="${chain_dir:-$(cd "$(dirname "$cur")" && pwd)}"
      cur="$parent/$base"
      [ -d "$cur" ] || die "pacote base ausente: $cur (a cadeia incremental precisa estar completa; use --chain-dir)"
    fi
  done
}

docs_object_path() {
  local sum="$1"; shift
  local pkg
  for pkg in "$@"; do
    if [ -f "$pkg/objects/$sum" ]; then echo "$pkg/objects/$sum"; return 0; fi
  done
  return 1
}
