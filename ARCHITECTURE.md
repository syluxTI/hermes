# ARCHITECTURE.md

**Hermes — Plataforma Enterprise de Gestão, Inteligência, Auditoria, Conciliação e Recuperação Financeira**
Sylux Technologies · Documento de arquitetura · Versão 0.2 · 17 de dezembro de 2026
Status: **Fase 2 — Fundação em implementação.**

---

## 1. Diagnóstico do repositório

### 1.1 Inventário completo da raiz

| Arquivo | Tamanho | Natureza | Uso no projeto |
|---|---|---|---|
| `# Hermes.txt` | 31,5 KB | Especificação mestre (29 seções) | Fonte de requisitos. Imutável. |
| `sylux-design-system.pdf` | 1,5 MB | Design System Sylux v1.0, 12 páginas, Novembro/2026 | Referência visual obrigatória. |
| `image_a688b37c.jpg` | 26,0 KB | Logo Hermes, 527×576, RGB — lâminas brancas sobre fundo preto | Marca para tema Ink (escuro). |
| `image_a688b37c - Cópia.jpg` | 26,6 KB | Logo Hermes, 512×581, RGB — lâminas pretas sobre fundo branco | Marca para tema Paper (claro). |

### 1.2 Estado do controle de versão

- Branch `main`, **zero commits**. O repositório nunca foi inicializado com conteúdo versionado.
- Nenhum `.gitignore`, `.gitattributes`, `.editorconfig` ou configuração de CI.

### 1.3 O que não existe

Nenhum código-fonte, `package.json`, `go.mod`, `angular.json`, Dockerfile, migração de banco, variável de ambiente, pipeline, teste ou integração. **Não há arquitetura prévia a preservar e não há risco de incompatibilidade com código existente.** Em consequência, os itens 4 a 9 da Seção 3 da especificação resolvem-se como "inexistente" — registrado aqui como limitação factual, não como omissão.

### 1.4 Consequência direta

O projeto é **greenfield**. A diretriz "não inicie uma reconstrução desnecessária" (Seção 29) não restringe nada neste momento: não existe nada a reconstruir. A restrição que permanece ativa é a inversa — **não substituir nem mover os quatro arquivos existentes**, que são insumo e não artefato descartável.

### 1.5 Ambiente local detectado

| Ferramenta | Versão | Situação |
|---|---|---|
| Node.js | v24.20.0 | OK |
| npm | 11.19.0 | OK |
| Angular CLI | 22.2.7 | OK — coerente com o Design System ("Angular 22") |
| Python | 3.14.7 | OK (uso auxiliar: extração de PDF, scripts) |
| Docker | 29.7.2 | OK — habilita PostgreSQL e Redis locais |
| Go | 1.27.5 | Instalado em 17/12/2026 |
| `psql` | — | Ausente (mitigável via Docker) |
| `redis-cli` | — | Ausente (mitigável via Docker) |
| `poppler-utils` | — | Ausente (afeta apenas rasterização de PDF; a extração textual foi feita via PyMuPDF) |

---

## 2. Princípios arquiteturais derivados da especificação

Os doze princípios da Seção 2 não são aspiracionais: cada um foi traduzido em uma restrição estrutural verificável.

| # | Princípio | Tradução arquitetural |
|---|---|---|
| 1 | Design System obrigatório | Tokens em fonte única (`tokens.css`); nenhum valor cromático literal em componente. |
| 2 | Integração só é funcional com comunicação real | O estado `connected` só é gravado após `TestConnection()` bem-sucedido com credencial real. |
| 3 | Nenhum dado financeiro inventado | Toda linha de `transactions` carrega `source_id` não-nulo apontando para um registro bruto preservado. |
| 4 | Nenhuma cobrança classificada sem evidência | `classification = 'irregular_confirmed'` exige ao menos uma evidência e aprovação humana. |
| 5 | Nenhuma operação externa sem autorização | Adaptadores são read-only por padrão; escrita exige capacidade explícita e autorização registrada. |
| 6 | Legislação só com vigência validada | `tax_rules` tem `valid_from`/`valid_to`; nenhuma regra é aplicada sem comparação com a data do fato gerador. |
| 7 | Estimado nunca é recuperado | Colunas monetárias segregadas por estágio; nenhuma view soma estágios diferentes. |
| 8 | Tela não é funcionalidade | Critérios de aceite da Seção 24 viram checklist obrigatório de PR. |
| 9 | Origem identificável | `source_system` + `source_record_id` + `ingestion_id` em toda movimentação. |
| 10 | Análise rastreável e reproduzível | Toda execução de motor grava `engine_version`, `ruleset_version`, `input_hash`. |
| 11 | Histórico de dados críticos | `activity_logs` mais tabelas de histórico para contratos, regras tributárias e achados. |
| 12 | Novos provedores sem tocar o núcleo | O núcleo depende da interface `ProviderAdapter`, nunca de um provedor concreto. |

---

## 3. Visão macro

```
┌──────────────────────────────────────────────────────────────────────┐
│  FRONTEND — Angular 22 (SPA)                                         │
│  Design System Sylux · temas Ink / Paper · GSAP · Three.js · Anime.js│
└───────────────────────────────┬──────────────────────────────────────┘
                                │ HTTPS · REST /api/v1 · JWT
┌───────────────────────────────▼──────────────────────────────────────┐
│  API — Go 1.23+ / Gin                                                │
│  ┌────────────┬────────────┬────────────┬────────────┬────────────┐  │
│  │ Identidade │  Cadastro  │  Ingestão  │   Núcleo   │ Relatórios │  │
│  │ RBAC · MFA │  Clientes  │ Import·OCR │ Financeiro │ Exportação │  │
│  └────────────┴────────────┴────────────┴─────┬──────┴────────────┘  │
│  ┌────────────┬────────────┬────────────┬─────▼──────┬────────────┐  │
│  │Conciliação │ Auditoria  │ Vazamento  │ Contratos  │ Tributário │  │
│  └────────────┴────────────┴────────────┴────────────┴────────────┘  │
│  ┌──────────────────────────────────────────────────────────────┐    │
│  │ CAMADA DE INTEGRAÇÕES — ProviderAdapter + Normalização       │    │
│  └──────────────────────────────────────────────────────────────┘    │
│  ┌──────────────────────────────────────────────────────────────┐    │
│  │ CAMADA DE IA — auxiliar, nunca autoritativa                  │    │
│  └──────────────────────────────────────────────────────────────┘    │
└──────┬──────────────────────────┬──────────────────────┬─────────────┘
       │                          │                      │
┌──────▼───────┐        ┌─────────▼────────┐    ┌────────▼──────────┐
│  PostgreSQL  │        │      Redis       │    │  Object Storage   │
│  verdade     │        │ cache·fila·lock  │    │  documentos       │
│  persistente │        │ nunca é verdade  │    │  originais        │
└──────────────┘        └─────────┬────────┘    └───────────────────┘
                                  │
                        ┌─────────▼────────┐
                        │     WORKERS      │
                        │ import · sync ·  │
                        │ reconcile·audit· │
                        │ ocr · report     │
                        └──────────────────┘
```

**Regra de ouro do fluxo:** `fonte externa → registro bruto preservado → staging validado → núcleo financeiro → motores de análise → evidência → decisão humana`. Nenhuma etapa pode ser pulada e nenhuma conclusão pode nascer fora desse caminho.

---

## 4. Estrutura de diretórios proposta

```
hermes/
├── apps/
│   └── web/                      # Angular 22
│       └── src/app/
│           ├── core/             # auth, interceptors, guards, api-client
│           ├── design-system/    # biblioteca de componentes Sylux
│           ├── features/         # os 19 módulos da Seção 23
│           └── shared/
├── services/
│   ├── api/                      # Go + Gin (HTTP)
│   │   ├── cmd/api/
│   │   └── internal/
│   │       ├── platform/         # db, redis, config, log, crypto, http
│   │       ├── identity/         # users, roles, permissions, mfa, sessions
│   │       ├── tenancy/          # clients, companies, escopo de acesso
│   │       ├── ingestion/        # upload, parsers, OCR, staging
│   │       ├── ledger/           # núcleo financeiro, normalização, idempotência
│   │       ├── reconciliation/   # motor de correspondência
│   │       ├── audit/            # motor de auditoria por evidências
│   │       ├── leakage/          # detecção de vazamento de receita
│   │       ├── contracts/        # documentos e extração
│   │       ├── tax/              # inteligência tributária
│   │       ├── disputes/         # contestações
│   │       ├── reporting/        # relatórios e exportação
│   │       ├── integrations/     # orquestração, credenciais, sync, webhooks
│   │       ├── providers/        # adaptadores concretos
│   │       └── ai/               # camada auxiliar
│   └── worker/                   # mesmos domínios, consumo de filas
├── db/migrations/                # SQL versionado (golang-migrate)
├── infra/
│   ├── docker/                   # compose local: postgres, redis, storage
│   └── railway/                  # definição dos 5 serviços × 3 ambientes
├── docs/                         # ADRs, matriz de provedores, runbooks
└── *.md                          # os 8 documentos mestres + PROGRESS.md
```

Um repositório único com fronteiras físicas explícitas. `services/api` e `services/worker` compartilham `internal/` por import de módulo Go, o que garante que nenhuma regra de negócio seja duplicada entre o caminho síncrono e o assíncrono.

---

## 5. Decisões de arquitetura

### ADR-001 — Monólito modular em Go, não microserviços
Os motores de conciliação e auditoria exigem transações ACID sobre o mesmo conjunto de dados. Distribuir isso cedo introduz consistência eventual exatamente onde a especificação exige integridade financeira (Prioridade 1). Os módulos têm fronteiras de pacote estritas para permitir extração futura sem reescrita.

### ADR-002 — Workers em processo separado, mesmo código de domínio
`services/worker` importa os mesmos domínios e consome filas Redis. Deploy independente na Railway permite escalar importação e OCR sem escalar a API.

### ADR-003 — PostgreSQL é a única verdade
Redis é cache, fila, lock e estado efêmero. Um `FLUSHALL` acidental não pode causar perda de dado financeiro. Toda fila tem registro-espelho durável em `tasks`.

### ADR-004 — Instância única, isolamento por `client_id` com Row Level Security
Decisão de produto de 17/12/2026 (Q-07): o Hermes é instância única da LF Gestão Financeira, não SaaS multi-organização. Não existe camada de organização; a chave de isolamento crítico é `client_id`, que é exatamente o isolamento exigido pela Seção 15.

Isolamento em duas camadas: filtro no repositório **e** política RLS no PostgreSQL via `SET LOCAL app.client_scope`. A segunda camada protege contra um `WHERE` esquecido. Detalhado em DATABASE_SCHEMA §0 e §13.

Custo aceito: migrar para SaaS no futuro exige acrescentar `organization_id` e reescrever as políticas.

### ADR-005 — Adaptadores de provedor read-only por padrão
A interface `ProviderAdapter` declara capacidades. Escrita externa exige capacidade explícita, autorização humana registrada e entrada em `activity_logs`.

### ADR-006 — Angular CLI oficial, sem Vite paralelo
Angular 22 já usa esbuild e Vite internamente no servidor de desenvolvimento. Conforme a Seção 4 da especificação, nenhuma configuração Vite independente será introduzida.

### ADR-007 — Determinismo primeiro, IA depois
Cálculo monetário, correspondência de valores e aplicação de cláusula contratual são código determinístico e testável. A IA opera em interpretação, classificação e sugestão, sempre com saída revisável e nunca gravando em tabela financeira.

### ADR-008 — Documentos em volume da Railway, sem provedor externo
Decisão de produto de 18/12/2026: **toda a infraestrutura fica na Railway**, sem serviço de terceiro para arquivos. Os documentos vão para um volume persistente montado no serviço, gravados pela interface `DocumentStore` com implementação única de sistema de arquivos. O original é imutável e endereçado por hash SHA-256 em caminho fatiado (`ab/cd/<sha256>`), o que torna a gravação idempotente e dispensa renomeação. `HERMES_STORAGE_ROOT` aponta para o ponto de montagem (`/data/documents` na Railway) e é obrigatoriamente absoluto fora de `development`.

**Consequências aceitas, registradas para que não surpreendam depois.** Um volume da Railway monta em **uma réplica**: enquanto os documentos viverem nele, o serviço que os serve não escala horizontalmente — a API de leitura/escrita de documento fica presa a uma instância. O volume também **não tem backup automático independente** do serviço; a rotina de backup precisa ser explícita (ADR-014) e é a única proteção contra perda de prova jurídica. A interface `DocumentStore` permanece de propósito: se um dia o volume deixar de bastar, troca-se a implementação sem tocar no domínio.

### ADR-009 — OCR auto-hospedado com Tesseract, atrás de interface substituível
Conversão de formato não produz dado legível por máquina: para auditar uma taxa num extrato digitalizado, o sistema precisa do **texto e dos valores**, não de uma imagem melhor. O motor é Tesseract 5 com `por`, executado no worker: sem custo por página, sem enviar documento financeiro de cliente a terceiro (relevante para a LGPD). A interface `OCREngine` permite trocar por serviço gerenciado (Google Document AI, AWS Textract) se a acurácia em extratos reais for insuficiente. Independentemente do motor, vale R-05: **nenhum valor vindo de OCR entra no núcleo financeiro sem confirmação humana no staging de importação.**

### ADR-010 — Original imutável mais renderização de alta qualidade por página
Todo documento é guardado duas vezes: o arquivo original byte a byte, que nunca é alterado, e uma renderização PNG de 300 DPI por página, usada para OCR e para exibir evidência na tela sem reabrir o original. A exportação de evidência remonta as páginas no formato pedido (PDF por padrão) a partir da renderização, preservando o original intacto como âncora de autenticidade.

### ADR-011 — E-mail transacional pela Resend, remetente único
> **Superado em 27/12/2026 por [ADR-019](#adr-019--e-mail-transacional-pelo-brevo-com-catálogo-de-modelos-e-registro-de-envio).** O provedor passou a ser o Brevo e a camada de e-mail saiu do papel para o código. O remetente único e a exigência de registro continuam valendo.

Envio por `no-reply@sylux.com.br` através da Resend, domínio verificado em 28/11/2026 na região `sa-east-1`. Todo disparo passa por uma interface `Mailer`, registra `activity_log` e respeita o escopo do destinatário. Em `development` a ausência de chave degrada para log, nunca para envio silencioso; em `production` a chave é obrigatória e a partida falha sem ela.

### ADR-012 — Anthropic como provedor de IA, modelo configurável
Provedor Anthropic, modelo padrão `claude-sonnet-5-5`, configurável por `HERMES_AI_MODEL`. Vale ADR-007 sem exceção: a camada de IA não grava em tabela financeira, toda saída entra como proposta revisável e toda chamada é registrada em `activity_logs`.

### ADR-014 — Backup do volume de documentos é explícito e verificado
O volume não tem backup próprio. Um job periódico empacota o volume e envia a cópia para o próprio ambiente Railway, com verificação de integridade por hash e **restauração testada** antes de a Fase 10 ser declarada concluída (Seção 24). Sem essa rotina, a perda do volume é perda definitiva de prova.

### ADR-015 — Base legal versionada com revalidação automática a cada seis meses
Os prazos de retenção não ficam apenas em prosa de documento: cada um aponta para um dispositivo em `legal_references`, com texto, URL da fonte, marco de contagem, data de verificação e `next_review_at`. Um trigger recalcula `next_review_at` como `verified_at + review_interval_months`, padrão **6 meses**. Vencido o prazo, o job de revalidação relê a fonte oficial, compara o texto com o armazenado e registra o resultado em `legal_reference_reviews` como `unchanged`, `amended`, `superseded` ou `unreachable`; qualquer resultado diferente de `unchanged` abre tarefa, notifica e **sinaliza os achados de auditoria que usaram a regra alterada**. A tabela de revisões é append-only.

### ADR-013 — Retenção: 5 anos fiscal, 10 anos contratual, exclusão real depois
Prazos conferidos contra fonte primária em 18/12/2026 e registrados em `legal_references` (migração `0008`).

| Classe | Prazo | Conta a partir de | Base |
|---|---|---|---|
| Documento fiscal e financeiro | **5 anos** | primeiro dia do exercício seguinte ao fato gerador | CTN arts. 173 e 174 |
| Contrato, aditivo e anexos | **10 anos** | fim da vigência | CC art. 205 |

Três refinamentos que a pesquisa impôs e que valem como requisito de implementação:

1. **O prazo se mede por operação, não por arquivo** (CTN art. 195, parágrafo único). O expurgo é calculado a partir da competência do documento, nunca da data de upload.
2. **O marco do art. 173 é o primeiro dia do exercício seguinte**, não a data do fato gerador. Na prática a guarda fiscal chega a cerca de seis anos a partir do evento, e o cálculo precisa refletir isso.
3. **O original pode ser destruído após digitalização** (ADI RFB nº 4/2019), o que sustenta ADR-010: a renderização de alta qualidade serve como guarda, e o expurgo do eletrônico é lícito após a prescrição.

Vencido o prazo e não havendo litígio, contestação aberta ou achado de auditoria que dependa do documento, o expurgo é **real**: o objeto é apagado do volume e resta apenas um registro de lápide em `activity_logs` com hash, tipo, datas e motivo — nunca o conteúdo. Guardar além do prazo é tratamento sem finalidade e viola os arts. 15 e 16 da LGPD.

**Ressalva que não deve ser apagada:** esta verificação é conferência documental contra fonte oficial, não parecer jurídico. A responsabilidade legal pelo expurgo continua sendo da LF Gestão Financeira. A revalidação semestral (ADR-015) reduz o risco de a regra envelhecer, mas não substitui advogado.

---

## 6. Camada de integrações

Contrato único, implementado por cada provedor:

```
Authenticate · TestConnection · FetchAccounts · FetchTransactions
FetchFees · FetchCharges · HandleWebhook · SyncHistory
Capabilities · RateLimitPolicy · Revoke
```

Operações não suportadas por um provedor retornam `ErrCapabilityUnsupported` — **nunca um valor sintético**. A camada de normalização converte o payload bruto em movimentações canônicas, preservando o original em `integration_syncs.raw_payload`. Detalhamento em INTEGRATIONS.md.

---

## 7. Topologia de deploy (Railway, conta Sylux)

| Serviço | Conteúdo | Escala |
|---|---|---|
| `hermes-web` | build estático Angular + servidor | horizontal |
| `hermes-api` | Go/Gin | horizontal |
| `hermes-worker` | consumidores de fila | horizontal por tipo de fila |
| `hermes-postgres` | PostgreSQL persistente | vertical + backup |
| `hermes-redis` | Redis | vertical |

Ambientes: `development`, `staging`, `production`. Migrações executam em passo de release explícito, com backup verificado antes de qualquer operação destrutiva (Seção 22).

---

## 8. Observabilidade

Logs estruturados em JSON com `request_id`, `user_id`, `client_id` e `module`, com **redação obrigatória** de credenciais, tokens, CPF/CNPJ e números de conta. Métricas: latência por endpoint, profundidade de fila, idade do job mais antigo, taxa de erro por provedor, duração de conciliação, divergências abertas. Health checks `/healthz` (processo) e `/readyz` (PostgreSQL, Redis e migrações aplicadas).

---

## 9. Riscos identificados

| # | Risco | Impacto | Probabilidade | Mitigação |
|---|---|---|---|---|
| ~~R-01~~ | ~~Go ausente~~ — **resolvido em 17/12/2026**: Go 1.27.5 instalado | — | — | — |
| R-02 | Credenciais de provedores inexistentes | Integrações não validáveis | Alta | Fase 5 entrega adaptador e suíte de contrato; `connected` só com credencial real |
| ~~R-03~~ | ~~Logo apenas em JPEG raster~~ — **resolvido em 18/12/2026**: marca vetorizada a partir do raster, divergência de 0,118% da área medida pixel a pixel | — | — | — |
| R-04 | Design System monocromático vs. densidade de dados financeiros | Legibilidade de gráficos | Alta | Diferenciação por alfa, traço e textura; acentos apenas para estado |
| R-05 | OCR de extratos digitalizados com baixa acurácia | Dado financeiro incorreto | Média | Staging obrigatório e conferência humana; nenhum valor de OCR entra no núcleo sem validação |
| R-06 | Open Finance exige homologação e papel regulatório | Conectividade bancária direta pode ser inviável | Alta | Investigar agregadores como caminho primário; documentar em INTEGRATIONS.md |
| R-07 | Legislação tributária muda durante o desenvolvimento | Regras desatualizadas | Alta | Regras versionadas com vigência e data de verificação, com alertas |
| R-08 | Precisão decimal | Erro financeiro silencioso | Média | `NUMERIC(20,6)` no banco, decimal em Go, string no JSON; `float` proibido |
| R-09 | Three.js e grão animado em dashboard denso | Queda de desempenho | Média | 3D restrito a superfícies pontuais; grão em CSS/SVG; respeitar `prefers-reduced-motion` |
| R-10 | Volume histórico de transações | Degradação de consulta | Média | Particionamento por período e índices planejados em DATABASE_SCHEMA.md |

---

## 10. Decisões pendentes

| # | Pergunta | Necessária até |
|---|---|---|
| ~~Q-01~~ | ~~Conta Railway~~ — **resolvida em 17/12/2026**: conta Sylux criada e liberada; CLI autenticada | — |
| ~~Q-02~~ | ~~Armazenamento de documentos~~ — **resolvida em 18/12/2026**: volume da Railway, sem provedor externo (ADR-008) | — |
| ~~Q-03~~ | ~~Provedor de IA~~ — **resolvida em 18/12/2026**: Anthropic, `claude-sonnet-5-5` (ADR-012) | — |
| ~~Q-04~~ | ~~Motor de OCR~~ — **resolvida em 18/12/2026**: Tesseract 5 auto-hospedado atrás de interface substituível (ADR-009) | — |
| Q-05 | Credenciais Conta Azul e Asaas — aba de credenciais prevista na Fase 5; as credenciais em si seguem pendentes | Fase 5 |
| ~~Q-06~~ | ~~Vetor da logo~~ — **resolvida em 18/12/2026**: `apps/web/public/brand/` | — |
| ~~Q-07~~ | ~~Modelo de tenancy~~ — **resolvida em 17/12/2026**: instância única da LF (ver ADR-004) | — |
| ~~Q-08~~ | ~~Retenção documental~~ — **resolvida em 18/12/2026**: 5 anos fiscal, 10 anos contratual, expurgo real depois (ADR-013) | — |

Com Q-02, Q-03, Q-04, Q-06 e Q-08 resolvidas em 18/12/2026, **nenhuma decisão de produto bloqueia as Fases 3 e 4**. Resta Q-05, que bloqueia apenas a declaração de integração funcional na Fase 5. Dois bloqueios passaram a ser de **acesso de infraestrutura**, não de decisão: a CLI da Railway autenticada numa conta sem acesso ao projeto `hermes`, e o Docker Desktop parado na máquina de desenvolvimento.

---

## Adendo de 23/12/2026 · ADR-016 e ADR-017

### ADR-016 — Acervo de originais no bucket nativo da Railway

> **Superado em 25/12/2026 quanto ao destino, por [ADR-018](#adr-018--acervo-de-originais-no-cloudflare-r2-substituindo-o-bucket-da-railway).** O acervo saiu do bucket da Railway para o Cloudflare R2. A arquitetura do driver, o endereçamento por SHA-256 e a separação por prefixo descritos abaixo continuam valendo; as particularidades medidas na Railway (endpoint comum, `virtual-host`, nome com sufixo, região `sjc`) **não** valem para o R2.

**Contexto.** ADR-008 definiu o volume da Railway como armazenamento dos originais. Duas limitações
reais apareceram depois: um volume da Railway **monta em um único serviço**, e API e worker precisam do
mesmo acervo (bloqueio B2 do checklist de go-live); e o volume não tem snapshot próprio.

**Decisão.** O acervo passa a viver num **bucket nativo da Railway** — armazenamento de objetos
privado, S3-compatível, cobrado por GB armazenado, que fica no mesmo projeto ao lado dos serviços. No
Hermes ele é um serviço próprio chamado `files`. O destino é selecionado por `HERMES_STORAGE_DRIVER`:

| Valor | Comportamento |
|---|---|
| `volume` (padrão) | Volume em disco, como em ADR-008 |
| `bucket` | Bucket da Railway, por `BUCKET_ENDPOINT`, `BUCKET_NAME`, `BUCKET_ACCESS_KEY_ID` e `BUCKET_SECRET_ACCESS_KEY` |
| `auto` | Usa o bucket quando há credencial; sem credencial, usa o volume e **declara o motivo** no log |

Os três módulos que consomem armazenamento (`ingestion`, `documents`, `reports`) já dependiam de
interface, não do tipo concreto, então o driver novo entrou sem tocar em regra de negócio.

**Consequências.** Resolve B2: o bucket é acessado por HTTP e API e worker enxergam o mesmo acervo, sem
disputa de montagem. Em troca, o acervo deixa de estar no mesmo ponto de recuperação do banco — banco e
bucket passam a ter pontos de recuperação independentes, e isso precisa constar do procedimento de
restauração.

**Correção de 24/12/2026 a uma afirmação anterior deste ADR.** Estava escrito aqui que o bucket "resolve
também a ausência de snapshot: a durabilidade passa a ser do provedor". **Está parcialmente errado**, e a
pesquisa de RPO/RTO mostrou por quê: o bucket da Railway **não tem versionamento, não tem *object lock* e
não tem backup nem instantâneo automático** — a própria documentação do provedor declara isso. O que o
bucket resolve é durabilidade contra falha de disco. Contra **remoção** — acidental, equivocada ou
maliciosa — ele não protege: um `DELETE` em objeto do acervo é **definitivo**. Bucket inteiro excluído
volta em 52 h; objeto apagado, não.

Consequência prática, e é séria para um produto cujo original é prova: **o acervo precisa de uma segunda
cópia mantida por nós**, não pelo provedor. As duas ferramentas para isso já existem — o pacote
verificável de `infra/backup/documents-backup.sh` e a cópia entre destinos do `hermesctl copy-storage`,
que serve tanto para migrar quanto para manter uma réplica em outro bucket ou em volume. O que falta é
**agendamento**, e isso está aberto em `docs/runbooks/rpo-rto.md`.

**Alternativa descartada: guardar o conteúdo no PostgreSQL em base64.** Chegou a ser implementada
(tabela `document_blobs`, migração aplicada e suíte verde) e foi **removida** quando o produto decidiu
pelo bucket nativo. O custo que a condenava: base64 ocupa cerca de 4/3 do original antes da compressão
TOAST, a leitura carrega o arquivo inteiro em memória, e todo backup do banco passaria a carregar o
acervo junto. Resolvia B2 ao preço de inchar o banco.

**Migração entre destinos.** Trocar o driver não move arquivo: a cópia é operação explícita, pelo
`hermesctl copy-storage`, nos dois sentidos, com conferência de hash em cada ponta e sem nunca remover
nada da origem. Procedimento em `docs/runbooks/operacao.md` §6.

**O que preserva a garantia de ADR-010.** O endereço continua sendo o conteúdo (SHA-256) e o original
segue imutável: objeto existente nunca é reescrito, e a leitura reconfere o hash antes de devolver o
arquivo. O prefixo do objeto separa os acervos (`operational/` e `documents/`), mantendo o isolamento
que antes era dado por dois diretórios: o descarte de uma importação não alcança o original de um
documento, ainda que o arquivo seja byte a byte idêntico.

**Particularidades da Railway, medidas no bucket real em 23/12/2026:**

| Fato | Consequência no código |
|---|---|
| O endpoint é `https://t3.storageapi.dev`, comum a todos os buckets | O bucket não é identificado pelo endereço, e sim pelo nome |
| `urlStyle` é **`virtual-host`**: o bucket vai no host, não no caminho | O driver suporta os dois estilos (`BUCKET_URL_STYLE`); o padrão é `virtual-host`. A assinatura SigV4 precisa assinar o host com o bucket embutido — path-style assinaria o host errado e toda chamada seria recusada |
| O nome recebe um sufixo: `files` virou `files-v56czvrumxelwxdljvi` | `BUCKET_NAME` é o nome real devolvido pela credencial, nunca o nome digitado |
| `region` é `auto` | Entra assim no escopo da assinatura |
| O bucket pertence a **um ambiente** | `staging` e `production` precisam de bucket próprio, com credencial própria |
| As regiões são `sjc`, `iad`, `ams` e `sin` — **não há região no Brasil** | O bucket foi criado em `sjc`, junto dos serviços do projeto, que rodam em `sfo`. A transferência internacional já estava declarada na Política de Privacidade |

**Dependência: nenhuma.** A assinatura SigV4 foi escrita no repositório. São quatro operações e o SDK da
AWS traria cerca de quinze módulos — logo depois de o projeto ter limpado quatro vulnerabilidades de
dependência. Segue a mesma escolha já feita nos leitores de XLSX e XLS.

### ADR-017 — Rotação da chave de criptografia por anel de versões

**Contexto.** Havia uma única chave AES-256-GCM e nenhuma recifragem: trocar a chave perdia segredos de
MFA, credenciais de integração e números de conta. Era bloqueio declarado para produção (B3).

**Decisão.** Anel de chaves indexado por versão. A aplicação cifra com a vigente
(`HERMES_ENCRYPTION_KEY` + `HERMES_ENCRYPTION_KEY_VERSION`) e decifra pela versão gravada na linha,
aceitando a anterior (`HERMES_ENCRYPTION_KEY_PREVIOUS`) durante a janela de rotação. A recifragem é um
comando de operação (`hermesctl rotate-encryption-key`), em lotes transacionais, reexecutável, com
conferência por linha e trilha append-only em `encryption_key_rotations`.

**Alternativa descartada.** Envelope encryption com chave de dados por registro (DEK/KEK) rotacionaria
só a chave mestra, sem reescrever conteúdo. Foi descartada porque exigiria migrar o formato de todas as
colunas cifradas já existentes — justamente a operação arriscada que se queria evitar — e porque o
volume de segredos aqui é pequeno: a recifragem completa termina em segundos.

**Consequência operacional.** A janela de rotação exige as duas chaves configuradas ao mesmo tempo nos
dois serviços. Enquanto `HERMES_ENCRYPTION_KEY_PREVIOUS` estiver definida, a chave antiga continua
podendo abrir o que ainda não foi recifrado — e por isso ela precisa sair da configuração assim que a
rotação terminar.

### ADR-018 — Acervo de originais no Cloudflare R2, substituindo o bucket da Railway

**Contexto.** ADR-008 pôs os originais num volume da Railway; ADR-016 os moveu para o bucket nativo da
Railway e, na correção de 24/12/2026, registrou que esse bucket **não tem versionamento, *object lock*
nem instantâneo**. Em 25/12/2026 o produto decidiu levar o acervo para o **Cloudflare R2**, revertendo a
parte de Q-02 que dizia "sem provedor externo".

**Decisão.** O acervo passa a viver no bucket `hermes-files` do R2, na conta `admsylux@gmail.com`
(`f59efedb…`), com token de conta `Hermes producao (api + worker)` — permissão *Object Read & Write*,
restrito a esse bucket, sem filtro de IP.

| Variável | Valor |
|---|---|
| `HERMES_STORAGE_DRIVER` | `bucket`, inalterado |
| `BUCKET_ENDPOINT` | `https://<conta>.r2.cloudflarestorage.com` |
| `BUCKET_NAME` | `hermes-files` |
| `BUCKET_REGION` | `auto` |
| `BUCKET_URL_STYLE` | **`path`** |

**O que não muda.** Nenhuma linha de regra de negócio. O driver, os três módulos que consomem
armazenamento, o endereçamento por SHA-256 de ADR-010, a imutabilidade do original e a separação por
prefixo (`operational/` e `documents/`) seguem iguais. A assinatura SigV4 continua escrita no
repositório, sem SDK.

**O que muda em relação a ADR-016.** As particularidades medidas na Railway não valem para o R2:

| Fato | Bucket da Railway | R2 |
|---|---|---|
| Endpoint | `https://t3.storageapi.dev`, comum a todos os buckets | Próprio da conta |
| `BUCKET_URL_STYLE` | `virtual-host` | **`path`** |
| Nome | Recebe sufixo (`files` → `files-v56czv…`) | Exatamente o nome criado |
| Região | `sjc`, escolhida | *Eastern North America*, atribuída pela opção *Automatic* |

**Migração: não houve.** O acervo estava **vazio** — 0 objetos em `operational` e em `documents`,
medido com `copy-storage -dry-run` contra o bucket da Railway antes da troca. Registre-se para a próxima
vez: o `copy-storage` copia entre **volume e bucket**, não entre dois buckets. Com dado dentro, o
caminho seria bucket → volume → bucket, em duas etapas, e não a troca direta de variáveis.

**Residência de dados.** O R2 não tem região na América do Sul, e as jurisdições oferecidas são apenas
UE e FedRAMP. O acervo fica fora do Brasil — como já ficava em `sjc`, então não é piora, mas é
transferência internacional de dado pessoal e precisa continuar declarada na Política de Privacidade.

**O que esta troca não resolve.** O bucket foi criado sem versionamento e sem *object lock*: um `DELETE`
em objeto continua **definitivo**. A necessidade registrada em ADR-016 — uma segunda cópia mantida por
nós, não pelo provedor — segue aberta, e agora sem contrapartida: as metas de RPO/RTO foram dispensadas
por decisão de produto em 24/12/2026, junto com o bloqueio B4, de modo que **não existe backup de
nenhum tipo em produção**, nem do banco nem do acervo.

**Dois defeitos encontrados ao executar esta troca**, ambos registrados porque custaram tempo:

1. `statusError` extraía o `<Code>` e a `<Message>` da resposta S3 e os **descartava** no ramo de 403 e
   401, devolvendo sempre "credencial do bucket inválida ou sem permissão". `InvalidAccessKeyId`,
   `SignatureDoesNotMatch` e `AccessDenied` viravam a mesma frase — três causas, três correções, uma
   mensagem só. Corrigido no commit `c99d9bc`.
2. Gravar as credenciais com `railway variable set --stdin` **pelo PowerShell acrescenta um byte** ao
   valor: ficaram com 33 e 65 caracteres em vez de 32 e 64. O `strings.TrimSpace` do `config.go` não deu
   conta do que sobrou e toda assinatura saía diferente. **Use a forma inline** (`railway variable set
   "CHAVE=valor"`) para credencial, ou confira o tamanho depois de gravar.

O primeiro escondia o segundo: enquanto a mensagem foi genérica, o byte a mais era invisível.

**Verificação executada em 25/12/2026.** Contra o bucket real, assinando à mão: `LIST` 200, `PUT` 200,
`GET` 200 com conteúdo idêntico byte a byte e `DELETE` 204, inclusive com a query exata que o driver
monta. Pelo caminho do próprio código, depois do deploy: `copy-storage -dry-run` enumera os dois acervos
sem recusa, e API e worker registram na partida `armazenamento operacional pronto` e `armazenamento da
biblioteca pronto`, com a raiz no R2. **Não verificado:** nenhum upload real passou pela interface — isso
depende do primeiro login.

**O bucket da Railway.** `files-production` não existe mais no projeto.

### ADR-019 — E-mail transacional pelo Brevo, com catálogo de modelos e registro de envio

**Contexto.** ADR-011 escolheu a Resend e, até 27/12/2026, a decisão existia só no papel: a chave era
lida pela configuração, aparecia no cofre de credenciais e **nenhuma linha do sistema enviava e-mail**.
O próprio catálogo de credenciais dizia isso. Em 27/12/2026 o produto decidiu trocar o provedor pelo
**Brevo** e construir a camada que faltava.

**Decisão.** Provedor Brevo pela API transacional (`POST /v3/smtp/email`, cabeçalho `api-key`), com a
assinatura HTTP escrita no repositório, sem SDK. Remetente `Hermes <no-reply@sylux.com.br>`, criado e
verificado na conta em 27/12/2026 sobre o domínio `sylux.com.br`, que já estava autenticado com DKIM e
DMARC. A chave vem do cofre da instância (`mail.api_key`) e cai para `HERMES_BREVO_API_KEY` apenas como
reserva, do mesmo modo que a chave da Anthropic.

| Variável | Valor |
|---|---|
| `HERMES_MAIL_PROVIDER` | `brevo` (ou `none` para desligar) |
| `HERMES_BREVO_API_KEY` | reserva da credencial `mail.api_key` do cofre |
| `HERMES_MAIL_FROM` | `no-reply@sylux.com.br` |
| `HERMES_MAIL_FROM_NAME` | `Hermes` |
| `HERMES_MAIL_REPLY_TO` | vazio, ou um endereço que receba resposta |
| `HERMES_MAIL_ENABLED` | `true`; `false` registra o envio como suprimido em vez de mandar |
| `HERMES_APP_BASE_URL` | base dos links do corpo; exigida em https fora de `development` |

**Como o envio acontece.** Nenhum e-mail sai da requisição que o originou. O fato grava
`email_messages` na **mesma transação** do que aconteceu e enfileira `mail.send`; o worker renderiza,
chama o provedor e fecha o registro. Repetir o job não duplica mensagem: `idempotency_key` é derivada
do modelo, do destinatário e da entidade, com índice único.

**O que o registro guarda, e o que não guarda.** Guarda modelo, destinatário, assunto, resultado,
identificador do provedor, tipo da falha e número de tentativas. **Não guarda o corpo**: ele é
reproduzível pelo modelo mais a entidade de origem, e gravar o texto duplicaria a exposição de dado
financeiro em mais uma tabela.

**Catálogo em vez de arquivos soltos.** Os 22 corpos vivem em um catálogo tipado
(`internal/notify/catalog.go`), e um único layout aplica o Design System. Cada modelo declara as
variáveis que usa, e um teste recusa modelo que use variável não declarada — sem isso, um corpo sairia
com buraco no texto para o cliente. Outro teste confere a paleta, os raios, as famílias tipográficas e
a regra de **um acento de estado por corpo**.

**Preferência do destinatário.** `users.email_opt_out` desliga o e-mail operacional de uma pessoa.
E-mail de segurança da conta ignora a marca, por decisão explícita: quem teve a senha trocada precisa
saber, mesmo tendo dispensado avisos.

**Limites conhecidos do corpo em e-mail.** Vidro, blur, grão e vinheta não existem em cliente de
e-mail: a superfície vira cor sólida equivalente à mesma opacidade sobre Paper. A hierarquia por
opacidade é mantida por cores pré-calculadas (`#63625F` para 62%, `#A3A29C` para 34%, `#D5D4CC` para
12%), não por alfa, que vários clientes descartam. O cliente em modo escuro pode inverter tudo; o
layout declara `color-scheme: light only`, que resolve na maioria e não em todos.

**O que esta decisão não resolve.** O Brevo gratuito entrega 300 e-mails por dia, e nada no sistema
conta esse limite hoje. A chave criada expira em 27/12/2027 **ou após 90 dias sem uso**, o que em uma
instância ainda sem tráfego de e-mail é prazo real: sem rotina de rotação, o envio morre sozinho.
