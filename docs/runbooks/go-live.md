# Checklist de go-live · estado real em 23/12/2026

Legenda: **✅ feito e verificado** (executado, com resultado registrado) · **🟡 feito, não
verificado** (existe, mas não rodou onde precisa rodar) · **❌ não feito**.

Resumo honesto: **a Fase 10 não está concluída, mas o que a bloqueava mudou de natureza.** O que
dependia de código foi feito: `development` e `staging` estão no ar e verificados de fora, o CI fechou
verde nos cinco jobs, e os bloqueios B1, B2, B3, B5, B9 e B11 caíram. O que continua aberto depende de
**operação e de terceiros**: não há coletor de métricas nem alerta ativo, `production` não tem serviços
(e exige aprovação humana), nenhuma integração foi exercitada contra provedor real por falta de
credencial, não há agendamento de backup em nenhum ambiente, e não existe teste de ponta a ponta no
navegador.

## 1. Critérios de aceite da Fase 10

| # | Critério (IMPLEMENTATION_PLAN) | Estado | Evidência / o que falta |
|---|---|---|---|
| 1 | CI verde em todas as suítes | ❌ | O workflow foi atualizado e cada comando dele foi rodado localmente (seção 3), mas **nunca rodou no GitHub Actions**. Além disso há um defeito que o deixará vermelho: `npm ci` falha em Linux (bloqueio B1). |
| 2 | Restauração de backup testada e documentada | ✅ local · ❌ Railway | Três ensaios locais reais do banco, com a API subindo sobre o banco restaurado, e cinco ensaios do acervo de documentos (três em diretório, um contra ponto S3 simulado e **um contra o bucket real da Railway**, com multipart de 24 MiB conferido), todos em [`backup-restore.md`](backup-restore.md). O banco nunca foi ensaiado contra a Railway, e o espelhamento do bucket nunca rodou de dentro de um serviço da Railway. |
| 3 | `/readyz` verde nos três ambientes | ❌ | Verde **só localmente** (API real: `{"status":"ready","checks":{"migrations":"0027","postgres":"ok","redis":"ok"}}`). `development` não foi reverificado; `staging` e `production` não têm serviços. O `/readyz` do worker está implementado e testado, mas não ligado no `main.go`. |
| 4 | Nenhum segredo em build de frontend | ✅ | `infra/ci/scan-frontend-secrets.sh` sobre um build de produção real: 77 arquivos, nenhum nome de variável sensível, nenhum padrão de chave, nenhum dos valores do `.env`, nenhum source map. Teste negativo (build adulterado) reprova. |
| 5 | Deploy não declarado concluído sem verificação real | ✅ (por ausência) | **Não houve deploy.** Nada foi declarado concluído. O roteiro com a verificação obrigatória está em [`deploy.md`](deploy.md). |

## 2. Bloqueios para produção

| # | Bloqueio | Por quê | Quem resolve |
|---|---|---|---|
| ~~B1~~ | ~~`package-lock.json` não instala em Linux~~ — **resolvido em 23/12/2026**: lock regenerado em contêiner Linux; o job de frontend do CI passou. Detalhe original preservado abaixo. | `npm ci` falha em `node:24-alpine`, `node:24-slim` e `node:25-alpine` com `Missing: @emnapi/core@2.0.0-beta.2 from lock file` (dependência opcional de plataforma ausente do lock gerado no Windows). A imagem `hermes-web` **não constrói** e a tarefa de frontend do CI falhará. Verificado em 22/12/2026. | Coordenador: regenerar o lock (`npm install --package-lock-only`) e conferir com `npm ci --dry-run` numa imagem Linux |
| ~~B2~~ | ~~API e worker precisam do mesmo volume de documentos~~ | **Resolvido em 23/12/2026.** O acervo passou a viver no bucket nativo da Railway (serviço `files`, S3-compatível, criado em `sjc`), acessado por HTTP: não há mais disputa de montagem entre API e worker. Driver em `internal/platform/storage/bucket.go`, selecionado por `HERMES_STORAGE_DRIVER`; ver ADR-016. **A ferramenta de migração existe e foi ensaiada contra o bucket real** (`hermesctl copy-storage`, nos dois sentidos, com ensaio, comparação e conferência de hash em cada ponta; ver [`operacao.md`](operacao.md#6-migrar-o-acervo-de-documentos-do-volume-para-o-bucket)). **Resta:** `staging` e `production` precisam de bucket próprio, porque o bucket pertence a um ambiente; e a migração não foi ensaiada em **escala** nem com a aplicação escrevendo ao mesmo tempo | — |
| ~~B3~~ | ~~Rotação da chave de criptografia inexistente~~ | **Resolvido em 23/12/2026.** Anel de chaves por versão em `crypto`, coluna de versão no número de conta (migração `0031`), comando `hermesctl rotate-encryption-key` com `-dry-run`, conferência por linha antes de gravar e trilha append-only em `encryption_key_rotations`. Ensaiado em esquema isolado; o ensaio do comando real contra o banco de desenvolvimento parou sem gravar ao achar um segredo que nenhuma chave abria, que é o comportamento exigido. Ver [`operacao.md`](operacao.md#33-chave-de-criptografia) | — |
| B4 | Backup dos documentos e do banco, e agendamento | **Parcialmente resolvido em 23/12/2026.** A rotina existe e está ensaiada (`infra/backup/documents-backup.sh`, `documents-restore.sh`, `documents-verify.sh`, `documents-bucket-mirror.sh`, com dois ensaios no CI): pacote com manifesto de chave/SHA-256/tamanho, incremental por hash, e restauração que recusa o pacote se qualquer hash divergir. O bucket real (`files`, ambiente `development`) foi ensaiado de ponta a ponta em 23/12/2026, sob o prefixo `ensaio-backup`, inclusive multipart, e ficou sem nenhum objeto ao final (ensaio H). **Continua aberto:** nada roda de dentro de um serviço da Railway, o espelhamento exige um cliente `aws` que nenhuma imagem do Hermes tem, o bucket só foi exercitado vazio e pequeno, não há destino externo definido para o pacote, não há cifragem no transporte e **não há agendamento em nenhum ambiente**. Ver [`backup-restore.md`](backup-restore.md#acervo-de-documentos) | Operação (agendar, definir destino e credenciais) + imagem do worker (cliente S3) | **Agravante descoberto em 24/12/2026:** PITR, backup manual e agendamento do PostgreSQL da Railway são **exclusivos de workspace Pro**, e o projeto está no plano Hobby — `pitr enable` e `pitr schedule set` falham com essa mensagem. Produção subiu, portanto, **sem capacidade nativa de backup**. Fechar isso é decisão de custo: ou assinar o Pro, ou agendar os scripts próprios com destino definido. Ver [`rpo-rto.md`](rpo-rto.md) |
| ~~B5~~ | ~~Ligação de métricas e do `/readyz` do worker~~ — **resolvido em 23/12/2026**: ligados em `cmd/api/main.go` e `cmd/worker/main.go`; `/metrics` responde 404 sem token, nunca 200. Detalhe original preservado abaixo. | Implementados e testados, fora do `main.go` (reservado). Sem isso não há `/metrics` nem saúde do worker. | Coordenador ([`monitoramento.md`](monitoramento.md#ligação)) |
| B6 | ~~Nenhum coletor de métricas nem alerta ativo~~ | **Fechado localmente em 24/12/2026, aberto para produção.** A pilha existe (`infra/monitoring/`: Prometheus 3.7.3, Alertmanager 0.28.1 e receptor de teste), coleta os dois alvos com token em arquivo de credencial, e **dois alertas reais foram provados de ponta a ponta** — `HermesWorkerFora`, com o worker encerrado de propósito, e `HermesTarefaEmDeadLetter`, que disparou sozinho ao encontrar tarefa parada que ninguém sabia que existia. As 16 regras conferidas contra a página `/metrics` real: **nenhuma referencia métrica inexistente**. **Continua aberto:** não há coletor em `staging` nem em `production` (a rede privada da Railway não é alcançável de fora), e nenhum destino humano foi exercitado — o receptor provado é webhook de teste. Ver [`monitoramento.md`](monitoramento.md) | Operação (coletor hospedado e destino real) |
| B7 | ~~`staging` e `production` sem serviços~~ | **`staging` verificado em 23/12/2026** e **`production` provisionado em 24/12/2026**, com autorização do produto: `Postgres` e `Redis` online em `sfo`, bucket `files-production` criado em `sjc`, e as variáveis não secretas e de referência definidas. **Falta:** os seis segredos, que só uma pessoa define (ver [`deploy.md`](deploy.md#primeiro-deploy-de-produção--estado-em-24122026)), e a implantação de `hermes-api` e `hermes-web` — que depende deles, porque sem segredo a API não sobe. | Humano, com os segredos |
| B8 | Integrações nunca exercitadas contra o provedor real | Só servidores de teste locais (faltam credenciais). | Humano, com credenciais de homologação |
| ~~B9~~ | ~~Vulnerabilidades de dependências Go não varridas~~ — **resolvido em 23/12/2026**: quatro vulnerabilidades alcançáveis corrigidas por atualização; `govulncheck` responde "No vulnerabilities found" e o job é verde. Detalhe original preservado abaixo. | `govulncheck` não instalado localmente; há módulos diretos desatualizados. | CI (tarefa informativa criada) + atualização de dependências |
| B10 | Versão do PostgreSQL diverge | Local e CI usam 17; a Railway usa `postgres-ssl:18`. O backup exige cliente ≥ versão do servidor. | Decidir a versão e alinhar |
| ~~B11~~ | ~~Teto global de corpo de requisição~~ — **resolvido em 23/12/2026**: `httpx.BodyLimit` aplicado no roteador, com teste de catálogo conferindo. Detalhe original preservado abaixo. | `httpx.BodyLimit` existe; falta uma linha no `main.go`. Sem ela, a maioria das rotas privadas lê o corpo inteiro antes de recusar. | Coordenador |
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

## 3.1 Decisão de produto · revisão jurídica dos documentos legais, cancelada

Registrado em 24/12/2026, a pedido do produto: **os três documentos legais não serão submetidos a
revisão jurídica.** Termos de Uso, Política de Privacidade e Política de Cookies permanecem como estão,
na condição de **minuta operacional**, e isso não é mais tratado como pendência de go-live.

Consequências, declaradas uma vez e sem alarde:

- Os três textos descrevem com fidelidade técnica o que o sistema faz — foram escritos a partir do
  código, das migrações e dos ADRs, e há teste automatizado conferindo que o catálogo de cookies do
  código e a política publicada coincidem. O que eles **não** são é parecer jurídico.
- A frase "ainda não passou por revisão jurídica", que aparece no corpo dos três, **fica**. Ela é
  verdadeira e diz ao leitor exatamente o que ele está lendo. Removê-la seria a única alteração aqui que
  pioraria a honestidade do texto.
- A coluna `counsel_reviewed_at` continua existindo e continua nula. Ela deixou de significar "pendente"
  e passou a significar "revisão não solicitada". Se o produto mudar de ideia, basta preenchê-la; não há
  nada a reimplementar.
- Alterar o texto depois **não é editar arquivo**: o corpo é selado pelo hash no banco e versão publicada
  é imutável. Mudar significa publicar versão nova, o que reabre o aceite de todos os usuários. Hoje o
  custo disso é zero, porque nenhum usuário aceitou nada ainda.

A responsabilidade pela adequação jurídica dos textos é de quem decidiu dispensar a revisão.

## 4. Antes do primeiro deploy de produção

- [ ] B1 a B5 resolvidos; B7 provisionado com segredos novos por ambiente.
- [ ] CI verde no GitHub no commit a publicar, incluindo `-race`.
- [ ] `HERMES_ENCRYPTION_KEY` de produção guardada em cofre, com cópia de recuperação, fora do banco e do backup.
- [ ] Backup automático do Postgres habilitado e **um ensaio de restauração executado contra a Railway**, com tempos registrados em `backup-restore.md`.
- [x] Rotina de backup do acervo funcionando e ensaiada **no ambiente local, no CI e contra o bucket real da Railway** (23/12/2026); falta executá-la de dentro de um serviço da Railway, pôr um cliente S3 na imagem e definir o destino externo do pacote.
- [ ] Backup do acervo agendado, com destino fora do serviço de origem e cifrado.
- [ ] RPO e RTO definidos com a Sylux e registrados. **Recomendação fundamentada pronta em
      [`rpo-rto.md`](rpo-rto.md)** (24/12/2026), com fonte para cada prática citada e alvo separado por
      classe de dado: banco transacional **RPO 15 min / RTO 4 h**; acervo de originais **zero perda
      tolerada em objeto com duas cópias, 24 h de janela máxima em cópia única / RTO 1 h para um
      documento e 24 h para o acervo inteiro**; trilha de auditoria **RPO 15 min, herdado do banco /
      RTO 8 h**. **Falta a aprovação da Sylux com a LF** — nenhuma norma prescreve valor, o alvo tem
      de ser aprovado por quem responde pelo negócio. A capacidade real hoje, medida em 24/12/2026 por
      leitura na CLI da Railway, é **RPO e RTO indefinidos nos três ambientes**: PITR desabilitado,
      nenhuma agenda de cópia de volume e nenhuma cópia existente em `development`, `staging` e
      `production`; o bucket não tem versionamento, *object lock* nem instantâneo. A lacuna item a
      item e o que depende de decisão ou de custo estão nas seções 8 e 10 de
      [`rpo-rto.md`](rpo-rto.md).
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
