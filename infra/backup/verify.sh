#!/usr/bin/env bash
# Confere um banco restaurado (e, opcionalmente, um diretório de documentos) contra o manifesto
# gravado no backup: contagem e soma de verificação de CADA tabela, schema_migrations idêntico,
# RLS (habilitada, forçada, políticas) idêntica, objetos e privilégios idênticos, documentos por conteúdo.
#
#   infra/backup/verify.sh --from <dir do backup> --database <banco restaurado> [--documents <dir restaurado>]
#
# Sai com código 0 só se tudo conferir.
source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

FROM=""; TARGET=""; DOCS=""
while [ $# -gt 0 ]; do
  case "$1" in
    --from) FROM="$2"; shift 2 ;;
    --database) TARGET="$2"; shift 2 ;;
    --documents) DOCS="$2"; shift 2 ;;
    *) die "argumento desconhecido: $1" ;;
  esac
done
[ -n "$FROM" ] && [ -n "$TARGET" ] || die "uso: verify.sh --from <dir do backup> --database <banco restaurado> [--documents <dir>]"

WORK="$(mktemp -d)"
trap 'remote_cleanup; rm -rf "$WORK"' EXIT
failures=0
check() { # check <descrição> <comando...>
  local label="$1"; shift
  if "$@"; then echo "OK     $label"; else echo "FALHA  $label"; failures=$((failures + 1)); fi
}

check "arquivos do backup íntegros (SHA256SUMS)" checksums_verify "$FROM"

core_dir manifest "$WORK/restored" "$TARGET"

same() { # same <arquivo>: idêntico ao do backup; em caso de diferença mostra as primeiras linhas
  if cmp -s "$FROM/db/$1" "$WORK/restored/$1"; then return 0; fi
  diff "$FROM/db/$1" "$WORK/restored/$1" | head -n 20 >&2 || true
  return 1
}
tables="$(wc -l < "$FROM/db/tables.tsv" | tr -d ' ')"
rows="$(awk -F'\t' '{ s += $2 } END { print s + 0 }' "$FROM/db/tables.tsv")"
check "contagem e soma de verificação de $tables tabelas ($rows linhas)" same tables.tsv
check "schema_migrations idêntico ($(wc -l < "$FROM/db/schema_migrations.tsv" | tr -d ' ') migrações)" same schema_migrations.tsv
check "RLS idêntica (habilitada, forçada e políticas por tabela)" same rls.tsv
check "objetos idênticos (índices, restrições, gatilhos, funções, privilégios)" same objects.tsv

# Além de idêntica à origem, a RLS precisa existir: nenhuma tabela com client_id pode chegar sem ela.
rls_tables="$(awk -F'\t' '$2 == "t" && $3 == "t" && $4 > 0' "$WORK/restored/rls.tsv" | wc -l | tr -d ' ')"
check "RLS presente no banco restaurado ($rls_tables tabelas com RLS habilitada, forçada e com política)" test "$rls_tables" -gt 0

if [ -n "$DOCS" ]; then
  [ -f "$FROM/documents.sha256" ] || die "este backup não contém manifesto de documentos"
  documents_manifest "$DOCS" > "$WORK/documents.sha256"
  docs="$(wc -l < "$FROM/documents.sha256" | tr -d ' ')"
  check "documentos idênticos ao manifesto ($docs arquivos)" cmp -s "$FROM/documents.sha256" "$WORK/documents.sha256"
  documents_check_content "$WORK/documents.sha256" > "$WORK/corrupted.txt"
  check "conteúdo de cada documento corresponde ao seu nome (SHA-256)" test ! -s "$WORK/corrupted.txt"
fi

if [ "$failures" -gt 0 ]; then
  echo "RESULTADO: $failures verificação(ões) falharam — NÃO use este banco" >&2
  exit 1
fi
echo "RESULTADO: todas as verificações passaram"
