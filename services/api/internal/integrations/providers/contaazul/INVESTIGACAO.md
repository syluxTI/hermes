# Ficha de investigação — Conta Azul

**Provedor:** Conta Azul (ERP de gestão financeira para pequenas empresas)
**Data da consulta:** 2026-12-22
**URL da documentação oficial:** <https://developers.contaazul.com/>

> **Como ler esta ficha.** Só entra aqui o que foi lido na documentação pública oficial, com a referência `[C-xx]` da seção "Fontes". O que não foi encontrado aparece como **NÃO CONFIRMADO**. As páginas foram lidas por ferramenta de consulta web, que devolve o conteúdo resumido: nomes de campos e números devem ser reconferidos na fonte. **Nada foi testado contra a API real: o Hermes não tem aplicação cadastrada nem credencial (bloqueio Q-05).**

---

## 1. Autenticação: tipo, fluxo, escopos, validade do token, renovação

- **Tipo:** OAuth 2.0, fluxo *authorization code* `[C-code]`.
- **Autorização:** `https://login.contaazul.com/#/oauth/authorize?response_type=code&client_id=…&redirect_uri=…&state=…&scope=openid+profile+aws.cognito.signin.user.admin` `[C-code]`. O registro de mudanças informa que esse endereço substituiu `auth.contaazul.com/login` (entrada de 2026-08-14) `[C-log]`.
- **Código de autorização:** válido por 3 minutos `[C-faq]`.
- **Troca do código:** `POST https://api-v2.contaazul.com/oauth/token`, cabeçalho `Authorization: Basic base64(client_id:client_secret)`, corpo de formulário `grant_type=authorization_code`, `code`, `redirect_uri`. Resposta: `access_token`, `expires_in` (3600), `refresh_token`, `token_type` (`Bearer`) `[C-token]`.
- **Renovação:** mesmo endpoint, `grant_type=refresh_token` e `refresh_token`. **Cada renovação devolve um refresh_token novo e invalida o anterior** `[C-refresh]`. O refresh_token vale até 2 anos (entrada de 2026-10-01 do registro de mudanças) `[C-log]`.
- **Falha de renovação:** HTTP 400 com `error: invalid_grant` e `error_subtype` `access_revoked`, `invalid_refresh_token` ou `invalid_client` `[C-refresh]`.
- **Escopos:** o parâmetro `scope` é o fixo mostrado acima; não há escopos por recurso documentados.
- **Revogação:** o registro de mudanças cita um endpoint de revogação de acesso (entrada de 2026-09-15) `[C-log]`; caminho e parâmetros **NÃO CONFIRMADOS**. O Hermes não o chama: desconectar apaga os tokens do cofre, mas **não revoga o acesso do lado da Conta Azul**.

## 2. Endpoints relevantes

Base: `https://api-v2.contaazul.com`, com `Authorization: Bearer <JWT>` `[C-fin]`.

| Assunto | Endpoint | Observações | Fonte |
|---|---|---|---|
| Contas a receber | `GET /v1/financeiro/eventos-financeiros/contas-a-receber/buscar` | Obrigatórios: `pagina`, `tamanho_pagina`, `data_vencimento_de`, `data_vencimento_ate`. Opcionais: `data_alteracao_de`/`ate`, datas de competência e pagamento, `status`, identificadores. | `[C-fin]` |
| Contas a pagar | `GET /v1/financeiro/eventos-financeiros/contas-a-pagar/buscar` | Mesmos parâmetros. | `[C-fin]` |
| Contas financeiras | `GET /v1/conta-financeira`, `GET /v1/conta-financeira/{id}/saldo-atual` | Esquema de resposta **NÃO CONFIRMADO**; não implementado. | `[C-fin]` |
| Transferências | `GET /v1/financeiro/transferencias` | Não implementado. | `[C-fin]` |
| Parcelas, alterações, saldo inicial | citados na referência | Não lidos em detalhe; não implementados. | `[C-fin]` |

- O registro de mudanças informa que a variante `POST …/buscar` foi removida em 2026-10-19; usa-se `GET` `[C-log]`.
- **Filtro de alteração:** `data_alteracao_de`/`ate` em ISO 8601, fuso de São Paulo (GMT-3), intervalo máximo de 365 dias `[C-fin]`. Se o formato aceita ou exige deslocamento de fuso: **NÃO CONFIRMADO** (o adaptador envia data e hora locais de São Paulo, sem deslocamento).
- Valores aceitos de `tamanho_pagina` e amplitude máxima do intervalo de vencimento: **NÃO CONFIRMADOS**.
- Erros documentados: 400, 401, 429, 500 `[C-fin]`.

## 3. Webhooks: eventos, assinatura, retentativa, garantias de entrega

**A Conta Azul informa que não oferece webhooks** `[C-faq]`. Toda atualização é por consulta periódica.

## 4. Permissões e níveis de acesso

O acesso é o do usuário que dá o consentimento, sobre a conta (empresa) do ERP à qual ele está conectado. Granularidade de permissões por recurso: **NÃO CONFIRMADA**.

## 5. Limites de requisição e política de 429

600 requisições por minuto e 10 por segundo, por conta do ERP conectada; o 429 traz `Retry-After` e os campos `error`/`error_description` (entrada de 2026-11-04 do registro de mudanças) `[C-log]`.

## 6. Dados efetivamente acessíveis (campo a campo)

**Evento financeiro (parcela a receber ou a pagar)** `[C-fin]`: `id`, `descricao`, `data_vencimento`, `status`, `status_traduzido` (`PERDIDO`, `RECEBIDO`, `EM_ABERTO`, `RENEGOCIADO`, `RECEBIDO_PARCIAL`, `ATRASADO`), `total`, `nao_pago`, `pago`, `data_criacao`, `data_alteracao`, `data_competencia`, `categorias`, `centros_custo`, `cliente {id, nome}` ou `fornecedor {id, nome}`, `renegociacao`. A resposta traz `itens_totais`, `itens[]` e `totais`.

- **Moeda:** não há campo de moeda. O adaptador grava `BRL` por **inferência**, não por informação da documentação.
- **Documento (CNPJ/CPF) da contraparte:** não vem no evento; só `id` e `nome`.
- **Data de pagamento efetivo:** não vem como campo do item na listagem lida; o adaptador não grava data de liquidação.

## 7. Profundidade do histórico disponível

**NÃO CONFIRMADO.** A documentação lida não declara limite de histórico. A busca exige intervalo de vencimento, cuja amplitude máxima também não foi confirmada.

## 8. Dados de taxas: existem? em que granularidade?

**Não identificados.** Os eventos trazem total, pago e não pago; não há campo de tarifa de meio de pagamento. O Hermes não grava taxa para a Conta Azul.

## 9. Dados bancários: existem? sob que condição?

O ERP mantém "contas financeiras" cadastradas pelo usuário, com saldo `[C-fin]`. São registros **do ERP**, não extrato do banco: o saldo é o que o ERP calcula a partir dos lançamentos. Não há acesso a extrato bancário. Leitura das contas financeiras não implementada (esquema não confirmado).

## 10. Limitações comerciais (plano mínimo, contrato, parceria)

É preciso cadastrar uma aplicação no portal de desenvolvedores para obter `client_id` e `client_secret`. Exigência de plano do ERP, contrato de parceria ou aprovação comercial: **NÃO CONFIRMADA**.

## 11. Necessidade de homologação / certificação

**NÃO CONFIRMADA.** Não foi localizada descrição de processo de homologação para a aplicação sair do modo de desenvolvimento.

## 12. Custos de utilização, quando públicos

**NÃO CONFIRMADO.** Nenhum preço de uso da API foi localizado.

## 13. Ambiente de sandbox: existe? como obter?

**Não há sandbox dedicado.** Uma aplicação de desenvolvimento dá acesso a uma conta de desenvolvimento com dados fictícios, válida por 30 dias `[C-faq]`. As chamadas vão para o mesmo endereço de produção.

## 14. O que este provedor NÃO fornece

- Webhooks.
- Extrato bancário real ou qualquer dado vindo do banco.
- Tarifas de meio de pagamento por transação.
- Campo de moeda.
- Documento da contraparte no evento financeiro.
- Sandbox dedicado e permanente.
- Escopos por recurso.
- Contratos e condições comerciais do cliente com seus fornecedores de pagamento.

---

## Estado no Hermes

- **Adaptador implementado** em `contaazul.go`, conforme esta ficha, e **aprovado na suíte de contrato** contra o emulador `contaazultest` (servidor HTTP de teste que reproduz o endpoint de token com rotação do refresh_token e as duas buscas com os parâmetros obrigatórios).
- **Não validado com credencial real.** O emulador nasce da mesma leitura da documentação que o adaptador: prova coerência interna, não conformidade com a Conta Azul.
- No catálogo aparece como `implemented_unvalidated` ("implementado, não validado com credencial real").
- Capacidades declaradas: transações (contas a receber e a pagar), carga histórica, sincronização incremental pelo filtro de alteração. Indisponíveis, com o motivo na tela: contas, cobranças, taxas, extrato, saldos, liquidações, estornos, webhooks, operações de escrita.
- Fluxo de consentimento: a tela `/integracoes` do Hermes é o `redirect_uri`; o `state` é guardado só como hash, com validade de 15 minutos e uso único; a troca do código acontece no servidor. O novo refresh_token é gravado no cofre na mesma transação em que é recebido.
- O `redirect_uri` precisa estar cadastrado na aplicação da Conta Azul — passo manual do titular da aplicação.
- A validar na primeira conexão real: formato exato de `data_alteracao_*`; valores aceitos de `tamanho_pagina` (o adaptador usa 100); amplitude máxima do intervalo de vencimento (o adaptador consulta da data inicial da janela até 730 dias à frente); grafia real dos valores monetários; mapeamento de `status_traduzido` para os estados do núcleo; valores de estado de contas a pagar (a enumeração lida usa termos de recebimento).

## Fontes

- `[C-code]` <https://developers.contaazul.com/requestingcode>
- `[C-token]` <https://developers.contaazul.com/changecode>
- `[C-refresh]` <https://developers.contaazul.com/renewingaccesstoken>
- `[C-fin]` <https://developers.contaazul.com/docs/financial-apis-openapi>
- `[C-faq]` <https://developers.contaazul.com/faq>
- `[C-log]` <https://developers.contaazul.com/changelog>
