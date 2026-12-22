# IMPLEMENTATION_PLAN.md

**Hermes · Plano de implementação**
Versão 0.1 · 17 de dezembro de 2026.
Segue a estratégia de dez fases da Seção 25 e a ordem de prioridade da Seção 27, que **não será invertida por conveniência de implementação**.

---

## 1. Regras do plano

1. Nenhuma fase crítica começa sem que a anterior passe no seu portão de saída.
2. Uma funcionalidade só é "concluída" com os treze critérios da Seção 24 atendidos: interface, regra de negócio, validação, persistência, integração real quando aplicável, tratamento de erro, estado de carregamento, estado vazio, feedback, permissões, testes, conformidade com o Design System e funcionamento no Chrome.
3. Antes de cada módulo apresenta-se: objetivo, escopo, dependências, componentes afetados, endpoints, estrutura de dados, regras de negócio, critérios de aceite e riscos (Seção 26).
4. Ao fim de cada fase apresenta-se: o que foi implementado, o que está funcional, o que depende de credenciais, o que depende de terceiros, testes executados e aprovados, problemas, pendências e próxima etapa.
5. `PROGRESS.md` é atualizado continuamente, não ao final.
6. Tarefa que ainda depende de implementação **não** é marcada como concluída.

---

## FASE 1 — Diagnóstico ✅ concluída

**Entregue:** inventário da raiz, estado do versionamento, ambiente local, extração integral do Design System, análise das duas versões da marca, e os oito documentos mestres (ARCHITECTURE, DESIGN_SYSTEM, DATABASE_SCHEMA, INTEGRATIONS, SECURITY, IMPLEMENTATION_PLAN, BUSINESS_RULES, API_SPECIFICATION).

**Constatação principal:** repositório greenfield, sem commits e sem código. Não há arquitetura prévia nem risco de incompatibilidade.

**Limitações registradas:** Go ausente no ambiente; marca disponível apenas em JPEG raster; nenhuma credencial de provedor; nenhuma documentação oficial de provedor consultada.

**Portão de saída:** aprovação dos documentos e resposta a Q-01 e Q-07.

---

## FASE 2 — Fundação

**Objetivo:** aplicação executável ponta a ponta, com autenticação real e nenhuma funcionalidade de negócio.

**Escopo:** repositório estruturado conforme ARCHITECTURE §4; `.gitignore`, `.editorconfig`, commit inicial; Angular 22 via CLI oficial (sem Vite paralelo), roteamento, interceptors, guards; Go + Gin com configuração, logger estruturado, pool PostgreSQL, cliente Redis, middlewares (request-id, recover, CORS, rate limit); `docker-compose` local com PostgreSQL e Redis; migrações 0001 a 0005 (organizations, users, roles, permissions, sessions, activity_logs) com RLS ativa; login, MFA TOTP, refresh com rotação, RBAC aplicado no backend; health checks; CI com lint, build e teste; os cinco serviços provisionados na Railway nos três ambientes.

**Dependências:** instalar Go 1.23+ (R-01); Q-01 e Q-07 respondidas.

**Critérios de aceite:** `docker compose up` sobe o ambiente local; usuário faz login com MFA; rota protegida nega sem permissão; RLS bloqueia acesso cross-tenant em teste automatizado; `/readyz` verifica versão de migração; deploy em `development` responde.

**Riscos:** R-01 (bloqueante), Q-01 (bloqueante).

---

## FASE 3 — Design System

**Objetivo:** biblioteca de componentes Sylux implementada e verificável.

**Escopo:** `tokens.css` com os nomes do checklist; carregamento único de Inter, Chakra Petch e IBM Plex Mono; dois temas (Hermes Ink e Hermes Paper) com alternância persistida; superfícies de vidro, grão e vinheta; a biblioteca listada em DESIGN_SYSTEM §8; AppShell com nav flutuante e navegação dos 19 módulos; motion com GSAP (transições de página, revelação por linha), Anime.js (microinterações) e Three.js restrito a superfícies pontuais; `prefers-reduced-motion` e `hover:none`; página de catálogo de componentes para revisão visual.

**Dependências:** Fase 2; Q-06 (vetor da marca) — se não houver, placeholder marcado como provisório.

**Critérios de aceite:** todo componente nos dois temas com estados de carregamento, vazio, erro, desabilitado e foco por teclado; nenhum valor cromático literal fora de `tokens.css`; checklist do PDF aplicado em revisão; `prefers-reduced-motion` reduz transições a 0,01ms; nenhuma biblioteca de animação disputa o mesmo elemento.

**Riscos:** R-03, R-04, R-09.

---

## FASE 4 — Núcleo financeiro (Prioridade 1)

> Situação em 22/12/2026: implementada na branch `fase-4-nucleo-financeiro`; critérios de aceite cobertos por testes automatizados. Falta validar as telas no navegador contra a API real. Detalhes em `PROGRESS.md`.

**Objetivo:** dado financeiro entra, é preservado, normalizado e rastreável. **A fase mais importante do produto.**

**Escopo:** migrações do cadastro, do núcleo e da ingestão; CRUD de clientes, empresas e contas financeiras com isolamento; upload múltiplo; parsers OFX, CSV, XLSX, XLS e PDF; OCR para digitalizados; detecção de formato; pré-visualização; mapeamento de colunas; validação; detecção de duplicidade; staging com promoção transacional; `raw_records` imutável; idempotência; exportação CSV, XLSX e PDF; histórico e reprocessamento; dashboard executivo alimentado **apenas** por dado real, com estados vazios.

**Dependências:** Fases 2 e 3; Q-02 (storage); Q-04 (OCR); Q-08 (retenção).

**Critérios de aceite:** importar o mesmo arquivo duas vezes não duplica nada; arquivo inválido não contamina a base; toda transação aponta para seu `raw_record`; precisão decimal validada em teste com valores de borda; dashboard sem dados mostra estado vazio e nunca zero decorativo; exportação reflete exatamente os filtros aplicados.

**Riscos:** R-05, R-08, R-10.

---

## FASE 5 — Integrações prioritárias (Prioridade 2)

**Objetivo:** framework de adaptadores e os dois provedores prioritários.

**Escopo:** conforme INTEGRATIONS §9 — framework, cofre de credenciais, motor de sincronização, receptor de webhooks, central de integrações com os dez estados; investigação documentada de Conta Azul e Asaas; adaptadores; depois investigação de agregadores e Open Finance.

**Dependências:** Fase 4; **Q-05 (credenciais reais) é bloqueante para declarar qualquer integração funcional.**

**Critérios de aceite:** suíte de contrato passa para todo adaptador; `connected` só após `TestConnection` real; sincronização interrompida retoma sem perder nem duplicar; webhook com assinatura inválida é rejeitado; capacidade não suportada aparece como indisponível com a razão; nenhuma credencial em log ou resposta de API.

**Riscos:** R-02 (alto), R-06 (alto).

**Declaração honesta prevista:** sem credenciais, a entrega para em "adaptador implementado e testado contra suíte de contrato" — e será comunicada exatamente nesses termos.

---

## FASE 6 — Conciliação (Prioridade 3)

**Objetivo:** motor de correspondência determinístico e auditável.

**Escopo:** correspondência exata e aproximada com os treze critérios ponderados; pontuação de confiança; os sete estados; detecção de duplicidade e de ausência; fila de revisão humana; associação e desassociação manual com justificativa; versionamento de engine e ruleset; UI de conciliação lado a lado.

**Dependências:** Fases 4 e 5 (ou Fase 4 apenas, usando dados importados por arquivo).

**Critérios de aceite:** BR-020 a BR-030 cobertas por teste; registro ambíguo nunca associado automaticamente; reexecutar a mesma conciliação com a mesma versão produz resultado idêntico; toda associação tem justificativa e é reversível com histórico.

---

## FASE 7 — Auditoria e vazamento (Prioridade 3)

**Objetivo:** motor de auditoria por evidências e os treze detectores de vazamento.

**Escopo:** regras contratuais aplicadas por vigência; análise de taxas, multas, juros e encargos; estrutura de achado com os doze campos; as nove classificações; anexo de evidências; aprovação; fluxo de contestação com autorização obrigatória; detectores de vazamento com estágios exclusivos; indicadores segregados.

**Dependências:** Fase 6; Fase 8 parcial (cláusulas contratuais são fonte do valor esperado).

**Critérios de aceite:** BR-040 a BR-065 cobertas por teste; `irregular_confirmed` impossível sem evidência e revisão; nenhuma soma cruza estágios; contestação não envia sem autorização; achado sem base documental é classificado como tal e nunca como indevido.

---

## FASE 8 — Documentos e tributação (Prioridade 4)

**Objetivo:** biblioteca documental com extração referenciada e legislação versionada.

**Escopo:** biblioteca de documentos com original preservado; extração de valores, percentuais, multas, prazos, juros, condições de cancelamento, reajuste e encerramento, com referência a página e trecho; contratos, aditivos e cláusulas versionadas; perfil tributário por empresa; `tax_rules` com os doze campos; alertas de alteração legislativa; módulo de análise tributária com a ressalva de apoio.

**Dependências:** Fase 4; Q-08.

**Critérios de aceite:** original nunca alterado; toda extração referencia documento e trecho quando possível; regra sem vigência válida não produz conclusão; nenhum regime tributário presumido; alteração de cláusula sinaliza achados que a usaram.

---

## FASE 9 — Inteligência artificial (Prioridade 5)

**Objetivo:** camada auxiliar sobre um núcleo já confiável.

**Escopo:** interpretação de documentos, classificação de transações, detecção de anomalias, sugestão de conciliação, resumo de auditoria, organização de evidências, rascunho de fundamentação e elaboração assistida de relatórios — tudo com origem, evidências, critérios, confiança e limitações.

**Dependências:** Fases 6, 7 e 8 estáveis; Q-03.

**Critérios de aceite:** BR-100 a BR-106 cobertas por teste; permissão de escrita em tabela financeira negada no banco; toda sugestão entra como proposta revisável; toda chamada registrada em `activity_logs`.

---

## FASE 10 — Produção

**Objetivo:** operar com segurança, desempenho e recuperação comprovados.

**Escopo:** suíte completa (unitários, integração, e2e no Chrome, segurança, performance, integridade financeira); testes específicos da Seção 24 — duplicidade, importação repetida, diferença de valores, precisão decimal, conciliação ambígua, falha de integração, expiração de token, sincronização interrompida, isolamento entre clientes, reprocessamento de fila; otimização de consulta e índices; monitoramento, métricas e alertas; backup com **restauração testada**; runbooks; deploy em produção com verificação real de disponibilidade.

**Critérios de aceite:** CI verde em todas as suítes; restauração de backup testada e documentada; `/readyz` verde nos três ambientes; nenhum segredo em build de frontend; deploy não é declarado concluído sem verificação de disponibilidade real dos serviços.

---

## 2. Dependências entre fases

```
F1 Diagnóstico ✅
 └→ F2 Fundação ──→ F3 Design System
      └→ F4 Núcleo financeiro ──┬→ F5 Integrações
                                ├→ F6 Conciliação ──→ F7 Auditoria e vazamento
                                └→ F8 Documentos e tributação ──┘
                                                       └→ F9 IA ──→ F10 Produção
```

F3 pode avançar em paralelo a F4 após a fundação. F8 alimenta F7 e deve ter as cláusulas contratuais prontas antes da auditoria de taxas por contrato.

---

## 3. Bloqueios ativos

| Bloqueio | Fase | Responsável |
|---|---|---|
| Go 1.23+ não instalado (R-01) | F2 | Ambiente de desenvolvimento |
| Conta Railway e credenciais (Q-01) | F2 | Sylux |
| Modelo de tenancy: SaaS ou instância única (Q-07) | F2 | Produto |
| Vetor da marca (Q-06) | F3 | Sylux |
| Storage de documentos (Q-02) | F4 | Infraestrutura |
| Motor de OCR (Q-04) | F4 | Técnico |
| Prazo de retenção (Q-08) | F4 | Jurídico |
| Credenciais de provedor (Q-05) | F5 | LF Gestão Financeira |
| Provedor de IA e orçamento (Q-03) | F9 | Produto |

---

## 4. Definição de sucesso (Seção 28)

A Fase 10 só termina quando um operador da LF Gestão Financeira consegue, de ponta a ponta: cadastrar cliente, configurar informações financeiras, conectar plataformas autorizadas, importar extratos e documentos, sincronizar dados externos, correlacionar transações, identificar divergências, auditar taxas, analisar contratos, identificar potenciais cobranças indevidas, detectar vazamentos, consultar regras tributárias, gerar evidências, preparar contestações, obter aprovação humana, acompanhar a recuperação e gerar relatórios completos — **com o sistema capaz de explicar, para cada número, de onde veio, como se chegou a ele e qual documentação o sustenta.**
