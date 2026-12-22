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
