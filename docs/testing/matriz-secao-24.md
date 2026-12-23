# Matriz de testes · Seção 24 da especificação

Levantamento feito na Fase 10 (22/12/2026). Cada linha liga um teste exigido pela Seção 24 de
`# Hermes.txt` ("Teste especialmente: …") ao teste automatizado que o comprova. O mapeamento foi
conferido lendo o corpo de cada teste, não só o nome.

Caminhos de backend são relativos a `services/api/internal/`; de frontend, a `apps/web/src/app/`.
Os testes de backend marcados com **(banco)** rodam contra o PostgreSQL real pelo papel
`hermes_app`, sujeito a RLS (`HERMES_TEST_DATABASE_URL`); sem a variável eles são ignorados, não
aprovados.

Estados usados:

- **Coberto** — já existia teste que comprova o requisito.
- **Coberto por teste novo** — havia lacuna; o teste foi escrito nesta fase.
- **Lacuna declarada** — não há teste automatizado; o motivo está dito.

## 1. Testes específicos ("Teste especialmente")

### 1.1 Duplicidade de transações — Coberto

| O que é comprovado | Teste |
|---|---|
| Identificador externo repetido no mesmo arquivo vira `duplicate` apontando a linha original; linhas idênticas sem identificador são mantidas e distinguidas por ordinal **(banco)** | `ingestion/pipeline_test.go` · `TestOFXEndToEndAndReimport` |
| Dois commits concorrentes da mesma ingestão promovem uma única vez **(banco)** | `ingestion/pipeline_test.go` · `TestConcurrentCommits` |
| Duas ingestões com o mesmo lançamento em corrida: só uma promove, a outra registra duplicata **(banco)** | `ingestion/pipeline_test.go` · `TestCommitRaceBetweenIngestions` |
| Mesmo identificador externo vindo de outra origem é conflito, não sobrescrita **(banco)** | `ingestion/regression_test.go` · `TestExternalIDReusedByAnotherSourceIsAConflict` |
| Lançamento manual repetido com a mesma chave de idempotência não duplica **(banco)** | `ledger/write_test.go` · `TestManualTransactionIsIdempotentAndKeepsItsProof` |
| Identidade determinística da linha (BR-004) e chave por identificador externo | `ingestion/normalize` · `TestIdentifierDeterministico`, `TestIdentifierIdExterno`, `TestRowIdentidadeBR004` |
| Detecção de duplicidade na conciliação (BR-028) **(banco)** | `reconciliation/rules_test.go` · `TestBR028DuplicateDetection` |
| Registro repetido pelo provedor não entra duas vezes; alteração de conteúdo é conflito **(banco)** | `integrations/integrations_test.go` · `TestProviderUpdateIsTrackedAndContentChangeIsConflict` |
| O mesmo fato nunca gera dois achados de vazamento (BR-065) **(banco)** | `leakage/leakage_test.go` · `TestBR065_SameFactNeverYieldsTwoFindings` |
| Tela: explica do que a linha é duplicata | `features/imports/imports.logic.spec.ts` · "diz do que a linha é duplicata" |

### 1.2 Importações repetidas — Coberto

| O que é comprovado | Teste |
|---|---|
| Mesmo arquivo enviado de novo devolve `duplicate_file` apontando a ingestão existente, sem criar nada; extrato reexportado com um lançamento a mais promove só o novo; reprocessar ingestão importada não promove nada **(banco)** | `ingestion/pipeline_test.go` · `TestOFXEndToEndAndReimport` |
| O mesmo comportamento pelo contrato HTTP (`outcome: duplicate_file`, `duplicate_of`) **(banco)** | `ingestion/http_test.go` · `TestHTTPContract` |
| Repetir o commit com a mesma `Idempotency-Key` devolve o mesmo resultado; outra chave é 409 **(banco)** | `ingestion/pipeline_test.go` · `TestOFXEndToEndAndReimport` |
| Períodos sobrepostos entre arquivos não duplicam | `ingestion/normalize` · `TestIdentifierPeriodoSobreposto` |
| Documento de conteúdo idêntico é recusado na biblioteca **(banco)** | `documents` · `TestDuplicateContentIsRefused` |
| Armazenamento endereçado por conteúdo é idempotente e imutável | `platform/storage` · `TestPutIdempotenteEImutavel`, `TestPutConcorrenteMesmoConteudo` |
| Tela: `duplicate_file` explica que nada foi duplicado | `features/imports/imports.logic.spec.ts` · "duplicate_file explica que nada foi duplicado e aponta para a ingestão existente" |

### 1.3 Diferenças de valores — Coberto

| O que é comprovado | Teste |
|---|---|
| Diferença acima da tolerância com identificador coincidente vira `divergent`, com a diferença exata e ida à revisão (BR-025) **(banco)** | `reconciliation/rules_test.go` · `TestBR025DivergentWithMatchingIdentifier` |
| Tolerâncias e janelas nas bordas (BR-027) **(banco)** | `reconciliation/rules_test.go` · `TestBR027TolerancesAndWindows` |
| Bordas de tolerância no motor puro (exatamente no limite, um centésimo além) | `reconciliation/engine/engine_test.go` · `TestToleranceEdges` |
| Conciliado com ressalva quando a diferença está dentro da tolerância (BR-023) **(banco)** | `reconciliation/rules_test.go` · `TestBR023ReconciledWithRemarks` |
| Saldo declarado do extrato × saldo calculado das movimentações **(banco)** | `ledger/movements_test.go` · `TestBankStatementBalanceCheck` |
| Diferença entre cobrado e esperado nasce como "divergência identificada", nunca como irregularidade (BR-042) **(banco)** | `audits/audits_test.go` · `TestBR042_DifferenceIsBornAsDivergence` |
| Tela: divergência exibida com sinal e magnitude | `features/ledger/ledger.filters.spec.ts` · "divergent destaca a diferença com sinal e a magnitude" |

### 1.4 Precisão decimal — Coberto

| O que é comprovado | Teste |
|---|---|
| Leitura de decimais (formatos brasileiro e americano, bordas, recusas) e soma exata | `ingestion/normalize` · `TestParseDecimalAceita`, `TestParseDecimalRecusa`, `TestSomaDecimalExata`, `TestPropriedadeIdaEVolta`, `TestFormatAmount` |
| Valores de borda do arquivo até o banco sem perda **(banco)** | `ingestion/pipeline_test.go` · `TestCSVTransactionsDecimalEdges`, `TestCSVAmericanDecimal` |
| Resumo soma exatamente e nunca mistura moedas **(banco)** | `ledger/transactions_test.go` · `TestSummaryAddsExactlyAndNeverMixesCurrencies` |
| Dashboard: somas exatas, nulo não é zero, moedas separadas **(banco)** | `dashboard` · `TestSummaryExactSumsNullsAndCurrencies` |
| Exportação preserva valores de borda e nulos **(banco)** | `reports/export_test.go` · `TestExportPreservesEdgeValuesNullsAndNeutralizesFormulas` |
| Percentuais de cláusula e de taxa em valores de borda | `audits/engine` · `TestPercentPrecisionOnEdgeValues`; `contracts` · `TestPercentPrecision`; `tax` · `TestDecimalPrecision` |
| Desconhecido não é zero na conciliação | `reconciliation/engine/engine_test.go` · `TestUnknownIsNotZero` |
| Frontend: dinheiro como string, sem float | `core/format/decimal.spec.ts`; `ui/values.spec.ts` · "não perde precisão em valores grandes que estourariam um float", "trunca sem arredondar, preservando a escala pedida" |

### 1.5 Conciliações ambíguas — Coberto

| O que é comprovado | Teste |
|---|---|
| Dois candidatos acima do limiar, ou candidato único fraco, vão para `awaiting_review` e nunca são associados automaticamente (BR-024) **(banco)** | `reconciliation/rules_test.go` · `TestBR024AmbiguousIsNeverAutoAssociated` |
| O mesmo no motor puro, independente da ordem de entrada | `reconciliation/engine/engine_test.go` · `TestAmbiguityIsNeverResolvedAutomatically`, `TestResultDoesNotDependOnInputOrder`, `TestMarginAndLockedRecords` |
| Só associa sozinho quando único e confiante (BR-022) **(banco)** | `reconciliation/rules_test.go` · `TestBR022AutoReconciledWhenUniqueAndConfident` |
| Fila de revisão humana: aprovar e rejeitar sugestões, com justificativa e reversão (BR-029) **(banco)** | `reconciliation/decisions_test.go` · `TestReviewQueueApproveAndRejectSuggestions`, `TestBR029AssociationsAreJustifiedAndReversibleWithHistory` |
| Cláusula contratual ambígua não é escolhida por conta própria **(banco)** | `contracts` · `TestClauseAtSpecificityAndAmbiguity` |
| Importação: data ou decimal ambíguos exigem escolha humana | `ingestion/normalize` · `TestSuggestAmbiguidades`; `features/imports/imports.logic.spec.ts` · "data ou decimal ambíguos na amostra exigem a escolha antes de salvar" |

### 1.6 Falhas de integração — Coberto

Todas contra servidores de teste locais que imitam o provedor (`asaastest`, `contaazultest`); nenhum
provedor real foi chamado — ver a lacuna em 3.

| O que é comprovado | Teste |
|---|---|
| 429 respeita `Retry-After`; falha transitória é repetida; última tentativa encerra com erro legível, estado `error` e notificação **(banco)** | `integrations/integrations_test.go` · `TestSyncFailureModes` |
| Registro ruim é rejeitado sozinho; o bruto é guardado antes da normalização **(banco)** | `integrations/integrations_test.go` · `TestRawIsStoredBeforeNormalizationAndBadRecordIsRejectedAlone` |
| Webhook com assinatura inválida, adulterado, antigo ou repetido **(banco)** | `integrations/integrations_test.go` · `TestWebhookSignatureReplayAndIdempotentProcessing`, `TestWebhookHMACRejectsTamperingAndOldTimestamp` |
| "Conectado" só depois de teste real de conexão **(banco)** | `integrations/integrations_test.go` · `TestConnectedOnlyAfterRealTestConnection` |
| Capacidade não suportada aparece como indisponível com motivo **(banco)** | `integrations/integrations_test.go` · `TestUnsupportedCapabilityIsUnavailableWithReason` |
| Erro de integração não vaza segredo em resposta, log ou trilha **(banco)** | `integrations/integrations_test.go` · `TestNoSecretInResponsesLogsOrTrail` |
| Limite de taxa do cliente HTTP | `integrations` · `TestBucketLimitsRate` |
| OCR indisponível falha com motivo, sem valor inventado | `ingestion/pdfocr` · `TestDigitalizadoSemMotorDisponivel`, `TestTesseractIndisponivel`; `documents` · `TestScannedDocumentWithoutOCRFailsHonestly` |
| Fila funciona com o Redis fora do ar | `platform/jobs/jobs_test.go` · `TestFuncionaSemRedis`, `TestFuncionaComRedisForaDoAr` |

### 1.7 Expiração de tokens — Coberto por teste novo

Antes desta fase só o token assinado isolado era testado (`identity/tokens_test.go` ·
`TestParseRejectsExpiredToken`) e a expiração do token do provedor. A sessão em si — refresh token
vencido, rotação, reuso, o 401 do middleware — não tinha teste, nem a reação da tela.

| O que é comprovado | Teste |
|---|---|
| Token de acesso vencido é recusado na análise | `identity/tokens_test.go` · `TestParseRejectsExpiredToken` |
| **Novo.** Refresh token vencido não renova, não cria sessão e não é confundido com reuso; token desconhecido tem a mesma resposta **(banco)** | `identity/session_fase10_test.go` · `TestFase10RefreshTokenVencidoNaoRenovaASessao` |
| **Novo.** Renovação troca o par; reapresentar o token trocado é reuso, derruba a família e fica na trilha; logout encerra a renovação **(banco)** | `identity/session_fase10_test.go` · `TestFase10RotacaoEReusoDeRefreshToken` |
| **Novo.** Token de acesso vencido recebe 401 no middleware, sem devolver token nem semente; token de MFA não vale como acesso; desafio de MFA vencido é recusado **(banco)** | `identity/session_fase10_test.go` · `TestFase10TokenDeAcessoVencidoRecebe401` |
| **Novo.** Tela: 401 renova uma vez e repete com o token novo; sessão vencida limpa o estado e leva ao login; rotas públicas não disparam renovação; não há repetição infinita | `core/auth/auth.interceptor.spec.ts` (4 casos) |
| Token OAuth do provedor vencido é renovado e o novo par gravado; autorização revogada vira `auth_expired`, falha definitiva, com notificação e nova autorização permitida **(banco)** | `integrations/integrations_test.go` · `TestOAuthFlowRefreshAndExpiry` |
| Renovação de código OAuth no provedor | `integrations/providers/contaazul` · `TestCodeExchange` |

### 1.8 Sincronizações interrompidas — Coberto

| O que é comprovado | Teste |
|---|---|
| Processo morto depois da primeira página e provedor fora do ar na segunda: a retomada parte do cursor, lê só o que falta, não perde nem duplica; segunda execução simultânea é recusada **(banco)** | `integrations/integrations_test.go` · `TestInterruptedSyncResumesWithoutLossOrDuplication` |
| Execução presa é encerrada pela rotina periódica; sincronização devida é agendada **(banco)** | `integrations/integrations_test.go` · `TestHousekeepingReconcilesStuckAndSchedulesDue` |
| Incremental usa o filtro de alteração do provedor | `integrations/providers/contaazul` · `TestIncrementalUsesChangeFilter` |
| Ingestão, relatório, leitura de documento e execução de conciliação presas são encerradas com motivo **(banco)** | `ingestion/stuck_test.go` · `TestReconcileStuckIngestions`; `reports/stuck_test.go` · `TestReconcileStuckReports`; `documents` · `TestReconcileStuckVersions`; `reconciliation/runs_test.go` · `TestRunLifecycleAsQueueJob` |
| Desligamento no meio do trabalho devolve a tarefa à fila sem consumir tentativa **(banco)** | `platform/jobs/jobs_test.go` · `TestDesligamentoDevolveOQueNaoTerminouSemConsumirTentativa` |

### 1.9 Isolamento entre clientes — Coberto

| O que é comprovado | Teste |
|---|---|
| RLS isola clientes; escopo vazio não vê nada; escopo restrito não cria nem altera cliente alheio **(banco)** | `tenancy/isolation_test.go` · `TestRowLevelSecurityIsolatesClients`, `TestEmptyScopeSeesNothing`, `TestRestrictedScopeCannotCreateClient`; `tenancy` · `TestRestrictedScopeCannotSeeOrChangeOtherClient` |
| Isolamento por domínio, cada um contra o banco real **(banco)** | `accounts` · `TestRestrictedScopeCannotSeeOrChangeOtherClientAccount`, `TestCompositeForeignKeyRejectsCompanyOfAnotherClient`; `ledger` · `TestTransactionsAreIsolatedByClientScope`; `ingestion` · `TestIsolationBetweenClients`, `TestHTTPPermissionsAndScope`; `integrations` · `TestScopeIsolationAndPermissions`; `reconciliation` · `TestClientIsolation`; `audits` · `TestClientIsolation`; `disputes` · `TestClientIsolation`; `leakage` · `TestClientIsolationAndRunRequest`; `documents` · `TestIsolationBetweenClients`, `TestHTTPPermissionsAndScope`; `contracts` · `TestIsolationBetweenClients`; `tax` · `TestClientIsolation` |
| Trilha e tarefas isoladas por RLS **(banco)** | `ops/activitylog_test.go` · `TestActivityLogsAreIsolatedByRLS`; `ops/tasks_test.go` · `TestTasksAreIsolatedByRLS`; `platform/jobs/jobs_test.go` · `TestEnqueueRespeitaEscopo` |
| Exportação usa o instantâneo de escopo de quem pediu **(banco)** | `reports/export_test.go` · `TestExportUsesTheRequesterScopeSnapshot` |
| Dashboard não soma volume de outro cliente **(banco)** | `dashboard` · `TestSummaryExactSumsNullsAndCurrencies`, `TestHTTPDashboard` |
| Escopo do principal respeita a restrição de carteira | `identity` · `TestScopeOfRespectsRestriction` |
| Teste genérico dirigido por catálogo: toda tabela com `client_id` tem RLS habilitada e forçada | `securitytest/rls_test.go` · `TestRLSCatalogo` (51 tabelas com `client_id`, todas com RLS habilitada, forçada e política), `TestRLSIsolaLeituraEmCadaTabela` (linha de prova de dois clientes em cada tabela: o escopo de um não lê a do outro), `TestRLSImpedeEscritaEmOutroCliente` |

### 1.10 Reprocessamento de filas — Coberto

| O que é comprovado | Teste |
|---|---|
| Tarefa em `dead_letter` não volta sozinha; reprocessamento manual e pela fila (`Requeue`) zera tentativas; fora do escopo a tarefa não existe **(banco)** | `platform/jobs/jobs_test.go` · `TestReprocessamentoDeDeadLetter` |
| Nova tentativa com backoff; esgotar tentativas leva a `dead_letter`; erro permanente vai direto **(banco)** | `platform/jobs/jobs_test.go` · `TestErroAgendaNovaTentativaComBackoff`, `TestRetryAteOSucesso`, `TestDeadLetterAoEsgotarTentativas`, `TestErroPermanenteVaiDiretoParaDeadLetter` |
| Worker morto: trava vencida é assumida por outro; trava válida não é tomada; cada tarefa executa uma vez **(banco)** | `platform/jobs/jobs_test.go` · `TestRecuperaTarefaComTravaExpirada`, `TestWorkerMortoTemTarefaAssumidaPorOutro`, `TestConcorrenciaCadaTarefaExecutaUmaVez`, `TestTravaPerdidaNaoPermiteConcluir` |
| Enfileiramento idempotente, inclusive concorrente **(banco)** | `platform/jobs/jobs_test.go` · `TestEnqueueTxIdempotente`, `TestEnqueueConcorrenteMesmaChave` |
| Reprocessar e cancelar pela operação: transições, concorrência, corrida com o worker **(banco)** | `ops/tasks_test.go` · `TestTaskRetryTransitions`, `TestTaskRetryUnderConcurrencyHappensOnce`, `TestTaskCancelRacesWithWorkerClaim`; `ops` · `TestRetryRefusesHumanTask`, `TestRetryWakesTheQueueOnlyOnSuccess` |
| Entrega duplicada da mesma tarefa não repete efeito financeiro **(banco)** | `audits/audits_test.go` · `TestRerunIsDeterministicAndIdempotent`; `leakage/leakage_test.go` · `TestRunIsIdempotentAndTracksClearedConditions`; `reports/export_test.go` · `TestGenerateIsIdempotentAndRecordsFile`, `TestGenerateFailureIsRetriableAndRecovers`; `reconciliation/runs_test.go` · `TestRerunWithSameVersionProducesIdenticalResult` |
| Reprocessar ingestão (não importada refaz o staging; importada cria outra que não duplica) **(banco)** | `ingestion/pipeline_test.go` · `TestStateMachineReprocessAndDiscard`, `TestOFXEndToEndAndReimport`; `ingestion/regression_test.go` · `TestInternalErrorOnLastAttemptFailsIngestion` |
| Tela: reprocessar só de `failed` e `dead_letter` | `features/tasks/tasks.model.spec.ts` · "reprocessar só de failed e dead_letter; cancelar só de queued" |

## 2. Categorias de teste ("Implemente testes")

| Categoria | Estado | Onde |
|---|---|---|
| Unitários | Coberto | Pacotes puros do backend (`ingestion/normalize`, `ingestion/parsers`, `reconciliation/engine`, `audits/engine`, `documents/extract`, `ledger/txfilter`, `platform/crypto`, `platform/migrate`, `platform/storage`) e 50 arquivos `*.spec.ts` do frontend (Vitest). |
| Integração | Coberto | Todos os testes marcados **(banco)** acima: serviço + repositório + PostgreSQL real com RLS, fila real e storage temporário. |
| End-to-end | **Lacuna declarada** | Não há suíte de navegador (Playwright/Cypress não estão no `package.json`, e dependência nova não pode ser instalada nesta fase). O que existe de ponta a ponta é de backend: contratos HTTP por pacote (`TestHTTPContract`, `TestHTTP*`) e a história financeira transversal `integritytest` · `TestFinancialIntegrityEndToEnd`. O fluxo real tela → API → banco no Chrome não tem teste automatizado. |
| Segurança | Coberto por pacote, mais teste novo | Permissão e escopo por pacote (`TestHTTPPermissions*`), ausência de segredo (`accounts` · `TestAccountNumberNeverLeaves`; `integrations` · `TestNoSecretInResponsesLogsOrTrail`; `ops` · `TestSanitizedJSONRemovesSensitiveKeysRecursively`; `platform/jobs` · `TestLogEstruturadoSemPayload`), imutabilidade (`documents` · `TestApplicationRoleCannotAlterOrDeleteOriginal`; `ops` · `TestActivityLogsAreAppendOnlyForApplicationRole`), sessão (1.7). Transversal, sobre as 206 rotas reais de `/api/v1`: `securitytest` · `TestRotasPrivadasExigemAutenticacao`, `TestRotasPrivadasExigemPermissao`, `TestContaInativaNaoAcessa`, `TestCabecalhosDeSeguranca`, `TestCORSNaoRefleteOrigemArbitraria`, `TestCORSCuringaComCredenciais`, `TestLimitesDeCorpo`, `TestErrosNaoVazamDetalheInterno`, `TestMontagemAcompanhaMain` (falha se o `main.go` registrar um handler que o teste não monta); RLS por catálogo em 1.9; `/metrics` protegido e sem dado de cliente: `platform/metrics` · `TestHandlerRequiresTokenAndIsDisabledWithoutOne`, `TestMiddlewareUsesRegisteredRouteNeverRawPath`. |
| Performance | Coberto em parte | `ingestion` · `TestLargeFileThroughput`; `reconciliation` · `TestVolumeFewThousandRecordsEachSide`; `ledger` · `TestKeysetPaginationHasNoRepetitionOrGap`. Regressão de desempenho das consultas quentes (mediana, plano sem varredura sequencial em tabela grande, teto de blocos por página): `perftest` · `TestHotQueries`, pulado com `-short`; medições em `docs/performance/indices.md`. Não há teste de carga HTTP concorrente. |
| Integridade financeira | Coberto por pacote, mais teste novo | `dashboard` · `TestDrilldownReproducesEveryNumber`; `disputes` · `TestDashboardIndicatorsAreReproducedByDrilldown`; `leakage` · `TestBR062_IndicatorsNeverSumAcrossStagesOrCurrencies`; `reports` · `TestExportReflectsExactlyTheScreenFilters`; `ingestion` (todo registro promovido aponta para seu `raw_record`, em `TestOFXEndToEndAndReimport`). A história única importação → conciliação → auditoria → vazamento → contestação → recuperação → exportação: `integritytest` · `TestFinancialIntegrityEndToEnd`. |

## 3. Lacunas declaradas

1. **End-to-end no navegador**: inexistente (ver a tabela acima). Exige decisão sobre ferramenta e
   dependência nova.
2. **Provedores reais**: falhas de integração, expiração de token OAuth e sincronização interrompida
   são comprovadas contra servidores de teste locais que imitam Asaas e Conta Azul. Nenhum teste
   chama o provedor real — depende de credenciais de terceiros.
3. **Carga concorrente pela API**: não há teste de desempenho sob requisições HTTP simultâneas.
4. **Renovação concorrente de sessão**: duas abas renovando com o mesmo refresh token ao mesmo tempo
   não têm teste dedicado. O comportamento esperado pelo código é uma renovar e a outra cair em
   reuso (derrubando a família); isso não foi exercitado sob concorrência real.
5. **Limite de tentativas de login** (`LoginRateLimit`, Redis): fora da lista da Seção 24 e sem
   teste automatizado no pacote `identity`.

## 4. Execução registrada (22/12/2026, ambiente local)

- `go test ./internal/identity/ -count=1 -v` — 12 testes, todos aprovados, incluindo os três novos.
- `npx ng test --watch=false --include "src/app/core/auth/**/*.spec.ts"` — 2 arquivos, 7 testes
  aprovados, incluindo os quatro novos.
- Os demais testes citados não foram reexecutados para montar esta matriz; a suíte completa é
  rodada no fechamento da fase.
