#!/usr/bin/env bash
# Restauração de um backup do Hermes em um banco NOVO (e, opcionalmente, dos documentos em um
# diretório novo). Nunca restaura por cima de banco ou diretório existente: a troca do banco em uso
# é uma decisão separada, tomada depois de verify.sh passar (ver docs/runbooks/backup-restore.md).
#
#   infra/backup/restore.sh --from <dir do backup> --database <banco novo> [--documents-to <dir novo>]
source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

FROM=""; TARGET=""; DOCS_TO=""
while [ $# -gt 0 ]; do
  case "$1" in
    --from) FROM="$2"; shift 2 ;;
    --database) TARGET="$2"; shift 2 ;;
    --documents-to) DOCS_TO="$2"; shift 2 ;;
    *) die "argumento desconhecido: $1" ;;
  esac
done
[ -n "$FROM" ] && [ -n "$TARGET" ] || die "uso: restore.sh --from <dir do backup> --database <banco novo> [--documents-to <dir novo>]"
[ -f "$FROM/db/db.dump" ] || die "backup inválido: $FROM/db/db.dump não existe"
[ "$TARGET" != "$SOURCE_DATABASE" ] || die "o destino não pode ser o banco em uso ($SOURCE_DATABASE)"

trap remote_cleanup EXIT
log "conferindo a integridade dos arquivos do backup"
checksums_verify "$FROM" || die "o backup está corrompido (SHA256SUMS não confere)"

if [ -s "$FROM/db/referential.tsv" ]; then
  echo "Referências órfãs no despejo (tabela, coluna(s), tabela referenciada, restrição, linhas):" >&2
  cat "$FROM/db/referential.tsv" >&2
  die "o pg_restore falharia ao recriar essas restrições; corrija na origem e refaça o backup (detalhes em $FROM/REFERENCIAS_ORFAS.txt)"
fi

started="$(now_ms)"
log "restaurando em $TARGET (banco novo)"
core_restore "$FROM/db/db.dump" "$TARGET"
log "banco restaurado em $(elapsed_s "$started" "$(now_ms)") s"

if [ -n "$DOCS_TO" ]; then
  [ -d "$FROM/documents" ] || die "este backup não contém documentos"
  if [ -e "$DOCS_TO" ] && [ -n "$(ls -A "$DOCS_TO" 2> /dev/null)" ]; then
    die "o diretório $DOCS_TO não está vazio; os documentos só são restaurados em diretório novo ou vazio"
  fi
  mkdir -p "$DOCS_TO"
  (cd "$FROM/documents" && tar -cf - .) | tar -xf - -C "$DOCS_TO"
  log "documentos restaurados em $DOCS_TO"
fi
log "restauração concluída; rode verify.sh antes de usar o resultado"
