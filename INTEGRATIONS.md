# INTEGRATIONS.md

**Hermes · Arquitetura de integrações e matriz de provedores**
Versão 0.1 · Fase 1.

> **Declaração de limitação, exigida pela Seção 2 da especificação.**
> Nenhuma integração foi implementada, autenticada ou testada. Nenhuma credencial foi fornecida. Nenhuma documentação oficial de provedor foi consultada nesta sessão — não há acesso de rede verificado a este repositório no momento da redação.
> Toda informação por provedor neste documento está marcada como **A VERIFICAR**. O que aparece em "nota preliminar" é hipótese de trabalho para orientar a investigação, **não** fato confirmado, e não pode ser usado para dimensionar prazos, custos ou promessas ao cliente antes da verificação na documentação oficial.
> A lista de provedores da Seção 6 representa alvos de investigação, **não contratos ou acessos confirmados da LF Gestão Financeira.**

---

## 1. Princípio estrutural

Integração **nunca** entra em regra de negócio. O núcleo financeiro conhece apenas a interface `ProviderAdapter` e as estruturas canônicas. Trocar, adicionar ou remover um provedor não toca o núcleo (Princípio 12).

```
Provedor externo
   │  HTTP / OAuth2 / webhook
┌──▼────────────────────────┐
│  ProviderAdapter          │  ← um por provedor, isolado
│  (contrato padronizado)   │
└──┬────────────────────────┘
   │  payload bruto preservado em raw_records
┌──▼────────────────────────┐
│  Normalizador             │  ← mapeia para estruturas canônicas
└──┬────────────────────────┘
   │  transactions · payment_fees · financial_movements
┌──▼────────────────────────┐
│  Núcleo financeiro        │  ← não sabe qual provedor originou o dado
└───────────────────────────┘
```

---

## 2. O contrato

```go
type ProviderAdapter interface {
    Key() string
    Capabilities() Capabilities

    Authenticate(ctx context.Context, cfg AuthConfig) (Credential, error)
    RefreshCredential(ctx context.Context, c Credential) (Credential, error)
    TestConnection(ctx context.Context, c Credential) (ConnectionReport, error)
    Revoke(ctx context.Context, c Credential) error

    FetchAccounts(ctx context.Context, c Credential) ([]RawRecord, error)
    FetchTransactions(ctx context.Context, c Credential, w Window) (Page[RawRecord], error)
    FetchCharges(ctx context.Context, c Credential, w Window) (Page[RawRecord], error)
    FetchFees(ctx context.Context, c Credential, w Window) (Page[RawRecord], error)
    FetchHistory(ctx context.Context, c Credential, w Window) (Page[RawRecord], error)

    VerifyWebhook(ctx context.Context, r *http.Request, secret []byte) error
    ParseWebhook(ctx context.Context, body []byte) ([]RawRecord, error)

    RateLimitPolicy() RateLimitPolicy
    Normalize(rec RawRecord) (Canonical, error)
}
```

### 2.1 Capacidades declaradas, não presumidas

```go
type Capabilities struct {
    Accounts, Transactions, Charges, Fees        bool
    BankStatements, Balances, Settlements        bool
    Webhooks, HistoricalBackfill, Refunds        bool
    WriteOperations                              bool  // falso por padrão
    MaxHistoryDays                               int   // 0 = desconhecido
    SupportsIncrementalCursor                    bool
}
```

**Regra absoluta:** operação não suportada retorna `ErrCapabilityUnsupported`. Nunca um array vazio que se confunde com "não há dados", nunca um valor sintético. A UI mostra a capacidade como indisponível, com a razão.

### 2.2 Escrita externa

`WriteOperations` nasce `false` em todo adaptador. Habilitar exige: capacidade declarada pelo provedor, autorização humana registrada em `activity_logs`, e passagem pelo fluxo de autorização de contestação (Seção 16). **Nenhuma operação financeira externa é executada automaticamente.**

---

## 3. Máquina de estados da conexão

```
available → not_configured → awaiting_auth → connecting → connected
                                   │             │            │
                                   │             └→ connection_error
                                   │                          │
                                   ↓                          ↓
                              auth_expired ←────────────── syncing
                                   │                          │
                                   └──────→ disconnected ←────┘
                                                 │
                                            suspended
```

| Estado | Significado | Como se entra |
|---|---|---|
| `available` | Adaptador existe no catálogo | Registro do provedor |
| `not_configured` | Nenhuma credencial | Integração criada |
| `awaiting_auth` | Aguardando o usuário concluir OAuth/consentimento | Início do fluxo |
| `connecting` | Validando credencial | `TestConnection` em andamento |
| `connected` | **Comunicação real confirmada** | `TestConnection` bem-sucedido |
| `syncing` | Sincronização em execução | Job iniciado |
| `connection_error` | Falha de comunicação | Erro de rede/5xx persistente |
| `auth_expired` | Token expirado ou revogado | 401/403 ou `expires_at` vencido |
| `disconnected` | Desconectado pelo operador | Ação humana |
| `suspended` | Bloqueado por limite, custo ou decisão administrativa | Ação administrativa |

**`connected` jamais é gravado por configuração, seed, migração ou mock.** Auditado em `activity_logs`.

---

## 4. Motor de sincronização

1. **Agendamento** — por `sync_interval_seconds`, com jitter para evitar rajadas.
2. **Lock distribuído** — `SET integration:{id}:lock NX EX` no Redis impede execução concorrente.
3. **Janela incremental** — cursor por `updated_at` ou cursor nativo do provedor; `full` apenas em backfill explícito.
4. **Paginação** — sempre até o fim da página; interrupção grava cursor parcial e status `partial`.
5. **Preservação** — todo payload vai íntegro para `raw_records` antes de qualquer transformação.
6. **Normalização** — produz canônicos; registro rejeitado vai para `integration_syncs.records_rejected` com motivo, nunca descartado em silêncio.
7. **Idempotência** — `UNIQUE (organization_id, source_system, source_record_id)` torna reprocessamento seguro.
8. **Retentativa** — backoff exponencial (1s, 4s, 16s, 64s, 256s), máximo 5 tentativas, depois dead-letter com notificação.
9. **Rate limit** — token bucket por provedor e por integração, baseado em `RateLimitPolicy()`; `429` respeita `Retry-After`.

### 4.1 Webhooks

Endpoint por provedor: `POST /api/v1/webhooks/{provider_key}`. Assinatura verificada **antes** de qualquer processamento; falha grava `signature_valid = false` e responde 401 sem processar. Resposta 2xx imediata, processamento assíncrono. Deduplicação por `UNIQUE (integration_id, provider_event_id)`. Webhook **complementa** a sincronização agendada; nunca a substitui, porque entrega não é garantida.

---

## 5. Credenciais

Cifradas com AES-256-GCM e chave envelopada, com `key_version` para rotação. Nunca trafegam para o frontend, nunca aparecem em log, exceção ou mensagem de erro. Redação obrigatória no logger. OAuth usa `state` com validação CSRF e PKCE quando disponível. Refresh automático antes do vencimento; falha de refresh move para `auth_expired` e notifica. Revogação local apaga a credencial e, quando o provedor suportar, chama o endpoint de revogação. Detalhes em SECURITY.md.

---

## 6. Matriz de provedores — plano de investigação

### 6.1 Status geral

| # | Provedor | Categoria | Prioridade | Status da investigação | Credencial disponível |
|---|---|---|---|---|---|
| 1 | Conta Azul | ERP / gestão | **Fase 5 — alvo primário** | A VERIFICAR | Desconhecida (Q-05) |
| 2 | Asaas | Cobrança / pagamentos | **Fase 5 — alvo primário** | A VERIFICAR | Desconhecida (Q-05) |
| 3 | Stripe | Gateway | Fase 5+ | A VERIFICAR | Não |
| 4 | Mercado Pago | Gateway / intermediador | Fase 5+ | A VERIFICAR | Não |
| 5 | Pagar.me | Gateway / adquirência | Fase 5+ | A VERIFICAR | Não |
| 6 | Pluggy | Agregador Open Finance | Fase 5+ | A VERIFICAR | Não |
| 7 | Belvo | Agregador Open Finance | Fase 5+ | A VERIFICAR | Não |
| 8 | Open Finance Brasil | Ecossistema regulado | Fase 5+ | A VERIFICAR | Não |
| 9 | Instituições com API empresarial | Bancos | Posterior | A VERIFICAR | Não |

### 6.2 Ficha de investigação obrigatória

Cada provedor recebe um arquivo `docs/providers/{provider_key}.md` preenchido **somente com informação verificada na documentação oficial**, com URL e data de consulta:

```
Provedor · Data da consulta · URL da documentação oficial
1.  Autenticação: tipo, fluxo, escopos, validade do token, renovação
2.  Endpoints relevantes (transações, cobranças, taxas, liquidações, contas)
3.  Webhooks: eventos, assinatura, retentativa, garantias de entrega
4.  Permissões e níveis de acesso
5.  Limites de requisição e política de 429
6.  Dados efetivamente acessíveis (campo a campo)
7.  Profundidade do histórico disponível
8.  Dados de taxas: existem? em que granularidade?
9.  Dados bancários: existem? sob que condição?
10. Limitações comerciais (plano mínimo, contrato, parceria)
11. Necessidade de homologação / certificação
12. Custos de utilização, quando públicos
13. Ambiente de sandbox: existe? como obter?
14. O que este provedor NÃO fornece
```

O item 14 é obrigatório. A especificação adverte: não assuma que todas as plataformas fornecem as mesmas informações, nem que acesso à API significa acesso a dados bancários ou contratuais.

### 6.3 Notas preliminares — hipóteses, não fatos

**Conta Azul** — ERP brasileiro; a expectativa é obter vendas, contas a pagar/receber e clientes, úteis como *lado do negócio* na conciliação. *Preliminar: possivelmente OAuth2 com aprovação de aplicação.* **A VERIFICAR.**

**Asaas** — plataforma de cobrança; expectativa de cobranças, pagamentos, estornos e taxas — útil como *lado da cobrança*. *Preliminar: possivelmente autenticação por API key e webhooks por evento.* **A VERIFICAR.**

Juntos, Conta Azul e Asaas cobrem os passos 1 e 2 do exemplo de conciliação da Seção 9, razão de serem o alvo da Fase 5.

**Stripe, Mercado Pago, Pagar.me** — gateways/adquirentes; o dado crítico para a auditoria de taxas é o **detalhamento de MDR, antecipação e parcelamento por transação**, cuja granularidade varia por provedor e plano. **A VERIFICAR por provedor.**

**Pluggy e Belvo** — agregadores de Open Finance. O dado crítico é: instituições efetivamente suportadas, profundidade de extrato, frequência de atualização, modelo de consentimento e renovação, e custo por item conectado. **A VERIFICAR.**

**Open Finance Brasil** — participação direta no ecossistema regulado envolve requisitos regulatórios, certificação e papéis institucionais que **podem inviabilizar acesso direto** por um software house ou por uma consultoria financeira. Por isso os agregadores são investigados como caminho primário e o acesso direto como hipótese a validar — inclusive juridicamente. **A VERIFICAR com assessoria regulatória.**

---

## 7. Conectividade bancária — regras rígidas

1. **Nunca** usar raspagem de internet banking como substituto de integração oficial.
2. **Nunca** solicitar, transmitir ou armazenar senhas bancárias do cliente.
3. O compartilhamento de dados é autorizado pelo cliente pelos mecanismos aplicáveis do provedor, com consentimento registrado: quem autorizou, quando, escopo, validade e como revogar.
4. A UI mostra quais instituições estão **efetivamente** disponíveis para conexão, consultando o catálogo do agregador em tempo real — nunca uma lista estática que sugira cobertura inexistente.
5. Consentimento expirado move a integração para `auth_expired` e **interrompe a sincronização**; dados já coletados permanecem, novos não são buscados.

---

## 8. Central de integrações (UI)

Catálogo com: provedor, categoria, descrição, status (os dez acima), tipo de autenticação, última sincronização, próxima sincronização, quantidade de registros, erros, histórico, permissões concedidas, e os botões Testar conexão, Sincronizar agora, Desconectar, Configurações e Documentação.

Exibição honesta exigida pela Seção 6:
- Provedor sem credencial aparece como `not_configured`, nunca como conectado.
- Capacidade não suportada aparece riscada, com a razão.
- "Última sincronização" mostra a data real ou "nunca".
- Erro mostra a mensagem real e a ação sugerida, não um aviso genérico.

---

## 9. Ordem de implementação

| Etapa | Entrega | Critério de conclusão |
|---|---|---|
| 5.0 | Framework de adaptadores, registro, cofre de credenciais, motor de sync, receptor de webhooks, UI da central | Suíte de contrato passa com adaptador de referência; nenhum provedor real marcado como conectado |
| 5.1 | Investigação documentada de Conta Azul e Asaas | Fichas completas, incluindo o item 14 |
| 5.2 | Adaptador Conta Azul | Autentica com credencial real; sincroniza; normaliza; reprocessa sem duplicar |
| 5.3 | Adaptador Asaas | Idem, mais webhook com assinatura verificada |
| 5.4 | Investigação de agregadores e Open Finance | Fichas completas, viabilidade e custos |
| 5.5 | Adaptador de agregador bancário | Conforme viabilidade apurada em 5.4 |

As etapas 5.2 e 5.3 **dependem de credenciais reais** (Q-05). Sem elas, a entrega para até o ponto de "adaptador implementado e testado contra suíte de contrato", e isso será declarado exatamente assim — nunca como "integração concluída".

---

## 10. Testes de integração

Suíte de contrato comum, executada contra todo adaptador: autenticação com credencial inválida retorna erro tipado; `TestConnection` falha sem credencial; paginação percorre todas as páginas; reprocessar a mesma janela não cria duplicata; token expirado dispara refresh e, se falhar, `auth_expired`; `429` respeita `Retry-After`; webhook com assinatura inválida é rejeitado; webhook duplicado é ignorado; capacidade não suportada retorna `ErrCapabilityUnsupported`; payload bruto é persistido antes da normalização; sincronização interrompida retoma do cursor sem perder nem duplicar registros.
