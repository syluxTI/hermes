# Ficha de investigação — Belvo

**Provedor:** Belvo — agregador de dados financeiros (produto "Open Finance Data Aggregation", OFDA, no Brasil) e iniciador de pagamentos
**Data da consulta:** 2026-12-22
**URL(s) da documentação oficial:**
- Índice da documentação: <https://developers.belvo.com/llms.txt>
- Portal do desenvolvedor: <https://developers.belvo.com/>
- Planos e preços: <https://belvo.com/pt-br/planos-precos/>

> **Como ler esta ficha.** Toda afirmação factual traz a referência `[B-xx]`, que aponta para a URL de origem listada na seção "Fontes" ao final. O que não foi encontrado na documentação oficial aparece como **NÃO CONFIRMADO**, com a descrição do que foi procurado. As páginas foram lidas por ferramenta de consulta web que devolve o conteúdo resumido; números e nomes de campos devem ser reconferidos na fonte antes de qualquer decisão contratual ou de implementação. Nada foi testado contra a API.

---

## Resumo crítico para o Hermes (leia primeiro)

Regra do Hermes: nunca solicitar, transmitir ou armazenar senha bancária do cliente; nunca usar raspagem.

| Modalidade | Como o usuário conecta | Respeita a regra do Hermes? |
|---|---|---|
| **Bancos no Brasil via OFDA** (instituições com código `of…_br_retail` / `of…_br_business`, `integration_type = openfinance`) | A aplicação já possui CPF (ou CPF + CNPJ) e nome do usuário; o widget hospedado guia a escolha da instituição e dos dados, redireciona para a instituição, o usuário concede o consentimento **lá** e volta ao widget `[B-intro]` `[B-widget]`. | **Sim.** É o fluxo regulado, por consentimento. Nenhuma página lida descreve coleta de senha bancária pela Belvo nesse fluxo. |
| **Instituições com `integration_type = credentials`** | O objeto de instituição tem `form_fields` (usuário, senha) e a API tem erros como `too_many_sessions`, cuja causa documentada inclui "pedir dados enquanto a Belvo está fazendo *scraping*" `[B-inst-det]` `[B-erros]`. | **Não.** Coleta de credencial e raspagem declarada na própria documentação. |

Observações honestas sobre o alcance dessa tabela:
- A página de instituições do Brasil lista **apenas** instituições bancárias OFDA (todas com prefixo `of`) `[B-inst-br]`. Não foi encontrado conector bancário brasileiro por credencial nas páginas lidas, mas a ausência total é **NÃO CONFIRMADA** — a verificação definitiva é consultar `GET /api/institutions/` e inspecionar `integration_type` de cada instituição com `country_codes` contendo `BR`.
- O produto "Employments Brazil" existe `[B-indice]`; sua modalidade de conexão é **NÃO CONFIRMADA** (página não lida) e, de todo modo, não é dado bancário.

**Consequência prática:** um adaptador Belvo no Hermes deve aceitar exclusivamente instituições com `integration_type = openfinance` e recusar em código qualquer instituição `credentials`.

---

## 1. Autenticação: tipo, fluxo, escopos, validade do token, renovação

- **Tipo:** HTTP Basic, com `secretId` como usuário e `secretPassword` como senha (`Authorization: Basic <base64(secretId:secretPassword)>`), em todas as requisições `[B-auth]`.
- **Chaves:** geradas no dashboard (Developers → API Keys), **uma por ambiente**; o `secretPassword` é exibido uma única vez `[B-inicio]`.
- **Ambientes:** sandbox `https://sandbox.belvo.com`; produção `https://api.belvo.com` `[B-auth]` `[B-checklist]`.
- **Validade e rotação das chaves:** **NÃO CONFIRMADO** — a referência não informa prazo nem política de rotação `[B-auth]`.
- **Token do widget:** `POST /api/token/` devolve `access` (aparência de JWT) `[B-token]`. Para o Brasil, o corpo leva `id`, `password`, `scopes`, `fetch_resources` e o objeto `widget` `[B-widget]`.
  - **Escopos exigidos:** `read_institutions`, `write_links`, `read_links`, `read_consents`, `write_consents`, `write_consent_callback`, `delete_consents` `[B-widget]`.
  - **Validade do token do widget:** **NÃO CONFIRMADO** — nem o guia nem a referência informam `[B-widget]` `[B-token]`. (`stale_in`, ex.: `"300d"`, é prazo de retenção de dados, não do token `[B-widget]`.)
- **Renovação:** não há refresh token documentado `[B-token]`.

## 2. Endpoints relevantes (transações, cobranças, taxas, liquidações, contas)

| Assunto | Endpoints | Fonte |
|---|---|---|
| Instituições | `GET /api/institutions/`, `GET /api/institutions/{id}/` | `[B-inst-list]` `[B-inst-det]` |
| Token do widget | `POST /api/token/` | `[B-token]` |
| Links (conexões) | família `/api/links/`, incluindo `POST /api/links/{id}/refresh/` (espera de 10 minutos por link; repetição devolve `409`) | `[B-auth]` |
| Consentimentos | `GET /api/consents/`, `GET /api/consents/{id}/` | `[B-consent]` |
| Titulares | `GET /api/owners/?link={id}` | `[B-widget]` |
| Contas e saldos | recursos `ACCOUNTS` e `BALANCES` | `[B-inst-det]` `[B-limites]` |
| Transações | `GET /api/transactions/` (exige `link`), `POST /api/transactions/`, `PATCH /api/transactions/`, `GET /api/transactions/{id}/`, `DELETE /api/transactions/{id}/` | `[B-tx]` |
| Faturas de cartão | recurso `BILLS` | `[B-intro]` |
| Investimentos | `/api/investments/`, `/api/investment-transactions/` (o guia também mostra `/api/br/investments/` e `/api/br/investment-transactions/` sem explicar a diferença) | `[B-widget]` |

- **Cobranças:** existem produtos de pagamento no Brasil (Pix via Open Finance, Transferências Inteligentes, "Smart Collections") `[B-indice]`; são iniciação de pagamento, não leitura de cobranças emitidas. Detalhes **NÃO CONFIRMADOS** (páginas não lidas, fora do escopo de leitura de dados).
- **Taxas e liquidações:** não há endpoint dedicado; ver itens 8 e 14.

**Catálogo de instituições em tempo real.** `GET /api/institutions/` lista as instituições disponíveis, paginado (100 por página, até 1000 com `page_size`) `[B-inst-list]`. Os nomes dos filtros de consulta são **NÃO CONFIRMADOS** (a página diz que há filtros mas não os lista) `[B-inst-list]`. Cada instituição traz `id`, `name` (código, ex.: `ofitau_br_retail`), `type` (`bank`, `fiscal`, `employment`), `display_name`, `country_codes`, `form_fields`, `features` (ex.: `token_required`), `resources`, **`integration_type` (`credentials` ou `openfinance`)**, **`status` (`healthy` ou `down`)** e `openbanking_information` (`participants`, `authorization_server_id`) `[B-inst-det]`. Há também uma página de status das instituições para assinar avisos de indisponibilidade `[B-inst-br]`.

## 3. Webhooks: eventos, assinatura, retentativa, garantias de entrega

- **Cadastro:** no dashboard (aba de webhooks de dados), com URL e um token de **Authorization** opcional, por ambiente `[B-webhook]` `[B-checklist]`.
- **Autenticação do webhook:** cabeçalho `Authorization` fixo, `Basic <base64>` ou `Bearer <token>` `[B-webhook]`. **Não há assinatura HMAC documentada** `[B-webhook]` — ponto mais fraco que o esperado para o Hermes; a mitigação documentada é a lista de IPs.
- **IPs de origem:** `3.130.254.46`, `18.220.61.186`, `18.223.45.212` `[B-webhook]` `[B-checklist]`.
- **Carga útil:** `webhook_id`, `webhook_type`, `process_type`, `webhook_code`, `link_id`, `request_id`, `external_id`, `data` (pode conter `errors[]` com `code` e `message`) `[B-webhook]`.
- **Eventos relevantes (por `webhook_type` → `webhook_code`)** `[B-webhook]`:
  - `ACCOUNTS` → `historical_update`, `new_accounts_available`
  - `TRANSACTIONS` → `historical_update`, `new_transactions_available`, `transactions_updated`, `transactions_deleted`
  - `OWNERS` → `historical_update`, `new_owners_available`
  - `BILLS` → `historical_update`, `new_bills_available`
  - `INVESTMENTS`, `INVESTMENT_TRANSACTIONS` → `historical_update`, `new_*_available`
  - `CONSENT` → `openfinance_consent_about_to_expire`, `openfinance_consent_expired`, `openfinance_consent_with_unrecoverable_resources`, `openfinance_consent_with_temporarily_unavailable_resources`, `consent_rejected`, `openfinance_consent_expiration_changed`
  - `LINK` → `invalid_credentials`, `token_required`, `link_deleted`
- **Resposta exigida:** `2XX` assim que recebido `[B-webhook]`; o checklist pede `200 OK` em até **cinco segundos** `[B-checklist]`.
- **Retentativa:** sem `2XX`, a Belvo tenta **cinco vezes com recuo linear**; o intervalo exato não é informado `[B-webhook]`.
- **Garantias de entrega, ordenação e deduplicação:** **NÃO CONFIRMADO** — a página não declara `[B-webhook]`.
- **Padrão de uso:** o webhook é só o sinal; a aplicação faz `GET` do recurso com o `link` depois de recebê-lo `[B-widget]` `[B-checklist]`.

## 4. Permissões e níveis de acesso

- **Permissões do consentimento Open Finance** pedidas no token do widget: `REGISTER`, `ACCOUNTS`, `CREDIT_CARDS`, `CREDIT_OPERATIONS` (o guia diz que são exigidas exatamente assim) `[B-widget]`. O objeto de consentimento agrupa as permissões em `ACCOUNTS`, `CREDIT_CARDS`, `CREDIT_OPERATIONS`, `REGISTER`, `RESOURCES`, `INVESTMENTS` `[B-consent-det]`. Pedir somente `ACCOUNTS` (escopo mínimo para conciliação): **NÃO CONFIRMADO** — o guia indica que o conjunto é obrigatório.
- **Escopos do token do widget:** ver item 1.
- **Modo de acesso do link:** `single` ou `recurrent` (padrão `recurrent`) `[B-widget]`.
- **Produtos opcionais:** categorização (`category`, `subcategory`) e `merchant` exigem produto habilitado `[B-tx-det]`.
- **Papéis de usuários no dashboard:** **NÃO CONFIRMADO** (não procurado em página específica; nada apareceu nas páginas lidas).

## 5. Limites de requisição e política de 429

**API da Belvo:**
- A Belvo aplica limites por endpoint, **que podem mudar**; excedeu → `429`, com estrangulamento ou bloqueio `[B-erros]`. **Os valores numéricos gerais não são publicados** — **NÃO CONFIRMADO** (o índice da documentação não tem página de limites de requisição `[B-indice]`).
- Limites numéricos documentados: exclusão de contas/transações: **5 por minuto** (`429` se exceder); exclusão de links: 5 por minuto sem o cabeçalho `X-Belvo-Request-Mode: async`; atualização de histórico de link: 10 minutos de espera por link (`409`) `[B-auth]` `[B-tx]`.
- **Retentativa recomendada:** erros `50x` → recuo exponencial, até 5 tentativas, base 3 s, fator 2 (3, 6, 12, 24, 48 s); erros `40x` → não repetir, exceto `too_many_sessions` `[B-erros]` `[B-auth]`.
- **Timeout:** `408 request_timeout`; a Belvo permite cinco minutos para a operação `[B-erros]`.

**Limites operacionais do Open Finance (mensais, por CPF/CNPJ)** `[B-limites]`:

| Recurso | Limite mensal |
|---|---|
| Titulares (owners) | 8 |
| Contas | 8 (informação de limite de cheque especial até 420) |
| Transações | 8 para pedidos de até 365 dias; 240 para pedidos de menos de 6 dias |
| Saldos | 420 |
| Faturas | 30 |
| Investimentos | 30 |
| Transações de investimento | 8 |

- Excedeu → nada mais é recuperado para aquele CPF/CNPJ até o mês seguinte. Síncrono: `400` com `operational_limits_reached` segundo a página de limites `[B-limites]` (a página de erros classifica o mesmo código como `429` `[B-erros]` — **divergência na documentação**). Assíncrono: webhook com `operational_limits_reached` em `data.errors` `[B-limites]`.
- Cada link novo cria um consentimento novo e consome limites; um usuário criar quatro links no mês pode esgotá-los `[B-limites]`. Os limites valem por CPF/CNPJ, por tipo de dado **e por certificado** `[B-widget]`.

## 6. Dados efetivamente acessíveis (campo a campo)

**Transação** `[B-tx-det]` — campos preenchidos no Brasil (OFDA):
`id`, `internal_identification` (ID da instituição), `account`, `collected_at`, `created_at`, `value_date`, `transacted_at` (algumas instituições devolvem 00:00:00), `accounting_date` (cartão), `inferred_accounting_date`, `amount` (sempre positivo; o sentido vem de `type`), `local_currency_amount` (cartão), `currency`, `description`, `type` (`INFLOW`/`OUTFLOW`), `status` (`PENDING`/`PROCESSED`), `operation_type` (ex.: `TRANSFERENCIA_MESMA_INSTITUICAO`), `operation_type_additional_info`, `payment_type`, `mcc` (cartão), `counterparty`, `credit_card_data`, `loan_data`, `category`/`subcategory` e `merchant` (com produto habilitado).

- **`counterparty`:** `type` (`INDIVIDUAL`/`COMPANY`), `document_number` (CPF/CNPJ), `clearing_code`, `agency`, `check_digit`, `number` `[B-tx-det]`. Taxa real de preenchimento por instituição: **NÃO CONFIRMADO** (a Belvo não publica tabela de cobertura por instituição nas páginas lidas).
- **Sempre nulos no Brasil:** `balance` (saldo após a transação), `observations`, `reference` `[B-tx-det]`.
- **`credit_card_data`:** `bill_name`, `bill_due_date`, `bill_internal_identification` (só faturas fechadas), `bill_amount`, `card_number`, `fee_type`, `installment_identifier`, `number_of_installments` etc. `[B-tx-det]`.

**Conta** (subobjeto `account`) `[B-tx-det]`: `id`, `link`, `institution`, `category` (`CHECKING_ACCOUNT`, `SAVINGS_ACCOUNT`, `CREDIT_CARD`, `LOAN_ACCOUNT` etc.), `balance_type`, `type`, `subtype`, `name`, `number`, `agency`, `check_digit`, `currency`, `internal_identification`, `public_identification_name`/`_value`, `balance` (`current`, `available`, `blocked`, `automatically_invested`), `overdraft` (`arranged`, `used`, `unarranged`), `reserved_balances[]`, `credit_data`, `loan_data`. `funds_data` é nulo no Brasil.

**Titular (owner):** nome, contatos, documentos `[B-intro]`. Campos exatos: **NÃO CONFIRMADO** (referência não lida).

**Consentimento** `[B-consent-det]`: `id`, `display_name`, `document_number` (CPF), `belvo_institution_name`, `institution_display_name`, `link_id`, `user_name`, `expired_at`, `undefined_consent_expiration`, `consent_duration`, `created_at`, `status` (`AUTHORISED`, `AWAITING_AUTHORISATION_CONFIRMATION`, `AWAITING_AUTHORISATION`, `REJECTED`, `EXPIRED`), `permissions`.

Paginação geral: 100 por página, até 1000 com `page_size` `[B-tx]`.

## 7. Profundidade do histórico disponível

- Após o consentimento, a Belvo busca automaticamente **os últimos 12 meses** de contas, titulares, transações e faturas de cartão `[B-intro]` `[B-widget]`; a tabela de instituições marca "12" de histórico para todas `[B-inst-br]`.
- Links `single` com `fetch_resources` recuperam até 365 dias de forma assíncrona `[B-limites]`.
- A referência ressalva que o histórico disponível depende da instituição: pedir um ano onde só há seis meses devolve os seis meses `[B-tx]`.

## 8. Dados de taxas: existem? em que granularidade?

- **Tarifas de cartão de crédito:** `credit_card_data.fee_type` (`ANNUAL_FEE`, `NATIONAL_WITHDRAWAL`, `INTERNATIONAL_WITHDRAWAL`, `EMERGENCY_CREDIT_EVALUATION_FEE`, `DUPLICATE_ISSUANCE_FEE`, `PAYMENT_FEE`, `SMS_FEE`, `OTHERS`) e `fee_type_additional_info`, por transação `[B-tx-det]`.
- **Operações de crédito:** `loan_data.fees[]` (`name`, `code`, `amount`) e `loan_data.charges[]` na transação; `fees[]`, `contracted_charges[]` e `interest_rates[]` na conta de empréstimo `[B-tx-det]`.
- **Tarifas de conta corrente:** aparecem como transações; existe a categoria "Fees & Charges" no produto de categorização (opcional) `[B-tx-det]`. Os valores possíveis de `operation_type` para tarifas: **NÃO CONFIRMADO** (a referência só mostra um exemplo).
- **Taxas de adquirência (MDR), antecipação de recebíveis, taxa por transação de gateway:** **não existem** nas páginas lidas.

## 9. Dados bancários: existem? sob que condição?

- **Existem:** titulares, contas, saldos, transações, faturas, investimentos e transações de investimento; empréstimos vêm dentro de contas `[B-intro]`.
- **Condições:**
  1. **Consentimento** concedido pelo usuário na instituição, via widget hospedado (`https://widget.belvo.io/`) `[B-widget]`. A aplicação precisa ter CPF e nome completo; para empresas, **CPF e CNPJ**, e o CPF deve ser de pessoa com acesso à conta da empresa `[B-widget]`.
  2. **Validade do consentimento:** `consent_duration` em dias, valores permitidos **92, 183, 275 ou 366** (3, 6, 9, 12 meses), ou sem expiração quando `undefined_consent_expiration = true` (`expired_at` nulo) `[B-consent-det]`. Qual é o padrão e como a aplicação escolhe a duração no token do widget: **NÃO CONFIRMADO** `[B-widget]` `[B-token]`.
  3. **Renovação e revogação:** só o usuário renova ou revoga `[B-intro]`. A Belvo envia `openfinance_consent_about_to_expire` (até sete dias antes, em links recorrentes) e `openfinance_consent_expired` `[B-webhook]`; a aplicação manda o usuário ao **My Belvo Portal** em modo de renovação (`action=renew`, com `link_id`, `consent_id` e novo `access_token`) `[B-portal]`.
  4. **Obrigação de interface:** a aplicação deve oferecer um link visível e fácil para o My Belvo Portal (`https://meuportal.belvo.com/`) — público, personalizado ou em modo de renovação; a Belvo apresenta isso como exigência das regras do Open Finance `[B-portal]` `[B-widget]` `[B-checklist]`.
  5. Apagar o link revoga o consentimento associado, mas a página ressalva que o usuário ainda deve revogar o consentimento original pelo My Belvo Portal `[B-intro]`.
- **Frequência de atualização:** em links recorrentes, a taxa de atualização (**diária, semanal ou mensal**) é definida **com o time comercial** `[B-checklist]`; a cada atualização chega um webhook `new_{recurso}_available` `[B-intro]`. Frequências recomendadas para chamadas `POST`: saldos diariamente; transações semanalmente (últimos seis dias); contas, titulares e faturas mensalmente `[B-limites]`. Tempo real: não documentado.
- **Múltiplos aprovadores em PJ:** existe o status `AWAITING_AUTHORISATION_CONFIRMATION` `[B-consent-det]`; fluxo detalhado **NÃO CONFIRMADO**.

**Instituições suportadas (OFDA Brasil).** A página lista 34 instituições em 43 códigos (pessoa física = `retail`, empresa = `business`) `[B-inst-br]`:
- **Fora de beta:** Banco do Brasil (PF e PJ), Banco Pan (PF), Bradesco (PF e PJ), BTG (PF e PJ), BTG Empresas, Caixa (PF e PJ), Itaú (PF e PJ), Itaucard, Mercado Pago (PF e PJ), Next, Nubank (PF e PJ), PicPay, Safra (PF e PJ), Santander (PF e PJ), Santander Card, Sicoob (PF e PJ), Sicredi (PF e PJ), XP (PF).
- **Em beta** (podem falhar ao criar consentimento ou devolver dados incompletos): Banco BMG, Banco BV, Banco do Nordeste, Banrisul, Bradesco Card, BS2 (PJ), Citi (PJ), Digio, Digio (Uber), Safrapay (PJ), Unicred, XP (PJ).
- **Ausências notáveis na lista lida** (relevantes para PJ no Brasil): Inter, C6 Bank, PagBank, Cora, Stone — **não aparecem** `[B-inst-br]`. Confirmar pelo catálogo vivo antes de concluir que não há suporte.

## 10. Limitações comerciais (plano mínimo, contrato, parceria)

- **Planos:** Sandbox (gratuito, só teste e avaliação); **Launch — R$ 1.500/mês**; **Growth — preço sob medida**; Launch e Growth exigem contato comercial `[B-preco]`.
- **Restrição de segmento do Launch:** exclusivo para instituições de crédito, bancos, empresas de pagamento, fintechs, proptech/imobiliário e telecom; a página diz que outros segmentos e uso pessoal não são atendidos `[B-preco]`. **Risco para o Hermes:** uma plataforma de conciliação operada por software house/consultoria pode não se enquadrar; enquadramento **NÃO CONFIRMADO** — depende de resposta comercial da Belvo.
- **O que cada plano inclui** (quantidade de links, chamadas): **NÃO CONFIRMADO** — a página mostra os mesmos itens para os três planos `[B-preco]`.
- **Acesso à produção:** exige pedido de acesso, reunião com vendas e sessão de certificação (item 11) `[B-auth]`.
- **Regulatório (Resolução Conjunta nº 21, de 22/10/2026):** quem recebe dados do Open Finance por meio de instituição participante passa a ser "entidade parceira" de uma "instituição integradora", com contrato de parceria, consentimento expresso por entidade parceira, atestado anual de capacidade por auditor independente registrado na CVM e vedação de repasse a terceiros `[BCB-RC21]`. Como a Belvo está tratando isso com seus clientes: **NÃO CONFIRMADO** (nenhuma página da Belvo sobre o tema foi encontrada nesta pesquisa).

## 11. Necessidade de homologação / certificação

- **Sim, pela Belvo:** para ir à produção é preciso pedir acesso, fazer reunião com vendas e uma **sessão de certificação com um engenheiro da Belvo**; depois, solicitar chaves de produção `[B-auth]`. O checklist de integração (widget, tratamento de erros, webhooks, My Belvo Portal, prevenção de links duplicados) deve estar cumprido antes do pedido `[B-checklist]`. Prazo do processo: **NÃO CONFIRMADO**.
- **Certificação própria no Open Finance (FAPI, diretório):** não é exigida do cliente nas páginas lidas — a Belvo é quem opera na rede. O que recai sobre o cliente é o regime de entidade parceira (item 10).
- **Status regulatório da Belvo:** o site afirma "A Belvo é autorizada pelo Banco Central como Iniciadora de Transação de Pagamento (ITP)" e cita ISO/IEC 27001:2022 e PCI DSS `[B-itp]`. Razão social, CNPJ e conferência no cadastro público do Banco Central: **NÃO CONFIRMADO** (não constam na página lida; cadastro do BC não consultado).

## 12. Custos de utilização, quando públicos

- Launch: **R$ 1.500/mês**; Growth: sob consulta; Sandbox: gratuito `[B-preco]`.
- **Custo por link conectado, por chamada ou por atualização:** **NÃO CONFIRMADO** — não é publicado `[B-preco]`.
- "Descontos por volume" aparecem como item de serviço, sem tabela `[B-preco]`.
- Programa de créditos para startups: visto apenas em notícia de terceiros, não em fonte oficial — **NÃO CONFIRMADO**.

## 13. Ambiente de sandbox: existe? como obter?

- **Existe e é gratuito**, por cadastro direto no dashboard (sem contato comercial) `[B-preco]` `[B-inicio]`. Base `https://sandbox.belvo.com` `[B-auth]`.
- **Open Finance Brasil no sandbox:** instituição `ofmockbank_br_retail`, para testar consentimento e dados; é mantida por **serviço externo**, sem garantia de qualidade ou disponibilidade; as credenciais de teste ficam em artigo externo de terceiro, citado pela página `[B-sandbox]`. Instituição de teste PJ (`business`) no sandbox: **NÃO CONFIRMADO**.
- **Limitações:** o sandbox é **zerado no primeiro dia de cada mês**; paginação de 10 itens (contra 100 em produção); Payments Brazil e Employments Brazil não estão disponíveis `[B-sandbox]`.
- É possível disparar webhooks de teste pelo dashboard `[B-webhook]`.

## 14. O que este provedor NÃO fornece (obrigatório)

1. **Liquidações de adquirentes, agenda de recebíveis, MDR e antecipação** — nenhum recurso na documentação lida `[B-indice]` `[B-inst-det]`.
2. **Saldo após cada transação no Brasil** — `balance` da transação é sempre nulo em OFDA `[B-tx-det]`; saldo progressivo teria de ser reconstruído pelo Hermes.
3. **Campo `reference` e `observations`** — nulos no Brasil `[B-tx-det]`.
4. **Assinatura criptográfica de webhook** — só cabeçalho `Authorization` fixo e lista de IPs `[B-webhook]`.
5. **Limites numéricos públicos de requisição** — a documentação diz que existem e podem mudar `[B-erros]`.
6. **Tempo real** — atualização diária, semanal ou mensal, acertada com vendas `[B-checklist]`.
7. **Histórico além de 12 meses** `[B-intro]`.
8. **Preço público por link** `[B-preco]`.
9. **Renovação ou revogação de consentimento pela aplicação** — só o usuário, via My Belvo Portal ou app do banco `[B-intro]` `[B-portal]`.
10. **Cobertura de vários bancos PJ relevantes** na lista lida (Inter, C6, PagBank, Cora, Stone ausentes; vários em beta) `[B-inst-br]`.
11. **Tabela de tarifas bancárias** — só lançamentos e tipos de tarifa de cartão/crédito `[B-tx-det]`.
12. **Dados de boletos emitidos/cobranças registradas** — não encontrados na documentação de agregação `[B-indice]`.
13. **Sandbox estável para Open Finance Brasil** — depende de terceiro e é zerado mensalmente `[B-sandbox]`.

---

## Lista do que ficou NÃO CONFIRMADO

- Inexistência total de conector bancário brasileiro por credencial (só verificável no catálogo vivo).
- Modalidade de conexão do produto Employments Brazil.
- Validade e rotação das chaves de API; validade do token do widget.
- Filtros aceitos por `GET /api/institutions/`.
- Garantias de entrega/ordenação de webhooks e intervalo exato das retentativas.
- Limites numéricos gerais de requisição.
- Código HTTP de `operational_limits_reached` (400 em uma página, 429 em outra).
- Duração padrão do consentimento e como configurá-la no token do widget; possibilidade de pedir só a permissão `ACCOUNTS`.
- Taxa de preenchimento de `counterparty` por instituição; valores de `operation_type` para tarifas.
- Campos exatos do recurso de titulares.
- Fluxo de múltiplos aprovadores em PJ.
- Enquadramento do Hermes no plano Launch; conteúdo de cada plano; preço por link.
- Prazo do processo de certificação da Belvo.
- Razão social/CNPJ da entidade regulada e conferência no cadastro do Banco Central.
- Tratamento da Resolução Conjunta nº 21/2026 pela Belvo.
- Instituição de teste PJ no sandbox.

---

## Conclusão de viabilidade para o Hermes

**CONDICIONADO** (com mais ressalvas que a Pluggy).

Viável para **extrato e saldo por consentimento Open Finance**, aceitando só instituições `integration_type = openfinance`. Pontos que pesam contra: restrição de segmento do plano de entrada, ausência de assinatura de webhook, limites de requisição não publicados, saldo por transação inexistente no Brasil, cobertura PJ menor na lista lida e frequência de atualização dependente de negociação. Inviável para taxas de adquirência e liquidações de cartão.

O que falta:
1. **Resposta comercial da Belvo** sobre o enquadramento do Hermes (plano Launch × Growth), preço por link e frequência de atualização contratável.
2. **Contrato** e **sessão de certificação** com a Belvo para acesso à produção.
3. **Credenciais** (`secretId`/`secretPassword`) de sandbox e produção — hoje inexistentes.
4. **Assessoria regulatória** sobre o regime de entidade parceira (Resolução Conjunta nº 21/2026), LGPD e a exigência de expor o My Belvo Portal aos usuários.
5. **Confirmações técnicas:** catálogo vivo de instituições PJ, duração de consentimento configurável, preenchimento de contraparte, garantias de webhook.
6. **Desenho do Hermes:** validação de webhook por segredo + lista de IPs, reconstrução de saldo, respeito às cotas mensais por CPF/CNPJ, prevenção de links duplicados e fluxo de renovação via My Belvo Portal.

## Estado no Hermes

somente investigação; nenhum adaptador implementado; nenhuma credencial disponível; nada foi testado contra o provedor.

---

## Fontes

- `[B-indice]` https://developers.belvo.com/llms.txt
- `[B-intro]` https://developers.belvo.com/products/aggregation_brazil/aggregation-brazil-introduction.md
- `[B-limites]` https://developers.belvo.com/products/aggregation_brazil/aggregation-brazil-data-retrieval-limits.md
- `[B-inst-br]` https://developers.belvo.com/products/aggregation_brazil/aggregation-brazil-institutions.md
- `[B-checklist]` https://developers.belvo.com/products/aggregation_brazil/aggregation-brazil-integration-checklist.md
- `[B-widget]` https://developers.belvo.com/products/aggregation_brazil/aggregation-brazil-integration-widget.md
- `[B-portal]` https://developers.belvo.com/products/aggregation_brazil/aggregation-brazil-mybelvoportal.md
- `[B-inicio]` https://developers.belvo.com/products/aggregation_brazil/prerequisites-get-started-in-10-minutes.md
- `[B-webhook]` https://developers.belvo.com/developer_resources/resources-webhooks-aggregation.md
- `[B-sandbox]` https://developers.belvo.com/developer_resources/resources-sandbox.md
- `[B-erros]` https://developers.belvo.com/developer_resources/resources-belvo-api-errors.md
- `[B-auth]` https://developers.belvo.com/reference/authentication-1
- `[B-inst-list]` https://developers.belvo.com/apis/belvoopenapispec/institutions
- `[B-inst-det]` https://developers.belvo.com/apis/belvoopenapispec/institutions/detailinstitution
- `[B-token]` https://developers.belvo.com/apis/belvoopenapispec/widget-access-token/generatewidgetaccesstoken
- `[B-consent]` https://developers.belvo.com/apis/belvoopenapispec/consents
- `[B-consent-det]` https://developers.belvo.com/apis/belvoopenapispec/consents/detailconsent
- `[B-tx]` https://developers.belvo.com/apis/belvoopenapispec/transactions
- `[B-tx-det]` https://developers.belvo.com/apis/belvoopenapispec/transactions/detailtransaction
- `[B-preco]` https://belvo.com/pt-br/planos-precos/
- `[B-itp]` https://belvo.com/pt-br/produtos/infraestrutura-de-pagamentos/
- `[BCB-RC21]` https://www.bcb.gov.br/estabilidadefinanceira/exibenormativo?tipo=Resolu%C3%A7%C3%A3o%20Conjunta&numero=21 (texto lido pela API do portal: https://www.bcb.gov.br/api/conteudo/app/normativos/exibenormativo?p1=Resolu%C3%A7%C3%A3o%20Conjunta&p2=21)
