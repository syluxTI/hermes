#!/usr/bin/env bash
# Funções comuns dos scripts de backup do Hermes. Não execute diretamente: é carregado pelos demais.
#
# Dois modos (HERMES_BACKUP_MODE):
#   docker (padrão) — ambiente local: as ferramentas do PostgreSQL rodam dentro do contêiner
#                     HERMES_PG_CONTAINER (padrão hermes-postgres) como HERMES_PG_USER/HERMES_PG_DATABASE.
#   direct          — as ferramentas (cliente PostgreSQL 17) estão nesta máquina e a conexão vem das
#                     variáveis da libpq (PGHOST, PGPORT, PGUSER, PGPASSWORD, PGDATABASE).
set -euo pipefail

# Git Bash no Windows reescreve argumentos que parecem caminho ao chamar docker.exe. Os scripts só
# trocam dados com o contêiner por fluxo (stdin/stdout), então a conversão é desligada por inteiro.
export MSYS_NO_PATHCONV=1
export MSYS2_ARG_CONV_EXCL='*'

HERMES_BACKUP_MODE="${HERMES_BACKUP_MODE:-docker}"
HERMES_PG_CONTAINER="${HERMES_PG_CONTAINER:-hermes-postgres}"
HERMES_PG_USER="${HERMES_PG_USER:-hermes}"
HERMES_PG_DATABASE="${HERMES_PG_DATABASE:-hermes}"

LIB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
RUN_ID="$(date -u +%Y%m%dT%H%M%SZ)-$$"
REMOTE_DIR="/tmp/hermes-backup-$RUN_ID"
REMOTE_READY=0

die() { echo "ERRO: $*" >&2; exit 1; }
log() { echo "[$(date -u +%H:%M:%S)] $*" >&2; }
now_ms() { date +%s%3N; }
elapsed_s() { awk -v a="$1" -v b="$2" 'BEGIN { printf "%.1f", (b - a) / 1000 }'; }

case "$HERMES_BACKUP_MODE" in
  docker)
    command -v docker > /dev/null || die "docker não encontrado (use HERMES_BACKUP_MODE=direct com cliente PostgreSQL local)"
    SOURCE_DATABASE="$HERMES_PG_DATABASE"
    ;;
  direct)
    for tool in psql pg_dump pg_restore createdb dropdb; do
      command -v "$tool" > /dev/null || die "$tool não encontrado no PATH (modo direct exige cliente PostgreSQL 17)"
    done
    SOURCE_DATABASE="${PGDATABASE:?defina PGDATABASE no modo direct}"
    ;;
  *) die "HERMES_BACKUP_MODE deve ser docker ou direct" ;;
esac

in_container() { docker exec -i -e PGUSER="$HERMES_PG_USER" -e PGDATABASE="$HERMES_PG_DATABASE" "$HERMES_PG_CONTAINER" "$@"; }

# Prepara, no modo docker, o diretório de trabalho e o núcleo dentro do contêiner.
remote_prepare() {
  [ "$HERMES_BACKUP_MODE" = docker ] || return 0
  [ "$REMOTE_READY" = 1 ] && return 0
  in_container sh -c "mkdir -p '$REMOTE_DIR' && tr -d '\r' > '$REMOTE_DIR/db-core.sh'" < "$LIB_DIR/db-core.sh"
  REMOTE_READY=1
}

remote_cleanup() {
  [ "$HERMES_BACKUP_MODE" = docker ] && [ "$REMOTE_READY" = 1 ] || return 0
  in_container rm -rf "$REMOTE_DIR" < /dev/null || true
  REMOTE_READY=0
}

# core <subcomando> [args]: executa o núcleo de banco onde estão as ferramentas.
core() {
  if [ "$HERMES_BACKUP_MODE" = docker ]; then
    remote_prepare
    in_container bash "$REMOTE_DIR/db-core.sh" "$@" < /dev/null
  else
    bash "$LIB_DIR/db-core.sh" "$@" < /dev/null
  fi
}

# core_dir <subcomando> <dir local> [args]: como core, para subcomandos que escrevem arquivos num
# diretório (dump, manifest); no modo docker o resultado é trazido do contêiner por fluxo tar.
core_dir() {
  local sub="$1" local_dir="$2"; shift 2
  mkdir -p "$local_dir"
  if [ "$HERMES_BACKUP_MODE" = docker ]; then
    remote_prepare
    local remote_out="$REMOTE_DIR/out-$sub"
    in_container bash "$REMOTE_DIR/db-core.sh" "$sub" "$remote_out" "$@" < /dev/null
    in_container tar -C "$remote_out" -cf - . < /dev/null | tar -xf - -C "$local_dir"
    in_container rm -rf "$remote_out" < /dev/null
  else
    bash "$LIB_DIR/db-core.sh" "$sub" "$local_dir" "$@" < /dev/null
  fi
}

# core_restore <dump local> <banco novo>
core_restore() {
  local dump="$1" target="$2"
  if [ "$HERMES_BACKUP_MODE" = docker ]; then
    remote_prepare
    in_container sh -c "cat > '$REMOTE_DIR/restore.dump'" < "$dump"
    in_container bash "$REMOTE_DIR/db-core.sh" restore "$REMOTE_DIR/restore.dump" "$target" < /dev/null
    in_container rm -f "$REMOTE_DIR/restore.dump" < /dev/null
  else
    bash "$LIB_DIR/db-core.sh" restore "$dump" "$target" < /dev/null
  fi
}

# documents_manifest <raiz>: uma linha "sha256  caminho" por arquivo, em ordem estável. Diretórios
# de temporários (tmp/) ficam de fora: guardam gravações em curso, não documentos.
documents_manifest() {
  local root="$1"
  [ -d "$root" ] || die "diretório de documentos não encontrado: $root"
  (cd "$root" && find . -type f -not -path './tmp/*' -not -path './documents/tmp/*' -print0 |
    LC_ALL=C sort -z | xargs -0 -r sha256sum | sed 's#  \./#  #; s# \*\./#  #')
}

# documents_check_content <manifesto>: no armazenamento endereçado por conteúdo o nome do arquivo É
# o SHA-256 do conteúdo. Lista os arquivos cujo conteúdo não corresponde ao nome (corrompidos).
documents_check_content() {
  awk '{ hash = $1; path = $2; n = split(path, parts, "/"); name = parts[n];
         if (path ~ /(^|\/)sha256\/[0-9a-f][0-9a-f]\/[0-9a-f][0-9a-f]\/[0-9a-f]+$/ && name != hash) print path }' "$1"
}

# checksums_write <dir>: grava SHA256SUMS de tudo que há no backup, exceto a árvore de documentos
# (coberta por documents.sha256) e o próprio arquivo.
checksums_write() {
  (cd "$1" && find . -type f -not -path './documents/*' -not -name SHA256SUMS -print0 |
    LC_ALL=C sort -z | xargs -0 -r sha256sum | sed 's#  \./#  #; s# \*\./#  #' > SHA256SUMS)
}

checksums_verify() {
  (cd "$1" && sha256sum --check --quiet --strict SHA256SUMS)
}
