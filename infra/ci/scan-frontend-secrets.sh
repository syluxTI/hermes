#!/usr/bin/env bash
# Varre o build do frontend atrás de segredos. Tudo o que está no `dist` é público: é entregue ao
# navegador de qualquer pessoa. O script falha (código 1) se encontrar:
#   1. o NOME de uma variável sensível do backend (HERMES_JWT_SEED, HERMES_ENCRYPTION_KEY, ...):
#      indica que configuração do servidor vazou para o código do cliente;
#   2. um padrão de chave ou token (chave privada PEM, chave de API de provedores, URL de banco com
#      senha, JWT assinado);
#   3. o VALOR de qualquer variável sensível presente no ambiente ou no arquivo passado em
#      --env-file (só o nome da variável é impresso, nunca o valor);
#   4. source maps (*.map), que devolveriam o código-fonte original.
#
#   infra/ci/scan-frontend-secrets.sh <dir do dist> [--env-file <.env>]
set -euo pipefail

DIST="${1:-}"; shift || true
ENV_FILE=""
while [ $# -gt 0 ]; do
  case "$1" in
    --env-file) ENV_FILE="$2"; shift 2 ;;
    *) echo "argumento desconhecido: $1" >&2; exit 2 ;;
  esac
done
[ -n "$DIST" ] && [ -d "$DIST" ] || { echo "uso: scan-frontend-secrets.sh <dir do dist> [--env-file <.env>]" >&2; exit 2; }
files="$(find "$DIST" -type f | wc -l | tr -d ' ')"
[ "$files" -gt 0 ] || { echo "ERRO: $DIST está vazio; nada foi varrido" >&2; exit 2; }

# Variáveis cujo nome ou valor nunca pode aparecer no cliente.
SENSITIVE_NAMES=(
  HERMES_JWT_SEED HERMES_ENCRYPTION_KEY HERMES_DB_APP_PASSWORD HERMES_DATABASE_URL HERMES_MIGRATION_URL
  HERMES_REDIS_URL HERMES_BREVO_API_KEY HERMES_ANTHROPIC_API_KEY HERMES_METRICS_TOKEN
  HERMES_TEST_DATABASE_URL POSTGRES_PASSWORD DATABASE_URL REDIS_URL RAILWAY_TOKEN
)
# Qualquer outra variável HERMES_* cujo nome termine como segredo também conta.
SENSITIVE_SUFFIX='HERMES_[A-Z0-9_]*(SECRET|PASSWORD|TOKEN|API_KEY|PRIVATE_KEY|SEED)'

failures=0
report() { echo "FALHA  $1"; failures=$((failures + 1)); }

# 1. nomes
names_regex="$(IFS='|'; echo "${SENSITIVE_NAMES[*]}")"
if hits="$(grep -rIlE "(^|[^A-Z0-9_])($names_regex)([^A-Z0-9_]|$)|$SENSITIVE_SUFFIX" "$DIST" 2> /dev/null)"; then
  report "nome de variável sensível do backend no build:"
  grep -rIoE "(^|[^A-Z0-9_])($names_regex)([^A-Z0-9_]|$)|$SENSITIVE_SUFFIX" "$DIST" | sed -E 's/^([^:]+):[^A-Z]*([A-Z0-9_]+).*/         \1: \2/' | sort -u | head -n 20
else
  echo "OK     nenhum nome de variável sensível"
fi

# 2. padrões de chave e token
declare -A PATTERNS=(
  ["chave privada PEM"]='-----BEGIN ([A-Z]+ )?PRIVATE KEY-----'
  ["chave de API Anthropic"]='sk-ant-[A-Za-z0-9_-]{20,}'
  ["chave de API no formato sk-"]='(^|[^A-Za-z0-9])sk-[A-Za-z0-9]{32,}'
  ["chave de API Brevo"]='xkeysib-[A-Za-z0-9]{32,}'
  ["chave SMTP Brevo"]='xsmtpsib-[A-Za-z0-9]{32,}'
  ["chave de API Asaas"]='\$aact_[A-Za-z0-9_=:-]{20,}'
  ["chave de acesso AWS"]='(^|[^A-Z0-9])AKIA[0-9A-Z]{16}([^A-Z0-9]|$)'
  ["token GitHub"]='gh[pousr]_[A-Za-z0-9]{36,}'
  ["token Slack"]='xox[baprs]-[A-Za-z0-9-]{10,}'
  ["URL de banco ou fila com senha"]='(postgres(ql)?|redis|rediss|amqp|mongodb(\+srv)?)://[^/[:space:]"'"'"':@]+:[^/[:space:]"'"'"'@]+@'
  ["JWT assinado"]='eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}'
)
for label in "${!PATTERNS[@]}"; do
  if hits="$(grep -rIlE -e "${PATTERNS[$label]}" "$DIST" 2> /dev/null)"; then
    report "$label em: $(echo "$hits" | tr '\n' ' ')"
  fi
done
[ "$failures" -gt 0 ] && true || echo "OK     nenhum padrão de chave, token ou URL com credencial (${#PATTERNS[@]} padrões)"

# 3. valores reais das variáveis sensíveis (do ambiente e, se informado, do arquivo .env)
checked=0
check_value() { # check_value <nome> <valor>
  local name="$1" value="$2"
  # Valores curtos demais (porta, "true", nome de serviço) dariam falso positivo e não são segredo.
  [ "${#value}" -ge 12 ] || return 0
  checked=$((checked + 1))
  if grep -rIqF -e "$value" "$DIST" 2> /dev/null; then
    report "o VALOR de $name aparece no build"
  fi
}
is_sensitive_name() {
  local name="$1"
  [[ "$name" =~ ^($names_regex)$ ]] || [[ "$name" =~ ^$SENSITIVE_SUFFIX$ ]] || [[ "$name" =~ (SECRET|PASSWORD|TOKEN|API_KEY|PRIVATE_KEY|SEED|_URL)$ ]]
}
while IFS='=' read -r name value; do
  is_sensitive_name "$name" && check_value "$name" "$value"
done < <(env | grep -E '^[A-Z][A-Z0-9_]*=' || true)
if [ -n "$ENV_FILE" ]; then
  [ -f "$ENV_FILE" ] || { echo "ERRO: $ENV_FILE não encontrado" >&2; exit 2; }
  while IFS= read -r line; do
    line="${line%$'\r'}"
    [[ "$line" =~ ^[[:space:]]*([A-Z][A-Z0-9_]*)=(.*)$ ]] || continue
    name="${BASH_REMATCH[1]}"; value="${BASH_REMATCH[2]}"
    value="${value%\"}"; value="${value#\"}"; value="${value%\'}"; value="${value#\'}"
    is_sensitive_name "$name" || continue
    check_value "$name" "$value"
    # Senha embutida em URL (postgres://usuario:SENHA@host): confere a senha isolada também.
    if [[ "$value" =~ ://[^:/@]+:([^@]+)@ ]]; then check_value "$name (senha da URL)" "${BASH_REMATCH[1]}"; fi
  done < "$ENV_FILE"
fi
echo "OK     valores de $checked variável(is) sensível(is) conferidos contra o build (nomes e valores não são impressos)"

# 4. source maps
maps="$(find "$DIST" -type f -name '*.map' | wc -l | tr -d ' ')"
if [ "$maps" -gt 0 ]; then
  report "$maps source map(s) no build de produção"
else
  echo "OK     nenhum source map"
fi

if [ "$failures" -gt 0 ]; then
  echo "RESULTADO: $failures problema(s) em $files arquivo(s) de $DIST" >&2
  exit 1
fi
echo "RESULTADO: $files arquivo(s) varridos em $DIST, nenhum segredo encontrado"
