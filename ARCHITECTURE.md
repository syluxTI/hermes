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
| R-03 | Logo disponível apenas em JPEG raster | Perda de qualidade em nav, loader e favicon | Certa | Solicitar SVG vetorial à Sylux (ver DESIGN_SYSTEM.md §9) |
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
| Q-02 | Armazenamento de documentos: volume Railway ou serviço S3-compatível? | Fase 4 |
| Q-03 | Provedor de IA e orçamento associado | Fase 9 |
| Q-04 | Motor de OCR: biblioteca local ou serviço gerenciado | Fase 4 |
| Q-05 | A LF Gestão Financeira já possui contratos ou credenciais com Conta Azul e Asaas? | Fase 5 |
| Q-06 | Existe versão vetorial (SVG ou AI) da logo Hermes? | Fase 3 |
| ~~Q-07~~ | ~~Modelo de tenancy~~ — **resolvida em 17/12/2026**: instância única da LF (ver ADR-004) | — |
| Q-08 | Retenção documental exigida (prazo fiscal ou contratual) | Fase 4 |

Com Q-01 e Q-07 resolvidas em 17/12/2026, **nenhuma pendência bloqueia a Fase 2**.
