#!/usr/bin/env bash
source "$(dirname "${BASH_SOURCE[0]}")/lib/documents-core.sh"

usage() {
  cat <<'TXT'
uso: documents-bucket-mirror.sh pull|push|count|wipe --dir <dir> [--prefix <prefixo>]

Espelha o acervo entre um bucket S3-compatível e um diretório local, para que a mesma rotina de
pacote do driver de volume (documents-backup.sh, documents-restore.sh, documents-verify.sh) sirva
também ao driver de bucket. O endereçamento por conteúdo é o que garante a integridade: depois de
"pull", documents-backup.sh confere o conteúdo de cada arquivo contra o próprio nome.

  pull   traz o bucket para <dir> (o diretório precisa não existir ou estar vazio)
  push   envia <dir> para o bucket
  count  imprime quantidade e bytes dos objetos do bucket
  wipe   apaga os objetos de um prefixo (exige --prefix: nunca apaga o bucket inteiro)

Credenciais, nas variáveis do serviço de bucket da Railway:
  BUCKET_ENDPOINT, BUCKET_ACCESS_KEY_ID, BUCKET_SECRET_ACCESS_KEY, BUCKET_NAME
  BUCKET_REGION (padrão auto), BUCKET_URL_STYLE (padrão virtual-host, como a Railway;
  ponha 1 só para alvos que exigem caminho, como simuladores)

Exige um cliente S3 na máquina (`aws`). Nada é cifrado por este script.
TXT
}

ACTION="${1:-}"
case "$ACTION" in
  pull|push|count|wipe) shift ;;
  --help|-h) usage; exit 0 ;;
  *) usage >&2; die "primeiro argumento deve ser pull, push, count ou wipe" ;;
esac

DIR=""; PREFIX=""
while [ $# -gt 0 ]; do
  case "$1" in
    --dir) DIR="$2"; shift 2 ;;
    --prefix) PREFIX="$2"; shift 2 ;;
    --help|-h) usage; exit 0 ;;
    *) usage >&2; die "argumento desconhecido: $1" ;;
  esac
done

: "${BUCKET_ENDPOINT:?defina BUCKET_ENDPOINT}"
: "${BUCKET_NAME:?defina BUCKET_NAME}"
: "${BUCKET_ACCESS_KEY_ID:?defina BUCKET_ACCESS_KEY_ID}"
: "${BUCKET_SECRET_ACCESS_KEY:?defina BUCKET_SECRET_ACCESS_KEY}"
command -v aws > /dev/null || die "cliente S3 'aws' não encontrado no PATH"

export AWS_ACCESS_KEY_ID="$BUCKET_ACCESS_KEY_ID"
export AWS_SECRET_ACCESS_KEY="$BUCKET_SECRET_ACCESS_KEY"
export AWS_DEFAULT_REGION="${BUCKET_REGION:-auto}"
export AWS_EC2_METADATA_DISABLED=true
AWS_WORK="$(mktemp -d)"
trap 'rm -rf "$AWS_WORK"' EXIT
if [ "${BUCKET_URL_STYLE:-virtual-host}" = path ]; then
  export AWS_CONFIG_FILE="$AWS_WORK/config"
  printf '[default]\ns3 =\n    addressing_style = path\n' > "$AWS_CONFIG_FILE"
fi

TARGET="s3://$BUCKET_NAME"
[ -z "$PREFIX" ] || TARGET="s3://$BUCKET_NAME/${PREFIX%/}/"

case "$ACTION" in
  count)
    aws --endpoint-url "$BUCKET_ENDPOINT" s3 ls --recursive "$TARGET" > "$AWS_WORK/lista.txt" || true
    echo "bucket_objects=$(wc -l < "$AWS_WORK/lista.txt" | tr -d ' ')"
    echo "bucket_bytes=$(awk '{ s += $3 } END { print s + 0 }' "$AWS_WORK/lista.txt")"
    ;;
  pull)
    [ -n "$DIR" ] || die "uso: documents-bucket-mirror.sh pull --dir <dir>"
    if [ -e "$DIR" ] && [ -n "$(ls -A "$DIR" 2> /dev/null)" ]; then
      die "o diretório $DIR não está vazio; o espelho do bucket só é trazido para diretório novo ou vazio"
    fi
    mkdir -p "$DIR"
    started="$(now_ms)"
    aws --endpoint-url "$BUCKET_ENDPOINT" --only-show-errors s3 sync "$TARGET" "$DIR"
    echo "pull_files=$(cd "$DIR" && docs_find | wc -l | tr -d ' ')"
    echo "pull_bytes=$(du -sb "$DIR" | awk '{print $1}')"
    echo "pull_seconds=$(elapsed_s "$started" "$(now_ms)")"
    ;;
  wipe)
    [ -n "$PREFIX" ] || die "wipe exige --prefix: este comando nunca apaga o bucket inteiro"
    aws --endpoint-url "$BUCKET_ENDPOINT" --only-show-errors s3 rm --recursive "$TARGET"
    echo "wiped_prefix=${PREFIX%/}"
    ;;
  push)
    [ -n "$DIR" ] || die "uso: documents-bucket-mirror.sh push --dir <dir>"
    [ -d "$DIR" ] || die "diretório não encontrado: $DIR"
    started="$(now_ms)"
    aws --endpoint-url "$BUCKET_ENDPOINT" --only-show-errors s3 sync "$DIR" "$TARGET" --exclude 'tmp/*' --exclude 'documents/tmp/*'
    echo "push_files=$(cd "$DIR" && docs_find | wc -l | tr -d ' ')"
    echo "push_seconds=$(elapsed_s "$started" "$(now_ms)")"
    ;;
esac
