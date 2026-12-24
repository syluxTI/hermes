# BUSINESS_RULES.md

**Hermes · Regras de negócio**
Versão 0.1 · Fase 1. Regras numeradas (`BR-###`) para referência em código, teste e revisão.
Toda regra aqui é **determinística** salvo marcação explícita. Cálculo financeiro não é tarefa de IA.

---

## 1. Valores monetários

| ID | Regra |
|---|---|
| BR-001 | Todo valor monetário é decimal exato (`NUMERIC(20,6)` no banco, decimal em Go, string no JSON). `float` é proibido em qualquer ponto do caminho. |
| BR-002 | Todo valor carrega moeda explícita. Valores de moedas distintas nunca são somados nem comparados sem conversão registrada com taxa, fonte e data. |
| BR-003 | Arredondamento só ocorre na apresentação, nunca no armazenamento. Exibição em BRL usa 2 casas; cálculo intermediário preserva 6. |
| BR-004 | Bruto, líquido, taxa, imposto e desconto são campos distintos. A identidade `líquido = bruto − taxas − impostos − descontos` é validada na ingestão; desvio gera `warning` em staging, não correção silenciosa. |
| BR-005 | Valor ausente é `NULL` e significa "desconhecido". Nunca é substituído por zero. Zero significa "zero apurado". |

---

## 2. Proveniência e integridade

| ID | Regra |
|---|---|
| BR-010 | Toda movimentação referencia um `raw_record` imutável. Sem origem, não entra no núcleo. |
| BR-011 | O registro original importado é preservado integralmente, mesmo quando a normalização falha. |
| BR-012 | Idempotência: `(organization_id, source_system, source_record_id)` é único. Reprocessar a mesma fonte atualiza, nunca duplica. |
| BR-013 | Nenhum dado de arquivo entra no núcleo sem passar por `staging_records` e validação. |
| BR-014 | Valor obtido por OCR nunca é promovido automaticamente ao núcleo. Exige conferência humana ou confiança acima do limiar **com** confirmação explícita. |
| BR-015 | Toda execução de motor registra `engine_version`, `ruleset_version` e `input_hash`. Mesma entrada e mesma versão produzem o mesmo resultado. |

---

## 3. Conciliação

### 3.1 Critérios

Os treze critérios da Seção 9, com peso de contribuição para a pontuação de confiança:

| Critério | Peso | Observação |
|---|---|---|
| ID da transação | 0,40 | determinante quando presente |
| ID da cobrança | 0,35 | |
| Referência externa | 0,25 | |
| Valor bruto | 0,20 | |
| Valor líquido | 0,15 | |
| Data do fato | 0,15 | decai com a distância |
| Data de liquidação | 0,10 | |
| CPF/CNPJ | 0,15 | **somente quando autorizado** |
| Cliente | 0,10 | |
| Parcela | 0,08 | |
| Taxa | 0,05 | |
| Instituição | 0,05 | |
| Descrição | 0,05 | similaridade textual |

| ID | Regra |
|---|---|
| BR-020 | **Correspondência exata:** identificador externo coincidente, mesmo valor e mesma moeda. Confiança 1,0. |
| BR-021 | **Correspondência aproximada:** soma ponderada dos critérios atendidos, normalizada em [0, 1]. |
| BR-022 | Confiança ≥ **0,90** e candidato único → `auto_reconciled`. |
| BR-023 | Confiança entre **0,70 e 0,90**, ou divergência apenas de data dentro da janela → `reconciled_with_remarks`, com a ressalva descrita. |
| BR-024 | Confiança < 0,70, ou **mais de um candidato acima de 0,70** → `awaiting_review`. **Registro ambíguo nunca é associado automaticamente.** |
| BR-025 | Divergência de valor acima da tolerância (BR-027) com identificador coincidente → `divergent`. |
| BR-026 | Sem candidato acima de 0,50 → `unmatched`. |
| BR-027 | Tolerância padrão: R$ 0,01 absoluto ou 0,01% relativo, o que for maior. Janela de data padrão: 3 dias para fato, 7 dias para liquidação. Configurável por cliente, com histórico de alteração. |
| BR-028 | **Duplicidade:** mesmo valor, mesma contraparte e mesma data, com identificadores distintos e nenhum vínculo de parcelamento → `duplicate`. Nunca excluído automaticamente; marcado para revisão. |
| BR-029 | Toda associação, automática ou manual, grava justificativa, critérios atendidos e confiança. Toda associação é reversível, com histórico. |
| BR-030 | Divergência que afeta saldo bancário conciliado ou rompe a identidade de BR-004 por valor material → `critical_inconsistency` e notificação imediata. **Valor material confirmado pelo produto em 23/12/2026: R$ 100,00**, gravado em `instance_settings` sob `reconciliation.material_difference` e ajustável por configuração da instância. |

### 3.2 Estados

`auto_reconciled` · `reconciled_with_remarks` · `divergent` · `duplicate` · `unmatched` · `awaiting_review` · `critical_inconsistency` — exatamente os sete da Seção 9.

---

## 4. Auditoria por evidências

| ID | Regra |
|---|---|
| BR-040 | Toda auditoria compara **valor cobrado** com **valor esperado**, e o esperado precisa de fonte: cláusula contratual, tabela de taxas, documentação do provedor ou norma vigente. |
| BR-041 | Sem fonte localizada, a classificação é `no_documentary_basis_found`. **Jamais** `possibly_undue` por ausência de documento. |
| BR-042 | **Diferença não é irregularidade.** Uma diferença apurada nasce como `divergence_identified`; evoluir dali exige fundamentação. |
| BR-043 | **Taxa acima da média de mercado não é indevida.** Comparação com mercado é contexto, nunca fundamento de classificação. |
| BR-044 | `irregular_confirmed` exige, cumulativamente: ao menos uma evidência documental, regra aplicada com versão, revisão humana registrada e aprovação da auditoria. |
| BR-045 | Todo achado carrega os doze campos da Seção 10: esperado, cobrado, diferença, origem, regra, documento, fonte, confiança, impacto, fundamentação, limitações e necessidade de validação. |
| BR-046 | Cláusula extraída por IA e não validada por humano não fundamenta classificação definitiva. Serve como indício, com confiança explicitada. |
| BR-047 | Toda regra de auditoria é versionada. Reexecutar uma auditoria antiga usa a versão original da regra; reavaliar com regra nova cria nova execução, sem sobrescrever a anterior. |
| BR-048 | Nenhuma classificação é alterada sem registro de quem, quando, de qual valor para qual e por quê. |

### 4.1 Hierarquia de fontes do valor esperado

1. Cláusula contratual validada por humano
2. Aditivo vigente na data do fato gerador
3. Tabela de taxas anexada ao contrato
4. Documentação oficial do provedor
5. Norma legal vigente na data do fato gerador

Havendo conflito, prevalece a fonte de maior hierarquia, e o conflito é **registrado no achado** — não resolvido em silêncio.

---

## 5. Vazamento de receita

| ID | Regra |
|---|---|
| BR-060 | Cada detector é identificado (`detector_key`), versionado e testado isoladamente. |
| BR-061 | Um achado ocupa **um único estágio por vez**: `identified` → `estimated` → `under_analysis` → `validated` → `disputed` → `recovered`, ou `dismissed`. |
| BR-062 | **Indicadores nunca somam estágios diferentes.** "Potencialmente perdido", "em análise", "contestado" e "recuperado" são totais independentes, apresentados separadamente. |
| BR-063 | Valor estimado jamais é apresentado como recuperado. A UI exibe rótulo e método de apuração ao lado de todo valor estimado. |
| BR-064 | `recovered` exige comprovação: transação de crédito identificada ou documento de acordo anexado. |
| BR-065 | O mesmo fato financeiro não gera achados simultâneos em dois detectores sem vínculo declarado; detectores correlatos agrupam-se em um achado com múltiplas evidências. |

### 5.1 Detectores

`sale_without_receipt` · `partial_receipt` · `excess_fee` · `duplicate_charge` · `missing_refund` · `unidentified_payment` · `withheld_amount` · `settlement_divergence` · `inconsistent_advance` · `recurring_tariff` · `unclassified_expense` · `charge_after_termination` · `unregistered_revenue` — os treze da Seção 11.

---

## 6. Contratos e documentos

| ID | Regra |
|---|---|
| BR-070 | O documento original é imutável. Extrações vivem em registros separados. |
| BR-071 | Toda informação extraída referencia documento e, quando tecnicamente possível, página e trecho. |
| BR-072 | Extração manual, por parser e assistida por IA são distinguidas por `extraction_method`, sempre com confiança. |
| BR-073 | Cláusula vigente é a do contrato ou aditivo cuja vigência contém a data do fato gerador. Aditivo prevalece sobre o contrato original no escopo que altera. |
| BR-074 | Contrato encerrado não impede análise de cobranças posteriores — ao contrário, é o gatilho do detector `charge_after_termination`. |
| BR-075 | Alteração de cláusula validada gera versão em histórico; achados que a usaram como evidência são sinalizados para reavaliação. |

---

## 7. Inteligência tributária

| ID | Regra |
|---|---|
| BR-080 | O regime tributário **nunca é presumido**. Nasce `undefined` e só é preenchido por declaração do cliente com documento de origem. |
| BR-081 | Toda regra tributária registra fonte, link oficial, publicação, vigência inicial e final, abrangência, regra anterior, versão atual, histórico, data de verificação e status de validação. |
| BR-082 | Nenhuma regra é aplicada sem comparar a data do fato gerador com a vigência. **Aplicação retroativa é proibida** salvo quando a própria norma a determina — e isso é registrado explicitamente. |
| BR-083 | Regra com `verification_status = 'unverified'` não produz conclusão; produz alerta de verificação pendente. |
| BR-084 | Alteração legislativa que afete operações cadastradas gera `tax_updates` com avaliação de impacto e notificação. |
| BR-085 | A plataforma é ferramenta de apoio. Nenhuma saída tributária substitui parecer de contador ou advogado responsável, e todo relatório tributário carrega essa ressalva. |

---

## 8. Contestações

| ID | Regra |
|---|---|
| BR-090 | Contestação nasce de uma auditoria aprovada. Não existe contestação sem auditoria. |
| BR-091 | O fluxo é: identificação → análise automatizada → revisão humana → validação documental → aprovação → preparação → **autorização** → envio → acompanhamento → recuperação ou encerramento. |
| BR-092 | `submitted_at` só é gravado se `authorized_by` existir. **Nenhum envio automático, em nenhuma hipótese.** |
| BR-093 | Quem prepara não autoriza (separação de responsabilidade, SECURITY.md §2). |
| BR-094 | Toda contestação carrega evidências anexadas no momento da autorização, congeladas por hash. |
| BR-095 | Todo evento do ciclo é append-only em `dispute_events`. |
| BR-096 | Valor recuperado só é registrado com comprovação; atualiza o estágio do achado de vazamento correspondente. |

---

## 9. Inteligência artificial

| ID | Regra |
|---|---|
| BR-100 | A IA é camada auxiliar. Cálculo, conciliação e aplicação de cláusula são determinísticos. |
| BR-101 | A IA **não tem permissão de escrita** em tabela financeira — restrição de banco, não apenas de código. |
| BR-102 | Toda saída de IA apresenta origem, evidências, critérios, confiança e limitações. |
| BR-103 | Sugestão de IA entra como proposta revisável, nunca como fato. Conciliação sugerida por IA fica em `awaiting_review`. |
| BR-104 | A IA não confirma irregularidade nem executa operação sensível. |
| BR-105 | Toda chamada de IA é registrada em `activity_logs` com entrada, saída, modelo e versão do prompt. |
| BR-106 | Dado de cliente só é enviado a provedor de IA conforme a finalidade declarada e o consentimento registrado; o mínimo necessário, nunca o conjunto completo por conveniência. |

---

## 10. Apresentação de números

| ID | Regra |
|---|---|
| BR-110 | Todo indicador do dashboard deriva de registro real. Sem dado, estado vazio — nunca zero decorativo, nunca exemplo. |
| BR-111 | Todo indicador informa período, filtros aplicados e data da última atualização. |
| BR-112 | Valores de estágios diferentes nunca aparecem somados em um mesmo total (reforço de BR-062). |
| BR-113 | Todo número é rastreável: clicar no indicador leva aos registros que o compõem. |
| BR-114 | Todo relatório traz período, cliente, filtros, fontes, metodologia, data de geração, responsável, evidências, observações e limitações (Seção 18). |
| BR-115 | Dado parcial é rotulado como parcial, com a razão (sincronização incompleta, integração em erro, período sem cobertura). |

---

## 11. Documentos legais, aceite e cookies (BR-120 a BR-129)

Acrescentadas em 23/12/2026. Cada uma tem teste nomeado em `internal/legal`.

| # | Regra |
|---|---|
| BR-120 | O hash do conteúdo de um documento legal é calculado **pelo banco**, a partir do próprio corpo, e nunca informado pela aplicação. Não existe documento cujo hash não corresponda ao texto. |
| BR-121 | Versão publicada é imutável: texto, vigência e exigência de aceite não podem ser alterados, e a versão não pode ser apagada. Mudar o texto significa publicar versão nova. |
| BR-122 | Há no máximo uma versão vigente por tipo de documento. Publicar aposenta a anterior na mesma transação. |
| BR-123 | O aceite registra o **hash do texto aceito**, não apenas a versão. Aceite cujo hash não seja o do texto vigente é recusado: não se registra aceite de um texto que não estava em tela. |
| BR-124 | Aceitar a mesma versão duas vezes é idempotente — devolve o registro original, com a data original, sem gerar linha nova. |
| BR-125 | O aceite é append-only: não pode ser alterado nem apagado, nem pela aplicação (privilégio revogado) nem por gatilho. |
| BR-126 | Enquanto houver documento vigente que exija aceite e ainda não aceito, nenhuma **escrita** é aceita pela API. A leitura permanece liberada, e as rotas de leitura e aceite dos documentos ficam de fora do bloqueio. |
| BR-127 | Cookie estritamente necessário não é objeto de escolha: a coluna que o marca é sempre verdadeira por restrição de banco. A política declara isso em vez de oferecer opção inexistente. |
| BR-128 | A recusa da categoria opcional tem efeito observável: o tema deixa de ser gravado, o sistema passa a seguir a preferência do sistema operacional e o valor já gravado é removido do navegador no momento da recusa. |
| BR-129 | A manifestação sobre cookies é trilha append-only: mudar de ideia grava linha nova e aposenta a anterior, sem apagar a decisão anterior. Há no máximo uma vigente por navegador, e um visitante sem login pode manifestar e revogar. |

**Nota sobre revogação.** A revogação do consentimento — tanto de cookies quanto da camada de IA
(BR-106) — não depende de o provedor externo estar disponível nem de nenhuma credencial estar
configurada. O caminho de revogação é deliberadamente separado do caminho de uso, para que uma falha
técnica nunca bloqueie um direito do titular. Essa separação foi uma correção de defeito real, feita
em 23/12/2026 na camada de IA, e vale como princípio para toda manifestação de vontade registrada no
sistema.
