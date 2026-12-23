# Checklist de go-live · estado real em 22/12/2026

Legenda: **✅ feito e verificado** (executado, com resultado registrado) · **🟡 feito, não
verificado** (existe, mas não rodou onde precisa rodar) · **❌ não feito**.

Resumo honesto: **a Fase 10 não está concluída.** O que dependia só de código e do ambiente local
foi feito e verificado. O que depende de ambiente remoto — CI no GitHub, três ambientes na Railway,
deploy de produção — não foi executado, e há bloqueios reais listados abaixo que impedem produção
mesmo que alguém execute o roteiro hoje.

## 1. Critérios de aceite da Fase 10

| # | Critério (IMPLEMENTATION_PLAN) | Estado | Evidência / o que falta |
|---|---|---|---|
| 1 | CI verde em todas as suítes | ❌ | O workflow foi atualizado e cada comando dele foi rodado localmente (seção 3), mas **nunca rodou no GitHub Actions**. Além disso há um defeito que o deixará vermelho: `npm ci` falha em Linux (bloqueio B1). |
| 2 | Restauração de backup testada e documentada | ✅ local · ❌ Railway | Três ensaios locais reais, com a API subindo sobre o banco restaurado: [`backup-restore.md`](backup-restore.md). Nenhum ensaio contra a Railway; backup dos documentos do volume remoto não existe. |
| 3 | `/readyz` verde nos três ambientes | ❌ | Verde **só localmente** (API real: `{"status":"ready","checks":{"migrations":"0027","postgres":"ok","redis":"ok"}}`). `development` não foi reverificado; `staging` e `production` não têm serviços. O `/readyz` do worker está implementado e testado, mas não ligado no `main.go`. |
| 4 | Nenhum segredo em build de frontend | ✅ | `infra/ci/scan-frontend-secrets.sh` sobre um build de produção real: 77 arquivos, nenhum nome de variável sensível, nenhum padrão de chave, nenhum dos valores do `.env`, nenhum source map. Teste negativo (build adulterado) reprova. |
| 5 | Deploy não declarado concluído sem verificação real | ✅ (por ausência) | **Não houve deploy.** Nada foi declarado concluído. O roteiro com a verificação obrigatória está em [`deploy.md`](deploy.md). |

## 2. Bloqueios para produção

| # | Bloqueio | Por quê | Quem resolve |
|---|---|---|---|
| B1 | `package-lock.json` não instala em Linux | `npm ci` falha em `node:24-alpine`, `node:24-slim` e `node:25-alpine` com `Missing: @emnapi/core@2.0.0-beta.2 from lock file` (dependência opcional de plataforma ausente do lock gerado no Windows). A imagem `hermes-web` **não constrói** e a tarefa de frontend do CI falhará. Verificado em 22/12/2026. | Coordenador: regenerar o lock (`npm install --package-lock-only`) e conferir com `npm ci --dry-run` numa imagem Linux |
| B2 | API e worker precisam do mesmo volume de documentos | Um volume da Railway monta em um serviço; o upload grava pela API e o worker lê. Não há solução implementada. | Decisão de arquitetura (ver [`deploy.md`](deploy.md#serviços-por-ambiente)) |
| B3 | Rotação da chave de criptografia inexistente | Uma chave, nenhuma recifragem; trocar a chave perde MFA, credenciais de integração e números de conta. | Código (ver [`operacao.md`](operacao.md#33-chave-de-criptografia--lacuna-declarada)) |
| B4 | Backup dos documentos no volume remoto e agendamento | A rotina do ADR-014 não existe; não há backup agendado em nenhum ambiente. | Código + operação |
| B5 | Ligação de métricas e do `/readyz` do worker | Implementados e testados, fora do `main.go` (reservado). Sem isso não há `/metrics` nem saúde do worker. | Coordenador ([`monitoramento.md`](monitoramento.md#ligação)) |
| B6 | Nenhum coletor de métricas nem alerta ativo | As 16 regras são um arquivo validado; não há Prometheus/Alertmanager. | Operação |
| B7 | `staging` e `production` sem serviços | Nunca provisionados. | Humano, com aprovação |
| B8 | Integrações nunca exercitadas contra o provedor real | Só servidores de teste locais (faltam credenciais). | Humano, com credenciais de homologação |
| B9 | Vulnerabilidades de dependências Go não varridas | `govulncheck` não instalado localmente; há módulos diretos desatualizados. | CI (tarefa informativa criada) + atualização de dependências |
| B10 | Versão do PostgreSQL diverge | Local e CI usam 17; a Railway usa `postgres-ssl:18`. O backup exige cliente ≥ versão do servidor. | Decidir a versão e alinhar |
| B11 | Teto global de corpo de requisição | `httpx.BodyLimit` existe; falta uma linha no `main.go`. Sem ela, a maioria das rotas privadas lê o corpo inteiro antes de recusar. | Coordenador |
| B12 | Sem teste de ponta a ponta no navegador | Não há Playwright/Cypress; o escopo da fase pede "e2e no Chrome". | Dependência nova + suíte |

## 3. O que foi executado localmente (substitui o CI enquanto ele não roda)

Windows 11, Go 1.26, Node 25, PostgreSQL 17.12 e Redis 7 em Docker, em 22/12/2026.

| Comando do workflow | Rodou aqui? | Resultado |
|---|---|---|
| `gofmt -l .` | sim | vazio, depois de normalizar para LF os 19 arquivos que só eram acusados por CRLF do checkout Windows (`.gitattributes` novo) |
| `go vet ./...` | sim | limpo |
| `go build ./...` | sim | ok |
| build dos binários `api`, `worker`, `hermesctl` | sim | ok (também dentro das imagens Docker) |
| `hermesctl migrate up` / `migrate status` | sim | 27 migrações aplicadas, nenhuma pendente ou alterada |
| `go test ./... -count=1` | sim, **sem `-race`** | 38 pacotes `ok`, nenhum falhando. `-race` exige cgo, ausente neste Windows: **a suíte nunca rodou com detector de corrida**; o CI Linux será a primeira vez |
| `go mod verify` | não | — |
| ensaio de backup e restauração | sim (modo `docker`, o mesmo do CI) | todas as verificações passaram |
| `npm ci` | **falha em Linux** (bloqueio B1); `--dry-run` passa no Windows | — |
| `npx ngc -p tsconfig.app.json --noEmit` | sim | sem erros |
| `npx ng test --watch=false` | sim | 50 arquivos, 967 testes aprovados |
| `ng build` de produção com orçamento | sim (saída em diretório de rascunho) | ok; inicial 456,72 kB (aviso em 500 kB, erro em 1 MB) |
| varredura de segredos no `dist` | sim | nada encontrado |
| `npm audit --omit=dev` | sim | 0 vulnerabilidades |
| `docker build` da API | sim | ok (19,7 MB) |
| `docker build` do worker | sim | ok (84,7 MB; Tesseract com `por`, `pdftoppm`, `curl`, migrações presentes) |
| `docker build` do frontend | sim | **falha** em `npm ci` (B1) |
| `govulncheck` | não (ferramenta ausente) | — |
| varredura de segredos versionados (`git grep`) | sim | nada encontrado |
| sintaxe do YAML do workflow | sim (`yaml.safe_load`) | válido; `actionlint` não disponível — expressões `${{ }}` não foram validadas |
| regras de alerta | sim (`promtool check rules` / `check config` / `check metrics`) | 16 regras válidas; página de métricas sem apontamentos |

## 4. Antes do primeiro deploy de produção

- [ ] B1 a B5 resolvidos; B7 provisionado com segredos novos por ambiente.
- [ ] CI verde no GitHub no commit a publicar, incluindo `-race`.
- [ ] `HERMES_ENCRYPTION_KEY` de produção guardada em cofre, com cópia de recuperação, fora do banco e do backup.
- [ ] Backup automático do Postgres habilitado e **um ensaio de restauração executado contra a Railway**, com tempos registrados em `backup-restore.md`.
- [ ] Rotina de backup dos documentos do volume funcionando e ensaiada.
- [ ] RPO e RTO definidos com a Sylux e registrados.
- [ ] Health check da Railway apontando para `/readyz` em `hermes-api` e `hermes-worker`.
- [ ] Coletor de métricas instalado, `alerts.yml` carregado, um alerta de teste recebido por um humano.
- [ ] Alerta de uso de disco (banco e volume de documentos) configurado na plataforma.
- [ ] `HERMES_MFA_ENFORCED=true`, `HERMES_COOKIE_SECURE=true`, `HERMES_CORS_ORIGINS` com o domínio exato, `HERMES_TRUSTED_PROXIES` restrito ao proxy.
- [ ] Primeiro usuário `owner` criado com senha própria e MFA matriculado.
- [ ] Ao menos uma integração validada contra o provedor real em homologação.
- [ ] Aprovação humana registrada para o deploy.

## 5. No dia

Siga [`deploy.md`](deploy.md) na ordem. O deploy só é declarado concluído com a saída do passo 5
colada no registro — `/readyz` da API e do worker verdes, `/version` com o commit publicado, login
real com MFA, e uma operação que atravessa a fila concluída.

## 6. Depois

- [ ] `/readyz` verde nos três ambientes, com data e resposta registradas aqui.
- [ ] Ensaio de restauração agendado (trimestral, e antes de toda migração destrutiva).
- [ ] Revisão dos limites dos alertas depois de duas semanas de tráfego real.
- [ ] Critério de encerramento da fase (IMPLEMENTATION_PLAN): um operador da LF percorre o fluxo
      completo, de cadastrar cliente a gerar relatório, com o sistema explicando cada número.
      **Não executado por pessoa nenhuma até esta data**; o equivalente automatizado, só de backend,
      é `integritytest · TestFinancialIntegrityEndToEnd`.
