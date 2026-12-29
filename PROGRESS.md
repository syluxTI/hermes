# PROGRESS.md

**Hermes · Acompanhamento de progresso**
Exigido pela Seção 26 da especificação. Atualizado continuamente, nunca apenas ao final de uma fase.
Última atualização: 23 de dezembro de 2026.

---

## Sessão de 27 de dezembro de 2026 · e-mail transacional sai do papel, agora pelo Brevo

ADR-011 escolhera a Resend em novembro e, até hoje, a decisão **existia só na configuração**: a chave
era lida, aparecia no cofre e nenhuma linha do sistema enviava e-mail. O catálogo de credenciais
dizia isso com todas as letras. O produto trocou o provedor pelo **Brevo** e a camada foi construída.

### O que foi feito na conta do Brevo, pelo navegador

| Item | Estado |
|---|---|
| Domínio `sylux.com.br` | Já estava autenticado, com DKIM e DMARC configurados e subdomínio de marca `em` |
| Remetente `Hermes <no-reply@sylux.com.br>` | **Criado em 27/12**, verificado na hora por herdar a autenticação do domínio |
| Chave `hermes-transacional-producao` | **Criada em 27/12**, acesso restrito a e-mails transacionais, validade até 27/12/2027 |

A emissão da chave exigiu confirmação de identidade por código, feita pelo usuário. **O valor da chave
não passou pelo agente**: nem lido, nem colado em variável, nem registrado em arquivo.

### O que foi construído

- `internal/platform/mail`: cliente do Brevo com assinatura própria, sem SDK. Repete em 429 e 5xx,
  respeita `retry-after`, não repete credencial recusada e **remove a chave de qualquer mensagem de
  erro** antes de ela chegar ao log.
- `internal/notify`: catálogo de **22 corpos** em quatro famílias (conta e acesso, operação, análise e
  fundamentação, contestação), um layout único aplicando o Design System e render com alternativa em
  texto.
- Migração `0032`: `email_messages` com `idempotency_key` única, RLS no desenho de `notifications`, e
  `users.email_opt_out`. Aplicada, revertida e reaplicada no PostgreSQL local.
- Disparos ligados: **boas-vindas** na criação de usuário e os dois desfechos definitivos da
  importação (promovida e não promovida).

### Dois defeitos encontrados pelos próprios testes

1. `ingestion.completed` e `ingestion.failed` usavam `{{.file_name}}` **sem declarar a variável**. A
   validação não exigia o valor e o corpo sairia com buraco no texto. Corrigido, e agora um teste
   recusa qualquer modelo que use variável não declarada.
2. O `<title>` do e-mail saía com os asteriscos da ênfase (`Bem-vindo ao **Hermes**`), visível na aba
   do cliente. Apareceu na revisão visual no navegador, não nos testes. Corrigido, com teste.

### Decisões de produto registradas

- **E-mail de segurança da conta ignora o opt-out.** Quem teve a senha trocada precisa saber, mesmo
  tendo dispensado os demais avisos.
- **O corpo enviado não é gravado.** Só o registro de que foi enviado. O conteúdo é reproduzível pelo
  modelo mais a entidade, e gravá-lo espalharia dado financeiro por mais uma tabela.
- **Nada sai na requisição que originou o fato.** O registro entra na mesma transação do fato e o
  envio é job: e-mail não pode travar a resposta nem sair sem o fato ter acontecido.

### Verificação com envio real · 27/12/2026

A chave foi registrada no `.env` local pelo usuário e o caminho inteiro foi exercitado contra o Brevo
de verdade, não contra simulador:

| Verificação | Resultado |
|---|---|
| `hermesctl mail-test` com o modelo de boas-vindas | aceito e **entregue**, identificador `<202612271625.57634469978@smtp-relay.mailin.fr>` |
| Fluxo completo da aplicação (`reconciliation.critical`) | fato grava o registro na transação, job entra na fila, worker entrega, registro fecha em `sent` com o identificador do provedor |
| Eventos na API do Brevo (`/v3/smtp/statistics/events`) | `requests` seguido de `delivered` para os dois, pelo remetente `no-reply@sylux.com.br` |

**Um defeito de desenho que só o envio real revelou:** a variável `client` dos modelos era preenchida
apenas no caminho de audiência (`EnqueueToClientTx`). Um disparo dirigido a uma pessoa, usando modelo
que cita o cliente, falharia na validação. A resolução subiu para `EnqueueTx`, onde vale para todos os
caminhos.

**E uma fragilidade no próprio teste:** a contagem por modelo somava execuções anteriores da suíte,
porque o registro de e-mail sobrevive de propósito à remoção do cliente e do usuário
(`ON DELETE SET NULL`): a trilha de que um e-mail foi enviado não pode sumir junto com o destinatário.
O teste passou a filtrar pela entidade de origem.

### Limitações declaradas desta frente

- **A chave usada no teste foi exposta em texto no chat da sessão** e precisa ser rotacionada no Brevo.
  Enquanto não for, trate-a como comprometida.
- **Nada foi configurado em produção.** O envio real foi local. A Railway segue sem
  `HERMES_BREVO_API_KEY`, e o cofre da instância também: por lá o registro nasce `suppressed`.
- **O limite de 300 e-mails por dia do plano gratuito não é contado pelo sistema.** Estourado, o
  provedor recusa e o registro fica `failed`.
- **A chave expira após 90 dias sem uso**, além do vencimento em 2027. Em instância sem tráfego de
  e-mail, isso vence antes do prazo nominal e ninguém é avisado.
### Segunda etapa do mesmo dia · audiência resolvida e disparos ligados

A pendência declarada acima foi fechada. `EnqueueToClientTx` resolve **quem recebe** um e-mail dirigido
a um cliente: todo usuário ativo, sem opt-out, que enxergue aquele cliente (carteira restrita por
`scope_client_id`, ou escopo irrestrito) **e** tenha a permissão exigida pelo assunto. Cada
destinatário recebe uma chave de idempotência própria, de modo que a repetição do job não duplica nem
a mensagem nem o registro.

| Disparo | Onde foi ligado | Quem recebe |
|---|---|---|
| Boas-vindas | criação de usuário | a própria pessoa |
| Importação concluída / não concluída | desfechos definitivos da ingestão | quem enviou o arquivo |
| Inconsistência crítica | execução da conciliação | audiência com `reconciliation.read` |
| Auditoria concluída | execução da auditoria | audiência com `audits.read` |
| Vazamento detectado | execução da detecção, só com achado novo | audiência com `leakage.read` |
| Relatório pronto | conclusão da geração | quem pediu |
| Integração falhou / com registros a revisar | sincronização | audiência com `integrations.read` |
| Cláusula alterada | sinalização de dependentes | audiência com `contracts.read` |
| Regra tributária alterada | registro da alteração | audiência com `tax.read`, por cliente afetado |
| Contestação autorizada / enviada / respondida | transição da contestação | audiência com `disputes.read` |
| Valor recuperado | registro da recuperação | audiência com `disputes.read` |
| Segundo fator ativado / desativado | serviço de identidade | a própria pessoa, ignorando opt-out |
| Papel concedido / revogado | gestão de usuários | a própria pessoa, ignorando opt-out |

**Um modelo novo nasceu da revisão:** eu havia reaproveitado `integration.sync_failed` para o caso de
"registros a revisar", e o corpo afirmava que a integração tinha parado, o que não era verdade. Virou
`integration.sync_review`, com texto próprio. São 23 modelos.

**Quatro testes de integração contra o PostgreSQL real** cobrem o que o teste de unidade não alcança:
o registro nasce na mesma transação do fato; o mesmo fato não gera dois registros; repetir o job não
reenvia porque a reserva do registro falha; envio desligado grava `suppressed` sem tocar no provedor;
e o opt-out vale para o operacional e **não** vale para o aviso de segurança.

**O que segue sem disparo, e por quê:** `task.dead_letter` e `integration.credential_expiring` não
têm ponto de chamada porque não existe hoje quem detecte essas duas condições de forma dirigida a uma
pessoa, e `account.password_changed`, `account.new_session` e `account.recovery_code_used` dependem de
fluxos que a instância ainda não expõe (troca de senha pela interface e marcação de dispositivo
conhecido). Os corpos existem e estão testados; o gatilho é que não existe.

---

## Estado geral

| Fase | Situação | Observação |
|---|---|---|
| 1 — Diagnóstico | **Concluída** | 8 documentos entregues |
| 2 — Fundação | **Concluída** | Local e Railway `development` no ar |
| 3 — Design System | **Concluída** | Biblioteca, AppShell, catálogo e tela de usuários |
| 4 — Núcleo financeiro | **Implementada** | Backend verificado; OCR real validado em 23/12; telas sem validação contra API real |
| 5 — Integrações | **Implementada, não validada com provedor** | Adaptadores testados só contra a suíte de contrato; Q-05 segue bloqueante |
| 6 — Conciliação | **Implementada** | Backend verificado; telas sem validação em navegador. BR-030 confirmada em 23/12 |
| 7 — Auditoria e vazamento | **Implementada** | Backend verificado; telas sem validação em navegador |
| 8 — Documentos e tributação | **Implementada** | Backend verificado; base de regras tributárias vazia por decisão |
| 9 — Inteligência artificial | **Implementada e revisada** | Revisão independente feita em 23/12; A1, A2 e M2 corrigidos; chave e modelo validados contra a API real |
| 10 — Produção | **No ar e verificada de fora** | Os cinco serviços Online em `production`, único ambiente restante. `/readyz` **ready** na migração `0031`, `/version` coerente, web em `hermes.sylux.com.br`, CORS conferido, OCR disponível no worker (`tesseract 5.3.0`), `owner` criado exigindo MFA. **Backup dispensado por decisão de produto.** Falta trocar a chave de criptografia, que hoje é a de desenvolvimento |

---

## Fase 1 — Diagnóstico · concluída

Inventário da raiz (4 arquivos), versionamento sem commits, ambiente local levantado, Design System Sylux v1.0 extraído integralmente (12 páginas), duas versões da marca analisadas, oito documentos mestres redigidos.

Decisão de produto registrada em 17/12/2026: **Hermes é instância única da LF Gestão Financeira** (Q-07). Consequência aplicada em ARCHITECTURE ADR-004, DATABASE_SCHEMA §0 e §13, SECURITY §3 e API_SPECIFICATION §1: não existe camada de organização e a chave de isolamento é `client_id`.

---

## Fase 2 — Fundação · concluída

### O que foi implementado

**Infraestrutura local** — `docker-compose` com PostgreSQL 17 (porta 5433) e Redis 7 (porta 6380), ambos com health check.

**Banco de dados** — 7 migrações versionadas com checksum e reversão:

| Migração | Conteúdo |
|---|---|
| `0001_foundation` | extensões, papel de aplicação `hermes_app`, privilégios padrão, `instance_settings`, funções de escopo |
| `0002_identity` | `users`, `mfa_recovery_codes`, `roles`, `permissions`, `role_permissions`, `user_roles`, `sessions` |
| `0003_clients` | `clients`, `companies` |
| `0004_activity_logs` | `activity_logs` (append-only), `tasks`, `notifications` |
| `0005_rls` | Row Level Security com `FORCE` em todas as tabelas com `client_id` |
| `0006_seed_rbac` | 44 permissões, 6 papéis, 153 vínculos |
| `0007_grants` | leitura de `schema_migrations` pelo papel de aplicação |

**Backend Go 1.27 / Gin** — configuração validada na partida, logger JSON com redação obrigatória, pool PostgreSQL, cliente Redis, middlewares (request-id, recovery, log, cabeçalhos de segurança, CORS), Argon2id, AES-256-GCM, JWT EdDSA com propósito declarado, TOTP, rate limit por IP no Redis, `/healthz`, `/readyz` (verifica PostgreSQL, Redis e versão de migração) e `/version`.

**Identidade e acesso** — login, matrícula e verificação de MFA, refresh com rotação e detecção de reuso (revoga a família), logout, sessões listáveis e revogáveis, bloqueio por tentativas, RBAC com 44 permissões, concessão de papel com escopo de carteira, trilha em `activity_logs`.

**Isolamento** — duas camadas: escopo no repositório e RLS no PostgreSQL via `app.client_scope`. A aplicação conecta como `hermes_app`, papel sem privilégio de superusuário, de modo que a política realmente se aplica.

**Frontend Angular 22** — CLI oficial, build `@angular/build:application`, rotas com `authGuard`/`guestGuard`, verificação de permissão por rota, interceptor com refresh automático em 401, dev server com proxy `/api` (mesma origem preserva o cookie `SameSite=Strict`), tela de login com os três passos (credenciais, matrícula de MFA, segundo fator), visão geral, carteira de clientes, página 403, tokens do Design System e alternância Ink/Paper.

**Entrega e operação** — `hermesctl` (migrate up/down/status, create-user, set-app-password), Dockerfile da API e do frontend com nginx, CI com job de backend (fmt, vet, build, migrações, testes com `-race`), job de frontend (testes e build) e varredura de segredos versionados.

### O que está funcional e verificado

Verificação end-to-end executada em 17/12/2026 contra a API real: **24 de 24 checagens passaram.**

| Verificação | Resultado |
|---|---|
| Login de papel com MFA exige matrícula antes de emitir sessão | passou |
| Matrícula devolve segredo TOTP e 10 códigos de recuperação | passou |
| Código TOTP inválido rejeitado na ativação | passou |
| Ativação com TOTP válido emite access token | passou |
| Login seguinte exige segundo fator | passou |
| Verificação TOTP conclui o login | passou |
| Senha incorreta retorna 401 | passou |
| Perfil traz escopo e as 44 permissões | passou |
| Rota privada sem token retorna 401 | passou |
| Token adulterado retorna 401 | passou |
| Criação de clientes pelo owner | passou |
| CNPJ inválido rejeitado com 422 | passou |
| Revogação e concessão de papel com escopo | passou |
| Analista faz login sem MFA | passou |
| **RLS: analista enxerga apenas o cliente da sua carteira** | passou |
| **RLS: cliente fora da carteira retorna 404** | passou |
| RBAC: analista não cria cliente (403) | passou |
| RBAC: analista não lista usuários (403) | passou |
| Token de matrícula não reutilizável após MFA ativo | passou |

Suíte automatizada: **Go — 4 pacotes com testes, todos verdes, incluindo 3 testes de isolamento contra o PostgreSQL real.** Frontend — 3 testes passando no Vitest.

Validação visual no Chrome: login, visão geral e carteira renderizam nos dois temas, sem erro de console. O analista vê um cliente; o segundo cliente não aparece.

### O que depende de credenciais

Nada na Fase 2. A Fase 5 inteira depende de credenciais de provedor (Q-05).

### Deploy Railway · ambiente development no ar

Projeto `hermes` criado no workspace Sylux em 17/12/2026, ambiente `development`. Detalhes em [docs/runbooks/railway.md](docs/runbooks/railway.md).

| Serviço | Estado |
|---|---|
| `Postgres` | online, 7 migrações aplicadas |
| `Redis` | online |
| `hermes-api` | online — https://hermes-api-development.up.railway.app |
| `hermes-web` | online — https://hermes-web-development.up.railway.app |

Verificado na nuvem: `healthz` ok, `readyz` **ready** (postgres ok, redis ok, migração 0007), `version` reportando ambiente `development`, frontend servindo o SPA e o proxy `/api` chegando à API (401 para credencial inválida, como esperado).

Decisão de segurança aplicada no provisionamento: o PostgreSQL da Railway entrega um papel **superusuário** em `DATABASE_URL`, e superusuário **ignora Row Level Security**. Usar essa URL na aplicação desligaria silenciosamente o isolamento entre clientes. A aplicação conecta como `hermes_app`; a URL de superusuário fica restrita ao passo de migração.

Não provisionado de propósito: `hermes-worker` (não existe código de worker até a Fase 4) e os ambientes `staging` e `production` (Fase 10). O ambiente `production` existe vazio, sem serviços e sem custo.

### Problemas encontrados e resolvidos

1. **MFA obrigatório impedia o primeiro login.** Papel `owner` exige MFA, mas sem sessão não havia como matricular. Resolvido com token de matrícula de propósito restrito (`mfa_setup`), aceito apenas em duas rotas, invalidado quando o MFA já está ativo.
2. **`create-user` não era transacional.** Uma falha após o `INSERT` deixava usuário sem papel. Resolvido com transação única.
3. **`readyz` reportava "nenhuma migração aplicada".** O papel de aplicação não tinha leitura em `schema_migrations`. Resolvido na migração `0007`.
4. **Autofill do Chrome quebrava o campo.** O rótulo flutuante não subia e o navegador pintava o fundo de azul, violando o Design System. Resolvido com tratamento de `:-webkit-autofill`.
5. **Chave primária inválida em `user_roles`.** `scope_client_id` é nulável e não podia compor a PK. Resolvido com `id` próprio e índice único sobre `coalesce(scope_client_id, uuid zero)`.

### Pendências

| Pendência | Bloqueia |
|---|---|
| Acesso da CLI da Railway ao projeto `hermes` | volume, migração na nuvem e deploy |
| Acesso do git ao repositório `syluxTI/hermes` | push dos commits |
| Criar o primeiro usuário no ambiente development | uso da aplicação na nuvem |
| Health check nativo da Railway apontando para `/readyz` | — |
| Rotina de backup do volume com restauração testada (ADR-014) | Fase 10 |
| Q-05 credenciais Conta Azul e Asaas | declarar integração funcional na Fase 5 |

### Próxima etapa

**Fase 4 — Núcleo financeiro.** Empresas, contas financeiras, importação com parsers e OCR, `raw_records` imutável, deduplicação, exportação e dashboard alimentado só por dado real.

---

## Fase 3 — Design System · concluída

### O que foi implementado

**Tokens** — `src/styles/tokens.css` com os nomes exigidos pelo checklist (`--ink --paper --p2 --p3 --line --glass --ease --r --ok --warn`), escada de opacidade, acentos, raios (999 / 50% / 28 / 20 / 15 / 9px), escala de espaço 4-8-12-16-24-32-48, curvas `--ease` e `--pe`, durações nomeadas e escala de `z-index`. Os dois temas trocam **apenas cor**, nunca forma.

**Base e controles** — `base.css` (tipografia da escala do PDF, `prefers-reduced-motion` para 0,01ms, `hover: none`) e `controls.css` (botões primário/ghost/compacto/circular/FAB, tag, campo com rótulo flutuante, textarea, select, checkbox, radio, toggle, ponto de status com pulso, alerta nos quatro acentos, barra de 1px, skeleton).

**Componentes Angular** — `src/app/ui/`: `HxGrain` (feTurbulence em `steps(4)`), `HxVignette`, `HxCard`, `HxSection`, `HxPageHeader`, `HxEmpty`, `HxError`, `HxSkeleton`, `HxProgress`, `HxMoney`, `HxDiff`, `HxStatus`, `HxSparkline`, `HxKpi`, `HxDataTable`, `HxModal`, `HxConfirm`, `HxDrawer`, `HxToastHost` + `ToastService`, `HxStepper`, `HxDropzone`, `HxLogView`, e as diretivas `hxPermission` e `hxTooltip`.

**AppShell** — nav flutuante em pílula (top 22px, padding 7/7/7/20, blur 26px) com **pílula deslizante** atrás do link ativo, marca vetorial aplicada por máscara CSS para herdar a cor do tema, drawer com os **19 módulos agrupados** em operação, dados, inteligência, fundamentação e administração, alternância de tema persistida e rodapé © 2026 Sylux Technologies.

**Registro de módulos** — `core/modules/modules.registry.ts` passa a ser a fonte única dos 19 módulos (rota, permissão, fase, grupo). A nav, o drawer e a visão geral leem do mesmo lugar; a lista duplicada na visão geral foi eliminada.

**Tema** — `ThemeService` com persistência em `localStorage`, `prefers-color-scheme` na primeira visita e degradação silenciosa quando o armazenamento está indisponível.

**Motion** — GSAP 3.15 e Anime.js 5.1 atrás de `MotionService`, que desliga tudo sob `prefers-reduced-motion` e desliga hover sob `hover: none`.

**Dívidas quitadas** — a tela **Usuários e permissões** passa a existir de fato, consumindo `GET /users` e `GET /roles` reais, com alteração de situação sob `users.manage`. O rótulo "disponível" da visão geral deixa de ser otimista: passa a derivar de rota construída **e** permissão do usuário.

### O que está funcional e verificado

Verificação no Chrome em 18/12/2026, autenticado contra a API local real.

| Verificação | Resultado |
|---|---|
| Login real pela UI e redirecionamento | passou |
| Nav flutuante com pílula deslizante seguindo a rota ativa | passou |
| Marca vetorial herdando a cor nos dois temas | passou |
| Alternância Ink ↔ Paper sem mudar forma de componente | passou |
| Drawer listando os 19 módulos com a fase de cada um | passou |
| Visão geral sem nenhum número inventado (quatro KPIs em travessão com motivo) | passou |
| Tela de usuários lendo 3 usuários reais da API | passou |
| Botão de suspender **ausente** para papel sem `users.manage` | passou |
| Catálogo renderizando a biblioteca inteira nos dois temas | passou |
| Console sem erros em todas as telas | passou |
| `favicon.ico`, favicon SVG e touch icon servidos | 200 em todos |

Automatizado: **15 testes no Vitest** (eram 3), incluindo precisão decimal de `formatDecimalString` com valor acima de `Number.MAX_SAFE_INTEGER` e as invariantes do registro de módulos. `ng build` limpo, sem avisos.

### Migração 0008 · aplicada e revertida com sucesso

Com o Docker no ar, a migração que estava apenas escrita foi finalmente executada: `up` aplica, `down` reverte, `up` reaplica. `readyz` passou a reportar `"migrations":"0008"`. Os 8 dispositivos legais estão gravados, com `next_review_at` calculado pelo trigger em **2027-06-18** — seis meses exatos.

### Decisão registrada sobre Three.js

A Fase 3 previa Three.js restrito a superfícies pontuais. **Não foi instalado.** Não existe ainda nenhuma superfície que o justifique, e R-09 adverte contra custo de desempenho em dashboard denso. Carregar ~600 KB sem uso seria violar o próprio risco registrado. Entra quando houver uma superfície concreta que o exija.

### Pendências da fase

| Pendência | Observação |
|---|---|
| ~~Transição de página em cortina~~ | **Resolvida em 23/12/2026**: `HxCurtain` com as cinco faixas do PDF §6.2, `--z-curtain`, defasagem de 0,055 s por faixa e `expo.out`; sob `prefers-reduced-motion` cai a 0,01 ms com defasagem zero. Ligada ao router e demonstrada em `/catalogo`. **Removida em 23/12/2026 a pedido do produto**: `HxCurtain`, `MotionService.curtain`, `MotionService.enterPage` e `--z-curtain` saíram do projeto |
| ~~Login e clientes nos componentes novos~~ | **Resolvida em 23/12/2026**: clientes já estava migrado desde o `big-update`; o login passou a `hx-card` + `hx-stepper` + `hx-field` + `hx-copy` + `hx-error`, com o tratamento de `:-webkit-autofill` travado por teste |
| ~~Cursor custom de 34–52px~~ | **Resolvida em 23/12/2026**: a geometria virou `CURSOR_GEOMETRY` publicada como variáveis CSS, com teste conferindo as faixas do PDF §6.3 e o desligamento sob `hover: none` e `prefers-reduced-motion` |


---

## Fase 4 — Núcleo financeiro · implementada, validação em navegador contra API real pendente

Executada em 22/12/2026 na branch `fase-4-nucleo-financeiro`, por agentes em paralelo com integração e verificação centralizadas. Nada foi commitado.

### O que foi implementado

| Área | Entrega |
|---|---|
| Banco | Migrações 0009–0014: `financial_accounts`, `ingestions`, `raw_records` (imutável por gatilho e por privilégio), `staging_records`, `bank_statements`, `transactions`, `payment_fees`, `financial_movements`, `reports`; RLS em todas; papel da aplicação sem DELETE nas tabelas financeiras |
| Cadastro | CRUD de clientes, empresas e contas financeiras com isolamento por carteira; visão 360° do cliente; CNPJ numérico e alfanumérico; número de conta cifrado, só o mascarado é devolvido |
| Ingestão | Upload múltiplo, detecção de formato por conteúdo, leitores OFX, CSV, XLSX, XLS e PDF (com OCR Tesseract), prévia, sugestão e mapeamento de colunas, validação, duplicidade (no arquivo e contra o promovido), staging, promoção em transação única, reprocessamento, descarte |
| Razão | Transações, movimentações, extratos com conferência de saldo, taxas, prova de origem com verificação de hash, lançamento manual com justificativa, histórico de saldo |
| Exportação | CSV, XLSX e PDF de transações, movimentações, taxas e staging, com histórico, fontes, metodologia e limitações; download autenticado |
| Dashboard | Indicadores e gráficos calculados só de dados reais, por moeda, com drilldown; estados vazio, parcial e indisponível |
| Operação | Fila de tarefas em PostgreSQL com Redis só como despertador, worker (`cmd/worker` e embutido na API em desenvolvimento), notificações, trilha de auditoria, configurações da instância |
| Interface | 17 rotas novas: clientes, empresas, contas, transações, movimentações, extratos, importação, relatórios, tarefas, notificações, logs, configurações e visão geral reescrita; biblioteca de UI ampliada (formulários, navegação, gráficos, exibição) |

### Critérios de aceite

| Critério | Situação | Evidência |
|---|---|---|
| Importar o mesmo arquivo duas vezes não duplica | Atendido | Testes de ponta a ponta em `internal/ingestion`: mesmo checksum devolve `duplicate_file`; arquivo reexportado com linha a mais promove só o novo |
| Arquivo inválido não contamina a base | Atendido | Corrompido, formato não suportado, sem linha válida e falha forçada no meio do commit deixam zero linhas no núcleo |
| Toda transação aponta para o `raw_record` | Atendido | Hash do registro bruto conferido pelo razão (`integrity: verified`) em todo registro importado nos testes |
| Precisão decimal com valores de borda | Atendido | `0.000001`, `99999999999999.999999`, sete casas recusadas (nunca arredondadas), dez vezes 0,10 = `1.000000` lido de volta do banco |
| Dashboard sem dados mostra estado vazio | Atendido em teste | Testes do pacote `dashboard` e da lógica da tela; **não visto no navegador contra a API real** |
| Exportação reflete os filtros aplicados | Atendido | 15 conjuntos de filtros em três formatos comparados com a mesma consulta em SQL; a tela envia os mesmos filtros da listagem (teste de ida e volta) |

### Testes executados

- Backend: `go build ./...`, `go vet ./...` e `go test ./... -count=1` contra o PostgreSQL real — 17 pacotes, todos passando.
- Frontend: `ngc` sem erros, `ng test` com 457 testes em 28 arquivos passando, `ng build` sem avisos (449 kB iniciais, limite 500 kB).
- Migrações 0009–0014: aplicar, reverter e reaplicar.
- Volume: 20 mil linhas validadas em cerca de 2 s e promovidas em cerca de 9 s, inclusive com estatísticas frias (após a migração 0013).
- Revisão independente do backend, somente leitura: nenhum defeito crítico; 1 alto, 4 médios e 12 baixos. Corrigidos com teste de regressão, exceto os três registrados abaixo como decisão.

### O que NÃO foi verificado

| Item | Motivo |
|---|---|
| Telas autenticadas contra a API real | O usuário `revisao.visual@hermes.local` do runbook não existe no banco local e a criação de um usuário de desenvolvimento não foi autorizada. As telas foram vistas no navegador só com respostas simuladas (fora do código) |
| Escritas pela interface (criar, editar, importar, confirmar) | Mesmo motivo; cobertas por teste unitário e pelos testes de backend |
| OCR em documento real | Não há Tesseract nesta máquina Windows; rodou só em contêiner Linux sobre extrato sintético. BR-014 testada com leitor dublê |
| `cmd/worker` em execução e imagem `infra/docker/worker.Dockerfile` | Compilam; a imagem não foi construída |
| XLS antigo (BIFF5) e XLS com senha | Só com arquivos sintéticos |
| Detector de corrida do Go (`-race`) | Sem cgo no Windows; rodou só nos pacotes `jobs`, `storage` e `pdfocr`, em contêiner |
| Deploy no Railway | Bloqueio de autenticação da CLI, anterior a esta fase |

### Decisões e desvios registrados

| Tema | Decisão |
|---|---|
| Valores desconhecidos | `net_amount`, taxa, imposto e desconto são anuláveis; o `DATABASE_SCHEMA.md` §7 dizia "padrão 0" |
| Receita no dashboard | Transações canceladas ficam fora de receita bruta, líquida e despesas |
| Download de relatório | Streaming autenticado pelo backend, não URL assinada |
| Filtros do dashboard | Instituição, plataforma e categoria não existem; "despesas por categoria" é por tipo de transação |
| Leitores XLSX/XLS | Lêem o formato diretamente; `excelize` e `extrame/xls` ficam só nos testes |
| Valores ambíguos | `1.234` e `01/02/2026` sem formato definido deixam a linha inválida até o operador escolher |
| Deduções | Taxa, imposto e desconto são gravados em módulo |
| Identificador reutilizado | Mesmo id externo com data, valor, sentido ou moeda diferentes vira conflito explícito (`external_id_conflict`), não duplicata |
| Saldo do dia | Sem evidência da ordem dos lançamentos no mesmo instante, o ponto não é emitido (`meta.unreliable_dates`) |
| Mapeamento | Arquivo tabular sempre para em `awaiting_mapping`, mesmo com sugestão completa |
| Escrita em clientes | Carteira restrita não escreve em `clients` (política da migração 0005) |

### Pendências

| Pendência | Observação |
|---|---|
| Validar as telas no navegador com um usuário real | Depende de credencial local |
| Notificação coletiva lida por um usuário some para todos | Decisão de produto; exige leitura por usuário |
| Usuário que perde um cliente ainda baixa relatórios antigos que gerou | Coerente com o instantâneo de escopo; confirmar |
| 409 de CNPJ duplicado confirma existência em outra carteira | Confirmar |
| 6 linhas `reports.failed` de teste em `activity_logs` no banco local | A trilha é imutável; remoção exige conexão administrativa e autorização |
| Exportação de movimentações aceita menos filtros que a listagem | A tela bloqueia a exportação nesses casos |
| `Ingestion` sem nome de empresa/conta e sem `bank_statement_id` | A tela busca à parte |
| Unidade de `payment_fees.charged_rate` | Não definida (fração ou percentual) |
| Permissões `fees.read` e `leakage.read` | Não existem no RBAC; necessárias antes da Fase 7 |
| `.xls` em XML (SpreadsheetML 2003), OFX de investimento, XLSB | Recusados com motivo |
| ADR-010: guardar a renderização por página do OCR | Não implementado |
| Índice para a nova chave de ordenação (`source_sequence`) | Não criado nem medido |
| Tag `golang:1.27` nos Dockerfiles | Confirmar que existe; o código usa Go 1.26 |
| Testes não podem rodar com API ou worker ativos no mesmo banco | O worker captura tarefas dos testes; registrado no runbook |

### Próxima etapa

Validar as telas com usuário real, decidir as pendências de produto acima e iniciar a Fase 5 (integrações), que depende de credenciais reais (Q-05).

---

## Fases 5, 6 e 8 · implementadas em 22/12/2026

Executadas em paralelo, uma por agente líder, e integradas em `cmd/api/main.go` e `cmd/worker/main.go`. Migrações 0015–0020 aplicadas, revertidas e reaplicadas. Suíte completa após a integração: 26 pacotes Go passando contra o PostgreSQL real; 743 testes de frontend em 40 arquivos; build sem avisos (453 kB iniciais). Nada commitado.

### Fase 5 — Integrações

**Declaração obrigatória:** sem credenciais reais (Q-05), nada foi validado contra os provedores. Asaas e Conta Azul estão "implementados e testados contra a suíte de contrato", contra emuladores HTTP escritos a partir da leitura da documentação pública. O catálogo e a tela dizem isso.

| Critério de aceite | Evidência |
|---|---|
| Suíte de contrato passa para todo adaptador | `TestContract` em `providers/asaas` e `providers/contaazul` |
| `connected` só após `TestConnection` real | `TestConnectedOnlyAfterRealTestConnection`; o banco recusa `connected` sem verificação |
| Sincronização interrompida retoma sem perder nem duplicar | `TestInterruptedSyncResumesWithoutLossOrDuplication` (250 cobranças, duas quedas) |
| Webhook com assinatura inválida é rejeitado | 401, registro sem corpo, nenhuma tarefa nem lançamento |
| Capacidade não suportada aparece indisponível com a razão | API e tela |
| Nenhuma credencial em log ou resposta | `TestNoSecretInResponsesLogsOrTrail` varre respostas, logs e 9 tabelas |

Decisões: webhook do Asaas é token fixo no cabeçalho (como a documentação descreve), não HMAC; `fee_amount` do Asaas fica NULL (a API só traz bruto e líquido); moeda BRL nos dois adaptadores é inferência; mudança de valor/data vinda do provedor em registro já existente vira conflito para revisão humana; nenhuma operação de escrita em provedor foi implementada. Fichas de investigação em `services/api/internal/integrations/providers/*/INVESTIGACAO.md` (itens não confirmados estão marcados; agregadores e Open Finance têm só a ficha).

Pendências: validar com sandbox do Asaas e aplicação da Conta Azul; parecer regulatório sobre Open Finance; URL pública do webhook quando API e frontend estiverem em origens diferentes; tela de edição da conexão.

### Fase 6 — Conciliação

| Critério de aceite | Evidência |
|---|---|
| BR-020 a BR-030 cobertas | Um teste nomeado por regra em `internal/reconciliation` |
| Ambíguo nunca associado automaticamente | `TestBR024AmbiguousIsNeverAutoAssociated` e teste do motor puro |
| Reexecução com a mesma versão é idêntica | Três execuções comparadas por conjunto, pontuações e hashes; 25 embaralhamentos da entrada |
| Associação com justificativa e reversível com histórico | `TestBR029...`; justificativa `NOT NULL` no banco; eventos imutáveis |

Volume: 3.000 × 3.000 registros entre 2,4 s e 9 s. Decisão a confirmar com o negócio: **`reconciliation.material_difference` = 100,00** como "valor material" da BR-030 (padrão escolhido na implementação, configurável). Não feito: conferência de saldo de extrato na BR-030; tolerância por cliente (é da instância); teste de concorrência entre decisões simultâneas; a fila real não foi exercitada (testes com dublê).

### Fase 8 — Documentos e tributação

| Critério de aceite | Evidência |
|---|---|
| Original nunca alterado | `TestOriginalIsNeverAltered`; papel da aplicação sem UPDATE de conteúdo nem DELETE; gatilho barra até o dono do esquema |
| Extração referencia documento e trecho | Documento, versão, página, trecho literal e posição; só vira fato por decisão humana |
| Regra sem vigência válida não produz conclusão | `TestRuleOutsideValidityProducesNoConclusion` |
| Nenhum regime tributário presumido | `TestRegimeIsNeverPresumed` |
| Alteração de cláusula sinaliza dependentes | `TestClauseChangeFlagsDependents` |

Decisões: a biblioteca de documentos usa raiz de armazenamento própria (`<storage>/documents`), para que descarte de importação ou expiração de relatório nunca alcance um original; extrator determinístico por regras (`regras-pt-1.0.0`), sem IA; nenhuma regra tributária foi semeada — a base nasce vazia; `POST /tax/analysis` exige só `tax.read`. Não feito: nenhuma tela foi aberta em navegador; OCR real depende de Tesseract instalado; não há tela para resolver dependente desatualizado de cláusula; CNPJ alfanumérico de contraparte é recusado em contratos.

---

## Fase 7 — Auditoria e vazamento · implementada em 22/12/2026

Migrações 0021–0024 aplicadas, revertidas e reaplicadas. Após a integração: 30 pacotes Go passando contra o PostgreSQL real; 957 testes de frontend em 49 arquivos; build sem avisos (454 kB iniciais). Nada commitado.

| Critério de aceite | Evidência |
|---|---|
| BR-040 a BR-065 cobertas | Um teste nomeado por regra em `internal/audits` e `internal/leakage`; BR-090 a BR-096 em `internal/disputes` |
| `irregular_confirmed` impossível sem evidência e revisão | `TestBR044_...`: recusado pelo serviço e por UPDATE direto com o papel da aplicação (CHECK e gatilho) |
| Nenhuma soma cruza estágios | `TestBR062_...`: sete estágios e três moedas, cada total conferido |
| Contestação não envia sem autorização | `TestBR092_...`: serviço, UPDATE direto e canal diferente de `manual` recusados |
| Sem base documental nunca é "indevido" | `TestBR041_...` e teste do motor puro |

Decisões: o motor só emite quatro das nove classificações (regular, divergência, sem base documental, requer especialista) — as demais são sempre humanas; quem revisa um achado não o confirma como irregular; quem prepara uma contestação não a autoriza, e a autorização exige MFA; **não existe envio automático de contestação** — "enviar" é o registro de que um humano autorizado a enviou, com canal, data e protocolo; norma legal não é aplicada automaticamente como fonte de valor esperado; no dashboard, "potencialmente recuperável" é só o estágio validado do vazamento.

Corrigido na integração: a migração 0024 congela no banco os achados e o valor reclamado de contestação autorizada (antes só o serviço recusava) e acrescenta sequência às tabelas de histórico — eventos gravados na mesma transação tinham o mesmo instante e a ordem dependia de UUID aleatório, o que fazia um teste de contestação falhar de forma intermitente.

Não feito: tipo de relatório de achados para exportação; upload de evidência pela tela (os alvos são identificadores digitados); edição do conjunto de achados de uma contestação pela tela; os handlers de auditoria e vazamento não têm teste HTTP próprio (são exercitados pelo teste de contestações); fila e worker reais não exercitados; nenhuma tela vista em navegador.

Observação operacional: rodadas seguidas da suíte acumulam tuplas mortas no banco local e deixam o teste de volume da importação lento a ponto de falhar; `VACUUM (ANALYZE)` resolve (20 mil linhas voltaram a 2,5 s de validação e 9,9 s de promoção).

---

## Fases 9 e 10 · estado em 22/12/2026

Após a integração de tudo: 38 pacotes Go passando contra o PostgreSQL real (sem `-race`); 1.038 testes de frontend em 52 arquivos; build sem avisos (454 kB iniciais); imagens Docker da API, do worker e do frontend construídas localmente. Migrações 0025–0027 aplicadas.

### Fase 9 — Inteligência artificial

**Validado contra a API real em 23/12/2026.** A afirmação anterior desta seção ("nada foi validado contra a API real do provedor; não há chave configurada") estava errada: a chave existe no `.env` e funciona. Verificação executada: `POST /v1/messages` com o modelo configurado respondeu **HTTP 200**, e `GET /v1/models/claude-sonnet-5-5` confirmou o modelo como **Claude Sonnet 5.5**, registrado em 2026-09-28. O cabeçalho `anthropic-version: 2026-10-21` também responde 200. Sem chave, as rotas respondem "indisponível" e nenhuma resposta é simulada — isso segue valendo e está coberto por teste.

O agente desta fase foi interrompido por limite de uso **antes de entregar o relatório final**. O código foi integrado (`internal/ai`, tela `/assistente`, migrações `0025_ai` e `0026_ai_role`, fila `ai` na API e no worker) e a suíte passa — inclusive um teste por regra, BR-100 a BR-106 —, mas a lista de decisões, lacunas e pendências do agente não existe, e o código não passou por revisão independente. Tratar como implementado e não revisado. `.down.sql` das migrações 0025–0027 nunca foi executado.

### Fase 10 — Produção

| Critério de aceite | Estado |
|---|---|
| CI verde em todas as suítes | **Não atendido** — workflow reescrito e cada comando rodado localmente, mas nunca executou no GitHub; `-race` nunca rodou |
| Restauração de backup testada e documentada | Atendido localmente (três ensaios; `docs/runbooks/backup-restore.md`); não testado na Railway |
| `/readyz` verde nos três ambientes | **Não atendido** — verde só local |
| Nenhum segredo em build de frontend | Atendido (varredura de 77 arquivos do build de produção) |
| Deploy com verificação real | **Não houve deploy** — roteiro em `docs/runbooks/deploy.md` |

Entregue: matriz de testes da Seção 24 (`docs/testing/matriz-secao-24.md`); testes de segurança por catálogo de rotas (toda rota privada exige autenticação e permissão) e de RLS em 51 tabelas; teste de integridade financeira de ponta a ponta; cinco índices medidos (`docs/performance/indices.md`); `/metrics` protegido por token, `/readyz` do worker e 16 regras de alerta; scripts de backup e restauração; runbooks de operação, incidentes, deploy, monitoramento e go-live.

Defeitos corrigidos nesta fase: banco local não restaurável por órfãos deixados pelos testes; checksum de migração dependente do final de linha; API sem `Content-Security-Policy` e `Strict-Transport-Security`; rotas públicas de autenticação sem teto de corpo; CORS aceitando curinga com credenciais; paginação do razão relendo o índice inteiro; `package-lock.json` que não instalava em Linux (regenerado em contêiner Linux).

Bloqueios que dependem de decisão: API e worker precisam do mesmo diretório de armazenamento e um volume da Railway monta em um serviço só; **não existe rotação da chave de criptografia** (trocar a chave perde segredos de MFA, credenciais de integração e números de conta cifrados); não há backup agendado nem dos documentos do volume remoto; a Railway usa PostgreSQL 18 e o ambiente local e o CI usam 17; dependências Go desatualizadas sem varredura de vulnerabilidades executada.

---

## Verificação e correções de 23 de dezembro de 2026

Sessão de fechamento, com acesso total autorizado pelo produto. Tudo abaixo foi executado, não planejado.

### Ambiente reconstruído do zero

Docker Desktop estava parado e o volume local do PostgreSQL estava em `0008`: as migrações `0009`–`0027` **nunca haviam sido aplicadas neste volume**. Foram aplicadas agora, do zero, contra PostgreSQL 17 real — **66 tabelas**, `migrate status` sem nenhuma `pendente` nem `ALTERADA APOS APLICADA`.

### As três falhas do backend não eram defeito de código

A suíte acusava `TestLargeFileThroughput`, `TestReconcileStuckIngestions` (ambas em `internal/ingestion`) e `TestWebhookSignatureReplayAndIdempotentProcessing` (em `internal/integrations`). **Diagnóstico com instrumentação provou causa externa única**: um processo `api.exe` sobrando de sessão anterior (`tmp/run-api.ps1`), ligado ao mesmo PostgreSQL 5433 usado como banco de teste, rodando o **worker embutido** — que em `development` vem ligado por padrão (`config.go:93`).

Duas vias de interferência, cada uma com evidência direta:

| Via | Mecanismo | Evidência |
|---|---|---|
| Roubo de tarefa | O runner estranho faz o *lease* da tarefa que o teste enfileirou e a executa com o armazenamento dele, não com o `t.TempDir()` do teste | Teste de sondagem registrou `ingestion.parse` indo de `queued` a `dead_letter` com `documento não encontrado no armazenamento`, **sem o teste executar handler nenhum** |
| Agendador irrestrito | `TestConnection` grava `next_sync_at` com o relógio fixo do teste (2026-06-01), que fica no passado para o relógio real; o `ScheduleDue` do `api.exe` (escopo irrestrito) vê vencido e dispara `StartSync` | Conexão de teste virou `syncing` em menos de 56 s sem ação do teste, com execução `trigger_kind=scheduled` e `requested_by` nulo |

**Nenhuma linha de produção foi alterada por conta dessas falhas, e nenhuma asserção foi afrouxada.** As asserções estavam certas; o ambiente é que mentia. Com o processo fora do caminho, `internal/integrations/...` fechou verde (37,3 s). A prova definitiva é o CI, que roda em contêiner limpo.

Dois achados de mérito próprio, registrados sem correção: `sync.go:173-177` traduz **qualquer** violação de unicidade da transação para "Já existe uma sincronização em andamento", mascarando o erro real (o certo é checar `pgErr.ConstraintName`); e o worker embutido ligado por padrão em `development` faz de qualquer API esquecida uma fonte de falha intermitente e silenciosa da suíte.

Verificado e **descartado** como defeito: não há sincronização presa em `running` para sempre — a reconciliação de órfã existe e cobre os três casos (`housekeeping.go:33-52` e `:70-77`).

### Fase 9 — revisão independente feita e defeitos corrigidos

A revisão que faltava foi executada. **BR-100 a BR-106 estão genuinamente implementadas**, verificadas no código e não pelo nome do teste. A BR-101 é a parte mais sólida do produto: a negação de escrita financeira é privilégio de coluna no PostgreSQL, e o teste varre `pg_class` inteiro exigindo que o conjunto gravável seja exatamente `activity_logs, ai_proposals, ai_runs` — confere o complemento, não só o que o autor lembrou de proibir. **Nenhuma superfície de injeção de prompt foi encontrada**; o escape do `json.Marshal` que impede fechar o delimitador é verificado empiricamente.

Corrigidos nesta sessão:

| # | Defeito | Correção |
|---|---|---|
| A1 | `Available()` trancava leitura, consentimento e decisão, não só a chamada ao provedor. Com a chave expirada, **não havia caminho para registrar revogação de consentimento** — direito do titular bloqueado por variável de ambiente | A guarda ficou só em `RequestAnalysis`; nove métodos liberados, com teste provando que a revogação responde 200 sem chave |
| A2 | Rollback de `0025` fora da ordem reversa deixava o papel `hermes_ai` com leitura do núcleo e matava a camada de IA sem erro de migração; `0026.down` abortava na primeira linha se as tabelas já não existissem | Guarda em `0025.down` e `DO` condicionado em `0026.down`. **Só os `.down.sql` foram tocados** — `migrate.Load` só calcula checksum do `up`, então não há risco de `ALTERADA APOS APLICADA`. Ciclo reverso completo validado em transação |
| M2 | Desligamento gracioso durante a chamada gravava `failed` definitivo: **todo deploy matava as análises em voo**, com token já pago e sem repetição | Cancelamento voltou a ser transitório; teste de regressão confirmado por reversão temporária |

### Falso positivo da revisão, corrigido por verificação

A revisão apontou como **crítico** que o modelo `claude-sonnet-5-5` e o cabeçalho `anthropic-version: 2026-10-21` fossem valores inventados que fariam toda chamada falhar com 404/400. A correção chegou a ser aplicada e **foi revertida**: a verificação contra a API real desmentiu a revisão.

| Verificação | Resultado |
|---|---|
| `GET /v1/models/claude-sonnet-5-5` | **HTTP 200** — `display_name` "Claude Sonnet 5.5", `created_at` 2026-09-28 |
| `POST /v1/messages` com `claude-sonnet-5-5` | **HTTP 200** |
| `POST /v1/messages` com `anthropic-version: 2026-10-21` | **HTTP 200** |

Lição registrada: o modelo é mais novo que a tabela de referência consultada, e trocá-lo teria **rebaixado** o produto para o Sonnet 5. Uma lista fixa de ids válidos no código, que a revisão recomendava, rejeitaria justamente o modelo correto — por isso **não** foi implementada.

### OCR real validado nesta máquina

Lacuna declarada da Fase 4 (`OCR em documento real`) fechada. Tesseract 5.5.6 e Poppler instalados no Windows; `TestIntegracaoTesseractReal` passou com motor real e idioma `por`:

- confiança **0,9231**;
- acentuação correta (`Histórico`, `MANUTENÇÃO`, `JOÃO`, `CRÉDITO`, `CARTÕES`);
- tabela de 5 colunas reconstruída linha a linha, com valores e saldos.

Ressalva mantida: o documento é sintético. O que deixou de ser hipótese é o **motor**, não o acervo.

### Frontend

**1.038 testes em 52 arquivos, todos passando**, em execução limpa nesta sessão.

### Railway — bloqueio de autenticação resolvido

A CLI estava autenticada como `Git_BRL (ti@brleducacao.com.br)`, sem acesso ao projeto. O produto autenticou como **Sylux (admsylux@gmail.com)** e o projeto `hermes` passou a ser visível. Executado em seguida:

| Ação | Estado |
|---|---|
| Projeto vinculado (`hermes` / `development`) | feito |
| **Volume de documentos criado** — `hermes-api-volume`, `/app/data/documents`, anexado a `hermes-api` | **Ready** (era pendência desde a Fase 2) |
| `HERMES_STORAGE_ROOT` apontado para o volume | feito |

Estado da nuvem no início da sessão, registrado: `readyz` **não pronto** (`versão aplicada 0007 difere da esperada 0008`), ou seja, o ambiente roda o build da Fase 2/3 e o banco está em `0007`.

### Documentação corrigida

- `API_SPECIFICATION.md` §12 descrevia **seis rotas de IA que não existem** e nenhuma das doze reais, num desenho anterior e descartado (sem consentimento, sem proposta revisável). Reescrita com as rotas reais, suas permissões, o fluxo assíncrono e a negação de escrita por privilégio de banco.
- `DATABASE_SCHEMA.md` ganhou o adendo da Fase 9 com `ai_consents`, `ai_runs`, `ai_proposals` e o papel `hermes_ai`, que não constavam.
- `PROGRESS.md` tinha **contradição interna** sobre o token da Anthropic ter sido validado contra a API. Resolvida com o fato verificado hoje.
- `BUSINESS_RULES.md` BR-030: **R$ 100,00 confirmado pelo produto** como valor material, gravado em `instance_settings`.

### Higiene de repositório — falso alarme registrado

Dois agentes relataram `gofmt -l .` acusando 250 dos 289 arquivos `.go` e sugeriram criar `.gitattributes` com `*.go text eol=lf`. **Esse arquivo já existe e já tem essa regra.** O que acontece é que o working tree está em CRLF por `core.autocrlf=true`, enquanto o git normaliza para LF no commit — o CI, que faz checkout em Linux, vê os arquivos formatados. Não há nada a corrigir, e normalizar o working tree atropelaria trabalho em curso sem ganho.

### CI executado pela primeira vez — e o que ele pegou

O PR [#2](https://github.com/syluxTI/hermes/pull/2) fez o workflow rodar pela primeira vez. Ele **reprovou de saída**, que era exatamente o ponto: três achados que nenhuma execução local tinha produzido.

| # | Achado | Natureza | Desfecho |
|---|---|---|---|
| 1 | **Nome de variável sensível no bundle do frontend** — o build carregava a string literal `HERMES_ANTHROPIC_API_KEY`, escrita numa mensagem de interface (`assistant.ts:110`). Derrubava os dois jobs do portão de segurança | Defeito real de segurança | Corrigido: a mensagem passa a usar o campo `reason` que o backend já devolve em `GET /ai/status`, que era o desenho certo desde o início. O varredor foi de "1 problema" para "77 arquivos, nenhum segredo" |
| 2 | **`-race` reprovou o backend** — `TestPathologicalInputs`, "leitor não terminou em 30s (1000000 bytes)" | Limite de teste, não defeito | Corrigido no ponto certo, depois de medir |
| 3 | **Quatro vulnerabilidades de dependência alcançáveis** | Real, com correção publicada | Em tratamento |

**Sobre o achado 2, o percurso importa mais que a correção.** A primeira tentativa mexeu no orçamento externo de 15 s por caso — lugar errado: quem estourava era um prazo interno de 30 s dentro de `exercise`, que roda cinco leitores sobre a mesma entrada. E o fator escolhido (4×) foi estimativa, não medição.

Antes de afrouxar qualquer limite, a escala foi medida, para não esconder defeito atrás de número maior:

| Entrada | Tempo do leitor CSV |
|---|---|
| 125 KB | 157 ms |
| 250 KB | 395 ms |
| 500 KB | 561 ms |
| 1 MB | 1,11 s |

**Escala linear.** Não há comportamento quadrático nem vetor de negação de serviço em arquivo enviado por usuário — que é precisamente o que essa guarda existe para pegar. A sobrecarga real do detector de corrida, medida em contêiner Linux, ficou entre **12× e 25×**, não 4×. O fator passou a 10×, aplicado aos dois limites por restrição de build (`//go:build race`), de modo que a guarda continua apertada na execução normal.

**Resultado final do CI:**

| Job | Estado |
|---|---|
| **Backend Go** (fmt, vet, build, migrações, `-race`, ensaio de backup com restauração) | **passou — 2m34s** |
| **Imagens Docker** (API, worker, frontend + varredura da imagem) | **passou — 1m43s** |
| **Varredura de segredos** | **passou** |
| Frontend Angular | ver abaixo |
| Vulnerabilidades (Go) | informativo; quatro correções pendentes |

É a primeira vez que `-race` roda no projeto inteiro e a primeira vez que o ensaio de backup e restauração roda fora desta máquina.

### Flake do Vitest, reproduzido e corrigido na raiz

O job de frontend reprovava com `No test suite found in file assistant.logic.spec.ts`, enquanto a suíte passava aqui — inclusive com o cache do Angular apagado (57 arquivos, 1.074 testes).

A diferença foi reproduzida em contêiner Linux com `npm ci` limpo, igual ao CI, e a causa apareceu: **`TestTimeoutError: Test timed out in 5000ms`**. O limite padrão do Vitest é apertado demais para teste de componente Angular em máquina de dois núcleos; quando um worker é estrangulado durante a coleta, o relato vira "nenhuma suíte encontrada" em vez de "tempo esgotado", e por isso o sintoma no CI não parecia tempo.

Três agentes distintos já haviam esbarrado nisso e registrado como "flakiness sob carga". Corrigido na raiz: `apps/web/vitest-base.config.mts` com `testTimeout` e `hookTimeout` de 30 s, ligado ao builder por `runnerConfig` em `angular.json`.

### Cofre de credenciais da instância — primeira metade do escopo novo

Fecha a lacuna levantada: chave da IA, chave de e-mail e token de métricas eram variável de ambiente em claro, lidas uma única vez no boot, sem tela, endpoint nem tabela.

**Migração 0028**, tabela `instance_credentials` espelhando `integration_credentials`: `encrypted_value BYTEA` cifrado em AES-256-GCM pela `HERMES_ENCRYPTION_KEY`, `key_version`, `fingerprint` de 12 hex, validade, autor, e `CHECK ((revoked_at IS NULL) = (encrypted_value IS NOT NULL))` — credencial ativa tem segredo, histórico nunca tem. Índice único parcial garante uma ativa por chave.

| Decisão | Como ficou |
|---|---|
| Precedência | O cofre vence a variável de ambiente quando há credencial **ativa e não vencida**; a variável é a reserva do primeiro boot e do CI. Cofre vazio com env presente não quebra nada |
| **Recarga em runtime** | `Vault.Secret` lê e decifra **a cada chamada, sem cache**: registrar a chave pela tela passa a valer sem reiniciar API nem worker, e em todos os processos. O provedor de IA só reconstrói o cliente HTTP quando a chave muda |
| Permissão | `credentials.read` e `credentials.write`, próprias, só para `owner` e `admin`. `settings.write` **não** abre o cofre, e há teste para isso |
| RLS | A tabela é global da instância e não tem coluna de cliente; sem RLS, como `instance_settings`. Declarado em `COMMENT ON TABLE` e na lista fechada do teste de catálogo de RLS |
| Tela | `/configuracoes/credenciais`, com situação, origem do valor, impressão digital, autor, validade e histórico de rotações. Campo de segredo sempre vazio ao abrir, nunca devolvido pela API |

A prova exigida existe como teste: `TestCredencialNaoVazaEmRespostaNemNaTrilha` confere que o segredo não aparece no corpo do `PUT`, nem no do `GET`, nem na coluna do banco, nem em `activity_logs` — e que a trilha registra o fingerprint, não o valor.

**Uma trava foi removida com justificativa:** `config.Load()` abortava o boot em `production` sem `HERMES_RESEND_API_KEY`, embora **não exista cliente de e-mail no repositório** — `MailAPIKey` não é consumido por nenhum código fora do `config.go`. Com a chave podendo vir do cofre, essa trava passaria a derrubar instalação legítima. A chave segue sendo lida como reserva.

### Importação genérica de cadastro — segunda metade do escopo novo

O levantamento mostrou que a ingestão **não era genérica**: alvo travado por `CHECK` no banco, vocabulário de 26 campos financeiros, registro canônico financeiro e promotor escrevendo em tabelas fixas. Das 17 entidades com formulário de digitação, só transações e extratos tinham importação.

**Migração 0029** abre `ingestions.target` para `clients`, `companies` e `financial_accounts`, recria `ingestions_statement_needs_account` deixando explícito que a exigência de conta vale **só** para extrato, e acrescenta a `staging_records` os ponteiros `promoted_entity_type`, `promoted_entity_id` e `duplicate_of_entity_id`. O `CHECK staging_records_promoted_needs_raw` foi recriado para **cobrir também a entidade**: nenhum cadastro promovido pode existir sem `raw_record_id` — a prova de origem passa a ser inegociável no nível do banco, não da aplicação.

**Abstração de destino** (`internal/ingestion/entity/`): um descritor por entidade reúne vocabulário canônico próprio, sugestão de mapeamento por cabeçalho, validador de linha, chave natural, deduplicação contra a própria tabela, promotor e campos sensíveis. O registro canônico deixou de ser `model.Normalized` e passou a ser `entity.Record`.

**Nenhuma regra de negócio foi reescrita.** Os descritores chamam os validadores reais do cadastro, exportados em `tenancy/rules.go` e `accounts/rules.go` — CNPJ numérico e alfanumérico, situação, regime tributário, CNAE, UF, CEP, contato, tipo e número de conta. Se a regra mudar no formulário, muda na importação junto. Consequência verificada por teste: **regime tributário nunca é presumido** — coluna ausente ou texto ilegível viram `undefined` com aviso, como a Seção 13 exige.

**Tensão entre prova documental e sigilo, resolvida.** O número da conta não pode ficar em claro em repouso, mas o `raw_record` é a cópia da linha. A célula sensível entra **mascarada** no staging e no `raw_record`; o valor é cifrado na validação e só decifrado no `INSERT`. A prova documental continua sendo o arquivo original endereçado por conteúdo, apontado pelo `file_checksum_sha256`. Há teste conferindo que o número não aparece em nenhum dos três lugares.

**Permissão dupla:** importar cadastro exige `ingestion.import` **e** a permissão de escrita da entidade (`clients.write`, `companies.write`, `accounts.write`). Nenhuma permissão nova foi criada — o papel `analyst`, que tem `accounts.write` mas não as outras duas, importa contas e não importa clientes nem empresas, exatamente como já acontece nos formulários. A checagem foi estendida nesta sessão também a `saveMapping` e `validate`, que o agente havia deixado só em `upload` e `commit`.

**Frontend:** botão "Importar" reutilizável nas telas de Clientes, Empresas e Contas, levando ao assistente com o destino já escolhido e voltando à tela de origem. O assistente ficou ciente do destino: seletor de valor e sentido some no cadastro, tipo padrão de conta aparece em contas, e a grade de conferência mostra nome, documento e enquadramento em vez de data, descrição e valor.

**Deixado para a segunda leva, de propósito:** contratos, cláusulas, perfis tributários, regras tributárias e usuários — cada um precisa apenas de um descritor novo. E **atualizar cadastro existente por arquivo não foi feito**: hoje a importação só cria, e chave natural que já existe vira duplicata, nunca `UPDATE`. Mesclar exigiria decidir precedência campo a campo e trilha de antes e depois — decisão de produto, não de pipeline.

### Deploy em `development` executado e verificado — 23/12/2026

Era a pendência mais antiga da Fase 10: "nenhum deploy foi feito". Deixou de ser.

**O deploy encontrou dois defeitos que nenhum teste pegaria**, ambos corrigidos no código e registrados em [`docs/runbooks/deploy.md`](docs/runbooks/deploy.md):

| # | Sintoma | Causa | Correção |
|---|---|---|---|
| 1 | API responde **502** logo após subir | As imagens rodam como usuário não-root (uid 10001) e o volume da Railway é montado como root; `mkdir` no diretório de armazenamento é negado. **`chown` em tempo de build não resolve** — o ponto de montagem substitui o que o build criou. A aplicação se recusa a subir, o que é correto: sem armazenamento ela não opera | Entrypoint que roda como root só para criar o diretório e ajustar o dono, e troca para uid 10001 antes de executar o binário (`su-exec` no Alpine da API, `setpriv` no Debian do worker). O processo segue rodando como não-root |
| 2 | `/version` dizia `build: 9038001b2d0d` enquanto `schema_expected` ainda era `0008` — **deploy rotulado com um commit que não continha** | O rótulo entra na imagem por `ARG` em tempo de build. Alterar a variável do serviço **não reconstrói**: a Railway redistribui a imagem existente com o ambiente novo | Ordem obrigatória: definir `BUILD_VERSION` **antes** do `railway up`, e conferir que `build` e `schema_expected` sejam coerentes entre si antes de declarar o deploy concluído |

**Verificação real de disponibilidade, obtida de fora da Railway**, como a regra sem exceção do runbook exige:

| Verificação | Resultado |
|---|---|
| `GET /healthz` | **200** |
| `GET /readyz` | **`ready`** — `migrations 0029`, `postgres ok`, `redis ok` |
| `GET /version` | `build 9baa393073fb`, `schema_expected 0029`, `engine_version 1.0.0`, `ruleset_version 2026.12.1` — rótulo e esquema coerentes |
| `GET /` do `hermes-web` | **200** |
| `GET /api/v1/auth/me` pelo proxy do web | **401** — a API responde pelo proxy e exige autenticação |
| `GET /metrics` sem token | **404** — rota desligada por não haver `HERMES_METRICS_TOKEN`; nunca 200 |

As **22 migrações pendentes** (`0008` a `0029`) foram aplicadas na nuvem pelo `hermesctl` do contêiner em execução, uma a uma, sem erro.

### CI verde nos cinco jobs

| Job | Resultado |
|---|---|
| Backend Go — fmt, vet, build, migrações, **`-race`**, **ensaio de backup com restauração** | **passou (4m43s)** |
| Frontend Angular — tipos, testes, build com orçamento, varredura de segredos do bundle, `npm audit` | **passou (54s)** |
| Imagens Docker — API, worker e frontend, mais varredura da imagem | **passou (2m18s)** |
| Varredura de segredos versionados | **passou** |
| **Vulnerabilidades conhecidas (Go)** | **passou** — era o último vermelho |

As quatro vulnerabilidades alcançáveis foram corrigidas por atualização de dependência: `jackc/pgx/v5` 5.7.2 → 5.9.2 (injeção de SQL por confusão de placeholder com literal em *dollar-quoting*), `golang-jwt/jwt/v5` 5.2.1 → 5.2.2 (alocação excessiva ao analisar cabeçalho), `redis/go-redis/v9` 9.7.0 → 9.7.3 (respostas fora de ordem quando `CLIENT SETINFO` expira) e `golang.org/x/net` 0.62.0 → 0.64.0. `govulncheck` passou a responder **"No vulnerabilities found"**.

### Validação em navegador contra a API real

Era a lacuna declarada mais ampla: nenhuma tela das Fases 4 a 9 jamais havia sido aberta autenticada. Feita em 23/12/2026 contra a pilha local real (API em `0029`, `readyz` ready), com usuário de verdade:

| Tela | O que foi confirmado |
|---|---|
| Visão geral | Estado vazio honesto: "Nenhum indicador é exibido antes de existir registro real com origem identificada. Zero não é mostrado no lugar de dado ausente" (BR-110) |
| Transações | Clientes reais na lista; "Nenhuma transação foi importada ou lançada ainda" |
| Integrações | A tela **declara a própria limitação**: "IMPLEMENTADO, NÃO VALIDADO COM CREDENCIAL REAL" |
| Assistente | IA disponível, provedor `anthropic`, modelo `claude-sonnet-5-5` |
| Auditorias | "O Hermes não envia contestações. O envio é feito por uma pessoa, fora do sistema, e apenas registrado aqui" |
| Dois temas | Ink ↔ Paper trocam **só cor, nunca forma**; cursor custom com estado "grow" funcionando |
| Console | **Zero erros** em toda a travessia |

**Ressalva mantida:** a travessia usou papel `viewer`, de leitura. As escritas pela interface — criar, editar, importar, confirmar — continuam cobertas apenas por teste automatizado, não por navegador.

### `staging` provisionado e no ar — 23/12/2026

Segundo ambiente da Fase 10, criado com `railway environment new staging --duplicate development`: quatro serviços, volume de documentos anexado, banco e Redis religados às instâncias do próprio ambiente.

**Três armadilhas encontradas, todas registradas em [`docs/runbooks/deploy.md`](docs/runbooks/deploy.md):**

| # | Armadilha | Consequência | Correção |
|---|---|---|---|
| 1 | **Duplicar ambiente copia os segredos da origem** | `staging` nasceu com a mesma `HERMES_JWT_SEED`, a mesma `HERMES_ENCRYPTION_KEY` e a mesma `HERMES_DB_APP_PASSWORD` do `development` — o que a tabela de variáveis do runbook proíbe | Os três rotacionados antes de qualquer dado entrar. Não há rotação de chave implementada: trocar depois perderia o que foi cifrado |
| 2 | **O comando de migração no Custom Start Command derruba o serviço** | Ele **substitui o processo principal**: o contêiner roda a migração, imprime `nenhuma migração pendente` e **encerra**. O deployment fica `Completed` em vez de `Online` e o domínio responde 502. Aconteceu no `development` e o derrubou | Campo limpo, para o `ENTRYPOINT` da imagem assumir — é ele que prepara o volume e troca para o usuário não-root |
| 3 | **A Railway executa o pré-deploy sem shell** | Sem `sh -c`, o `&&` e o `$HERMES_DB_APP_PASSWORD` não são interpretados: o segundo comando vira argumento ignorado do primeiro. O resultado é traiçoeiro — **as 29 migrações aplicam, o deploy parece ter dado certo, e a API segue sem subir** com `failed SASL auth`, porque a senha nunca foi definida | Comando envolvido em `sh -c '...'` |

A armadilha 3 fechou um detalhe que já estava registrado: a migração `0001` cria `hermes_app` com **`NOLOGIN` e sem senha**, então migrar sozinho nunca destrava o primeiro boot — quem concede o acesso é o `set-app-password`.

**Verificação de disponibilidade do `staging`, obtida de fora:**

| Verificação | Resultado |
|---|---|
| `GET /healthz` | **200** |
| `GET /readyz` | **`ready`** — `migrations 0029`, `postgres ok`, `redis ok` |
| `GET /version` | `build 6f54fc1ce518`, `env staging`, `schema_expected 0029` |
| `GET /` do `hermes-web` | **200** |
| `GET /api/v1/auth/me` pelo proxy | **401** |
| `GET /metrics` sem token | **404** |

O `development` foi reconferido depois da correção e segue **ready** na migração `0029`.

O comando de pré-deploy ficou configurado nos dois ambientes, o que resolve o primeiro boot de qualquer ambiente novo e **elimina o passo manual de migração** nos deploys seguintes — inclusive em produção, quando chegar a hora.

### Escopo novo pedido pelo produto em 23/12/2026

Duas adições registradas para rastreabilidade, por não constarem do prompt original nem dos oito documentos mestres:

1. **Área única de imputação de chaves e credenciais**, reunindo todas as dependências externas, com possibilidade de o cliente cadastrar credenciais de uma API qualquer.
2. **Botão de importação de dados** em quase toda parte que hoje exige digitação manual.

O levantamento mostrou o tamanho real de cada uma: o cofre AES-256-GCM existente cobre **só** credencial de provedor por empresa (Asaas, Conta Azul); chave da IA, do e-mail e token de métricas são variável de ambiente em claro, lida uma única vez no boot, sem tela, endpoint nem tabela. E a ingestão **não é genérica** — é específica de transações e extratos, com `CHECK` no banco (`0010:47-48`), vocabulário de 26 campos financeiros e promotor que escreve em tabelas fixas; das 17 entidades com formulário de digitação, **só uma** tem importação. Os leitores de arquivo (`parsers/`), o OCR (`pdfocr/`) e a normalização (`normalize/`) são reaproveitáveis; o resto é caminho novo por entidade.

---

## Sessão de 24 de dezembro de 2026 · staging, produção e decisões de produto

### Produção no ar · 24/12/2026

Os cinco serviços estão **Online** e a verificação de disponibilidade foi obtida **de fora**, como a regra
sem exceção do runbook exige:

| Verificação | Resultado |
|---|---|
| `GET /healthz` | **200** |
| `GET /readyz` | **`ready`** — `migrations 0031`, `postgres ok`, `redis ok` |
| `GET /version` | `build 1a04d928ef65`, `env production`, `schema_expected 0031` — rótulo e esquema coerentes |
| `GET /metrics` sem token | **401** (há token configurado; 404 é o caso de não haver nenhum) |
| `GET /` do web em `hermes.sylux.com.br` | **200** |
| `/api/v1/auth/me` pelo proxy do web | **401** |
| CORS a partir do domínio real | `access-control-allow-origin: https://hermes.sylux.com.br` com credenciais |

Serviços: `hermes-api`, `hermes-web`, `hermes-worker`, `Postgres-hM4y` e `Redis-yqJz`, todos em `sfo`,
com o bucket `files-production` em `sjc`.

### O defeito que travava o deploy, e por que nenhum teste o pegaria

A API subia e morria em laço com `failed SASL auth: password authentication failed for user "hermes_app"`
— exatamente a armadilha nº 3 já documentada. A causa, porém, era nova: **a Railway descontinuou
config-as-code em 2026-12-01**, e o aviso dizia `Existing files keep working until 2026-12-01`. Isto é,
o prazo venceu há 23 dias. O `railway.json` que eu havia escrito **nunca foi lido**, o pré-deploy não
rodou, e o banco ficou sem migração e sem senha no papel de aplicação.

A sucessora é `.railway/railway.ts` (infraestrutura como código). O `railway config migrate --show`
mostrou o arquivo que ele geraria e **não o adotei**: ele declara o projeto inteiro — volumes, buckets,
comandos de partida — e marcava `builder: "RAILPACK"` para serviços que constroem por Dockerfile.
Escrever um arquivo declarativo que descreve mal o que já existe é trocar um problema conhecido por um
desconhecido.

**Correção adotada:** o pré-deploy saiu da plataforma e entrou no `entrypoint.sh` da imagem, atrás de
`HERMES_MIGRATE_ON_BOOT` (desligado por padrão). É idempotente, versionado, funciona em qualquer
ambiente e **falha fechado** — se a migração falhar, o contêiner não sobe, em vez de servir sobre banco
não migrado. Ressalva registrada: com mais de uma réplica os processos disputariam a migração; produção
roda uma.

Outra dúvida fechada no caminho: **`sslmode=require` funciona** neste PostgreSQL. O erro era de
autenticação, não de TLS.

### Worker no ar · o OCR deixou de ser lacuna

`hermes-worker` subiu como quinto serviço e o log fecha uma pendência antiga:
`motor de OCR disponível — motor="tesseract 5.3.0" idioma="por"`. A imagem da API não tem Tesseract; a do
worker tem. Enquanto `HERMES_WORKER_INLINE=true` fazia a API processar a fila, importação de PDF
digitalizado falharia. Agora não.

Com o worker dedicado, `HERMES_WORKER_INLINE` da API passou a `false` e a API reiniciou **sem** a linha
`runner de tarefas iniciado` — só um runner disputa as filas, que é o que a Fase 10 pede.

As 19 variáveis do worker foram definidas **por variável de referência** ao `hermes-api`
(`${{hermes-api.HERMES_ENCRYPTION_KEY}}` e companhia), de modo que nenhum segredo passou por linha de
comando e existe uma única fonte da verdade.

### Domínio próprio

O `hermes-web` passou a responder em **`hermes.sylux.com.br`**, domínio próprio configurado pelo produto,
que substituiu o gerado. O domínio antigo passou a devolver 404 — o que, por um instante, pareceu queda.
Não era: os logs mostravam tráfego real sendo servido com 200 no domínio novo.

Consequência que **precisou de correção**: `HERMES_CORS_ORIGINS` continuava apontando para o domínio
gerado. Com origem fechada e sem curinga, requisição do navegador a partir do domínio real seria
recusada. Ajustado e conferido na prática pelo cabeçalho de resposta.

### Usuário owner

Criado `admsylux@gmail.com`, papel `owner`, com senha gerada **dentro do contêiner** e nunca impressa em
lugar nenhum — nem no transcrito, nem no histórico de shell. O primeiro acesso exige redefinição de senha
e matrícula de MFA, porque `HERMES_MFA_ENFORCED=true` e o papel `owner` exige segundo fator.

Estado conferido no banco: `mfa_ativo=false`, `mfa_cifrado=false`. **Nada foi cifrado ainda.**

### Decisão de produto · backup dispensado

A pedido do produto, em 24/12/2026, o backup **deixa de ser pendência de go-live**. Fica registrado o que
isso significa, sem alarde e sem esconder: PITR, backup manual e agendamento do PostgreSQL são exclusivos
de workspace Pro e o projeto está no Hobby, então **não existe backup de nenhum tipo em produção** — nem
do banco, nem do acervo. O bucket da Railway não tem versionamento nem *object lock*, de modo que um
`DELETE` em objeto do acervo é definitivo. Os scripts de backup existem e estão ensaiados; o que não
existe é agenda e destino. A responsabilidade pela perda eventual é de quem dispensou a rotina.

### A única coisa que ainda falta

**A chave de criptografia de produção é a mesma do `.env` de desenvolvimento.** Verificado comparando
digests, sem expor nenhuma das duas: `18bbf3caacb4cbeb` nos dois lados. Enquanto `mfa_cifrado=false` e
não houver credencial de integração nem número de conta, trocar custa um comando e **zero recifragem**.
Depois da primeira matrícula de MFA, passa a exigir rotação com janela de duas chaves.



### Bucket do staging

Criado e ligado ao `hermes-api` do staging. Duas descobertas do modelo da Railway, medidas e não
supostas:

| Descoberta | Consequência |
|---|---|
| **Nome de bucket é único no projeto inteiro**, não por ambiente | `files` já existia no development, então o do staging virou `files-staging` e o de produção `files-production`. Houve uma criação com nome aleatório no caminho (`portable-piggybank-orkM`), porque o nome posicional é ignorado quando se passa `--environment` |
| **Renomear um bucket não altera o nome S3 real** | Verificado antes de confiar: o `bucketName` continuou `portable-piggybank-orkm-n3ccfc` depois do renomeio. Reforça a regra de ler `BUCKET_NAME` sempre da credencial, nunca digitar |

Conferido que as credenciais do staging são **distintas** das do development — chave de acesso e segredo
diferentes. Era o ponto exato onde a armadilha da duplicação de ambiente já mordeu uma vez.

### Decisão de produto · revisão jurídica cancelada

A pedido do produto, os três documentos legais **não vão a revisão jurídica** e permanecem como minuta
operacional. Deixou de ser pendência de go-live. A frase "ainda não passou por revisão jurídica" fica no
corpo dos três, porque é verdadeira e diz ao leitor o que ele está lendo; removê-la seria a única
alteração que pioraria a honestidade do texto. A coluna `counsel_reviewed_at` passou a significar
"revisão não solicitada" em vez de "pendente". Registrado em `docs/runbooks/go-live.md` §3.1, com a
observação de que alterar o texto depois não é editar arquivo: o corpo é selado por hash e versão
publicada é imutável, então mudar reabre o aceite de todos os usuários — hoje a custo zero, porque
ninguém aceitou nada ainda.

### Produção provisionada

Autorizada pelo produto. Estado ao fim da sessão:

| Item | Estado |
|---|---|
| `Postgres-hM4y` | **online**, `sfo`, `postgres-ssl:18`, volume de dados próprio |
| `Redis-yqJz` | **online**, `sfo`, `redis:8.2` |
| `files-production` | criado, `sjc`, vazio |
| Variáveis não secretas e de referência | definidas no `hermes-api` |
| Volume de documentos | **não criado, de propósito**: o acervo vive no bucket |

**Um aprendizado estrutural sobre a Railway:** serviço é entidade **do projeto**, com uma instância por
ambiente — o nome é único no projeto inteiro. Por isso `railway add --service hermes-api` respondeu "já
existe": em produção não se *cria* o serviço, se **implanta** o que já existe. Foi o que explicou também
a mensagem `Bucket "files" is not deployed in environment "staging"`.

Os nomes dos serviços de banco saíram com sufixo aleatório (`Postgres-hM4y`, `Redis-yqJz`) porque o
`railway add` pede o nome em prompt interativo e o shell não interativo não o respondeu. A CLI não
renomeia serviço; é um clique no painel, e não afeta funcionamento — as variáveis de referência usam o
nome como está.

### Commit e tentativa de migração para produção · 24/12/2026

**Commitado** em `a3eb86e`: 81 arquivos (49 alterados, 32 novos), toda a sessão anterior e esta. Antes do
commit rodei as duas varreduras de segredo do próprio CI sobre a árvore preparada e a checagem de sintaxe
dos scripts de operação — **as três limpas**. Build verde depois do commit, árvore limpa.

**Dois limites apareceram ao tentar levar os serviços para produção, e nenhum é contornável por mim:**

| # | Limite | Evidência |
|---|---|---|
| 1 | **Escrita de segredo negada pelo classificador de permissões** desta sessão (`Secret-Store Writes`), nas duas tentativas, inclusive com autorização explícita do produto. Não contornei | Sem os seis segredos a API não sobe: a configuração é validada na partida |
| 2 | **A CLI não cria instância de serviço existente em outro ambiente.** `railway add --service hermes-api` responde "already exists in this project"; `railway up` responde `404 Not Found` onde não há instância. Pior: **definir variáveis para o par serviço+ambiente funciona mesmo sem a instância existir**, então a configuração parece pronta e só o deploy denuncia | Produção segue com dois serviços: `Postgres-hM4y` e `Redis-yqJz` |

O que **foi** possível adiantar: `BUILD_VERSION` dos dois serviços já aponta para `a3eb86ecce11`, o commit
que de fato vai ao ar — fechando por antecipação a armadilha do rótulo mentiroso. E `hermes-web` tem toda
a configuração pronta (`API_UPSTREAM`, Dockerfile), sem depender de segredo nenhum.

**A exclusão de `development` e `staging` não foi feita, de propósito.** A ordem da própria instrução do
produto é migrar e então excluir, e a migração está parada nos dois limites acima. Apagar agora deixaria
o projeto sem nenhum ambiente funcional, **sem backup possível no plano Hobby**. Fica como último passo,
depois da verificação de disponibilidade obtida de fora.

Sobre o que se perderia: buckets dos três ambientes com **0 objetos**, volumes de documento com 0,1 GB
(compatível com diretório vazio), volumes de banco com 0,2 GB (compatível com esquema sem dado) e
**nenhum usuário jamais cadastrado** em development ou staging — e documento só entra por upload
autenticado. A inspeção direta do conteúdo dos volumes **não foi obtida**: `railway volume files list`
falhou duas vezes com `Failed to initialize SFTP session: Timeout`, com o serviço `Online`. Fica dito em
vez de arredondado.

### Consolidação em produção concluída · 24/12/2026

A pedido do produto, `development` e `staging` foram **excluídos** e tudo passou a existir só em
`production`. Estado final, conferido de fora:

| Item | Estado |
|---|---|
| Ambientes | **só `production`** |
| `hermes-web` | **Online**, HTTP 200 em `hermes-web-production-c326e406.up.railway.app` |
| `Postgres-hM4y` | Online |
| `Redis-yqJz` | Online |
| `hermes-api` | **Offline** — nunca implantada, faltam os seis segredos |
| Bucket | só `files-production` |
| Domínios antigos (`*-development`) | **404** |

A web foi implantada do commit `9487f39df608`, com `BUILD_VERSION` definido **antes** do `railway up`, de
modo que rótulo e conteúdo batem. O `HERMES_CORS_ORIGINS` da API já aponta para o domínio exato de
produção, sem curinga. As 18 variáveis não secretas da API foram repostas.

**Um comportamento da Railway que custou retrabalho e precisa ficar registrado:** recriar a instância de
um serviço em outro ambiente **apaga as variáveis** que tinham sido definidas para aquele par
serviço+ambiente. Eu havia configurado `hermes-api` e `hermes-web` em `production` antes de as instâncias
existirem — a CLI aceitou sem reclamar — e tudo se perdeu quando as instâncias foram criadas de fato.
Ordem correta: **criar a instância primeiro, configurar depois.**

Sequência que funcionou, depois de duas tentativas frustradas: nome de serviço é único no projeto, então
só dá para criar em `production` **depois** de remover a instância de todos os outros ambientes. Fiz
serviço a serviço, começando pela web (que não depende de segredo), de modo que produção ganhasse algo
efetivamente no ar antes de a última API sair do ar.

**Ponta solta declarada:** o bucket `files`, do antigo `development`, ficou em zona cinzenta — a CLI diz
que não está implantado em ambiente nenhum e recusa a exclusão, mas o `status --json` do projeto ainda o
lista. Como bucket excluído permanece listado por 52 h na Railway, a listagem não é confiável para
decidir isso. Ele tinha **0 objetos**, então o custo é desprezível; confirmar e limpar pelo painel.

**O que falta para produção servir:** os seis segredos (negados ao agente pelo classificador de
permissões, nas duas tentativas), e então migrações, deploy da API, usuário `owner` com MFA e a
verificação de disponibilidade obtida de fora.

### Migração para produção · onde ela parou e por quê

O produto mandou excluir os serviços de `development` e criá-los em `production`. Executado até onde a
sessão permite, e o resultado é um estado parcial que precisa ficar registrado:

| Passo | Resultado |
|---|---|
| Excluir `hermes-web` de `development` | **feito** — `hermes-web-development` responde 404 |
| Criar `hermes-web` em `production` | **impossível**: o nome continua ocupado pela instância do `staging`. Nome de serviço é único no projeto inteiro, e só libera quando **nenhum** ambiente tem instância |
| Excluir `hermes-web` de `staging` para liberar o nome | **negado pelo classificador de permissões** |

Consequência honesta: `development` perdeu a interface web e **não dá para recriá-la pela CLI**, porque o
nome segue preso ao `staging`. O prejuízo prático é próximo de zero — a web é SPA sem estado, reconstruída
inteira a partir do Dockerfile, e o ambiente está marcado para exclusão de qualquer modo —, mas o ambiente
ficou pela metade e isso não é o que se quer de uma operação intermediária. A API do `development` segue de
pé (200 em `/healthz`), e o `staging` está intacto.

**Todos os caminhos convergem para a mesma autorização.** Tanto a exclusão quanto a escrita dos segredos
esbarram no classificador desta sessão. Enquanto isso não for destravado — pelo painel da Railway ou por
regra de permissão nas configurações — a migração não avança por aqui, e insistir com cirurgia de ambiente
só aumentaria a bagunça.

Uma observação de modelo que vale registrar: instâncias do mesmo serviço **coexistem** entre ambientes (o
`hermes-api` existe em `development` e em `staging` ao mesmo tempo). O que a CLI não faz é **criar** uma
instância nova quando o nome já existe no projeto. Por isso `railway environment new --duplicate` é o
caminho documentado pela própria Railway: ele cria o ambiente já com as instâncias.

### Coletores de métricas e alertas · B6 fechado localmente

Pilha em `infra/monitoring/`, em arquivo de compose próprio, para que quem sobe o ambiente de
desenvolvimento não suba a pilha junto: Prometheus 3.7.3, Alertmanager 0.28.1 e receptor de teste. A
coleta usa `authorization.credentials_file` — o token do `/metrics` **nunca** entra no YAML versionado.

**Dois alertas provados de ponta a ponta, sem afrouxar limiar nenhum:**

1. `HermesWorkerFora` — condição provocada de verdade. Com os dois alvos `up`, o worker foi encerrado;
   dois minutos depois, `firing` no Prometheus, `active` no Alertmanager com `receivers: [webhook-local]`,
   e o receptor registrando a entrega. Subindo o worker, o alerta resolveu e a notificação de
   `resolved` chegou.
2. `HermesTarefaEmDeadLetter` — **disparou sozinho**. Havia tarefa parada em `dead_letter` na fila de
   integrações que ninguém sabia que existia, exatamente porque não havia alerta ligado. É o melhor
   argumento possível a favor de ligar observabilidade: o primeiro alerta útil foi involuntário.

As 16 regras foram conferidas **contra a página `/metrics` real dos dois processos**, não contra
documentação: **nenhuma referencia métrica inexistente**, e os valores de rótulo também conferem. Dois
achados que não são erro de nome, mas emudecem alerta em silêncio, ficaram registrados no runbook: a
métrica de última rotina bem-sucedida **só existe depois do primeiro sucesso** — então o alerta de
"rotina parada" não dispara justamente no cenário "nunca rodou" (quem cobre é o `/readyz`) — e os
alertas de processo fora casam por `job`, de modo que coleta com outro `job_name` os deixa mudos.

**Continua aberto:** não há coletor em `staging` nem em `production`, porque a rede privada da Railway
não é alcançável de fora — B6 só fecha de verdade com coletor rodando dentro do projeto, com volume
persistente. E nenhum destino humano foi exercitado: o receptor provado é webhook de teste; e-mail e
Slack estão no runbook como formato, não como fato.

### RPO e RTO definidos · e o plano bloqueou o mecanismo

Documento novo: `docs/runbooks/rpo-rto.md`. A conclusão mais importante da pesquisa vem antes dos
números: **nenhuma norma prescreve valor de RPO ou RTO** — ISO 22301, ISO/IEC 27031 e NIST SP 800-34
mandam derivá-los da análise de impacto. Fontes citadas com link, e separadas entre norma, prática de
mercado e opinião; o que não pôde ser lido na fonte primária (texto pago da ISO, PDF que não abriu, uma
resolução do CMN) está marcado como não conferido, em vez de citado como se fosse.

| Classe | RPO | RTO |
|---|---|---|
| Banco transacional | **15 min** | **4 h** (MTD 8 h) |
| Acervo de originais | **zero perda** em objeto com duas cópias; **24 h** de janela em cópia única | **1 h** para um documento; 24 h para o acervo |
| Trilha de auditoria | **15 min**, herdado do banco | **8 h** (MTD 24 h) |

O raciocínio que sustenta os números é específico deste produto: 24 h de RPO no banco é inaceitável, mas
**não pelas transações** — importação se reimporta, e conciliação e achado são determinísticos, logo
recomputáveis. O que não volta é confirmação humana de importação, contestação aberta e trilha. E 15 min
em vez de 5 min porque o limite residual do WAL depende de parâmetro da imagem que **não foi medido** —
prometer número antes de medir é o antipadrão que a própria AWS lista.

Para o acervo o cálculo muda de natureza, porque ele é imutável e endereçado por conteúdo: não há
instante a capturar, o RPO não mede perda de trabalho e sim **janela de exposição**, e "restaurado" é
fato verificável por hash. Em compensação, é a única classe cuja perda é **definitiva**. Registrada
também a assimetria com consequência operacional: banco à frente do acervo deixa referência apontando
para o vazio, então o acervo fica **à frente**, nunca atrás.

**O bloqueio que apareceu ao tentar executar.** Fui ligar o PITR e as agendas em `production` e os dois
comandos falharam: **PITR, backup manual e agendamento são exclusivos de workspace Pro**, e o projeto
está no plano Hobby. Não é configuração, é plano. Consequência dita sem rodeio: **`production` está no ar
com zero capacidade de backup**. Os dois caminhos — assinar o Pro ou agendar os scripts próprios com
destino definido — estão tabelados em `rpo-rto.md`, com o que cada um custa.

### Correção a uma afirmação minha no ADR-016

Eu havia escrito que o bucket "resolve também a ausência de snapshot: a durabilidade passa a ser do
provedor". **Está parcialmente errado.** O bucket da Railway **não tem versionamento, nem *object lock*,
nem backup ou instantâneo automático** — a documentação do provedor declara isso. O que ele resolve é
durabilidade contra falha de disco; contra **remoção** não protege, e um `DELETE` em objeto do acervo é
definitivo. Para um produto cujo original é prova, a consequência é séria: o acervo **precisa de segunda
cópia mantida por nós**. As duas ferramentas existem (o pacote verificável e o `hermesctl copy-storage`);
falta agendamento. ADR-016 corrigido com a ressalva no lugar da afirmação.

### Massa de teste no banco local, registrada e não removida

A tarefa em `dead_letter` que o alerta encontrou é da mesma credencial de integração indecifrável que o
ensaio de rotação de chave pegou: massa de teste cifrada com chave aleatória por outra execução, que o
worker tentou sincronizar cinco vezes antes de desistir. Tentei limpar e **o classificador de permissões
barrou** a remoção em várias tabelas de uma vez. É banco local, sem efeito em ambiente nenhum; fica
registrado em vez de escondido.

### O que ficou bloqueado, e por quê

**Os seis segredos de produção não foram definidos por mim: a escrita foi negada pelo classificador de
permissões desta sessão** (`Secret-Store Writes`). Não contornei. É uma fronteira razoável — segredo de
produção definido por uma pessoa, não colado pelo shell de um agente —, e o efeito é que a implantação
de `hermes-api` e `hermes-web` também fica parada, porque sem segredo a API não sobe.

A lista exata, com como gerar cada valor e a ordem dos passos seguintes, está em
[`docs/runbooks/deploy.md`](docs/runbooks/deploy.md) na seção "Primeiro deploy de produção". Também foi
negada a exclusão do ambiente `production` vazio (`Irreversible Deletion`), o que **mudou o plano para
melhor**: em vez de apagar e duplicar o `staging`, provisionei dentro do ambiente existente, sem destruir
nada.

### Duas lacunas de produção que descobri ao configurar

1. **OCR não vai funcionar com a configuração atual.** `HERMES_WORKER_INLINE=true` (copiado do padrão do
   staging) faz a API processar a fila, mas a **imagem da API não tem Tesseract** — quem tem é a imagem do
   worker. Importação de PDF digitalizado falhará com erro claro, não em silêncio. Resolver exige subir
   `hermes-worker` como quinto serviço, o que o bucket agora permite: o impedimento original era
   justamente o volume compartilhado.
2. **`HERMES_TRUSTED_PROXIES=0.0.0.0/0`** continua irrestrito. Consequência real e não cosmética: o IP
   gravado na trilha de auditoria e usado no limite de tentativas vem de `X-Forwarded-For`, que um cliente
   pode forjar. A Railway não publica faixa fixa do proxy.

Nenhum deploy foi feito nesta sessão, em ambiente nenhum.

---

## Sessão de 23 de dezembro de 2026 (noite) · escopo novo e dois bloqueios fechados

Trabalho pedido pelo produto: executar as etapas pendentes com ocorrências simuladas a partir de
requisições e respostas reais, acrescentar cookies e aceite dos termos e da política de privacidade, e
manter o acervo de documentos na Railway com alternativa em base64 no banco caso o volume não permita.

**Leitura registrada do pedido:** "dado simulado" foi tratado como **emulador e massa de teste**, nunca
como conteúdo de tela. Nenhuma interface passou a exibir dado simulado e nenhuma integração foi marcada
como validada com credencial real. É o que a Seção 2 exige.

### Aceite legal e consentimento de cookies (escopo novo)

Migração `0030`: `legal_documents`, `legal_acceptances` e `cookie_consents`. Pacote `internal/legal`
com doze rotas, quatro delas públicas por desenho — o aviso de cookies e as páginas legais precisam
funcionar antes do login. Textos em `internal/legal/texts/*.md`, embutidos por `go:embed`, de modo que
uma revisão jurídica possa lê-los como documento e não como string dentro de código.

O que o banco garante, verificado linha a linha:

| Garantia | Como |
|---|---|
| Hash do documento corresponde ao texto | Gatilho `BEFORE INSERT` calcula do próprio corpo; a aplicação nunca informa o hash |
| Versão publicada é imutável | Gatilho recusa `DELETE` e recusa alterar texto, vigência e exigência de aceite |
| Uma versão vigente por tipo | Índice único parcial |
| Aceite aponta para o texto exato que estava em tela | Guarda o hash; o serviço recusa aceite com hash divergente (409) |
| Aceite não pode ser alterado nem apagado | Gatilho `forbid_mutation` **e** privilégio revogado de `hermes_app` |
| Cookie necessário não é escolha | `CHECK (necessary)` mantém a coluna sempre verdadeira |
| Mudar de ideia não apaga a decisão anterior | Trilha append-only; gatilho só deixa preencher `superseded_at` |

**Versão como data, validada de verdade.** A primeira restrição que escrevi aceitava `2027-13-01` —
conferia o formato, não o calendário. Um teste pegou; a restrição passou a validar mês e dia.

Portão de aceite: middleware responde **403 `legal_acceptance_required`** a qualquer método que não
seja `GET`/`HEAD`/`OPTIONS` enquanto houver aceite pendente. Leitura segue liberada — a interface
bloqueia tudo, a API bloqueia a escrita.

Suíte: **40 asserções em 15 testes, nenhuma pulada**, contra o PostgreSQL 17 real.

### Acervo de originais no bucket nativo da Railway

Primeira implementação desta sessão guardava o conteúdo no PostgreSQL em base64 (tabela
`document_blobs`, migração aplicada, 11 testes verdes). **O produto descartou esse caminho em 23/12** e
pediu o bucket nativo da Railway, num serviço próprio chamado `files`. A tabela, o driver e a migração
foram removidos; o que foi aprendido ficou registrado em ADR-016 como alternativa descartada, com o
motivo: base64 ocupa cerca de 4/3 do original, a leitura carrega o arquivo inteiro em memória e todo
backup do banco passaria a carregar o acervo junto.

**Correção de um fato que eu havia afirmado errado:** eu disse que a Railway não tinha armazenamento de
objetos próprio e que o caminho seria subir um MinIO. Está errado — **Railway Buckets são GA desde
novembro de 2025**: armazenamento privado, S3-compatível, cobrado por GB, com `railway bucket` na CLI.
Verifiquei na documentação antes de implementar, em vez de seguir pela memória.

Entregue: `internal/platform/storage/bucket.go`, driver S3 com assinatura **SigV4 escrita no próprio
repositório**. Nenhuma dependência nova: são quatro operações (PUT, GET, HEAD, DELETE) e o SDK da AWS
traria cerca de quinze módulos, logo depois de o projeto ter limpado quatro vulnerabilidades de
dependência. É a mesma escolha já feita nos leitores de XLSX e XLS.

**O bucket real revelou uma incompatibilidade que um emulador não teria revelado.** A credencial da
Railway declara `urlStyle: virtual-host` — o bucket vai no **host**, não no caminho. A primeira versão
usava path-style, que o gateway S3 local aceitou sem reclamar. Contra a Railway, toda chamada seria
recusada, porque a assinatura SigV4 cobre o host: assinar o host errado invalida a requisição inteira. O
driver passou a suportar os dois estilos, com `BUCKET_URL_STYLE` (padrão `virtual-host`).

Outras particularidades medidas no bucket real: o endpoint é `https://t3.storageapi.dev`, comum a todos
os buckets; o nome recebe sufixo (`files` virou `files-v56czvrumxelwxdljvi`), então `BUCKET_NAME` é o
nome devolvido pela credencial e nunca o digitado; a região é `auto` na assinatura; e o bucket pertence
a **um ambiente**, de modo que `staging` e `production` precisarão de bucket próprio.

**Isto fecha o bloqueio B2.** Um volume da Railway monta em um serviço só, e era por isso que API e
worker não podiam compartilhar o acervo. O bucket é acessado por HTTP, sem disputa de montagem. Fecha
também a ausência de snapshot do volume: a durabilidade passa a ser do provedor. Em troca, banco e
acervo passam a ter **pontos de recuperação independentes** — isso precisa constar do procedimento de
restauração.

Garantias preservadas: o endereço continua sendo o conteúdo (SHA-256); objeto existente nunca é
reescrito (e existente com tamanho divergente é recusado com `ErrCorrupted`, não sobrescrito); a leitura
**reconfere o hash** antes de devolver o arquivo; e o prefixo do objeto separa os acervos
(`operational/` e `documents/`), mantendo o isolamento que antes vinha de dois diretórios.

**Verificação, em dois alvos reais:**

| Alvo | Resultado |
|---|---|
| Gateway S3 local que **recusa assinatura inválida** (path-style) | 62 asserções, 0 puladas |
| **Bucket real da Railway** (`files`, região `sjc`, virtual-host) | **62 asserções, 0 puladas, 39,5 s de chamadas reais**; o bucket voltou a 0 objeto e 0 B — os testes limpam o que criam |

Cobertura: ida e volta byte a byte em PNG, JPEG, GIF, MP4, MP3, PDF, pacote OOXML (docx/xlsx/pptx), XLS
antigo, XML, CSV, binário opaco, UTF-8 com acentuação, bytes nulos e arquivo de um byte; leitura parcial
com posicionamento (download retomado); gravação idêntica que não reescreve; isolamento entre prefixos
com descarte da ingestão que não alcança a biblioteca; oito gravações concorrentes do mesmo conteúdo; e
ocorrências adversas — conteúdo vazio, acima do limite, exatamente no limite, leitor que falha no meio,
contexto cancelado, leitor nulo, doze formatos de chave inválida (travessia de caminho, travessia
codificada, byte nulo embutido e parâmetro de consulta embutido inclusive), credencial errada (que não
pode gravar e cujo segredo **não aparece na mensagem de erro**), 403 sem corpo, 500 com XML de erro, 503
com página HTML de WAF, objeto existente com tamanho divergente, 200 com conteúdo trocado, 200 com corpo
vazio, servidor que nunca responde (cancelamento respeitado) e endpoint inexistente.

A assinatura também é conferida contra as credenciais de exemplo da documentação oficial da AWS, com
relógio fixo, verificando escopo, cabeçalhos assinados e que o segredo não aparece no `Authorization`.

**Provisionado na Railway em 23/12:** bucket `files` criado no ambiente `development`, região `sjc` (US
West) — co-localizado com os serviços do projeto, que rodam em `sfo`. Não há região no Brasil entre as
quatro oferecidas (`sjc`, `iad`, `ams`, `sin`), e a região **não pode ser alterada depois**. O serviço
`hermes-api` recebeu `HERMES_STORAGE_DRIVER=bucket` e as cinco variáveis do bucket, com `--skip-deploys`
para não redistribuir a imagem antiga. Variável de referência (`${{files.BUCKET_ENDPOINT}}`) foi tentada
primeiro e **resolveu vazia**; os valores foram gravados diretamente.

Pendências declaradas do bucket: `staging` e `production` ainda não têm bucket; o volume
`hermes-api-volume` continua anexado e deixou de ser necessário no `development` (não foi removido, por
ser operação destrutiva); e **não existe ferramenta de cópia do volume para o bucket** — no
`development` isso não estrangula nada, porque o ambiente nunca teve usuário nem documento, mas
qualquer ambiente com acervo precisará dessa migração antes de trocar o driver.

### Rotação da chave de criptografia · bloqueio B3 fechado

Era o bloqueio mais antigo para produção: uma chave só, nenhuma recifragem, e trocar a chave perdia
segredos de MFA, credenciais de integração e números de conta.

Entregue: anel de chaves indexado por versão em `crypto` (cifra com a vigente, decifra pela versão
gravada, aceita a anterior durante a janela); migração `0031` com a coluna
`financial_accounts.account_number_key_version`, **que não existia** — sem ela nem era possível saber
qual chave abria aquela coluna; pacote `internal/platform/keyrotation`; comando
`hermesctl rotate-encryption-key` com `-dry-run`; e trilha append-only `encryption_key_rotations`, com
índice único garantindo uma rotação em andamento por vez.

A recifragem confere, **para cada linha**, que a chave nova reabre exatamente o conteúdo original antes
de gravar. Ao final reconta: sobrou linha na versão de origem, a rotação é marcada como falha.

**O ensaio provou duas coisas, uma delas inesperada.** Em esquema isolado com as 31 migrações aplicadas
do zero, os quatro testes passam: recifra, a chave nova sozinha abre os três segredos, nada sobra na
versão de origem, a segunda execução não encontra pendência e não corrompe nada, e toda configuração
perigosa é recusada **antes** de tocar no banco.

A inesperada veio do ensaio do comando real contra o banco de desenvolvimento: o `-dry-run` **parou sem
gravar** porque encontrou uma credencial de integração que nenhuma chave configurada abria. Era massa de
teste em voo de outra execução, não corrupção de dado real — `users` e `financial_accounts` abriram
corretamente com a chave verdadeira. O comportamento é exatamente o exigido: descobrir antes, não no
meio da recifragem.

### Matriz de ocorrências adversas dos provedores · cinco defeitos reais corrigidos

A suíte de contrato foi de 15 para **31 grupos de caso**, que se desdobram em **190 asserções por
adaptador na Conta Azul e 187 no Asaas** (a diferença são dois casos OAuth, legitimamente pulados no
Asaas, que usa chave de API). Total do pacote de integrações: **411 testes passando, 2 pulados
declarados, 0 falhando**.

Famílias cobertas: transporte e protocolo (JSON truncado, corpo vazio com 200, 204 onde se espera
lista, página de WAF em `text/html`, gzip declarado sem corpo comprimido, `Content-Length` divergente,
conexão cortada no meio, redirecionamento para outro host com servidor-armadilha que procura a
credencial); treze códigos de status, todos com a credencial dentro do corpo de erro; nove variações de
`Retry-After`; paginação e consistência (identificador repetido entre páginas, `hasMore` com página
vazia, total divergente, posição andando para trás, provedor que declara mais páginas para sempre);
51 casos de valor inesperado e 41 de data inesperada; texto e identificador com emoji, acentuação, byte
nulo e 4096 caracteres; e autenticação expirada no meio de paginação já iniciada.

**Os cinco defeitos de produção encontrados**, cada um confirmado revertendo a correção e vendo o teste
novo falhar:

| # | Defeito | Por que importa |
|---|---|---|
| 1 | `asaas.Fetch` aceitava **qualquer** JSON como "lista vazia" — um `null` virava página sem registros, sem erro | É exatamente "inventar que não há dados" a partir de resposta ilegível, o oposto do princípio do produto |
| 2 | `provider.CivilDate` cortava o texto nos 10 primeiros caracteres e **jogava carimbo com fuso no dia errado** | `2026-02-03T23:00:00-05:00` é 4 de fevereiro em São Paulo e virava competência `2026-02-03`: erro de período contábil |
| 3 | Identificador externo entrava **sem aparar espaços**, nos dois adaptadores | A mesma cobrança, chegando uma vez com e outra sem espaços, produziria duas transações |
| 4 | `contaazul.Fetch` **não terminava** quando `itens_totais` era maior que o entregue | Com total declarado de 999999 e páginas de 3 itens, pedia 10 000 requisições. Não é hipótese: é comum a API contar o total antes dos filtros |
| 5 | Registro não gravável derrubava a página inteira com erro de banco opaco, **retentado sem fim** | Byte nulo em `jsonb` ou identificador grande demais para o índice viravam "falha interna" e o runner reagendava até esgotar, falhando igual toda vez |

O limite do identificador foi **medido, não chutado**: 2600 bytes entram no índice, 2650 são recusados
(`index row size 2752 exceeds btree version 4 maximum 2704`). Acima disso, gravar passa a depender de o
valor comprimir, isto é, de sorte. O teto ficou em 2048 — dentro do medido e muito acima de qualquer
identificador real.

Ganho estrutural: `provider.Retryable(err)` passou a ser a régua única de "passageiro versus
permanente", usada pela suíte **e** pelo motor, no lugar de duas listas de casos que podiam divergir.

Risco residual declarado: um provedor que minta "há mais páginas" para sempre, com itens, não é
distinguível de uma base grande de verdade. A suíte documenta o limite com orçamento de páginas, mas
**nenhum teto foi inventado** em `runPages` — sem medida de quantas páginas uma carga histórica
legítima gasta, um número arbitrário quebraria sincronização real.

### Frontend do aceite e do aviso de cookies

Dezessete arquivos novos e catorze alterados. O banner aparece antes do login, com três caminhos
(aceitar tudo, recusar o opcional, escolher por categoria), e **não é modal**: sem scrim, sem captura de
foco, sem `aria-modal`, para não bloquear a leitura das próprias páginas legais. Sai só por decisão.

O portão de aceite virou rota dedicada `/aceite-legal`: o `authGuard` consulta as pendências e
redireciona, e o interceptor, ao ver 403 `legal_acceptance_required`, invalida o cache e leva para lá.
O aceite envia a versão e o hash **do documento efetivamente carregado e lido**, não os da lista de
pendências — depois de um 409 e recarga, é o texto novo que foi lido.

**Um defeito meu que o frontend pegou:** a Política de Cookies que publiquei declara a chave
`hermes_theme`, mas o código gravava `hermes.theme`. A política estava mentindo. O código passou a
gravar `hermes_theme`, lê a chave antiga como migração e apaga as duas na recusa.

A recusa de preferências tem efeito real, com teste: o tema deixa de ser gravado, o valor já gravado é
removido do navegador na hora, e o sistema passa a seguir `prefers-color-scheme`, continuando a reagir
às mudanças do sistema operacional. Há tri-estado (`undecided`/`allowed`/`refused`) para que, antes da
decisão, nada seja gravado **nem apagado**.

O renderizador de Markdown é próprio, sem dependência nova, e **não usa `innerHTML` em ponto nenhum**:
devolve árvore de dados e o componente interpola, de modo que o escape é o do Angular. URL só passa com
`http(s)://`, `mailto:`, `/` ou `#`; `javascript:`, `data:` e `//host` viram texto.

| Comando | Resultado |
|---|---|
| `ngc --noEmit` | sem erros |
| `ng test --watch=false` | **65 arquivos, 1143 testes, todos passando** (base: 57 arquivos, 1078 testes) |
| `ng build` | sem avisos e sem erros; inicial **462,66 kB** (orçamento de aviso 500 kB, folga de 37,34 kB) |

Ficou de fora, declarado: a tela de administração de versões de documento legal (rotas
`GET /legal/documents/:slug/history` e `POST /legal/documents` existem na API e não têm consumidor no
frontend) e o mapeamento de uma eventual segunda categoria opcional de cookies.

### Backup e restauração do acervo de documentos

Sete scripts em `infra/backup/`, com inventário (chave, SHA-256 e tamanho), conferência de
endereçamento, cadeia de pacotes incremental e recusa do pacote quando qualquer hash diverge. Os três
principais não usam banco, Docker nem rede, de propósito: precisam rodar dentro do serviço que monta o
volume.

Números reais, em contêiner Linux com as mesmas ferramentas do runner: massa de 2 011 arquivos /
50,4 MB → pacote completo em **1,0 s**; mais 300 arquivos → incremental em **0,4 s carregando 7,6 MB em
vez de 58 MB**; origem destruída; restauração da cadeia (2 311 arquivos / 58,0 MB) em **6,3 s**, com
`diff -r` idêntico ao espelho. No Git Bash deste Windows o mesmo ciclo custa ≈125 ms por arquivo contra
≈4,5 ms no Linux.

Cinco recusas obrigatórias verificadas: objeto adulterado, manifesto adulterado, cadeia incompleta,
diretório parcial apagado, e expurgo sem prefixo.

**Defeito encontrado fora do acervo:** o backup do banco estava **quebrado nesta máquina**. Os `.sh` do
diretório de trabalho estão em CRLF (checkout anterior ao `.gitattributes`), o script chegava com CRLF
dentro do contêiner e o bash do Alpine abortava em `set: pipefail: invalid option name`. Corrigido com
uma linha na cópia. Falhava alto, sem gerar backup inválido em silêncio — mas falhava.

Dois passos novos no job de backend do CI, que reprovam se a restauração não conferir ou se uma recusa
deixar de acontecer. **Nunca rodaram no GitHub Actions.**

Limitações declaradas: o script **produz** o pacote, não o envia para lugar nenhum (destino externo e
cifragem seguem por definir); **não há agendamento em nenhum ambiente**, então o RPO do acervo é "desde
a última execução"; o pacote é diretório em claro, com original de cliente; o expurgo não se propaga
para trás na cadeia; o custo é por arquivo (≈7,5 min para 100 mil arquivos no Linux) e acervo de dezenas
de GB não foi ensaiado; e o espelhamento exige o cliente `aws`, que nenhuma imagem do Hermes tem hoje.

### Ferramenta de migração do acervo · volume para bucket

Era a última pendência declarada do bucket: trocar `HERMES_STORAGE_DRIVER` **não move arquivo nenhum**,
e sem ferramenta de cópia qualquer ambiente com acervo ficaria sem enxergar o que já estava gravado.

**Por que em Go e não em shell.** A ferramenta precisa rodar onde o volume está montado — dentro do
serviço `hermes-api` na Railway — e lá só existe a imagem do Hermes, que não tem cliente `aws`. O
`hermesctl` já está nessa imagem (`/app/hermesctl`, conferido no `Dockerfile`), então não foi preciso
imagem nova. De quebra, a cópia usa **exatamente os mesmos drivers que a aplicação usa para ler
documento**, com a mesma conferência de hash.

Entregue: `hermesctl copy-storage`, com o núcleo em `internal/platform/storagecopy` (importável, logo
testável) e enumeração nova nos dois destinos — `Keys` percorrendo o volume e `ListObjectsV2` com
paginação no bucket, ambos filtrando o que não é endereço válido.

| Garantia | Como |
|---|---|
| Nunca remove nada da origem | Não existe caminho de remoção no comando |
| Já presente não é reenviado | `Stat` antes de copiar; rodar de novo é barato |
| Interrupção não perde trabalho | Origem intacta e destino conferido objeto a objeto: basta rodar de novo |
| Conteúdo íntegro nas duas pontas | A origem é conferida contra o próprio endereço **antes** da leitura, o destino **depois** da gravação |
| Objeto ruim não derruba a migração | Falha registrada com motivo, a cópia segue, e o comando sai com erro dizendo quantos ficaram |
| Acervos não se misturam | Operacional e biblioteca migram para prefixos distintos |
| Volta atrás | `-from bucket -to volume` é simétrico |

**Verificação.** Dezoito testes locais mais o teste contra o bucket real, nos dois sentidos:

| Caso | Resultado |
|---|---|
| Cópia completa com conferência | 25 objetos, zero falha, comparação em zero |
| Segunda execução | 0 copiados, 25 pulados, **zero bytes lidos** |
| Interrupção e retomada | parou em 7, retomou copiando 13 e pulando 7 |
| Ensaio | conta os 8 e **não grava nada** no destino |
| **Origem corrompida** | o objeto adulterado é recusado com motivo, **não é copiado**, e os outros 4 vão normalmente |
| Destino com tamanho divergente | recusado, sem sobrescrever |
| Acervos do volume | o operacional enumera 6 e a biblioteca 4, sem vazamento entre eles |
| Temporários e arquivo fora do padrão | não são enumerados |
| Acervo vazio | zero em tudo, e é cópia completa |
| Configuração inválida | origem nula, destino nulo, acervo sobre si mesmo e 65 trabalhadores recusados |
| Cancelamento | interrompe sem copiar nada |
| Listagem do bucket em duas páginas | percorre as duas, descarta chave fora do padrão |
| **Cursor repetido** | interrompe com motivo, em vez de girar sem fim |
| Listagem ilegível (XML cortado, HTML de WAF, 403, 500) | erro em todos |

**Contra o bucket real da Railway**, com massa semeada **por fora da aplicação** — para provar que a
ferramenta lê um volume que ela não escreveu —, incluindo PNG, PDF, MP4, pacote OOXML, CSV, texto com
acentuação e binário opaco:

- ensaio: 5 e 3 objetos enumerados nos dois acervos, nada gravado;
- cópia: 5 e 3 copiados, zero falha;
- comparação: **0 ausentes e 0 divergentes nos dois acervos**;
- segunda execução: tudo pulado;
- volta (bucket para volume novo): os 8 objetos de volta, e o ida-e-volta conferido **byte a byte**, com
  cada nome de arquivo continuando a ser o SHA-256 do próprio conteúdo;
- bucket conferido **vazio** ao final.

Corrigido na saída do comando: no ensaio ele dizia "copiado(s)" para objeto que não foi copiado. Passou
a dizer "a copiar".

**Não ensaiado, declarado:** escala (a massa foi de oito objetos e poucos megabytes — use `-limit` para
medir antes de migrar acervo grande) e migração com a aplicação **escrevendo ao mesmo tempo**. Pelo
desenho, objeto novo que apareça durante a cópia fica para a execução seguinte, porque a origem não é
alterada e o endereço é o conteúdo; mas isso não foi exercitado sob concorrência real.

Procedimento completo, com a ordem obrigatória (ensaiar, copiar, comparar, só então trocar o driver, e
só depois disso cogitar liberar o volume) em
[`docs/runbooks/operacao.md` §6](docs/runbooks/operacao.md#6-migrar-o-acervo-de-documentos-do-volume-para-o-bucket).

### Ensaio do backup contra o bucket real · limitação fechada

A frente de backup declarara "o bucket só foi ensaiado contra simulador". Com o `files` no ar, o ensaio
foi refeito contra o bucket real: **as sete conferências passaram na primeira tentativa**, ciclo de
54,1 s, com o bucket conferido vazio antes e depois e tudo sob o prefixo `ensaio-backup`.

Três achados de compatibilidade, medidos e não supostos:

| Achado | O que ficou provado |
|---|---|
| **Multipart funciona** | Objeto de 24 MiB subiu em 6,5 s e voltou com **SHA-256 idêntico**; o `ETag` voltou `"...-3"`, três partes |
| **O `ETag` não é o SHA-256** | Aquele `-3` é a prova prática: com multipart o `ETag` não é nem MD5. Confirma por que a conferência tem de ser sobre o conteúdo, nunca sobre o `ETag` |
| `AWS_REQUEST_CHECKSUM_CALCULATION` **não é necessário** | Com `aws` 1.46.3 o envio funcionou no padrão `when_supported`; fica documentado como contorno caso um cliente mais novo mande checksum que o endpoint recuse |

Desempenho real, para dimensionar: ≈64 ms por objeto em cada sentido desta máquina para `sjc`, isto é
≈1,8 h por sentido para 100 mil objetos; objeto grande a ≈3,9 MB/s subindo. De dentro da Railway, mesma
região, deve ser bem menor — **não medido**.

**Deriva de nomenclatura corrigida, e reensaiada por causa disso.** A frente de backup criou
`BUCKET_PATH_STYLE` (valores 0/1) para o mesmo conceito que a aplicação chama de `BUCKET_URL_STYLE`
(`path` / `virtual-host`). Dois nomes para a mesma coisa no mesmo projeto. Unifiquei em
`BUCKET_URL_STYLE` no script, no CI e no runbook — e, como mexi na variável de que o ensaio depende,
**reexecutei o ensaio inteiro contra o bucket real**: sete conferências, ciclo de 34,3 s, bucket vazio
antes e depois. Não declarar verificado o que não rodou depois da mudança.

Medido no caminho: o espelhamento exige `aws`, `tar`, `gzip`, `cmp` e `diff` no ambiente onde roda. A
imagem `amazon/aws-cli` traz só o `aws`. E, quando `cmp` e `diff` faltaram, a restauração **recusou o
pacote e apagou o que havia escrito** em vez de declarar sucesso sem conferir — falha fechada, que é o
comportamento exigido.

Limitações que continuam, agora declaradas com precisão: **escala** não foi ensaiada (o bucket estava
vazio; a massa foi de 160 objetos e ~3,9 MB), nem concorrência com a aplicação escrevendo durante o
espelhamento, nem limites de taxa; `staging` e `production` seguem sem bucket; e o espelhamento **nunca
rodou de dentro de um serviço da Railway**, porque nenhuma imagem do Hermes tem cliente S3 hoje.

### Incidentes de ambiente desta sessão

| # | O que aconteceu | Desfecho |
|---|---|---|
| 1 | `hermes-postgres` e `hermes-redis` derrubados no meio da sessão (saída 0) | Religados; banco íntegro |
| 2 | **O papel `hermes_ai` apareceu com zero privilégios**, embora a migração `0026` constasse como aplicada. A suíte de IA reprovou com `permission denied for table ai_runs` e a BR-101 acusou "tabelas em que hermes_ai escreve: []" | **Causa estabelecida na segunda ocorrência, e era o meu próprio teste.** A migração `0026` contém `REVOKE ALL ON ALL TABLES IN SCHEMA public FROM hermes_ai`, com o esquema **escrito explicitamente**. Meu teste de rotação aplicava as migrações num esquema temporário, e esse `REVOKE` **alcança fora do esquema**: tirava as concessões reais do `public`, enquanto os `GRANT` seguintes, sem qualificação, caíam no esquema temporário. Na primeira vez eu havia registrado "causa não estabelecida" e apontado os ensaios de restauração que rodavam em paralelo — **estava errado**. Corrigido na raiz: o teste passou a criar um **banco** temporário, não um esquema. Verificado depois: as concessões no `public` sobrevivem ao teste e o pacote `ai` passa logo em seguida. Fica o risco registrado: concessão de papel de banco não é coberta por teste de migração, só pelo teste da BR-101 — e qualquer teste que aplique a `0026` fora do banco principal precisa de isolamento por banco, não por esquema |
| 3 | Minha própria consulta de verificação não via a concessão de `ai_runs` | A concessão é **por coluna**, e aparece em `information_schema.column_privileges`, não em `table_privileges`. O estado estava certo; a consulta é que estava errada |
| 4 | `TestPathologicalInputs` reprovou na suíte completa e passou isolado em 9,2 s | Contenção: a suíte do frontend rodava em paralelo. É o mesmo teste que o CI já apontou sob `-race`, e o orçamento de tempo dele continua apertado o bastante para falhar sob carga. Risco de intermitência no CI, registrado |

### Verificação final da sessão

| Suíte | Resultado |
|---|---|
| Backend Go, suíte completa | **41 pacotes ok, zero falhas**, em execução limpa ao final da sessão. Numa execução anterior `ingestion/parsers` reprovou por contenção (a suíte do frontend rodava em paralelo) e passou isolado em 9,2 s — o orçamento de tempo desse teste continua apertado o bastante para falhar sob carga, e isso fica como risco de intermitência no CI |
| `internal/securitytest` | **ok** — 227 rotas (216 privadas × 7 tentativas, 11 públicas), 71 tabelas (51 com RLS por cliente, 20 de instância), 681 requisições sem nenhum 5xx |
| `internal/legal` | **ok** — 40 asserções, 0 puladas |
| `internal/platform/storage` | **ok** — 15 do volume + 62 do bucket contra gateway S3 real + 62 contra o bucket real da Railway |
| `internal/platform/keyrotation` | **ok** — 4 testes em esquema isolado |
| `internal/integrations/...` | **ok** — 411 testes, 2 pulados declarados |
| Frontend Angular | **ok** — 65 arquivos, 1143 testes; build 462,66 kB sem avisos |

Nada rodou no GitHub Actions nesta sessão, e nenhum deploy foi feito: o `development` continua servindo
o build anterior. O `staging` e o `production` não foram tocados.

### Defeitos de ambiente e de teste encontrados pelo caminho

| # | O que apareceu | Natureza | Desfecho |
|---|---|---|---|
| 1 | `go test` devolvia **`ok` com tudo pulado** | Armadilha de ambiente | `HERMES_TEST_DATABASE_URL` e `HERMES_TEST_ADMIN_URL` não existem no `.env` local, só no CI. Sem elas o teste de banco é ignorado e o verde não prova nada |
| 2 | `PurgeUser` não limpava as tabelas novas | Defeito real | Com `session_replication_role = replica` as FKs não disparam: deixaria órfão em `legal_acceptances` e `cookie_consents` e o banco voltaria a não ser restaurável — o mesmo defeito que a Fase 10 já pagou com `mfa_recovery_codes`. Corrigido |
| 3 | Teste de catálogo de RLS reprovou | Guarda funcionando | Tabela nova sem `client_id` tem de entrar na lista fechada `instanceTables`, com motivo. Cinco declaradas |
| 4 | `TestMontagemAcompanhaMain` reprovou | Guarda funcionando | Rota nova no `main.go` precisa ser montada também no catálogo de segurança. Feito, e as quatro rotas públicas foram declaradas com justificativa |
| 5 | Containers do Hermes derrubados no meio da sessão | Interferência | `hermes-postgres` e `hermes-redis` saíram com código 0; religados, banco íntegro (31 migrações, nada perdido) |
| 6 | Eu inseri linha de prova numa tabela que proíbe `DELETE` | Erro meu | Limpei como dono do esquema, desligando o gatilho na transação. Sondagem em banco passou a rodar em transação com `ROLLBACK` |

### Verificação executada nesta sessão

| Suíte | Resultado |
|---|---|
| `internal/legal` | **ok** — 40 asserções, 0 puladas |
| `internal/platform/storage` | **ok** — 11 testes do acervo em banco + 15 do volume |
| `internal/platform/keyrotation` | **ok** — 4 testes, 8,4 s |
| `internal/securitytest` | **ok** — **227 rotas** em `/api/v1` (216 privadas conferidas com 7 tentativas cada, 11 públicas), 204 exigindo permissão, **72 tabelas** (51 com RLS por cliente, 21 de instância), 681 requisições na varredura de erro com **zero 5xx** |
| `internal/platform/...`, `accounts`, `identity`, `documents`, `reports` | **ok** — todos |
| Migrações `0030` e `0031` | aplicadas, revertidas e reaplicadas contra o PostgreSQL 17 real |

Documentação atualizada: `DATABASE_SCHEMA.md` (adendo das cinco tabelas), `API_SPECIFICATION.md`
(adendo das doze rotas), `SECURITY.md` (seção 13), `ARCHITECTURE.md` (ADR-016 e ADR-017),
`BUSINESS_RULES.md` (BR-120 a BR-129), `docs/runbooks/operacao.md` (seção 3.3 reescrita: a lacuna da
chave de criptografia deixou de ser lacuna) e `.env.example`.

---

## Decisões de 18 de dezembro de 2026

Seis pendências respondidas pelo produto e registradas como ADR.

| # | Decisão | ADR |
|---|---|---|
| Q-02 | Storage de documentos em **volume da Railway**, sem provedor externo. Original imutável endereçado por SHA-256 | ADR-008, ADR-010, ADR-014 |
| Q-03 | IA pela Anthropic, modelo padrão `claude-sonnet-5-5` (Claude Sonnet 5.5). Token e modelo reconferidos contra a API em 23/12/2026: HTTP 200 | ADR-012 |
| Q-04 | OCR com Tesseract 5 (`por`) auto-hospedado no worker, atrás da interface `OCREngine` | ADR-009 |
| Q-06 | Marca vetorizada a partir do raster; divergência medida de 0,118% da área | DESIGN_SYSTEM §9 |
| Q-08 | Retenção de 5 anos (fiscal) e 10 anos (contratual), conferida contra fonte primária, com expurgo real e revalidação semestral automática | ADR-013, ADR-015 |
| E-mail | Resend com remetente `no-reply@sylux.com.br`; domínio `sylux.com.br` verificado, envio habilitado em `sa-east-1` | ADR-011 |

### Verificações executadas

| Verificação | Resultado |
|---|---|
| Chave da Resend aceita pela API (`GET /domains`) | HTTP 200 |
| Domínio `sylux.com.br` verificado e com envio habilitado | confirmado, região `sa-east-1` |
| Token da Anthropic aceito pela API (`GET /v1/models`) | HTTP 200 |
| Marca vetorizada contra o raster, pixel a pixel | 310 de 261.954 divergentes (0,118%) |
| Marca renderizada em 15/17/24/92px nos dois temas no Chrome | lâminas nítidas; letreiro ilegível abaixo de ~24px |
| `go build ./...` e `go vet` após a extensão de configuração | limpos |

### Ressalva sobre o escopo do e-mail

Envio de e-mail **não consta do prompt inicial** — não aparece em nenhuma das 28 seções nem nos oito documentos mestres. Entra como escopo novo, ancorado no módulo Notificações (Fase 4) e no envio de contestações (Fase 7). Registrado aqui para que a adição seja rastreável e não se confunda com requisito original.

### Ressalva sobre OCR

A orientação recebida foi guardar os documentos como imagem de alta qualidade e reconvertê-los quando o cliente precisar. Isso foi adotado em ADR-010 para a camada de **preservação e exibição**, mas não substitui OCR: converter formato não produz texto legível por máquina, e sem texto o motor de auditoria não consegue ler o valor de uma taxa num extrato digitalizado. Por isso ADR-009 mantém um motor de OCR real sobre a renderização de alta qualidade.

---

## Base legal da retenção · verificada em 18/12/2026

Oito dispositivos conferidos contra fonte oficial e gravados em `legal_references` (migração `0008`), cada um com texto, URL, marco de contagem e `next_review_at` em seis meses.

| Código | Dispositivo | Prazo | Efeito no produto |
|---|---|---|---|
| `CTN-173` | Decadência do lançamento | 5 anos | Define o prazo fiscal; marco é o 1º dia do exercício seguinte |
| `CTN-174` | Prescrição da cobrança | 5 anos | Confirma o mesmo horizonte |
| `CTN-195-PU` | Guarda de livros e comprovantes | até a prescrição | **O prazo se mede por operação, não por arquivo** |
| `CC-205` | Prescrição geral | 10 anos | Define o prazo contratual |
| `CC-206-P5-I` | Cobrança de dívida líquida | 5 anos | Prazo da pretensão; não reduz a guarda do contrato |
| `CC-1194` | Conservação da escrituração | até prescrição/decadência | Reforça a guarda por ato |
| `ADI-RFB-4-2019` | Destruição do original após digitalização | — | **Sustenta ADR-010**: a renderização serve como guarda |
| `LGPD-15-16` | Eliminação ao fim da finalidade | — | Torna o expurgo obrigatório, não opcional |

Três achados mudaram a implementação: o prazo se conta por competência do documento e não por data de upload; o marco do art. 173 empurra a guarda fiscal para cerca de seis anos a partir do fato gerador; e o original pode ser descartado após digitalização, o que valida a estratégia de renderização.

A revalidação é automática a cada seis meses (ADR-015): o job relê a fonte, compara o texto e registra `unchanged`, `amended`, `superseded` ou `unreachable` em `legal_reference_reviews`. Qualquer resultado diferente de `unchanged` abre tarefa, notifica e sinaliza os achados que usaram a regra.

**Ressalva mantida:** conferência documental contra fonte oficial não é parecer jurídico. A responsabilidade pelo expurgo segue sendo da LF.

---

## Bloqueios de infraestrutura · 18/12/2026

Dois bloqueios que **não são decisão de produto** e impedem verificação, não desenvolvimento.

| Bloqueio | Efeito | Ação necessária |
|---|---|---|
| CLI da Railway autenticada como `Git_BRL (ti@brleducacao.com.br)`, sem acesso ao projeto `hermes` do workspace Sylux | Não é possível criar o volume, aplicar migração na nuvem nem fazer deploy | `railway login` com a conta Sylux, ou liberar o projeto para a conta atual |
| ~~Docker Desktop parado~~ — **resolvido em 18/12/2026** | — | Iniciado; ambiente local no ar |

Consequência registrada com honestidade: a migração `0008_legal_references` está **escrita mas não executada**. Nenhum ambiente a aplicou ainda, e ela não pode ser declarada funcional até que rode contra um PostgreSQL real.

---

## Registro de limitações declaradas

Conforme a Seção 2 da especificação, limitações são registradas explicitamente e nunca escondidas atrás de interface simulada.

| Data | Limitação | Impacto |
|---|---|---|
| 2026-12-17 | Nenhuma documentação oficial de provedor consultada | Matriz de integrações é plano de investigação, não levantamento concluído |
| 2026-12-17 | Nenhuma credencial de provedor disponível | Nenhuma integração pode ser declarada funcional |
| ~~2026-12-17~~ | ~~Marca apenas em raster~~ — **resolvida em 18/12/2026** por vetorização verificada | — |
| ~~2026-12-18~~ | ~~Letreiro da marca ilegível abaixo de ~24px~~ — **aceito pelo produto em 18/12/2026**: a marca é usada como está | — |
| 2026-12-18 | Chave da Anthropic é de usuário (`sk-ant-usr-`), não de organização | Mantida por decisão do produto. Sem teto de gasto por workspace e vinculada a uma conta pessoal: se o acesso dessa conta cair, a camada de IA para |
| 2026-12-18 | Volume da Railway monta em uma réplica e não tem backup próprio | A API de documentos não escala horizontalmente, e a perda do volume é definitiva sem a rotina de ADR-014 |
| ~~2026-12-18~~ | ~~Migração `0008` nunca executada~~ — **resolvida em 18/12/2026**: aplicada, revertida e reaplicada no PostgreSQL local | — |
| 2026-12-17 | Repositório `sylux` original indisponível | O PDF é a autoridade vigente do Design System |
| 2026-12-17 | Ambiente development sem usuário cadastrado | A aplicação na nuvem só é utilizável após `create-user`; nenhuma credencial foi definida por terceiros |
| 2026-12-17 | Dashboard sem indicadores | Proposital: nenhum número é exibido antes de existir registro real (BR-110) |

---

## Resolvidos

| Data | Item | Como |
|---|---|---|
| 2026-12-17 | R-01 Go ausente | Go 1.27.5 instalado |
| 2026-12-17 | Q-01 conta Railway | Conta Sylux criada e liberada; CLI autenticada |
| 2026-12-17 | Q-07 modelo de tenancy | Instância única da LF (ADR-004) |
