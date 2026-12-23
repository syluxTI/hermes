# Desempenho — consultas quentes e índices (Fase 10)

Medição de 22/12/2026 no ambiente local (PostgreSQL 17 em contêiner Docker, Windows 11). Tudo aqui foi
executado; o que não foi medido está dito no fim. **Nada foi medido na Railway.**

## Como foi medido

- Ferramenta: `services/api/internal/perftest` (`go test ./internal/perftest/`). O mesmo código é a
  regressão de desempenho da suíte e, com `HERMES_PERF_REPORT=<arquivo>`, o modo de medição.
- Volume, criado por fixture e removido ao fim (a remoção é conferida por consulta administrativa):

  | Tabela | Linhas (cliente principal) |
  | --- | --- |
  | `transactions` | 60 000 (+ 15 000 de um segundo cliente, de ruído) |
  | `financial_movements` | 60 000 (+ 15 000) |
  | `raw_records` | 120 000 (+ 30 000) |
  | `payment_fees` | 12 000 (+ 3 000) |
  | `staging_records` | 30 000 em uma ingestão |
  | `activity_logs` | 60 000 (além das ~21 000 já existentes no banco local) |
  | `tasks` | 30 000 em sete filas próprias (60 em fila, 30 em `dead_letter`) |
  | `reconciliation_items` / `_members` | 30 000 / 54 000 em cinco execuções |
  | `audit_findings` / `leakage_findings` | 15 000 / 15 000 |

  Dois anos de lançamentos; metade com data sem hora (meia-noite), o caso em que a ordem depende de
  `source_sequence`.
- Antes de medir: `VACUUM (ANALYZE)` nas tabelas grandes e `ANALYZE` nas tabelas pequenas das junções.
- Cada consulta roda como **`hermes_app`**, numa transação com `app.client_scope`/`app.user_id` definidos
  como `db.InScope` faz — a RLS participa do plano. `EXPLAIN (ANALYZE, BUFFERS)`: um aquecimento, cinco
  execuções, **mediana**.
- As listagens de transações usam as peças exportadas do código (`ledger.TransactionColumns`,
  `ledger.TransactionFrom`, `txfilter.Filter.Where`). As demais consultas foram copiadas dos repositórios
  (mesmo `FROM`, `WHERE`, `ORDER BY`); nas agregações do dashboard, a lista de agregados foi resumida, o que
  não muda o plano. Além disso os **repositórios reais** são chamados e cronometrados (seção 5).
- Três situações de escopo, porque dão planos diferentes: irrestrito com filtro `client_id`, irrestrito sem
  filtro, e carteira restrita sem filtro (só a RLS recorta).
- **Ruído**: outros agentes rodavam testes, `pg_dump` e restauração no mesmo banco. Consultas que não
  mudaram variaram até ~30 % entre a rodada "antes" e a "depois" (por exemplo `tx_resumo_cliente` 40 → 50 ms,
  `staging_resumo` 24 → 45 ms). Só diferenças de ordem de grandeza são tratadas como resultado; a contagem de
  buffers, que não sofre com a concorrência, é o número mais confiável.
- Saídas brutas, com todos os planos: `docs/performance/medicoes/`.

## 1. Três achados que explicam os planos

1. **A política de RLS não vira condição de índice.** `app_client_scope_allows(client_id)` é embutida como
   um `CASE` que o planejador só sabe aplicar como filtro. Para um operador de carteira restrita **sem**
   `client_id` na query string, nenhum índice iniciado por `client_id` serve: a listagem ordenava todas as
   linhas visíveis a cada página.
2. **Sob RLS, o cursor com `COALESCE` não vira condição de índice.** A paginação compara
   `(occurred_at, COALESCE(source_sequence, 0), id) < (...)`. O PostgreSQL só usa como condição de índice,
   à frente de uma política de segurança, expressões à prova de vazamento, e `COALESCE` não é tratado assim.
   Resultado: a comparação virava filtro e cada página relia o índice desde o começo — custo proporcional à
   profundidade (30 459 blocos para chegar ao meio de 60 000 linhas), **com qualquer índice**. Reproduzido
   isoladamente em tabela temporária: sem RLS a comparação é `Index Cond`; com RLS, `Filter`; com a coluna
   pura (sem `COALESCE`), `Index Cond`.
3. **Estatística velha das tabelas pequenas derruba os planos.** Na primeira rodada, com `companies`,
   `clients`, `financial_accounts` e `users` sem `ANALYZE` recente (as fixtures criam e apagam linhas o tempo
   todo), o planejador estimava 150 linhas onde havia 60 000 e ordenava tudo: listagens de 100–140 ms que,
   só com `ANALYZE`, caíram para menos de 1 ms. Não é caso para índice: é manutenção (autovacuum ligado;
   `ANALYZE` depois de carga em lote ou restauração). Os números "antes" abaixo já são com estatística correta.

## 2. Antes e depois

Tempo = mediana de execução em ms; buffers = blocos tocados.

| Consulta | Antes | Depois | O que mudou |
| --- | --- | --- | --- |
| Transações, 1ª página, carteira restrita sem filtro | 137,11 ms · 3 263 (Seq Scan + Sort) | 0,35 ms · 56 | `transactions_listing_idx` |
| Transações, 1ª página, irrestrito sem filtro | 120,17 ms · 3 263 (Seq Scan + Sort) | 0,36 ms · 56 | `transactions_listing_idx` |
| Transações, página profunda, carteira restrita | 96,58 ms · 3 263 | 0,42 ms · 56 | índice + limite do cursor |
| Transações, página profunda, com `client_id` | 15,64 ms · 30 459 | 0,82 ms · 89 | só o limite do cursor (índice já existia) |
| Movimentações, 1ª página, carteira restrita | 123,90 ms · 2 885 (Seq Scan + Sort) | 0,36 ms · 56 | `financial_movements_listing_idx` |
| Movimentações, página profunda, com `client_id` | 15,39 ms · 30 458 | 0,69 ms · 89 | só o limite do cursor |
| Dashboard: valores divergentes no período | 4 808,76 ms · 2 908 107 | 84,69 ms · 36 642 | `reconciliation_item_members_item_idx` |
| Trilha de atividade sem filtro, 1ª página | 47,48 ms · 1 623 (Seq Scan + Sort) | 0,20 ms · 9 | `activity_logs_listing_idx` |
| Tarefas sem filtro, 1ª página | 29,62 ms · 807 (Seq Scan + Sort) | 0,19 ms · 6 | `tasks_listing_idx` |

Sem mudança relevante (já bem atendidas, diferença dentro do ruído):

| Consulta | Antes | Depois | Plano |
| --- | --- | --- | --- |
| Transações, 1ª página, com `client_id` | 0,39 · 57 | 0,47 · 57 | `transactions_occurred_idx` + Incremental Sort |
| Transações por conta | 0,67 · 88 | 0,77 · 89 | `transactions_account_idx` |
| Transações com período, sentido e situação | 0,96 · 1 282 | 2,50 · 208 | passou a combinar dois índices por bitmap |
| Resumo do razão, 30 dias | 1,53 · 219 | 1,99 · 218 | `transactions_occurred_idx` |
| Dashboard, contagem e indicadores, 30 dias | 1,25 / 1,71 | 1,77 / 2,21 | `transactions_occurred_idx` |
| Dashboard, contas sem dados no período | 0,14 · 17 | 0,20 · 17 | `transactions_account_idx`, `financial_movements_account_idx` |
| Movimentações, 1ª página / por conta | 0,28 / 0,30 | 0,34 / 0,39 | índices existentes |
| Fila de revisão da conciliação | 0,41 · 71 | 0,56 · 71 | `reconciliation_items_review_idx` |
| Fila de revisão, carteira restrita | 0,42 · 73 | 0,52 · 73 | `reconciliation_items_listing_idx` |
| Resultados de uma execução | 0,36 · 65 | 0,43 · 66 | `reconciliation_items_listing_idx` |
| Membros de uma página de resultados | 0,38 · 294 | 0,48 · 296 | índice único parcial |
| Achados de auditoria, com `client_id` | 0,56 · 14 | 0,69 · 15 | `audit_findings_listing_idx` (planejamento ~6 ms: dez junções) |
| Achados de vazamento, com `client_id` | 0,19 · 7 | 0,19 · 7 | `leakage_findings_listing_idx` |
| Staging: página, cursor, por situação | 0,13 / 0,14 / 0,21 | 0,16 / 0,30 / 0,52 | `staging_records_row_unique` |
| Trilha por entidade | 0,11 · 9 | 0,13 · 9 | `activity_logs_entity_idx` |
| Trilha por cliente | 0,26 · 10 | 0,20 · 9 | — |
| Tarefas por fila e estado (listagem) | 0,18 · 19 | 0,29 · 19 | `tasks_dispatch_idx` |
| Captura de tarefa pelo worker | 0,38 · 123 | 0,63 · 125 | `tasks_dispatch_idx` |

Proporcionais ao volume, sem índice que resolva (ver seção 4):

| Consulta | Antes | Depois |
| --- | --- | --- |
| Resumo do razão, cliente inteiro (60 000) | 40,13 ms | 50,10 ms |
| Resumo de movimentações, cliente inteiro | 30,52 ms | 37,35 ms |
| Dashboard, série mensal, cliente inteiro | 75,49 ms | 78,16 ms |
| Transações ordenadas por valor | 103,31 ms | 109,72 ms |
| Transações com busca textual | 48,72 ms | 55,00 ms |
| Staging, resumo por situação (30 000) | 24,09 ms | 44,96 ms |
| Painel de filas (`GROUP BY queue, status`, 30 000) | 11,97 ms | 20,36 ms |
| Dashboard, valores auditados (15 000 achados) | 11,53 ms | 13,74 ms |
| Achados de auditoria, carteira restrita sem filtro | 38,21 ms ¹ | 40,84 ms |
| Achados de vazamento, carteira restrita sem filtro | 22,54 ms ¹ | 22,54 ms |

¹ Incluídas no catálogo depois da primeira rodada; o "antes" é da rodada intermediária, em que só os índices
globais existiam (nenhum deles toca essas tabelas).

## 3. O que foi criado

### Migração `0027_performance_indexes`

| Índice | Definição | Evidência |
| --- | --- | --- |
| `transactions_listing_idx` | `(occurred_at DESC, COALESCE(source_sequence, 0) DESC, id DESC)` | listagem sem igualdade de cliente: 120–137 ms → 0,35 ms |
| `financial_movements_listing_idx` | idem em `financial_movements` | 124 ms → 0,36 ms |
| `activity_logs_listing_idx` | `(occurred_at DESC, id DESC)` | tela de logs sem filtro: 47 ms → 0,20 ms; a trilha só cresce |
| `tasks_listing_idx` | `(created_at DESC, id DESC)` | tela de tarefas sem filtro: 30 ms → 0,19 ms; o histórico só cresce |
| `reconciliation_item_members_item_idx` | `(item_id)` | indicador de divergências com período: 4,8 s → 85 ms |

Tamanho com o volume de teste: 6,8 MB, 10 MB, 4,7 MB, 2,4 MB e 3,4 MB.

O índice de ordenação é o `(occurred_at, source_sequence, id)` previsto, com duas diferenças ditadas pela
medição: a coluna do meio é a **expressão** `COALESCE(source_sequence, 0)`, porque é ela que a API ordena
(um índice sobre a coluna pura não elimina a ordenação), e **não começa por `client_id`**, porque o caso sem
cobertura era justamente o que não tem igualdade de cliente.

### Mudança de código em `internal/ledger` (produção, Fase 4)

`ListTransactions` e `ListMovements` passaram a emitir, junto do cursor, o limite redundante
`<coluna de ordenação> <= $cursor` (ou `>=` na ordem crescente), além da comparação de linha que já existia.
É implicado pela comparação de linha — o conjunto devolvido é o mesmo — e é o que o planejador consegue usar
como condição de índice sob RLS (achado 2). Sem ele o índice novo não basta: na rodada intermediária, só com
o índice, a página profunda custou 36,41 ms e 38 106 blocos; com o limite, 0,42 ms e 56 blocos. A suíte de
`internal/ledger` continua passando.

## 4. O que foi medido e **não** virou índice

| Candidato | Por que não |
| --- | --- |
| `(client_id, occurred_at DESC, COALESCE(source_sequence,0) DESC, id DESC)` em transações e movimentações | Com `client_id`, o índice existente `(client_id, occurred_at DESC, id DESC)` + Incremental Sort já entrega a 1ª página em 0,4 ms e, com o limite do cursor, a página profunda em 0,8 ms. Seria um segundo índice largo nas duas tabelas de maior escrita, sem ganho medido. |
| Índice para `sort=-gross_amount` | 103 ms para 60 000 linhas de um cliente; ordenação opcional. Cresce linearmente: reavaliar se virar uso frequente. |
| Trigramas (`pg_trgm`) para a busca `q` | 49–55 ms. Exigiria extensão nova e quatro índices GIN na tabela de maior escrita. Reavaliar com volume real. |
| Índices para os resumos e séries (razão, dashboard) | Agregam todas as linhas do recorte: o custo é ler as linhas (40–80 ms por 60 000). Com período, os índices existentes já restringem (1–2 ms por mês). O caminho, se necessário, é pré-agregação, não índice. |
| Achados de auditoria e de vazamento com carteira restrita e sem `client_id` | 41 ms e 23 ms para 15 000 achados (Seq Scan + Sort). Tabelas ordens de grandeza menores que o razão; a correção certa é no código (abaixo). |
| Resumo do staging e painel de filas | 24–45 ms e 12–20 ms; o índice existente cobre as colunas, mas o planejador prefere a leitura sequencial quando a ingestão é quase a tabela toda. O painel de filas cresce com o histórico de `tasks`: o remédio é expurgar tarefas concluídas antigas, que hoje não existe. |
| Remover `transactions_occurred_idx` / `financial_movements_occurred_idx` | Continuam sendo o índice das listagens com `client_id` e das buscas da conciliação (`ORDER BY occurred_at, id`). |

## 5. Repositórios reais (60 000 linhas; segunda de duas chamadas)

| Chamada | Antes | Depois |
| --- | --- | --- |
| `ledger.ListTransactions`, 3 páginas, com `client_id` | 9,5 ms | 13,3 ms |
| `ledger.ListTransactions`, carteira restrita | 133,2 ms | 3,1 ms |
| `ledger.SummarizeTransactions`, cliente / 30 dias | 38,6 / 3,8 ms | 55,9 / 4,6 ms |
| `ledger.ListMovements` | 3,1 ms | 3,5 ms |
| `ledger.SummarizeMovements`, cliente | 30,7 ms | 38,8 ms |
| `dashboard.Summary`, cliente inteiro | 205,5 ms | 275,5 ms |
| `dashboard.Summary`, 30 dias | **4 809,1 ms** | **155,5 ms** |
| `dashboard.Chart cash_flow`, cliente | 228,5 ms | 264,4 ms |
| `reconciliation.ListItems`, fila de revisão | 7,3 ms | 10,7 ms |
| `audits.ListFindings` | 10,2 ms | 15,3 ms |
| `leakage.ListFindings` | 3,1 ms | 5,0 ms |
| `ingestion.Staging` (página + resumo) | 25,9 ms | 28,3 ms |
| `ops.ListLogs`, por entidade / global | 2,1 / 40,4 ms | 2,8 / 3,1 ms |
| `ops.ListTasks`, global | 28,4 ms | 4,0 ms |
| `ops.QueuesStatus` | 11,9 ms | 22,5 ms |

## 6. Regressão automática

`TestHotQueries` (`internal/perftest`), pulado com `-short`. Cria 20 000 transações e 20 000 movimentações
(ajustável por `HERMES_PERF_ROWS`), mede o catálogo e chama os repositórios. Reprova quando:

- a mediana passa do limite da consulta (200 ms a 3 s, conforme o tipo — ordens de grandeza acima do medido);
- uma tabela grande volta a ser lida por varredura sequencial onde há índice;
- a ordem deixa de vir do índice nas listagens sem igualdade de cliente, na trilha e nas tarefas;
- uma página toca mais de 3 000 blocos (é o que denuncia a volta do custo proporcional à profundidade);
- um repositório real passa do seu limite (1 a 10 s).

Tempo local: 9 a 11 s. Roda dentro de `go test ./...`, depois das migrações, como o CI faz.

## 7. Implicações para produção

- A ferramenta de migração executa cada arquivo em transação: **`CREATE INDEX CONCURRENTLY` não pode ser
  usado na migração**. `CREATE INDEX` comum bloqueia escrita na tabela durante a construção (leitura
  continua). Com a base vazia do go-live isso é instantâneo. Se a `0027` (ou índice futuro) for aplicada em
  base já volumosa: criar antes, à mão, os mesmos índices com `CONCURRENTLY` e os mesmos nomes; o
  `IF NOT EXISTS` da migração passa a ser só o registro. Conferir depois que nenhum ficou `INVALID`
  (`SELECT indexrelid::regclass FROM pg_index WHERE NOT indisvalid`).
- Depois de restauração de backup ou carga em lote: `ANALYZE` (achado 3).
- Cada índice novo custa escrita. São dois nas tabelas de maior inserção (um em cada) e um na trilha.

## 8. Recomendações que não foram implementadas

1. **Escopo restrito como condição explícita.** Acrescentar, no código, `client_id = ANY($carteira)` quando o
   escopo é restrito (a RLS continua sendo a garantia; a condição serve ao planejador). Resolve de uma vez as
   listagens de achados de carteira restrita e protege o caso em que a carteira do operador é uma fração
   pequena e antiga dos dados — situação em que a leitura ordenada pelo índice global percorre muitas linhas
   de outros clientes antes de completar a página. **Esse caso não foi medido** (no volume de teste o cliente
   restrito tinha 80 % das linhas).
2. **Indicador de valores divergentes** (`dashboard/phase6.go`): a subconsulta que data cada resultado é
   avaliada duas vezes por linha (uma para cada limite do período). Com o índice ficou em 85 ms; calcular a
   data uma vez (`LATERAL`) ou gravá-la no resultado elimina o custo por linha.
3. **Expurgo de tarefas concluídas** (retenção de `tasks`), para o painel de filas e as métricas não
   crescerem com o histórico.

## 9. O que não foi feito ou medido

- Nenhuma medição na Railway nem com dados reais; o volume é sintético e de um cliente dominante.
- Não foi medido com a carteira restrita a um cliente minoritário (recomendação 1).
- Não foram medidas escritas (custo de inserção com os índices novos), nem concorrência de leitura e escrita.
- Não foram medidos: listagens de extratos, taxas, ingestões, documentos, contratos, regras tributárias,
  contestações, integrações e o assistente de IA; exportação de relatórios; execução dos motores de
  conciliação, auditoria e vazamento (processamento em lote, fora das "consultas quentes").
- O plano medido é o de parâmetros concretos. Uma conexão do pool pode adotar plano genérico depois de várias
  execuções da mesma instrução preparada; isso não foi isolado (as chamadas aos repositórios reais, que usam
  o pool, não mostraram diferença).
- `-race` não foi executado localmente (Windows sem cgo); no CI a suíte roda com `-race`.
