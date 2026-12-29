#!/usr/bin/env bash
# Núcleo de banco do backup do Hermes. Roda ONDE estão as ferramentas do PostgreSQL (psql, pg_dump,
# pg_restore, createdb, dropdb): dentro do contêiner `hermes-postgres` no ambiente local, ou numa
# máquina de operação com cliente PostgreSQL 17 quando o banco é gerenciado.
#
# A conexão vem das variáveis padrão da libpq (PGHOST, PGPORT, PGUSER, PGPASSWORD, PGDATABASE).
# O usuário precisa ser superusuário ou ter BYPASSRLS: com RLS forçada, um papel comum despejaria
# só as linhas do próprio escopo (o pg_dump aborta nesse caso, em vez de gerar um backup parcial).
#
# Subcomandos:
#   dump <dir> [--no-referential-check]
#                              despejo consistente + manifesto + conferência de integridade
#                              referencial, tudo tirado do MESMO instantâneo
#   manifest <dir> <banco>     manifesto de um banco (usado para conferir a restauração)
#   restore <dump> <banco>     restaura em um banco NOVO; recusa se o banco já existir
#   drop <banco>               remove um banco temporário de teste (só nomes hermes_restore_test_*)
set -euo pipefail

die() { echo "ERRO: $*" >&2; exit 1; }

# SQL do manifesto. Roda dentro de uma transação já aberta (dump) ou sozinho (conferência).
# Cada tabela vira uma linha: nome, contagem, soma de verificação do conteúdo. A soma é a adição dos
# 60 primeiros bits do MD5 de cada linha: independe da ordem e usa memória constante.
manifest_sql() {
  local dir="$1"
  cat <<SQL
\\pset format unaligned
\\pset tuples_only on
\\pset fieldsep '\\t'
\\o $dir/tables.tsv
SELECT format('SELECT %L, count(*), COALESCE(sum((''x'' || substr(md5(t::text), 1, 15))::bit(60)::bigint::numeric), 0) FROM %I.%I t',
              c.relname, n.nspname, c.relname)
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')
 ORDER BY c.relname
\\gexec
\\o $dir/schema_migrations.tsv
SELECT version, name, checksum, applied_at FROM schema_migrations ORDER BY version;
\\o $dir/rls.tsv
SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity,
       (SELECT count(*) FROM pg_policy p WHERE p.polrelid = c.oid),
       COALESCE((SELECT md5(string_agg(
                   p.polname::text || '|' || p.polcmd::text || '|' || p.polpermissive::text || '|' ||
                   COALESCE(pg_get_expr(p.polqual, p.polrelid), '') || '|' ||
                   COALESCE(pg_get_expr(p.polwithcheck, p.polrelid), '') || '|' ||
                   (SELECT string_agg(r::regrole::text, ',' ORDER BY r::regrole::text) FROM unnest(p.polroles) r),
                   ';' ORDER BY p.polname))
                   FROM pg_policy p WHERE p.polrelid = c.oid), '-')
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')
 ORDER BY c.relname;
\\o $dir/objects.tsv
SELECT 'tabelas', count(*)::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')
UNION ALL SELECT 'indices', count(*)::text FROM pg_indexes WHERE schemaname = 'public'
UNION ALL SELECT 'restricoes', count(*)::text FROM pg_constraint k JOIN pg_namespace n ON n.oid = k.connamespace
 WHERE n.nspname = 'public'
UNION ALL SELECT 'gatilhos', count(*)::text FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
  JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND NOT t.tgisinternal
UNION ALL SELECT 'funcoes', count(*)::text FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
 WHERE n.nspname = 'public'
UNION ALL SELECT 'privilegios_md5', COALESCE(md5(string_agg(grantee || '|' || table_name || '|' || privilege_type, ','
                                    ORDER BY grantee, table_name, privilege_type)), '-')
  FROM information_schema.role_table_grants WHERE table_schema = 'public'
UNION ALL SELECT 'definicao_indices_md5', COALESCE(md5(string_agg(indexdef, ';' ORDER BY indexname)), '-')
  FROM pg_indexes WHERE schemaname = 'public'
UNION ALL SELECT 'definicao_restricoes_md5', COALESCE(md5(string_agg(k.conname || '|' || pg_get_constraintdef(k.oid), ';'
                                    ORDER BY k.conrelid::regclass::text, k.conname)), '-')
  FROM pg_constraint k JOIN pg_namespace n ON n.oid = k.connamespace WHERE n.nspname = 'public';
\\o
SQL
}

referential_sql() {
  local dir="$1"
  cat <<SQL
\\pset format unaligned
\\pset tuples_only on
\\pset fieldsep '\\t'
\\o $dir/referential.tsv
SELECT format('SELECT %L, %L, %L, %L, count(*) FROM %I.%I c WHERE %s AND NOT EXISTS (SELECT 1 FROM %I.%I p WHERE %s) HAVING count(*) > 0',
              c.relname, cols.child_cols, p.relname, k.conname,
              cn.nspname, c.relname, cols.not_null, pn.nspname, p.relname, cols.join_cond)
  FROM pg_constraint k
  JOIN pg_class c ON c.oid = k.conrelid
  JOIN pg_namespace cn ON cn.oid = c.relnamespace
  JOIN pg_class p ON p.oid = k.confrelid
  JOIN pg_namespace pn ON pn.oid = p.relnamespace
  CROSS JOIN LATERAL (
    SELECT string_agg(ca.attname, ',' ORDER BY u.ord) AS child_cols,
           string_agg('c.' || quote_ident(ca.attname) || ' IS NOT NULL', ' AND ' ORDER BY u.ord) AS not_null,
           string_agg('p.' || quote_ident(pa.attname) || ' = c.' || quote_ident(ca.attname), ' AND ' ORDER BY u.ord) AS join_cond
      FROM unnest(k.conkey) WITH ORDINALITY AS u(attnum, ord)
      JOIN pg_attribute ca ON ca.attrelid = k.conrelid AND ca.attnum = u.attnum
      JOIN pg_attribute pa ON pa.attrelid = k.confrelid AND pa.attnum = k.confkey[u.ord::int]
  ) AS cols
 WHERE k.contype = 'f' AND k.conparentid = 0 AND cn.nspname = 'public'
 ORDER BY c.relname, k.conname
\\gexec
\\o
SQL
}

cmd_dump() {
  local dir="${1:?diretório de saída obrigatório}"
  local referential=1
  shift || true
  while [ $# -gt 0 ]; do
    case "$1" in
      --no-referential-check) referential=0; shift ;;
      *) die "argumento desconhecido em dump: $1" ;;
    esac
  done
  mkdir -p "$dir"
  rm -f "$dir/.dump-ok" "$dir/referential.tsv"
  {
    cat <<SQL
\\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SELECT pg_export_snapshot() AS snapshot \\gset
\\setenv HERMES_SNAPSHOT :snapshot
\\! pg_dump --format=custom --compress=6 --no-password --snapshot="\$HERMES_SNAPSHOT" --file="$dir/db.dump" && touch "$dir/.dump-ok"
SQL
    manifest_sql "$dir"
    if [ "$referential" = 1 ]; then referential_sql "$dir"; fi
    echo "COMMIT;"
  } | psql --no-psqlrc --quiet --no-password
  [ -f "$dir/.dump-ok" ] || die "pg_dump falhou; nenhum backup válido foi produzido em $dir"
  rm -f "$dir/.dump-ok"

  # Papéis (hermes_app e afins) não fazem parte do despejo de um banco: sem eles a restauração em
  # um servidor novo falha nos GRANTs e nas políticas. As senhas ficam de fora de propósito.
  if ! pg_dumpall --roles-only --no-role-passwords --no-password > "$dir/globals.sql" 2> "$dir/globals.err"; then
    echo "AVISO: não foi possível despejar os papéis (veja globals.err); recrie hermes_app à mão antes de restaurar em servidor novo" >&2
  else
    rm -f "$dir/globals.err"
  fi

  {
    echo "source_database=$(psql --no-psqlrc -AtX --no-password -c 'SELECT current_database()')"
    echo "server_version=$(psql --no-psqlrc -AtX --no-password -c 'SHOW server_version')"
    echo "database_bytes=$(psql --no-psqlrc -AtX --no-password -c 'SELECT pg_database_size(current_database())')"
    echo "pg_dump_version=$(pg_dump --version | awk '{print $NF}')"
    echo "dump_bytes=$(wc -c < "$dir/db.dump" | tr -d ' ')"
    echo "dump_sha256=$(sha256sum "$dir/db.dump" | awk '{print $1}')"
  } > "$dir/db.meta"
}

cmd_manifest() {
  local dir="${1:?diretório de saída obrigatório}" database="${2:?banco obrigatório}"
  mkdir -p "$dir"
  { echo '\set ON_ERROR_STOP on'; echo 'BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;'; manifest_sql "$dir"; echo 'COMMIT;'; } |
    psql --no-psqlrc --quiet --no-password --dbname="$database"
}

valid_name() { [[ "$1" =~ ^[a-z][a-z0-9_]{0,62}$ ]]; }

database_exists() {
  [ "$(psql --no-psqlrc -AtX --no-password --dbname=postgres -v name="$1" <<<"SELECT count(*) FROM pg_database WHERE datname = :'name'")" = "1" ]
}

cmd_restore() {
  local dump="${1:?arquivo de despejo obrigatório}" target="${2:?banco de destino obrigatório}"
  [ -f "$dump" ] || die "despejo não encontrado: $dump"
  valid_name "$target" || die "nome de banco inválido: $target"
  [ "$target" != "${PGDATABASE:-}" ] || die "o destino não pode ser o banco de origem ($target)"
  if database_exists "$target"; then
    die "o banco $target já existe; a restauração só é feita em banco novo, nunca por cima de um existente"
  fi
  createdb --no-password --template=template0 --encoding=UTF8 "$target"
  if ! pg_restore --no-password --exit-on-error --dbname="$target" "$dump"; then
    die "pg_restore falhou; o banco $target ficou incompleto e deve ser removido"
  fi
  psql --no-psqlrc --quiet --no-password --dbname="$target" -c 'ANALYZE'
}

cmd_drop() {
  local target="${1:?banco obrigatório}"
  [[ "$target" =~ ^hermes_restore_test_[a-z0-9_]+$ ]] ||
    die "recusado: este comando só remove bancos temporários hermes_restore_test_*, não '$target'"
  dropdb --no-password --if-exists "$target"
}

case "${1:-}" in
  dump) shift; cmd_dump "$@" ;;
  manifest) shift; cmd_manifest "$@" ;;
  restore) shift; cmd_restore "$@" ;;
  drop) shift; cmd_drop "$@" ;;
  exists) shift; if database_exists "$1"; then echo yes; else echo no; fi ;;
  *) die "uso: db-core.sh dump <dir> | manifest <dir> <banco> | restore <dump> <banco> | drop <banco> | exists <banco>" ;;
esac
