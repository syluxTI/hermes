#!/usr/bin/env bash
source "$(dirname "${BASH_SOURCE[0]}")/lib/documents-core.sh"

usage() {
  cat <<'TXT'
uso: documents-bucket-restore-test.sh [--generate <n>] [--add <n>] [--prefix <prefixo>] [--keep]

Ensaio completo do acervo em bucket S3-compatível: semeia massa sob um prefixo próprio do ensaio,
espelha o bucket para disco, faz o pacote completo e o incremental, APAGA os objetos do prefixo,
restaura o pacote, devolve o acervo ao bucket, espelha de novo e compara byte a byte com o espelho.
Nunca toca em objeto fora do prefixo do ensaio.

  --generate  objetos da primeira geração (padrão 120)
  --add       objetos acrescentados antes do pacote incremental (padrão 30)
  --prefix    prefixo do ensaio no bucket (padrão ensaio-acervo-<UTC>)
  --keep      mantém o diretório de trabalho

Sem BUCKET_ENDPOINT definido o ensaio é ignorado (sai com código 0 dizendo que foi ignorado).
TXT
}

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
GENERATE=120; ADD=30; PREFIX=""; KEEP=0
while [ $# -gt 0 ]; do
  case "$1" in
    --generate) GENERATE="$2"; shift 2 ;;
    --add) ADD="$2"; shift 2 ;;
    --prefix) PREFIX="$2"; shift 2 ;;
    --keep) KEEP=1; shift ;;
    --help|-h) usage; exit 0 ;;
    *) usage >&2; die "argumento desconhecido: $1" ;;
  esac
done

if [ -z "${BUCKET_ENDPOINT:-}" ]; then
  echo "IGNORADO: BUCKET_ENDPOINT não está definido; sem bucket S3-compatível não há o que ensaiar"
  exit 0
fi
command -v aws > /dev/null || die "cliente S3 'aws' não encontrado no PATH"

[ -n "$PREFIX" ] || PREFIX="ensaio-acervo-$(date -u +%Y%m%dT%H%M%SZ)"
DEST="$(mktemp -d)"
ORIGEM="$DEST/origem"
MIRROR="$HERE/documents-bucket-mirror.sh"
WIPED=0
cleanup() {
  local status=$?
  if [ "$WIPED" != 1 ]; then
    bash "$MIRROR" wipe --prefix "$PREFIX" > /dev/null 2>&1 ||
      echo "ATENÇÃO: não foi possível apagar o prefixo $PREFIX; apague à mão" >&2
  fi
  [ "$KEEP" = 1 ] || rm -rf "$DEST"
  exit "$status"
}
trap cleanup EXIT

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

log "conferindo que o prefixo $PREFIX está vazio no bucket"
bash "$MIRROR" count --prefix "$PREFIX" > "$DEST/count-0.txt"
cat "$DEST/count-0.txt"
check "prefixo do ensaio vazio antes de começar" \
  bash -c '[ "$(sed -n "s/^bucket_objects=//p" "$1")" = 0 ]' _ "$DEST/count-0.txt"

log "gerando $GENERATE objeto(s) e enviando ao bucket"
t0="$(now_ms)"
gerar "$ORIGEM" "$GENERATE" "."
gerar "$ORIGEM" 10 "documents"
head -c 4096 /dev/urandom > "$ORIGEM/tmp/gravacao-em-curso.part"
bash "$MIRROR" push --dir "$ORIGEM" --prefix "$PREFIX"
t1="$(now_ms)"
bash "$MIRROR" count --prefix "$PREFIX" > "$DEST/count-1.txt"
cat "$DEST/count-1.txt"
echo "seed_seconds=$(elapsed_s "$t0" "$t1")"
check "temporário em tmp/ não subiu para o bucket" \
  bash -c '[ "$(sed -n "s/^bucket_objects=//p" "$1")" = "$2" ]' _ "$DEST/count-1.txt" \
  "$(cd "$ORIGEM" && docs_find | wc -l | tr -d ' ')"

log "espelhando o bucket para disco e empacotando"
t2="$(now_ms)"
bash "$MIRROR" pull --dir "$DEST/espelho-1" --prefix "$PREFIX"
t3="$(now_ms)"
COMPLETO="$(bash "$HERE/documents-backup.sh" --documents "$DEST/espelho-1" --dest "$DEST/pacotes" --full)"
t4="$(now_ms)"
cat "$COMPLETO/package.meta"
echo "full_backup_seconds=$(elapsed_s "$t3" "$t4")"
check "pacote completo verificável" bash "$HERE/documents-verify.sh" --from "$COMPLETO"

log "acrescentando $ADD objeto(s) e empacotando o incremental"
gerar "$ORIGEM" "$ADD" "."
bash "$MIRROR" push --dir "$ORIGEM" --prefix "$PREFIX"
bash "$MIRROR" pull --dir "$DEST/espelho-2" --prefix "$PREFIX"
t5="$(now_ms)"
INCREMENTAL="$(bash "$HERE/documents-backup.sh" --documents "$DEST/espelho-2" --dest "$DEST/pacotes" --base auto)"
t6="$(now_ms)"
cat "$INCREMENTAL/package.meta"
echo "incremental_backup_seconds=$(elapsed_s "$t5" "$t6")"
check "pacote incremental carrega só os objetos novos" \
  bash -c '[ "$(sed -n "s/^objects_in_package=//p" "$1/package.meta")" = "$2" ]' _ "$INCREMENTAL" "$ADD"

log "APAGANDO os objetos do prefixo $PREFIX"
bash "$MIRROR" wipe --prefix "$PREFIX"
bash "$MIRROR" count --prefix "$PREFIX" > "$DEST/count-2.txt"
check "bucket vazio depois do expurgo do ensaio" \
  bash -c '[ "$(sed -n "s/^bucket_objects=//p" "$1")" = 0 ]' _ "$DEST/count-2.txt"

log "restaurando o pacote e devolvendo o acervo ao bucket"
t7="$(now_ms)"
bash "$HERE/documents-restore.sh" --from "$INCREMENTAL" --to "$DEST/restaurado"
t8="$(now_ms)"
bash "$MIRROR" push --dir "$DEST/restaurado" --prefix "$PREFIX"
t9="$(now_ms)"
bash "$MIRROR" pull --dir "$DEST/conferencia" --prefix "$PREFIX"
t10="$(now_ms)"
echo "restore_seconds=$(elapsed_s "$t7" "$t8")"
echo "push_back_seconds=$(elapsed_s "$t8" "$t9")"
echo "pull_back_seconds=$(elapsed_s "$t9" "$t10")"

check "acervo de volta no bucket confere com o manifesto do pacote" \
  bash "$HERE/documents-verify.sh" --from "$INCREMENTAL" --documents "$DEST/conferencia"
check "acervo de volta no bucket idêntico ao espelho byte a byte" \
  diff -r --no-dereference "$DEST/espelho-2" "$DEST/conferencia"

bash "$MIRROR" wipe --prefix "$PREFIX" > /dev/null
WIPED=1

echo
echo "=== Ensaio do acervo em bucket S3 ==="
echo "prefix=$PREFIX"
echo "endpoint=$BUCKET_ENDPOINT"
echo "cycle_seconds=$(elapsed_s "$t0" "$t10")"
if [ "$failures" -gt 0 ]; then
  echo "RESULTADO: $failures conferência(s) falharam" >&2
  exit 1
fi
echo "RESULTADO: todas as conferências passaram"
