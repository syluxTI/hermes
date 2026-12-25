#!/usr/bin/env sh
set -eu

servico=${1:-}
ambiente=${2:-production}

if [ -z "$servico" ]; then
  echo "uso: infra/railway/deploy.sh <servico> [ambiente]" >&2
  echo "     servicos: hermes-api, hermes-worker, hermes-web" >&2
  exit 2
fi

raiz=$(git rev-parse --show-toplevel)
cd "$raiz"

if [ -n "$(git status --porcelain)" ]; then
  echo "recusado: a árvore tem alteração não registrada." >&2
  echo "o 'railway up' envia o diretório de trabalho, não o commit, então o carimbo" >&2
  echo "de versão descreveria um código que não é o que vai ao ar." >&2
  exit 1
fi

commit=$(git rev-parse --short=12 HEAD)
ramo=$(git rev-parse --abbrev-ref HEAD)

if ! git merge-base --is-ancestor HEAD "origin/$ramo" 2>/dev/null; then
  echo "aviso: $commit não está em origin/$ramo. O que for publicado não é recuperável pelo remoto." >&2
fi

echo "serviço:  $servico"
echo "ambiente: $ambiente"
echo "commit:   $commit ($ramo)"

case "$servico" in
  hermes-api|hermes-worker)
    railway variable set "BUILD_VERSION=$commit" \
      --service "$servico" --environment "$ambiente" --skip-deploys >/dev/null
    echo "BUILD_VERSION carimbado"
    ;;
  *)
    echo "BUILD_VERSION não se aplica a $servico"
    ;;
esac

railway deployment up --service "$servico" --environment "$ambiente" --detach
