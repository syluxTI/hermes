# Ficha de investigação — Pluggy

**Provedor:** Pluggy (Pluggy Brasil Instituição de Pagamento Ltda.) — agregador de dados financeiros e iniciador de pagamentos
**Data da consulta:** 2026-12-22
**URL(s) da documentação oficial:**
- Índice da documentação: <https://docs.pluggy.ai/llms.txt>
- Documentação: <https://docs.pluggy.ai/>
- Preços: <https://www.pluggy.ai/pricing>
- Página institucional de Open Finance: <https://www.pluggy.ai/open-finance>

> **Como ler esta ficha.** Toda afirmação factual traz a referência `[P-xx]`, que aponta para a URL de origem listada na seção "Fontes" ao final. O que não foi encontrado na documentação oficial aparece como **NÃO CONFIRMADO**, com a descrição do que foi procurado. As páginas foram lidas por ferramenta de consulta web que devolve o conteúdo resumido; números e nomes de campos devem ser reconferidos na fonte antes de qualquer decisão contratual ou de implementação. Nada foi testado contra a API.

---

## Resumo crítico para o Hermes (leia primeiro)

A Pluggy tem **duas famílias de conectores** e elas se comportam de forma oposta diante da regra do Hermes ("nunca solicitar, transmitir ou armazenar senha bancária do cliente; nunca usar raspagem"):

| Modalidade | Como o usuário conecta | Respeita a regra do Hermes? |
|---|---|---|
| **Conectores Open Finance** (`isOpenFinance = true`) | O usuário informa CPF (PF) ou CNPJ (PJ); a autenticação ocorre na página/app da própria instituição, em pop-up ou redirecionamento; depois ele escolhe os dados a compartilhar `[P-of-item]`. A Pluggy afirma: "Nenhuma credencial bancária passa pelo seu sistema" `[P-site-of]`. | **Sim.** É o fluxo regulado, por consentimento. |
| **Conectores diretos** ("Pluggy connectors", `isOpenFinance = false`) | O usuário digita as credenciais do banco no widget Pluggy Connect (ou a aplicação as envia cifradas pela API); a Pluggy guarda as credenciais do Item até ele ser apagado `[P-dataprot]` `[P-sec]` `[P-widget]`. A FAQ descreve esses conectores como tecnologia própria, com acesso "direto à instituição financeira", lendo os dados "como mostrados no internet banking" `[P-faq]`. | **Não.** Há solicitação e armazenamento (pela Pluggy) da credencial bancária do cliente final, e o acesso não é o canal regulado. A documentação **não usa a palavra "raspagem"** `[P-faq]` `[P-sec]`; a técnica exata é **NÃO CONFIRMADA**, mas a descrição oficial ("como mostrados no internet banking", com credenciais do usuário) é incompatível com a regra do Hermes de qualquer forma. |
| **MeuPluggy** | Conector gratuito, apenas para dados pessoais do próprio usuário, com limite de 5 conexões ativas por titular `[P-preco]`. | Fora de escopo: não serve para uso comercial multi-cliente. |
| **Boleto Management API (beta)** | Usa uma "Boleto Connection" que guarda as credenciais com que a Pluggy age na instituição; pode ser criada a partir de um Item existente ou enviando credenciais `[P-boleto]`. | **NÃO CONFIRMADO** se são credenciais de API corporativa emitidas pelo banco ou credenciais de acesso do usuário (a página remete à página de cobertura, não lida em detalhe). Tratar como vedado até confirmação. |

**Consequência prática:** um adaptador Pluggy no Hermes só pode listar e aceitar conectores com `isOpenFinance = true` e deve bloquear tecnicamente os demais (filtro em `GET /connectors?isOpenFinance=true` e lista explícita de `connectorIds` no widget).

---

## 1. Autenticação: tipo, fluxo, escopos, validade do token, renovação

- **Tipo:** par `CLIENT_ID` / `CLIENT_SECRET` trocado por uma **API Key** em `POST /auth`, sempre no servidor `[P-auth]`.
- **API Key:** dá acesso completo aos endpoints; **expira em 2 horas** `[P-auth]`. É enviada no cabeçalho `X-API-KEY` `[P-conn-list]`.
- **Renovação:** não há refresh token documentado; renova-se chamando `POST /auth` de novo. A documentação recomenda reutilizar a API Key para não esbarrar no limite de `/auth` `[P-rate]`.
- **Client secret:** segredos novos têm prefixo `pluggy_sk_` e 56 caracteres; **valem 180 dias** a partir da geração; segredos gerados antes de 24/11/2026 expiram em 24/11/2027 00:00 UTC; segredo expirado devolve `401` com `CLIENT_SECRET_EXPIRED` `[P-auth]`. Há uma receita oficial de rotação de segredo `[P-indice]`.
- **Connect Token:** criado por `POST /connect_token` com a API Key; **vale 30 minutos**; recomendação de um token por conexão; opções (`webhookUrl`, `clientUserId`, `oauthRedirectUri`, `avoidDuplicates`) vão dentro de `options`; `itemId` na raiz serve para atualizar um Item `[P-auth]`.
- **Escopos:** não há escopos OAuth por recurso. O Connect Token tem alcance reduzido (permite `GET /items/:id` e `GET /accounts?itemId=` com dados reduzidos; dados detalhados devolvem `403`) `[P-auth]`.
- **Lista de IPs permitidos:** existe página de "IP allowlist" na seção de segurança `[P-indice]`; conteúdo **NÃO CONFIRMADO** (página não lida).

## 2. Endpoints relevantes (transações, cobranças, taxas, liquidações, contas)

Base: `https://api.pluggy.ai` `[P-conn-list]`.

| Assunto | Endpoints | Fonte |
|---|---|---|
| Autenticação | `POST /auth`, `POST /connect_token` | `[P-indice]` |
| Catálogo de conectores | `GET /connectors`, `GET /connectors/{id}`, `POST /connectors/{id}/validate` | `[P-indice]` |
| Itens (conexões) | `POST /items`, `GET /items/{id}`, `PATCH /items/{id}`, `DELETE /items/{id}`, `GET /items/{id}/resources`, `POST /items/{id}/mfa`, `PATCH /items/{id}/disable-auto-sync`, `GET /v2/items` | `[P-indice]` |
| Consentimentos | `GET /consents`, `GET /consents/{id}`, `GET /consents/{id}/terms` | `[P-indice]` |
| Contas | `GET /accounts`, `GET /accounts/{id}`, `GET /accounts/{id}/balance` (saldo em tempo real, só Open Finance) | `[P-indice]` `[P-of-vs-direct]` |
| Transações | `GET /v2/transactions` (cursor), `GET /transactions` (marcado como descontinuado na página de webhooks), `GET /transactions/{id}`, `PATCH /transactions/{id}` | `[P-indice]` `[P-webhook]` |
| Faturas de cartão | `GET /bills`, `GET /bills/{id}` | `[P-indice]` |
| Empréstimos, investimentos, identidade | `GET /loans`, `GET /v2/investments`, `GET /identity` etc. | `[P-indice]` |
| Cobranças (boleto, beta) | `POST /boleto-connections`, `POST /boleto-connections/from-item`, `POST /boletos`, `GET /boletos/{id}`, `POST /boletos/{id}/cancel` | `[P-indice]` `[P-boleto]` |
| Pagamentos (Pix via Open Finance) | família `/payments/*`, `/smart-transfers/*`, `/pix-biometric/*` | `[P-indice]` |
| Status | `GET /api/status`, `GET /api/connectors-incidents`, `GET /api/summary` | `[P-indice]` |

- **Taxas:** não existe endpoint de taxas. Tarifas bancárias aparecem apenas como transações classificadas (ver item 8).
- **Liquidações (adquirência/recebíveis de cartão):** não existe endpoint. Ver item 14.

**Catálogo de conectores em tempo real.** `GET /connectors` aceita os filtros `countries`, `types`, `name`, `sandbox` (padrão `false`), `isOpenFinance`, `supportsPaymentInitiation` e `healthDetails`; devolve `page`, `total`, `totalPages`, `results[]`. Cada conector traz `id`, `name`, `institutionUrl`, `credentials[]` (campos de login exigidos), `type`, `health { status, stage }`, `products[]`, `isOpenFinance`, `oauth`, `hasMFA`, `isSandbox`, `country`, `createdAt`, `updatedAt` e as flags `supportsPaymentInitiation`, `supportsScheduledPayments`, `supportsSmartTransfers`, `supportsBoletoManagement` `[P-conn-list]`. A documentação orienta usar `/connectors?isOpenFinance=true` para a lista viva de instituições Open Finance e validar os produtos pelo campo `products` de cada conector `[P-of-overview]` `[P-of-inst]`.

## 3. Webhooks: eventos, assinatura, retentativa, garantias de entrega

- **Cadastro:** pelo Dashboard (Applications → Configure → Webhooks) ou passando `webhookUrl` ao criar Item, Connect Token ou Payment Request. A API **não** expõe a configuração de webhooks a API Keys (`403 WEBHOOKS_WRITE_NOT_ALLOWED`). URL deve ser HTTPS; `localhost` não é aceito `[P-webhook]`. Observação: a página de segurança de webhooks faz referência a `POST /webhooks` ao mesmo tempo em que diz que webhooks não são geridos pela API — **inconsistência na própria documentação** `[P-webhook-sec]`.
- **Eventos de dados:** `item/created`, `item/updated`, `item/deleted`, `item/error`, `item/waiting_user_input`, `item/waiting_user_action`, `item/login_succeeded`, `connector/status_updated`, `transactions/created`, `transactions/updated`, `transactions/deleted` `[P-webhook]`. Há também eventos de pagamento (`payment_intent/*`, `scheduled_payment/*`, `automatic_pix_payment/*`, `smart_transfer_*`, `pix_biometric_enrollment/*`) e `boleto/updated` `[P-webhook]` `[P-boleto]`.
- **Carga útil:** `event`, `eventId` (igual para o mesmo evento em todos os destinos), `clientId`, `triggeredBy` (`USER`, `CLIENT`, `SYNC`, `INTERNAL`), identificadores (`itemId`, `accountId`, `transactionIds` etc.) e `clientUserId` apenas nos eventos `item/*`. `transactions/created` traz `createdTransactionsLink` apontando para `GET /v2/transactions` com cursor `[P-webhook]`.
- **Assinatura:** opcional, por aplicação. Cabeçalho `X-Pluggy-Signature` no formato `t=<unix>,v1=<hex>`, HMAC-SHA256 sobre `<t>.<corpo bruto>` com o segredo de assinatura (prefixo `whsec_`, exibido uma única vez no Dashboard); rejeitar carimbos com mais de 5 minutos `[P-webhook]` `[P-webhook-sec]`. Também é possível configurar cabeçalhos próprios (ex.: `Authorization`); eles **não** são enviados quando o `webhookUrl` é definido por Item ou Connect Token `[P-webhook-sec]`.
- **IP de origem:** `52.67.145.81` `[P-webhook]`. mTLS não é mencionado `[P-webhook-sec]`.
- **Resposta exigida:** `2XX` em até **10 segundos**; responder primeiro, processar depois `[P-webhook]`.
- **Retentativa:** até **3 tentativas** — imediata, ~15 minutos após a primeira falha e ~2 horas após a segunda. Sem retentativa para `400`, `401`, `403`, `404`, `405`; demais não-2XX, erros de conexão e timeouts são repetidos; redirecionamentos `3XX` contam como falha. `item/waiting_user_input` e `item/login_succeeded` têm 3 tentativas com ~6 minutos de intervalo `[P-webhook]`.
- **Garantias de entrega e ordenação:** **NÃO CONFIRMADO** — a página não declara "pelo menos uma vez", "exatamente uma vez" nem ordem dos eventos; só diz que `eventId` permite idempotência `[P-webhook]` `[P-webhook-sec]`. Com apenas 3 tentativas em ~2h15, o Hermes precisaria de reconciliação periódica por consulta, não só por webhook.
- **Limitação relevante:** quando o consentimento expira, **nenhum webhook é enviado naquele momento**; o `item/error` só vem na próxima sincronização `[P-consent]`.

## 4. Permissões e níveis de acesso

- **API Key × Connect Token:** dois níveis apenas (acesso total no servidor; acesso reduzido no cliente) `[P-auth]`.
- **Permissões por produto no consentimento:** o objeto de consentimento lista `products` e, nos conectores Open Finance, `openFinancePermissionsGranted` (o que o usuário efetivamente autorizou) `[P-consent]`. `GET /items/{id}/resources` mostra o que a instituição declarou compartilhar naquele Item `[P-cobertura]`.
- **Recursos condicionados ao plano:** Open Finance é descrito como **recurso Premium**, habilitado mediante contato com vendas `[P-of-overview]`; `category` e `merchant` exigem plano **Pro** `[P-tx]`; a listagem de itens vem desabilitada por padrão e não existe no plano gratuito `[P-faq]`.
- **Equipe:** há página de "Team access" `[P-indice]`; papéis **NÃO CONFIRMADOS** (página não lida; sabe-se apenas que o "Owner" gera o segredo de assinatura `[P-webhook-sec]`).

## 5. Limites de requisição e política de 429

**API da Pluggy (por minuto, por IP, por endpoint)** `[P-rate]`:
- **360 req/min:** `POST /auth`; `GET /accounts` e `/accounts/{id}`; `GET /transactions` e `/transactions/{id}`; `GET /investments*`; `GET /v2/items`; `GET /items/{id}/resources`; `GET /consents*`.
- **20 req/min:** `PATCH /items` (pensado para atualização disparada pelo usuário; para atualização diária usar auto-sync).
- **429:** mensagem "Too many requests. Please try again later"; continua em 429 até o contador de um minuto zerar. Cabeçalhos `RateLimit-Limit`, `RateLimit-Reset` (segundos) e `Retry-After` (a documentação diz que devolve sempre 60). Recomendação: esperar `RateLimit-Reset`, evitar paralelismo no mesmo endpoint, pedir aumento ao suporte se necessário.

**Limites operacionais do Open Finance (mensais, por CPF/CNPJ + instituição + produto)** `[P-of-rate]`:

| Produto | Teto mensal | Quando é buscado |
|---|---|---|
| Lista e detalhes de contas | 4 | criação e depois a cada 7 dias |
| Saldo | 420 | a cada atualização |
| Transações recentes (1–6 dias) | 240 | a cada atualização |
| Transações não recentes (7–365 dias) | 4 | criação e depois a cada 7 dias |
| Cartões: lista/detalhes | 4 | criação e a cada 7 dias |
| Cartões: faturas e transações de fatura | 30 | criação e diariamente |
| Cartões: limites / transações recentes | 240 / 240 | a cada atualização |
| Identidade; lista de empréstimos | 4 | criação e a cada 7 dias |

- **HTTP 423:** cota mensal do produto esgotada; nada mais chega à instituição até o dia 1º do mês seguinte. Vários Itens do mesmo CPF/CNPJ na mesma instituição consomem a mesma cota `[P-of-rate]` `[P-faq]`.
- **HTTP 429 da instituição:** limite por minuto do banco; não consome a cota mensal `[P-of-rate]`.
- Na API da Pluggy isso aparece como Item em `PARTIAL_SUCCESS`, aviso em `statusDetail` (código genérico `004`) e produto com `isUpdated: false` `[P-of-rate]`.
- A Pluggy aborta chamadas Open Finance que passem de **15 segundos** `[P-of-rate]`.
- Contas correntes têm limite rígido de **260 recursos**; acima disso contas deixam de ser coletadas `[P-of-faq]`.

## 6. Dados efetivamente acessíveis (campo a campo)

**Conta** `[P-contas]`: `id`, `type` (`BANK`/`CREDIT`), `subtype` (`CHECKING_ACCOUNT`/`SAVINGS_ACCOUNT`/`CREDIT_CARD`), `number`, `balance`, `currencyCode`, `name`, `marketingName`, `owner`, `taxNumber` (CPF/CNPJ; disponibilidade varia), `bankData` (`transferNumber` no formato `<compe>/<agência>/<conta>`, `closingBalance`, `automaticallyInvestedBalance`, `overdraftContractedLimit`, `overdraftUsedLimit`, `unarrangedOverdraftAmount`), `creditData` (`minimumPayment`, `availableCreditLimit`, `creditLimit`, `balanceDueDate`, `balanceCloseDate` — sempre `null` em Open Finance —, `level`, `brand`, `status`, `holderType`, limites desagregados).

**Transação** `[P-tx]`: `id`, `date` (ISO 8601 em UTC — converter para GMT-3), `description`, `descriptionRaw`, `amount`, `amountInAccountCurrency`, `balance` (saldo após a transação; só em instituições suportadas — segundo `[P-of-vs-direct]`, apenas em conectores diretos como Itaú PJ e Bradesco PJ), `currencyCode`, `category` (plano Pro), `providerCode`, `status` (`PENDING`/`POSTED`), `type` (`DEBIT`/`CREDIT`), `operationType`, `providerId` (**só Open Finance**), `paymentData`, `creditCardMetadata`, `merchant` (plano Pro).

- `paymentData`: `payer`, `receiver` (cada um com `name`, `branchNumber`, `accountNumber`, `routingNumber`, `routingNumberISPB`, `documentNumber`), `referenceNumber`, `receiverReferenceId`, `paymentMethod` (PIX/TED/DOC), `reason`, `boletoMetadata` (`digitableLine`, `barcode`, `baseAmount`, `interestAmount`, `penaltyAmount`, `discountAmount`) `[P-tx]`.
  - **Atenção — divergência entre páginas:** a página de transações diz que `paymentData` está disponível só em conectores diretos `[P-tx]`; a página de diferenças diz que Open Finance e direto podem preenchê-lo, com completude variável `[P-of-vs-direct]`; a página de cobertura Open Finance trata apenas do **CPF/CNPJ da contraparte**, por tipo de operação e por instituição `[P-of-paydata]`. Para o Hermes: em Open Finance, contar no máximo com o documento da contraparte, e nem sempre. Nome e conta da contraparte em Open Finance: **NÃO CONFIRMADO**.
  - Cobertura do CPF/CNPJ da contraparte em Open Finance: PIX é o mais consistente (🟢 na maioria); TED a débito é fraco em vários (ex.: Itaú Empresas 618, Safra Empresas 697 marcados 🔴); operações em lote (TED, PIX, boleto, folha) não trazem contraparte; tarifas nunca trazem `[P-of-paydata]`.
  - `boletoMetadata` cobre só boletos já pagos; a Pluggy **não suporta DDA** `[P-tx]`.
- `operationType` (contas): `TED`, `DOC`, `PIX`, `TRANSFERENCIA_MESMA_INSTITUICAO`, `BOLETO`, `CONVENIO_ARRECADACAO`, `PACOTE_TARIFA_SERVICOS`, `TARIFA_SERVICOS_AVULSOS`, `FOLHA_PAGAMENTO`, `DEPOSITO`, `SAQUE`, `CARTAO`, `ENCARGOS_JUROS_CHEQUE_ESPECIAL`, `RENDIMENTO_APLIC_FINANCEIRA`, `PORTABILIDADE_SALARIO`, `RESGATE_APLIC_FINANCEIRA`, `OPERACAO_CREDITO`, `OUTROS` `[P-tx]`.
- Paginação: cursor, até 500 por página; filtros `accountId`, `ids` (máx. 500), `createdAtFrom`, `dateFrom`/`from`/`to`; não há filtro "alterado desde" — atualizações vêm pelos IDs do webhook `transactions/updated` `[P-tx]`.

**Consentimento** `[P-consent]`: `id`, `itemId`, `products`, `createdAt`, `openFinancePermissionsGranted`, `expiresAt` (`null` = sem expiração), `revokedAt`.

**Boleto (beta)** `[P-boleto]`: `id`, `boletoConnectionId`, `amount`, `status` (`OPEN`, `PAID`, `OVERDUE`, `CANCELLED`, `PROTESTED`), `seuNumero`, `dueDate`, `pixQr`, `digitableLine`, `nossoNumero`, `barcode`, `amountPaid`, `paymentOrigin`.

## 7. Profundidade do histórico disponível

- Transações: **até 12 meses** `[P-tx]`; a tabela de limites Open Finance fala em transações "não recentes" de 7 a 365 dias `[P-of-rate]`.
- Exceção documentada: Santander PJ (via operador de conta, conector direto) limitado aos **últimos 3 meses** e a **400 transações por dia** `[P-tx]`.
- Investimentos XP na primeira conexão: 1 ano (regulado) ou 4 anos (direto) `[P-of-faq]`.
- Pagamentos agendados (Itaú, C6): janela de 90 dias `[P-of-faq]`.
- Profundidade por instituição em Open Finance além do teto de 12 meses: **NÃO CONFIRMADO** (não há tabela por instituição).

## 8. Dados de taxas: existem? em que granularidade?

- **Tarifas bancárias:** existem apenas como **transações** classificadas por `operationType` (`PACOTE_TARIFA_SERVICOS`, `TARIFA_SERVICOS_AVULSOS`, `ENCARGOS_JUROS_CHEQUE_ESPECIAL`; em cartão, `TARIFA`) `[P-tx]`. Granularidade: o lançamento debitado, sem tabela de preços nem base de cálculo.
- **Encargos de boleto pago:** `interestAmount`, `penaltyAmount`, `discountAmount` em `boletoMetadata` (conectores diretos) `[P-tx]`.
- **Taxas de adquirência (MDR), antecipação, taxa por transação de maquininha/gateway:** **não existem** na documentação lida. A visão geral de Open Finance menciona que tipos "Payment Processor" e "Digital Economy" não são suportados em Open Finance, mas que há conectores diretos para eles `[P-of-overview]`; quais dados esses conectores trazem é **NÃO CONFIRMADO** — e, sendo diretos, ficam fora do que o Hermes pode usar.

## 9. Dados bancários: existem? sob que condição?

- **Existem**: contas, saldos, extrato, cartões, faturas, empréstimos, investimentos, identidade `[P-of-overview]`.
- **Condições:**
  1. consentimento do titular por Item; em Open Finance o consentimento, por padrão, **não expira** (`expiresAt: null`), mas o usuário pode mudar isso; a página cita o Inter PJ com validade padrão de um ano `[P-consent]`. O site institucional diz que o usuário escolhe os dados e a duração `[P-site-of]`;
  2. revogação a qualquer momento no app do banco; a instituição não avisa em tempo real — a Pluggy só detecta na próxima sincronização (`USER_AUTHORIZATION_REVOKED`, webhook `item/error`) `[P-consent]`;
  3. consentimento expirado: endpoints devolvem lista vazia/404; renovação pelo widget com `updateItem` no mesmo Item, o usuário reautoriza na instituição `[P-consent]`;
  4. a documentação alerta para **não** disparar atualizações automáticas em lote sobre Itens com consentimento expirado/revogado `[P-consent]`;
  5. Open Finance precisa estar habilitado no plano (recurso Premium, via vendas) `[P-of-overview]`.
- **Frequência de atualização:** Itens atualizáveis sincronizam **uma vez por dia** por padrão; algumas conexões atualizam mais de uma vez ao dia, mas só parte dos produtos `[P-ciclo]`. Em Open Finance, transações novas podem levar **até 24 horas** `[P-faq]`. Auto-sync só existe em aplicações de produção, com hora de início escolhida pelo cliente `[P-faq]`. Atualização manual: `PATCH /items/{id}` (20/min) `[P-rate]`.
- **Fluxo PJ com múltiplos aprovadores:** o sandbox tem CPFs de teste para "autorização múltipla aprovada/rejeitada" `[P-sandbox]` e existe o status `WAITING_USER_ACTION` / `USER_AUTHORIZATION_PENDING` `[P-ciclo]`; a descrição detalhada do fluxo de alçada dupla é **NÃO CONFIRMADA**.

**Instituições Open Finance.** A página de cobertura lista com cobertura completa, entre outras: Banco do Brasil, Banco do Nordeste, Banrisul, BRB, Bradesco, BTG Pactual, C6 Bank, Caixa, Citi, InfinitePay, Inter, Itaú, Mercado Pago, Nubank, PagBank, Sicoob, Sicredi, Santander, Safra, Unicred, XP `[P-of-inst]`. Cada contexto (PF, PJ, investimentos) é um conector separado com ID próprio `[P-of-inst]`. A contagem total de instituições **não é informada** `[P-site-of]`; a fonte de verdade é `GET /connectors?isOpenFinance=true` `[P-of-inst]`.

## 10. Limitações comerciais (plano mínimo, contrato, parceria)

- Plano **Dados** a partir de **R$ 2.500/mês**, com até 500 conexões ativas; outros volumes exigem contato com vendas `[P-preco]`.
- Open Finance descrito na documentação como recurso Premium a habilitar com vendas `[P-of-overview]`. Se o plano Dados de R$ 2.500 já inclui Open Finance: a página de preços fala em acesso a "contas reais via Open Finance" no teste `[P-preco]`, mas a correspondência exata plano ↔ Premium é **NÃO CONFIRMADA**.
- Ambiente de Desenvolvimento limitado a **100 itens**; produção sem limite de itens `[P-faq]`.
- **Regulatório (Resolução Conjunta nº 21, de 22/10/2026):** quem recebe dados do Open Finance por meio de instituição participante passa a ser "entidade parceira", com contrato de parceria, consentimento expresso e nominado por entidade parceira, atestado anual de capacidade por auditor independente registrado na CVM e vedação de repasse dos dados a terceiros `[BCB-RC21]`. A Pluggy afirma estar preparando contrato com as cláusulas exigidas, adaptação do fluxo de consentimento e registro de marca `[P-rc21]`. O cronograma de adequação de contratos vigentes ainda será definido pelo Banco Central `[BCB-RC21]`. **Isso se aplicaria ao Hermes** como cliente da Pluggy; o custo e o processo do atestado de auditoria são **NÃO CONFIRMADOS**.

## 11. Necessidade de homologação / certificação

- Processo formal de homologação da Pluggy antes da produção: **NÃO CONFIRMADO**. Existe um "Integration Checklist" `[P-indice]`, mas a página de visão geral lida trouxe só a introdução `[P-checklist]`; não se encontrou menção a sessão de certificação obrigatória.
- Certificação própria no Open Finance (FAPI, diretório): **não é exigida do cliente** no modelo de agregador — a Pluggy é quem participa como instituição autorizada (ITP) `[P-site-of]`. O que recai sobre o cliente é o regime de entidade parceira (item 10).
- Status regulatório da Pluggy: a empresa declara ser autorizada pelo Banco Central como Iniciadora de Transação de Pagamento, CNPJ 37.943.755/0001-30 `[P-site-of]`. Conferência no cadastro público do Banco Central: **NÃO CONFIRMADO** (não consultado nesta pesquisa).
- Certificações de segurança (ISO 27001, SOC 2): **NÃO CONFIRMADO** — não constam nas páginas de segurança lidas `[P-sec]` `[P-dataprot]`. O site cita AES-256 em repouso e TLS 1.3 em trânsito `[P-site-of]`.

## 12. Custos de utilização, quando públicos

- **Dados:** a partir de R$ 2.500/mês, até 500 conexões ativas incluídas; acima do mínimo, excedente cobrado **por requisição de leitura** (saldo, transações, investimentos contam como requisições) `[P-preco]`.
- **Pagamentos:** a partir de R$ 500/mês, cobrança por volume `[P-preco]`.
- **Preço unitário por item conectado:** **NÃO CONFIRMADO** — a página não publica valor por conexão nem o preço da requisição excedente `[P-preco]`. (Conta ilustrativa, não é preço oficial: R$ 2.500 ÷ 500 conexões = R$ 5,00 por conexão ativa/mês se o pacote for usado por inteiro.)
- **Teste grátis:** 15 dias em produção, sem cartão; ao fim, conexões pausadas e dados guardados por 30 dias `[P-preco]`.

## 13. Ambiente de sandbox: existe? como obter?

- **Existe.** Conectores de sandbox ficam acessíveis a partir do próprio ambiente (parâmetro `sandbox=true` em `GET /connectors`) `[P-sandbox]` `[P-conn-list]`. O site cita sandbox gratuito `[P-site-of]`.
- **Credenciais de teste (conector direto de sandbox "Pluggy Bank"):** usuário `user-ok`, senha `password-ok`, MFA `123456`; outros usuários simulam erros `[P-sandbox]`.
- **Open Finance no sandbox:** CPF `761.092.776-73` (fluxo básico); `238.242.640-30` e `051.177.670-55` (autorização múltipla aprovada/rejeitada); login no banco fictício `ralph.bragg@gmail.com` / `P@ssword01` `[P-sandbox]`.
- **Limitações:** dados sintéticos, renovados semanalmente; contas correntes de exemplo **sem Pix, TED ou transferências**; Itens de sandbox sem atualização há 30 dias são apagados; não serve como alvo de testes automatizados do comportamento da Pluggy `[P-sandbox]`.
- Passo a passo para criar a conta e obter as chaves: **NÃO CONFIRMADO** em detalhe (página "Get your API keys" existe em `[P-indice]`, não lida).

## 14. O que este provedor NÃO fornece (obrigatório)

1. **Liquidações de adquirentes, agenda de recebíveis de cartão, MDR e antecipação** — nenhum endpoint ou campo na documentação lida `[P-indice]`. A conciliação de vendas em cartão continua dependendo das adquirentes/registradoras.
2. **Tabela de tarifas ou taxa por operação** — só o lançamento de tarifa no extrato `[P-tx]`.
3. **DDA** — declarado como não suportado `[P-tx]`.
4. **Tempo real** — transações só após atualização do Item; em Open Finance, até 24 horas `[P-faq]`.
5. **Aviso imediato de revogação ou expiração de consentimento** — só na sincronização seguinte `[P-consent]`.
6. **Saldo após cada transação em Open Finance** — `balance` por transação só em conectores diretos `[P-of-vs-direct]`.
7. **Contraparte garantida** — em Open Finance, CPF/CNPJ da contraparte varia por instituição e tipo de operação; lotes e tarifas nunca trazem `[P-of-paydata]`.
8. **Histórico além de 12 meses** `[P-tx]`.
9. **Fatura aberta de cartão** — só após fechar ou vencer `[P-of-faq]`.
10. **Garantia de entrega de webhook** — não declarada; 3 tentativas `[P-webhook]`.
11. **Cobertura universal sem credencial** — instituições fora do Open Finance só por conector direto, que o Hermes não pode usar `[P-of-overview]` `[P-faq]`.
12. **Gestão de webhooks por API** `[P-webhook]`.
13. **Emissão de boleto em vários bancos** — beta, hoje Inter Empresas e sandbox; Bradesco em desenvolvimento `[P-boleto]`.

---

## Lista do que ficou NÃO CONFIRMADO

- Técnica exata dos conectores diretos (a documentação não usa "raspagem"; descreve leitura "como no internet banking" com credenciais do usuário).
- Natureza das credenciais da "Boleto Connection".
- Garantias de entrega e ordenação de webhooks.
- Nome e conta da contraparte em conectores Open Finance (páginas divergem).
- Profundidade de histórico por instituição.
- Fluxo detalhado de múltiplos aprovadores em PJ.
- Se o plano Dados de R$ 2.500/mês inclui Open Finance ("Premium") sem aditivo.
- Preço por item e preço da requisição excedente.
- Existência de homologação formal antes da produção.
- Certificações ISO 27001 / SOC 2.
- Autorização da Pluggy conferida no cadastro do Banco Central (só a declaração da própria empresa foi lida).
- Custo e processo do atestado de auditor independente exigido pela Resolução Conjunta nº 21.
- Papéis de equipe no Dashboard e conteúdo da página de IP allowlist.
- Dados oferecidos pelos conectores diretos de "Payment Processor".

---

## Conclusão de viabilidade para o Hermes

**CONDICIONADO.**

Viável para **extrato e saldo bancário por consentimento Open Finance**, desde que o adaptador aceite exclusivamente conectores `isOpenFinance = true`. Inviável para taxas de adquirência e liquidações de cartão (o provedor não as fornece) e vedado para qualquer conector direto.

O que falta:
1. **Contrato** com a Pluggy (plano Dados a partir de R$ 2.500/mês) com Open Finance habilitado e confirmação escrita de preço por conexão e por requisição excedente.
2. **Credenciais** (`CLIENT_ID`/`CLIENT_SECRET`) de desenvolvimento e produção — hoje inexistentes.
3. **Assessoria regulatória** sobre o enquadramento do Hermes como "entidade parceira" (Resolução Conjunta nº 21/2026): contrato de parceria, consentimento nominado, atestado anual por auditor registrado na CVM, vedação de repasse a terceiros (avaliar o impacto se o Hermes for operado por consultoria em nome de vários clientes) e LGPD.
4. **Confirmações técnicas com a Pluggy:** bloqueio de conectores diretos na aplicação, garantias de webhook, contraparte em Open Finance, fluxo PJ com alçada.
5. **Desenho do Hermes:** reconciliação periódica por consulta (webhook não basta), respeito às cotas mensais por CPF/CNPJ, tela de renovação de consentimento, e deduplicação de Itens por titular/instituição.

## Estado no Hermes

somente investigação; nenhum adaptador implementado; nenhuma credencial disponível; nada foi testado contra o provedor.

---

## Fontes

- `[P-indice]` https://docs.pluggy.ai/llms.txt
- `[P-auth]` https://docs.pluggy.ai/docs/authentication
- `[P-conn-list]` https://docs.pluggy.ai/en/reference/connector/connectors-list
- `[P-consent]` https://docs.pluggy.ai/en/docs/connections/consents.md
- `[P-ciclo]` https://docs.pluggy.ai/en/docs/connections/item-lifecycle.md
- `[P-cobertura]` https://docs.pluggy.ai/en/docs/connections/connectors-coverage.md
- `[P-of-vs-direct]` https://docs.pluggy.ai/en/docs/connections/open-finance-vs-direct-fields.md
- `[P-of-overview]` https://docs.pluggy.ai/en/docs/open-finance/overview.md
- `[P-of-inst]` https://docs.pluggy.ai/en/docs/open-finance/institutions-coverage.md
- `[P-of-item]` https://docs.pluggy.ai/en/docs/open-finance/creating-item.md
- `[P-of-faq]` https://docs.pluggy.ai/en/docs/open-finance/considerations-faq.md
- `[P-of-paydata]` https://docs.pluggy.ai/en/docs/open-finance/payment-data.md
- `[P-of-rate]` https://docs.pluggy.ai/en/docs/open-finance/rate-limits.md
- `[P-rate]` https://docs.pluggy.ai/en/docs/developer-tools/rate-limits.md
- `[P-webhook]` https://docs.pluggy.ai/en/docs/developer-tools/webhooks-ref.md
- `[P-webhook-sec]` https://docs.pluggy.ai/en/docs/developer-tools/webhook-security.md
- `[P-tx]` https://docs.pluggy.ai/en/docs/products/transactions.md
- `[P-contas]` https://docs.pluggy.ai/en/docs/products/accounts.md
- `[P-sandbox]` https://docs.pluggy.ai/en/docs/guides/sandbox.md
- `[P-sec]` https://docs.pluggy.ai/en/docs/security/overview.md
- `[P-dataprot]` https://docs.pluggy.ai/en/docs/security/data-protection.md
- `[P-widget]` https://docs.pluggy.ai/en/docs/connect-widget/introduction.md
- `[P-checklist]` https://docs.pluggy.ai/en/docs/integration-checklist/overview.md
- `[P-faq]` https://docs.pluggy.ai/en/docs/get-started/faq.md
- `[P-boleto]` https://docs.pluggy.ai/en/docs/boleto/management-api.md
- `[P-preco]` https://www.pluggy.ai/pricing
- `[P-site-of]` https://www.pluggy.ai/open-finance
- `[P-rc21]` https://www.pluggy.ai/blog/resolucao-conjunta-21-open-finance
- `[BCB-RC21]` https://www.bcb.gov.br/estabilidadefinanceira/exibenormativo?tipo=Resolu%C3%A7%C3%A3o%20Conjunta&numero=21 (texto lido pela API do portal: https://www.bcb.gov.br/api/conteudo/app/normativos/exibenormativo?p1=Resolu%C3%A7%C3%A3o%20Conjunta&p2=21)
