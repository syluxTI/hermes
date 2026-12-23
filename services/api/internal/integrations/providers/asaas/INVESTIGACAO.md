# Ficha de investigação — Asaas

**Provedor:** Asaas (plataforma de cobrança e conta digital)
**Data da consulta:** 2026-12-22
**URL da documentação oficial:** <https://docs.asaas.com/>

> **Como ler esta ficha.** Só entra aqui o que foi lido na documentação pública oficial, com a referência `[A-xx]` da seção "Fontes". O que não foi encontrado aparece como **NÃO CONFIRMADO**. As páginas foram lidas por ferramenta de consulta web, que devolve o conteúdo resumido: nomes de campos e números devem ser reconferidos na fonte antes de qualquer decisão. **Nada foi testado contra a API real nem contra o sandbox do Asaas: o Hermes não dispõe de credencial (bloqueio Q-05).**

---

## 1. Autenticação: tipo, fluxo, escopos, validade do token, renovação

- **Tipo:** chave de API estática, enviada no cabeçalho `access_token` (não é `Authorization: Bearer`) `[A-auth]`.
- **Formato:** a chave de produção começa com `$aact_prod_`; a de sandbox, com `$aact_hmlg_` `[A-auth]`.
- **Ambientes:** produção `https://api.asaas.com/v3`; sandbox `https://api-sandbox.asaas.com/v3`. Chave e ambiente precisam combinar `[A-auth]`.
- **`User-Agent`:** obrigatório para contas raiz criadas a partir de 13/06/2024 `[A-auth]`.
- **Erros de autenticação (HTTP 401):** `invalid_environment`, `access_token_not_found`, `invalid_access_token_format`, `invalid_access_token` `[A-auth]`.
- **Fluxo:** não há OAuth nem troca de token; a chave é gerada no painel do Asaas pelo titular da conta.
- **Escopos:** cada endpoint declara a permissão que a chave precisa ter (ver item 4).
- **Validade e renovação:** prazo de expiração da chave **NÃO CONFIRMADO** (a página de autenticação não informa prazo). Não há renovação automática: a rotação é manual, no painel.

## 2. Endpoints relevantes

| Assunto | Endpoint | Observações | Fonte |
|---|---|---|---|
| Cobranças | `GET /v3/payments` | Paginação `offset`/`limit` (máximo 100). Filtros `dateCreated[ge]`/`[le]`, `paymentDate[ge]`/`[le]`, `dueDate[ge]`/`[le]`, `status` e outros. Resposta `object`, `hasMore`, `totalCount`, `limit`, `offset`, `data`. Enviar corpo em GET devolve 403. | `[A-pay]` |
| Extrato | `GET /v3/financialTransactions` | `offset`, `limit` (máximo 100), `startDate`, `finishDate`, `order`. | `[A-ext]` |
| Dados da conta | `GET /v3/myAccount/commercialInfo/` | Dados comerciais do titular; usado pelo Hermes como teste de conexão. | `[A-conta]` |
| Taxas | — | Não há endpoint de taxa por cobrança identificado; ver item 8. | — |
| Liquidações | — | Não há leitura dedicada identificada; a cobrança traz `paymentDate`, `creditDate` e `estimatedCreditDate`, e o crédito aparece no extrato. | `[A-pay]` `[A-ext]` |

**Não há filtro "alterado desde" na listagem de cobranças** `[A-pay]`: a leitura incremental por API depende de data de criação, pagamento ou vencimento; mudanças de estado chegam por webhook (item 3).

## 3. Webhooks: eventos, assinatura, retentativa, garantias de entrega

- **Autenticação da entrega:** o Asaas envia, no cabeçalho `asaas-access-token`, o token que o integrador cadastra ao configurar o webhook `[A-wh]`. **Não há assinatura HMAC do corpo documentada.**
- **Corpo:** `id` (identificador do evento), `event`, `dateCreated` e o objeto do recurso (`payment`, nos eventos de cobrança) `[A-wh]`.
- **Garantia de entrega:** ao menos uma vez; o mesmo evento pode chegar mais de uma vez, e a documentação orienta a deduplicar pelo `id` do evento `[A-wh]`.
- **Resposta esperada:** HTTP 200, com processamento assíncrono do lado do integrador `[A-wh]`.
- **Retentativa e penalização:** após 15 falhas consecutivas a fila de envio é interrompida; os eventos ficam guardados por 14 dias `[A-wh]`.
- **Eventos de cobrança:** `PAYMENT_CREATED`, `PAYMENT_UPDATED`, `PAYMENT_CONFIRMED`, `PAYMENT_RECEIVED`, `PAYMENT_OVERDUE`, `PAYMENT_DELETED`, `PAYMENT_RESTORED`, `PAYMENT_REFUNDED`, entre outros `[A-wh-pay]`.
- **Tempo limite da entrega:** **NÃO CONFIRMADO** (valor não encontrado).
- **Proteção contra repetição por carimbo de tempo:** não existe; sem assinatura do corpo, a única defesa documentada é o `id` do evento.

## 4. Permissões e níveis de acesso

Cada endpoint exige uma permissão da chave: `PAYMENT:READ` para cobranças `[A-pay]`, `FINANCIAL_TRANSACTION:READ` para o extrato `[A-ext]`, `ACCOUNT_INFO:READ` para os dados comerciais `[A-conta]`. O Hermes só precisa de permissões de leitura. Como as permissões são atribuídas à chave no painel: **NÃO CONFIRMADO** em detalhe.

## 5. Limites de requisição e política de 429

- 50 requisições GET concorrentes; cota de 25.000 requisições a cada 12 horas; limites por endpoint informados nos cabeçalhos `RateLimit-Limit`, `RateLimit-Remaining` e `RateLimit-Reset`; excesso devolve HTTP 429 `[A-limite]`.
- **Ressalva:** a página de limites foi obtida pelo resumo de um resultado de busca, não pela leitura direta da página; reconferir os números.
- Presença do cabeçalho `Retry-After` no 429: **NÃO CONFIRMADO** (o adaptador usa `Retry-After` se vier e, na falta, `RateLimit-Reset`).

## 6. Dados efetivamente acessíveis (campo a campo)

**Cobrança (`payment`)** `[A-pay]`: `id`, `dateCreated`, `customer` (identificador), `value`, `netValue`, `originalValue`, `interestValue`, `description`, `billingType`, `status`, `dueDate`, `paymentDate`, `clientPaymentDate`, `installmentNumber`, `invoiceNumber`, `externalReference`, `deleted`, `creditDate`, `estimatedCreditDate`, `refunds`, `chargeback`.
Estados: `PENDING`, `RECEIVED`, `CONFIRMED`, `OVERDUE`, `REFUNDED`, `RECEIVED_IN_CASH`, `REFUND_REQUESTED`, `REFUND_IN_PROGRESS`, `CHARGEBACK_REQUESTED`, `CHARGEBACK_DISPUTE`, `AWAITING_CHARGEBACK_REVERSAL`, `DUNNING_REQUESTED`, `DUNNING_RECEIVED`, `AWAITING_RISK_ANALYSIS`.

**Lançamento de extrato** `[A-ext]`: `id` (prefixo `ftn_`), `value`, `balance`, `type` (enumeração extensa), `date`, `description`, `paymentId`, `transferId`.

- **Moeda:** não há campo de moeda nos objetos lidos. O adaptador grava `BRL`; isso é uma **inferência** (o Asaas opera em reais), **não uma informação explícita da documentação**.
- **Sinal do valor no extrato:** o exemplo da documentação traz valor negativo; a convenção de sinal **não é descrita explicitamente**. O adaptador trata negativo como saída e positivo como entrada — **a confirmar com dados reais**.
- **Nome e documento do pagador:** a cobrança traz só o identificador `customer`; os dados do cliente exigem outra leitura, não implementada.

## 7. Profundidade do histórico disponível

**NÃO CONFIRMADO.** A documentação lida não declara limite de histórico para cobranças nem para o extrato. O Hermes usa a janela configurada na instância (`integrations.backfill_days`).

## 8. Dados de taxas: existem? em que granularidade?

- A cobrança traz `value` (bruto) e `netValue` (líquido) `[A-pay]`. A diferença é o total descontado, **sem discriminação por tipo de tarifa**.
- As tarifas aparecem como lançamentos próprios no extrato, com `type` específico e `paymentId` `[A-ext]`.
- O Hermes grava `net_amount` e **deixa `fee_amount` desconhecido (NULL)**: derivar a taxa por subtração seria apresentar como informado pelo provedor um valor calculado. A ligação tarifa–cobrança pelo extrato não está implementada.

## 9. Dados bancários: existem? sob que condição?

Existe o extrato da **conta Asaas** do titular da chave (saldo após cada lançamento incluído) `[A-ext]`. Não há acesso a contas em outros bancos: o Asaas não é agregador bancário.

## 10. Limitações comerciais (plano mínimo, contrato, parceria)

**NÃO CONFIRMADO.** Não foi localizada exigência de plano ou contrato para uso da API de leitura; a chave é gerada pelo próprio titular.

## 11. Necessidade de homologação / certificação

**NÃO CONFIRMADO.** Não foi localizada exigência de homologação da aplicação integradora para leitura.

## 12. Custos de utilização, quando públicos

**NÃO CONFIRMADO** para o uso da API. As tarifas do Asaas incidem sobre as cobranças do titular, não sobre as leituras do Hermes — esta frase é entendimento do produto, não citação da documentação.

## 13. Ambiente de sandbox: existe? como obter?

Existe: `https://api-sandbox.asaas.com/v3`, com chave própria de prefixo `$aact_hmlg_` `[A-auth]`. Procedimento de criação da conta de sandbox: **NÃO CONFIRMADO** em detalhe. O Hermes ainda não tem conta de sandbox.

## 14. O que este provedor NÃO fornece

- Dados de contas em outras instituições (não é Open Finance nem agregador).
- Filtro por data de alteração na listagem de cobranças.
- Taxa discriminada por cobrança no objeto da cobrança.
- Assinatura criptográfica do corpo do webhook (só token fixo em cabeçalho).
- Campo de moeda.
- Nome e documento do pagador dentro da cobrança.
- Contrato ou taxa contratada do cliente (não há leitura das condições comerciais negociadas).

---

## Estado no Hermes

- **Adaptador implementado** em `asaas.go`, conforme esta ficha, e **aprovado na suíte de contrato** contra o emulador `asaastest` (servidor HTTP de teste que reproduz autenticação, paginação e filtros descritos acima).
- **Não validado com credencial real.** O emulador foi escrito a partir da mesma leitura da documentação que o adaptador: ele prova coerência interna, não conformidade com o Asaas.
- No catálogo aparece como `implemented_unvalidated` ("implementado, não validado com credencial real").
- Capacidades declaradas: cobranças, extrato (exige conta financeira vinculada à conexão), saldos (saldo após lançamento do extrato), webhooks de cobrança, carga histórica. Indisponíveis, com o motivo na tela: contas, transações, taxas por transação, liquidações, estornos, sincronização incremental por cursor, operações de escrita.
- Webhook: token conferido em tempo constante contra o segredo do cofre; repetição barrada pelo `id` do evento.
- A validar na primeira conexão real: convenção de sinal do extrato; formato real dos valores; comportamento do 429; permissões mínimas da chave; se `netValue` vem preenchido antes do recebimento.

## Fontes

- `[A-auth]` <https://docs.asaas.com/docs/autentica%C3%A7%C3%A3o-1>
- `[A-pay]` <https://docs.asaas.com/reference/listar-cobrancas>
- `[A-ext]` <https://docs.asaas.com/reference/recuperar-extrato>
- `[A-conta]` <https://docs.asaas.com/reference/recuperar-dados-comerciais>
- `[A-wh]` <https://docs.asaas.com/docs/sobre-os-webhooks>
- `[A-wh-pay]` <https://docs.asaas.com/docs/webhook-para-cobrancas>
- `[A-limite]` <https://docs.asaas.com/reference/rate-e-quota-limit> (lida por resumo de busca)

Endereços que devolveram 404 na consulta e não foram usados: `https://docs.asaas.com/docs/autenticacao`, `https://docs.asaas.com/docs/rate-limit`.
