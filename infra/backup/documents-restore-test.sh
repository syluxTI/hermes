#!/usr/bin/env bash
source "$(dirname "${BASH_SOURCE[0]}")/lib/documents-core.sh"

usage() {
  cat <<'TXT'
uso: documents-restore-test.sh [--generate <n>] [--add <n>] [--dest <dir>] [--keep]

Ensaio completo do acervo de documentos no driver de volume, sempre sobre um acervo sintético
próprio (nunca escreve no acervo real): gera massa no formato sha256/ab/cd/<hash>, faz o pacote
completo, acrescenta arquivos, faz o pacote incremental, DESTRÓI o acervo de origem, restaura a
partir da cadeia, compara byte a byte com um espelho e exercita as recusas (objeto adulterado e
cadeia incompleta). Sai com código diferente de zero se qualquer conferência falhar.

  --generate  arquivos da primeira geração (padrão 200)
  --add       arquivos acrescentados antes do pacote incremental (padrão 40)
  --dest      diretório de trabalho (padrão: temporário removido ao final)
  --keep      mantém o diretório de trabalho
TXT
}

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
GENERATE=200; ADD=40; DEST=""; KEEP=0
while [ $# -gt 0 ]; do
  case "$1" in
    --generate) GENERATE="$2"; shift 2 ;;
    --add) ADD="$2"; shift 2 ;;
    --dest) DEST="$2"; KEEP=1; shift 2 ;;
    --keep) KEEP=1; shift ;;
    --help|-h) usage; exit 0 ;;
    *) usage >&2; die "argumento desconhecido: $1" ;;
  esac
done

if [ -z "$DEST" ]; then DEST="$(mktemp -d)"; fi
mkdir -p "$DEST"
DEST="$(cd "$DEST" && pwd)"
cleanup() {
  local status=$?
  [ "$KEEP" = 1 ] || rm -rf "$DEST"
  exit "$status"
}
trap cleanup EXIT

ORIGEM="$DEST/acervo"
ESPELHO="$DEST/espelho"
PACOTES="$DEST/pacotes"
mkdir -p "$ORIGEM/tmp" "$PACOTES"

failures=0
check() {
  local label="$1"; shift
  if "$@" > "$DEST/check.out" 2>&1; then
    echo "OK     $label"
  else
    echo "FALHA  $label"
    tail -n 10 "$DEST/check.out" >&2 || true
    failures=$((failures + 1))
  fi
}
check_fails() {
  local label="$1"; shift
  if "$@" > "$DEST/check.out" 2>&1; then
    echo "FALHA  $label (o comando deveria ter sido recusado)"
    failures=$((failures + 1))
  else
    echo "OK     $label"
  fi
}

gerar() {
  local root="$1" n="$2" sub="$3" i bytes sum dir tmpf
  mkdir -p "$root/tmp"
  for i in $(seq 1 "$n"); do
    tmpf="$root/tmp/gen.part"
    bytes=$(( (RANDOM % 48 + 1) * 1024 ))
    head -c "$bytes" /dev/urandom > "$tmpf"
    sum="$(sha256sum "$tmpf" | awk '{print $1}')"
    dir="$root/$sub/sha256/${sum:0:2}/${sum:2:2}"
    mkdir -p "$dir"
    mv -f "$tmpf" "$dir/$sum"
  done
}

log "gerando $GENERATE arquivo(s) de massa no formato do acervo"
t0="$(now_ms)"
gerar "$ORIGEM" "$GENERATE" "."
gerar "$ORIGEM" 10 "documents"
primeiro="$(cd "$ORIGEM" && find ./sha256 -type f | LC_ALL=C sort | awk 'NR == 1')"
primeiro_sum="$(basename "$primeiro")"
mkdir -p "$ORIGEM/documents/sha256/${primeiro_sum:0:2}/${primeiro_sum:2:2}"
cp "$ORIGEM/$primeiro" "$ORIGEM/documents/sha256/${primeiro_sum:0:2}/${primeiro_sum:2:2}/$primeiro_sum"
head -c 4096 /dev/urandom > "$ORIGEM/tmp/gravacao-em-curso.part"
t1="$(now_ms)"
echo "generate_seconds=$(elapsed_s "$t0" "$t1")"
echo "generated_files=$(cd "$ORIGEM" && docs_find | wc -l | tr -d ' ')"
echo "generated_bytes=$(du -sb "$ORIGEM" | awk '{print $1}')"

log "pacote completo"
t2="$(now_ms)"
COMPLETO="$(bash "$HERE/documents-backup.sh" --documents "$ORIGEM" --dest "$PACOTES" --full)"
t3="$(now_ms)"
cat "$COMPLETO/package.meta"
echo "full_backup_seconds=$(elapsed_s "$t2" "$t3")"
echo "full_package_bytes=$(du -sb "$COMPLETO" | awk '{print $1}')"
check "pacote completo verificável sem restaurar" bash "$HERE/documents-verify.sh" --from "$COMPLETO"
check "temporário em tmp/ ficou fora do pacote" \
  bash -c '! grep -q "tmp/" "$1/manifest.tsv"' _ "$COMPLETO"
check "conteúdo repetido entrou uma vez só no pacote" \
  bash -c '[ "$(sed -n "s/^objects_total=//p" "$1/package.meta")" -lt "$(sed -n "s/^files_total=//p" "$1/package.meta")" ]' _ "$COMPLETO"

log "acrescentando $ADD arquivo(s) e fazendo o pacote incremental"
gerar "$ORIGEM" "$ADD" "."
t4="$(now_ms)"
INCREMENTAL="$(bash "$HERE/documents-backup.sh" --documents "$ORIGEM" --dest "$PACOTES" --base auto)"
t5="$(now_ms)"
cat "$INCREMENTAL/package.meta"
echo "incremental_backup_seconds=$(elapsed_s "$t4" "$t5")"
echo "incremental_package_bytes=$(du -sb "$INCREMENTAL" | awk '{print $1}')"
check "pacote incremental declarado como incremental" \
  bash -c '[ "$(sed -n "s/^mode=//p" "$1/package.meta")" = incremental ]' _ "$INCREMENTAL"
check "pacote incremental carrega só os objetos novos" \
  bash -c '[ "$(sed -n "s/^objects_in_package=//p" "$1/package.meta")" = "$2" ]' _ "$INCREMENTAL" "$ADD"
check "pacote incremental verificável com a cadeia" bash "$HERE/documents-verify.sh" --from "$INCREMENTAL"

log "espelhando o acervo e destruindo a origem"
mkdir -p "$ESPELHO"
(cd "$ORIGEM" && tar --exclude='./tmp' --exclude='./documents/tmp' -cf - .) | tar -xf - -C "$ESPELHO"
espelho_files="$(cd "$ESPELHO" && docs_find | wc -l | tr -d ' ')"
rm -rf "$ORIGEM"
check "acervo de origem destruído" bash -c '[ ! -d "$1" ]' _ "$ORIGEM"

log "restaurando a partir do pacote incremental"
t6="$(now_ms)"
bash "$HERE/documents-restore.sh" --from "$INCREMENTAL" --to "$DEST/restaurado"
t7="$(now_ms)"
echo "restore_chain_seconds=$(elapsed_s "$t6" "$t7")"
check "acervo restaurado confere com o manifesto" \
  bash "$HERE/documents-verify.sh" --from "$INCREMENTAL" --documents "$DEST/restaurado"
check "acervo restaurado idêntico ao espelho byte a byte ($espelho_files arquivos)" \
  diff -r --no-dereference "$ESPELHO" "$DEST/restaurado"

log "restaurando só o pacote completo (primeira geração)"
bash "$HERE/documents-restore.sh" --from "$COMPLETO" --to "$DEST/restaurado-completo" > /dev/null
check "pacote completo restaura a primeira geração" \
  bash -c '[ "$(cd "$1" && find . -type f | wc -l | tr -d " ")" = "$2" ]' _ \
  "$DEST/restaurado-completo" "$(sed -n 's/^files_total=//p' "$COMPLETO/package.meta")"

log "recusas obrigatórias"
ADULTERADO="$DEST/adulterado"
cp -r "$PACOTES" "$ADULTERADO"
alvo="$(find "$ADULTERADO/$(basename "$INCREMENTAL")/objects" -type f | LC_ALL=C sort | awk 'NR == 1')"
printf 'X' | dd of="$alvo" bs=1 seek=0 conv=notrunc status=none
check_fails "restauração recusa objeto adulterado" \
  bash "$HERE/documents-restore.sh" --from "$ADULTERADO/$(basename "$INCREMENTAL")" --to "$DEST/recusa-1"
check "nada ficou em pé depois da recusa" bash -c '[ ! -d "$1" ]' _ "$DEST/recusa-1"
check_fails "verificação recusa objeto adulterado" \
  bash "$HERE/documents-verify.sh" --from "$ADULTERADO/$(basename "$INCREMENTAL")"

SEM_BASE="$DEST/sem-base"
cp -r "$PACOTES" "$SEM_BASE"
rm -rf "$SEM_BASE/$(basename "$COMPLETO")"
check_fails "restauração recusa cadeia incompleta" \
  bash "$HERE/documents-restore.sh" --from "$SEM_BASE/$(basename "$INCREMENTAL")" --to "$DEST/recusa-2"

MANIFESTO="$DEST/manifesto-adulterado"
cp -r "$PACOTES" "$MANIFESTO"
sed -i '1s/\t[0-9a-f]\{64\}\t/\t0000000000000000000000000000000000000000000000000000000000000000\t/' \
  "$MANIFESTO/$(basename "$INCREMENTAL")/manifest.tsv"
check_fails "restauração recusa manifesto adulterado" \
  bash "$HERE/documents-restore.sh" --from "$MANIFESTO/$(basename "$INCREMENTAL")" --to "$DEST/recusa-3"

echo
echo "=== Ensaio do acervo no driver de volume ==="
echo "full_package=$(basename "$COMPLETO")"
echo "incremental_package=$(basename "$INCREMENTAL")"
echo "cycle_seconds=$(elapsed_s "$t0" "$(now_ms)")"
if [ "$failures" -gt 0 ]; then
  echo "RESULTADO: $failures conferência(s) falharam" >&2
  exit 1
fi
echo "RESULTADO: todas as conferências passaram"
