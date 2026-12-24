# SECURITY.md

**Hermes · Segurança, privacidade e LGPD**
Versão 0.2 · Fase 2 em implementação.

O Hermes processa dados financeiros de terceiros, credenciais de acesso a instituições financeiras e documentos contratuais. O modelo de ameaça parte disso: **o dano de um vazamento aqui não é do Hermes, é do cliente da LF Gestão Financeira.**

---

## 1. Autenticação

| Controle | Decisão |
|---|---|
| Senha | Argon2id (`m=64MB, t=3, p=2`), mínimo 12 caracteres, verificação contra listas de senhas vazadas |
| Token de acesso | JWT curto (15 min), assinado EdDSA, claims mínimos: `sub`, `roles`, `scope`, `jti`, `exp` |
| Refresh token | Opaco, 128 bits, armazenado apenas como hash, rotação a cada uso, reuso detectado revoga a família inteira |
| Sessão | `sessions` com IP, user-agent, expiração e revogação; o usuário vê e encerra sessões ativas |
| MFA | TOTP (RFC 6238) obrigatório para `owner`, `admin` e qualquer papel com `disputes.authorize`; segredo cifrado; códigos de recuperação de uso único |
| Força bruta | Sem bloqueio de conta nem limite de tentativas de senha (removidos por decisão do projeto em 2026-12-22); Argon2id, MFA com limite de tentativas por IP e registro de falhas em `activity_logs` |

Tokens nunca vão para `localStorage`. Refresh em cookie `HttpOnly`, `Secure`, `SameSite=Strict`; access token em memória do SPA.

---

## 2. Autorização (RBAC)

Permissões granulares por módulo e verbo: `clients.read`, `transactions.import`, `reconciliation.approve`, `audits.classify`, `disputes.authorize`, `integrations.connect`, `tax_rules.edit`, `users.manage`...

| Papel | Alcance |
|---|---|
| `owner` | Tudo, incluindo faturamento e gestão de usuários |
| `admin` | Configuração, integrações, usuários; sem autorizar contestação |
| `analyst` | Operação diária: importar, conciliar, analisar; sem aprovar nem autorizar |
| `auditor` | Classificar achados, aprovar auditorias, montar contestação; **não** autoriza envio |
| `viewer` | Somente leitura |
| `client_portal` | Acesso restrito aos próprios dados de um cliente |

Três separações de responsabilidade são obrigatórias:
1. Quem **classifica** um achado não é quem **aprova** a auditoria.
2. Quem **monta** a contestação não é quem **autoriza** o envio.
3. Quem **conecta** uma integração não é quem **aprova** operação de escrita externa.

Autorização verificada no backend em toda rota. O frontend esconde o que o usuário não pode fazer — mas esconder nunca é o controle.

---

## 3. Isolamento entre clientes

O Hermes é instância única da LF Gestão Financeira (ADR-004). A fronteira que importa é **entre clientes da LF**, conforme a Seção 15.

Duas camadas independentes:

1. **Aplicação** — todo repositório recebe o escopo de clientes do contexto autenticado; nenhuma query de domínio é escrita sem ele.
2. **Banco** — RLS ativa em toda tabela com `client_id`; `SET LOCAL app.client_scope` por transação. Um `WHERE` esquecido retorna zero linhas em vez de dados de outro cliente.

Usuário com papel de carteira restrita recebe em `app.client_scope` apenas os `client_id` de `user_roles.scope_client_id`; os demais recebem `all`. Testes automatizados de isolamento (analista da carteira A nunca enxerga dado do cliente B) são bloqueantes no CI — exigência direta da Seção 24.

---

## 4. Criptografia e segredos

**Em trânsito:** TLS 1.2+ obrigatório; HSTS; nenhum endpoint em texto claro.

**Em repouso:** credenciais de provedor, segredos MFA e números de conta cifrados com AES-256-GCM, chave envelopada por chave mestra do ambiente, `key_version` em cada registro para rotação sem downtime. Documentos ficam em storage privado com acesso por URL assinada de curta validade.

**Segredos de ambiente:** apenas em variáveis/secrets da Railway. Nunca em repositório, nunca em build do frontend, nunca em log. Rotação programada e rotação imediata em caso de suspeita.

**Regra que não admite exceção:** credencial de provedor **nunca** é retornada por nenhuma rota da API, nem mascarada, nem parcialmente. O frontend exibe apenas metadados (tipo, validade, escopos).

---

## 5. Defesas de aplicação

| Vetor | Controle |
|---|---|
| SQL Injection | Consultas parametrizadas sempre; identificadores dinâmicos por lista branca |
| XSS | Angular com sanitização padrão; `bypassSecurityTrust*` proibido sem revisão; CSP restritiva |
| CSRF | Cookie `SameSite=Strict` + token anti-CSRF nas rotas que usam cookie |
| Upload malicioso | Lista branca de MIME, verificação de magic bytes, limite de tamanho, storage fora do webroot, sem execução |
| XXE / bomba de zip | Parsers com entidades externas desabilitadas e limites de expansão |
| SSRF | Sem URLs arbitrárias fornecidas pelo usuário em requisição de servidor; lista branca de hosts de provedor |
| Enumeração | Respostas uniformes em login e recuperação de senha |
| Rate limiting | Por IP e por usuário; limites mais rígidos em MFA, upload e exportação; o login por senha não tem limite |
| Massa de dados | Paginação obrigatória; exportações grandes vão para fila e geram notificação |

Validação de entrada em toda borda: tipo, faixa, formato, tamanho. Valores monetários chegam como string e são convertidos para decimal — **nunca** por `parseFloat`.

Cabeçalhos: `Content-Security-Policy` (sem `unsafe-eval`), `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin`, `Permissions-Policy` restritiva, `X-Frame-Options: DENY`.

---

## 6. Logs e trilha de auditoria

Logs estruturados em JSON com `request_id`, `user_id`, `client_id`, `module`, `action`, `duration_ms`, `status`.

**Redação obrigatória** (lista de negação no logger, com teste automatizado): senhas, tokens, chaves de API, segredos MFA, números completos de conta, CPF/CNPJ fora do contexto autorizado, payloads de credencial, cabeçalhos `Authorization` e `Cookie`.

`activity_logs` é append-only e registra: autenticação e falha de autenticação, alteração de permissão, conexão e revogação de integração, importação e promoção de staging, classificação de achado, aprovação de auditoria, autorização e envio de contestação, geração e download de relatório, alteração de regra tributária, qualquer acesso a documento, e toda ação de IA com entrada e saída.

Retenção: logs de aplicação 90 dias; `activity_logs` pelo prazo de retenção documental definido em Q-08.

---

## 7. LGPD

**Dados pessoais tratados:** identificação de contatos de clientes empresariais; CPF/CNPJ de contrapartes quando presente em transações; dados constantes de documentos financeiros. Dados de pessoas físicas aparecem sobretudo como contraparte em transações de clientes PJ.

**Papéis:** a LF Gestão Financeira é controladora frente a seus clientes; o Hermes opera como ferramenta que materializa esse tratamento. O enquadramento formal deve ser confirmado por assessoria jurídica — **registrado aqui como pendência, não como conclusão.**

**Princípios aplicados:**

| Princípio | Implementação |
|---|---|
| Finalidade | Cada integração declara a finalidade do dado coletado; escopos mínimos |
| Necessidade | Coleta limitada ao necessário para auditoria e conciliação; CPF/CNPJ de contraparte só quando autorizado |
| Transparência | Consentimento registrado com quem, quando, escopo e validade; cliente visualiza o que está conectado |
| Segurança | Seções 1 a 6 deste documento |
| Responsabilização | `activity_logs` demonstra quem acessou o quê e quando |

**Direitos do titular:** rotinas de exportação de dados por titular, retificação com histórico preservado e eliminação. A eliminação observa o conflito real entre direito de eliminação e obrigação legal de retenção fiscal/contábil — nesses casos aplica-se bloqueio de tratamento com justificativa registrada, não exclusão física de registro financeiro.

**Pendências jurídicas:** definição do encarregado (DPO), política de privacidade, contratos de operador com provedores, relatório de impacto (RIPD) e prazo de retenção (Q-08).

---

## 8. Proteção específica de dados financeiros

1. Nenhuma operação financeira externa sem autorização humana explícita e registrada.
2. Nenhuma alteração de valor financeiro consolidado sem trilha com valor anterior e posterior.
3. Dado financeiro nunca é apagado fisicamente; apenas marcado com `deleted_at` e justificativa.
4. A IA não possui permissão de escrita em tabela financeira — restrição de banco, não apenas de código.
5. Exportação de dado financeiro é evento auditado, com registro de quem, quando, filtros e destino.
6. Ambientes de desenvolvimento e homologação **nunca** recebem cópia de dado real de cliente sem anonimização.

---

## 9. Backup e recuperação

PostgreSQL: backup automático diário, retenção mínima de 30 dias, e PITR quando o plano da Railway permitir. Documentos: versionamento no storage e cópia independente. **Teste de restauração trimestral obrigatório** — backup não testado não conta como backup.

Nenhuma migração destrutiva em produção sem backup verificado imediatamente antes e aprovação registrada (Seção 22). RTO e RPO alvo a definir com a Sylux; serão documentados em `docs/runbooks/disaster-recovery.md`.

---

## 10. Resposta a incidentes

Severidades: **S1** vazamento de dado ou credencial; **S2** indisponibilidade total; **S3** falha de integração ou processamento; **S4** degradação.

Fluxo: detecção → contenção (revogar credenciais, invalidar sessões, isolar integração) → avaliação de impacto por organização afetada → notificação (ANPD e titulares conforme a LGPD, quando aplicável) → correção → post-mortem sem busca de culpado, com ação preventiva registrada.

Gatilho automático de S1: detecção de reuso de refresh token, acesso cross-tenant negado pela RLS, ou credencial de provedor aparecendo em log.

---

## 11. Segurança no ciclo de desenvolvimento

Revisão obrigatória em PR que toque autenticação, autorização, criptografia, consulta SQL ou integração. Varredura de dependências e de segredos no CI. Testes de segurança na suíte: isolamento entre clientes, escalação de privilégio, expiração de token, rejeição de assinatura de webhook, redação de log, limites de upload. Dependências atualizadas em cadência mensal e imediatamente em caso de vulnerabilidade crítica.

---

## 12. Estado verificado na Fase 10 (22/12/2026)

Acréscimo factual: o que está comprovado por teste automatizado ou por execução real, e o que não está. As seções anteriores descrevem a política; esta registra a evidência.

**Comprovado por teste (suíte `services/api/internal/securitytest`, contra PostgreSQL e Redis reais):**

- As 206 rotas de `/api/v1` foram enumeradas a partir do roteador montado como no `main.go`: 7 são públicas (login, MFA de login, refresh, logout e o webhook de integração, autenticado por assinatura) e 199 respondem 401 sem credencial válida. Das 199, 190 exigem permissão RBAC (403 para usuário sem papel) e 9 são restritas à própria conta (`/auth/me`, sessões, MFA da conta, notificações).
- Cabeçalhos de segurança em toda resposta, inclusive de erro: `Content-Security-Policy`, `Strict-Transport-Security`, `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`, `Permissions-Policy`, `Cross-Origin-Opener-Policy`. Os dois primeiros estavam ausentes da API e foram acrescentados nesta fase.
- **Cabeçalhos do frontend (nginx), acrescentados em 24/12/2026.** `hermes.sylux.com.br` servia só `nosniff`, `X-Frame-Options` e `Referrer-Policy`, e os perdia nos estáticos (`add_header` em `location` cancela a herança do `server`). Agora o HTML e os estáticos levam também `Strict-Transport-Security: max-age=31536000; includeSubDomains` e `Content-Security-Policy` com `default-src 'self'`, `object-src 'none'`, `frame-ancestors 'none'`, `form-action 'self'`, `connect-src 'self'`, fontes restritas a `fonts.gstatic.com` e `script-src 'self'` mais o hash do único script embutido (o restaurador de `media` gerado pelo beasties). `style-src` mantém `'unsafe-inline'` porque o Angular injeta estilo de componente em tempo de execução. O `/api/` não recebe esses cabeçalhos: continua repassando os da própria API. **Acoplamento a registrar:** se uma atualização do Angular mudar aquele script embutido, o hash para de bater e a folha de estilo não é aplicada — conferir o hash contra o `index.html` publicado depois de cada atualização do frontend.
- CORS não reflete origem arbitrária, com ou sem credenciais; `HERMES_CORS_ORIGINS` com curinga passou a ser recusado na partida.
- Rotas públicas de autenticação limitam o corpo a 16 KiB (413). O teto global de corpo para as demais rotas (`httpx.BodyLimit`) está implementado e **aguarda uma linha de ligação no `main.go`**.
- Respostas de erro (inclusive pânico forçado) não trazem SQL, pilha, caminho de arquivo, token nem segredo.
- RLS: 51 tabelas com `client_id`, todas com RLS habilitada **e forçada** e política por escopo; para cada uma, um escopo restrito a um cliente não lê linha de outro. Tabela nova com `client_id` sem RLS faz o teste falhar.
- `/metrics` exige token (`HERMES_METRICS_TOKEN`, 32+ caracteres), fica desligado sem ele e não tem rótulo por cliente (`internal/platform/metrics`).
- Nenhum segredo no build do frontend: `infra/ci/scan-frontend-secrets.sh` varre o `dist` por nomes de variáveis sensíveis, padrões de chave e pelos valores reais do `.env` (executado localmente: 77 arquivos, nada encontrado).
- Backup com restauração ensaiada localmente, inclusive RLS e privilégios conferidos no banco restaurado: `docs/runbooks/backup-restore.md`.

**Lacunas declaradas:**

- **Rotação da chave de criptografia** (§4): o código tem uma única chave e nenhuma rotina de recifragem; `key_version` é gravado e nunca lido. Trocar `HERMES_ENCRYPTION_KEY` hoje torna ilegíveis os segredos de MFA, as credenciais de integração e os números de conta cifrados. Procedimento e consequências em `docs/runbooks/operacao.md`. Bloqueia produção com dado real.
- **Varredura de vulnerabilidades em dependências Go**: `govulncheck` não está instalado na máquina de desenvolvimento e não foi executado; o CI passou a ter uma tarefa informativa. `npm audit --omit=dev`: 0 vulnerabilidades. Há módulos Go diretos com atualização disponível (gin, pgx, go-redis, golang-jwt, x/crypto) ainda não avaliados por ferramenta.
- **Limite de tentativas de MFA (429)** e **renovação concorrente de sessão** não têm teste dedicado.
- **Nada disto foi verificado em ambiente remoto.** Não há `staging` nem `production` com serviços; cabeçalhos, TLS, proxy e cookies precisam ser conferidos no ambiente real no primeiro deploy (`docs/runbooks/deploy.md`).
- Metas de RPO/RTO (§9): **dispensadas por decisão de produto em 24/12/2026**, fora do passo a passo de go-live. A recomendação fundamentada segue em `docs/runbooks/rpo-rto.md`; não há backup de nenhum tipo em produção, conforme registrado em `docs/runbooks/go-live.md` (B4).

---

## 13. Adendo de 23/12/2026 · rotação de chave, aceite legal e cookies

### 13.1 Rotação da chave de criptografia — lacuna fechada

A Seção 12 registrava como bloqueio que "não existe rotação da chave de criptografia (trocar a chave
perde segredos de MFA, credenciais de integração e números de conta cifrados)". Deixou de existir.

O `crypto` passou a aceitar um **anel de chaves indexado por versão**: cifra sempre com a vigente e
decifra tentando a vigente e depois as anteriores, ou diretamente pela versão gravada na linha
(`OpenVersion`). `financial_accounts` ganhou a coluna de versão que faltava (migração `0032`), de modo
que as quatro colunas cifradas do sistema passaram a declarar com qual chave foram escritas.

O comando `hermesctl rotate-encryption-key` recifra em lotes transacionais e, para **cada linha**,
confere que a chave nova reabre exatamente o conteúdo original **antes** de gravar. Ao final reconta: se
sobrar qualquer linha na versão de origem, a rotação é marcada como falha na trilha
`encryption_key_rotations`. O modo `-dry-run` confere que toda linha cifrada do banco pode ser aberta
por alguma chave configurada e **para sem gravar** se alguma não puder.

Três propriedades que importam para segurança:

1. **Sem a chave anterior, a rotação é recusada antes de tocar no banco.** Não há caminho em que a
   ferramenta comece a recifrar e descubra no meio que não consegue decifrar.
2. **É reexecutável.** Interrompida, basta rodar de novo; o que já foi recifrado não é tocado. Índice
   único no banco garante uma rotação em andamento por vez.
3. **A conferência é por linha, não por amostra.** O custo é maior e é intencional: recifragem que
   corrompe silenciosamente um segredo de MFA só apareceria no próximo login do usuário.

Procedimento, janela de convivência das duas chaves e o ensaio executado estão em
[`docs/runbooks/operacao.md`](docs/runbooks/operacao.md#33-chave-de-criptografia).

**O que não mudou:** a chave continua sendo parte do backup. Banco restaurado sem a chave com que foi
escrito tem esses quatro dados perdidos, e a chave daquele backup precisa entrar como
`HERMES_ENCRYPTION_KEY_PREVIOUS` ao restaurar depois de uma rotação.

### 13.2 Prova de aceite dos documentos legais

O aceite guarda o **SHA-256 do texto aceito**, e não apenas o número da versão. O hash é calculado
pelo próprio banco a partir do corpo do documento, por gatilho, e nunca é informado pela aplicação:
não existe caminho para gravar documento cujo hash não corresponda ao texto, nem aceite que aponte
para um texto diferente do que estava em tela. Versão publicada é imutável — alterar significa
publicar nova versão, e o aceite anterior permanece registrado, vinculado ao texto exato de então.

A tabela de aceites é append-only por gatilho **e** por privilégio: `UPDATE` e `DELETE` são revogados
do papel da aplicação.

### 13.3 Cookies e armazenamento local

Não há cookie de publicidade, de rede social, de rastreamento entre sites nem de medição de audiência,
e não há pixel nem coletor de terceiro. O catálogo tem quatro itens, três deles estritamente
necessários, e um teste automatizado confere que o catálogo do código e a lista fechada esperada
coincidem: **item novo obriga a atualizar a política**.

A categoria necessária não é apresentada como escolha, porque não é: `CHECK (necessary)` no banco
mantém a coluna sempre verdadeira, justamente para que ninguém possa, no futuro, fingir que ela é
opcional. A recusa da categoria opcional tem efeito observável — o tema deixa de ser gravado e o valor
já gravado é removido do navegador na hora.

A manifestação é registrada em trilha append-only por navegador e, havendo login, por usuário. Mudar
de ideia **não apaga** a decisão anterior: ela é aposentada e permanece como histórico, que é o que
torna o consentimento auditável.

### 13.4 Acervo de originais em bucket

Quando o acervo fica no bucket nativo da Railway (`HERMES_STORAGE_DRIVER=bucket`), três propriedades
são mantidas:

- **O endereço continua sendo o conteúdo.** A chave do objeto deriva do SHA-256, e a leitura
  **reconfere o hash** antes de devolver o arquivo: objeto trocado no bucket vira `ErrCorrupted` em vez
  de conteúdo errado entregue ao usuário.
- **Objeto existente nunca é reescrito.** Antes de gravar, o driver confere se já existe objeto naquele
  endereço; se existir com tamanho divergente, recusa com `ErrCorrupted` em vez de sobrescrever.
- **A credencial não vaza.** A assinatura vai no cabeçalho `Authorization` e o segredo nunca entra em
  URL, log ou mensagem de erro. Há teste conferindo que uma recusa por credencial inválida não repete o
  segredo na mensagem.

O bucket é **privado**: a Railway não serve arquivo público, e o download passa sempre pela API
autenticada, que é também onde a permissão por carteira é aplicada. Não há URL assinada entregue ao
navegador — decisão da Fase 4, mantida.

A assinatura SigV4 é implementada no próprio repositório, sem SDK: são quatro operações (PUT, GET,
HEAD, DELETE) e o SDK da AWS traria cerca de quinze módulos para isso, logo depois de o projeto ter
limpado as vulnerabilidades de dependência. A implementação é verificada contra um gateway S3 real que
recusa assinatura inválida, e o cabeçalho produzido é conferido contra as credenciais de exemplo da
documentação oficial da AWS.
