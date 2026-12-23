import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, TestRequest, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { afterEach, describe, expect, it } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { Assistant } from './assistant';
import { purposeInfo, validOutput } from './assistant.logic.spec';
import { AiStatus, Consent, Proposal, Run } from './assistant.model';

const ALL = ['ai.read', 'ai.use', 'ai.review', 'ai.consent', 'clients.read', 'documents.write', 'reconciliation.match'];
const CLIENT = '11111111-0000-4000-8000-000000000001';
const ENTITY = '22222222-0000-4000-8000-000000000002';

// Dados de exemplo: existem só neste teste.
const PURPOSES = [
  purposeInfo(),
  purposeInfo({
    key: 'reconciliation_suggestion', label: 'Sugestão de conciliação', forward: 'reconciliation_awaiting_review',
    forward_permission: 'reconciliation.match', destination: 'Ao aceitar, a sugestão entra na fila de revisão da conciliação.',
  }),
  purposeInfo({ key: 'anomaly_detection', label: 'Detecção de anomalias', entity_type: 'company', entity_label: 'Empresa', needs_period: true }),
];

function status(overrides: Partial<AiStatus> = {}): AiStatus {
  return { available: true, reason: null, provider: 'anthropic', model: 'claude-sonnet-5-5', consent_term_version: '2026-12-v1', purposes: PURPOSES, ...overrides };
}

function proposal(overrides: Partial<Proposal> = {}): Proposal {
  return {
    id: 'p1', client_id: CLIENT, client_name: 'Cliente de Teste', run_id: 'r1', purpose: 'transaction_classification',
    purpose_label: 'Classificação de transações', entity_type: 'transaction', entity_id: ENTITY, status: 'proposed',
    output: validOutput(), model: 'claude-sonnet-5-5', prompt_version: 'transaction_classification/v1', input_tokens: 1000,
    output_tokens: 500, estimated_cost_usd: '0.007000', requested_by: { id: 'u1', full_name: 'Ana Analista' }, decided_by: null,
    decided_at: null, decision_justification: null, forwarded: [], destination: 'A proposta fica registrada para consulta; a transação não é alterada.',
    forward: null, forward_permission: null, created_at: '2026-12-20T12:00:00Z', ...overrides,
  };
}

function run(overrides: Partial<Run> = {}): Run {
  return {
    id: 'r1', client_id: CLIENT, client_name: 'Cliente de Teste', purpose: 'transaction_classification',
    purpose_label: 'Classificação de transações', entity_type: 'transaction', entity_id: ENTITY, params: {}, status: 'queued',
    provider: 'anthropic', model: 'claude-sonnet-5-5', prompt_version: 'transaction_classification/v1', provider_calls: 0,
    input_tokens: null, output_tokens: null, estimated_cost_usd: null, failure_code: null, failure_reason: null,
    requested_by: { id: 'u1', full_name: 'Ana Analista' }, requested_at: '2026-12-20T12:00:00Z', started_at: null, finished_at: null,
    proposal_id: null, ...overrides,
  };
}

function consent(overrides: Partial<Consent> = {}): Consent {
  return {
    id: 'c1', client_id: CLIENT, client_name: 'Cliente de Teste', purpose: 'transaction_classification',
    purpose_label: 'Classificação de transações', term_version: '2026-12-v1', term_text: 'O cliente autoriza…',
    evidence_note: 'Aditivo de 10/12/2026.', active: true, granted_by: { id: 'u1', full_name: 'Ana Analista' },
    granted_at: '2026-12-10T12:00:00Z', revoked_by: null, revoked_at: null, revoke_reason: null, ...overrides,
  };
}

describe('Assistant · tela do assistente', () => {
  let fixture: ComponentFixture<Assistant>;
  let http: HttpTestingController;

  async function setup(permissions: string[] = ALL, url = '/'): Promise<void> {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([{ path: '**', children: [] }]),
        { provide: AuthService, useValue: { principal: signal({ permissions }), can: (p: string) => permissions.includes(p) } },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    await TestBed.inject(Router).navigateByUrl(url);
    fixture = TestBed.createComponent(Assistant);
    fixture.detectChanges();
  }

  const el = (): HTMLElement => fixture.nativeElement as HTMLElement;
  const text = (): string => (el().textContent ?? '').replace(/\s+/g, ' ');
  const one = (path: string, method = 'GET'): TestRequest => http.expectOne((r) => r.url === `${API_BASE_URL}${path}` && r.method === method);
  const button = (label: string): HTMLButtonElement => {
    const found = [...el().querySelectorAll<HTMLButtonElement>('button')].find((b) => (b.textContent ?? '').trim().includes(label));
    if (!found) {
      throw new Error(`botão não encontrado: ${label}`);
    }
    return found;
  };
  const type = (selector: string, value: string): void => {
    const input = el().querySelector<HTMLInputElement | HTMLTextAreaElement>(selector);
    if (!input) {
      throw new Error(`campo não encontrado: ${selector}`);
    }
    input.value = value;
    input.dispatchEvent(new Event('input'));
    fixture.detectChanges();
  };
  const submit = (): void => {
    el().querySelector('form')?.dispatchEvent(new Event('submit'));
    fixture.detectChanges();
  };

  /** Responde o estado e, quando pedida, a lista de clientes. */
  /**
   * Avança efeitos e microtarefas sem esperar a estabilidade: um recurso ainda carregando mantém a
   * aplicação instável, e `whenStable` só resolveria depois da resposta que o teste ainda vai dar.
   */
  async function pump(): Promise<void> {
    for (let i = 0; i < 3; i++) {
      fixture.detectChanges();
      await new Promise((resolve) => setTimeout(resolve));
    }
    fixture.detectChanges();
  }

  /** Responde o estado e, quando pedida, a lista de clientes. */
  async function boot(s: AiStatus = status()): Promise<void> {
    one('/ai/status').flush(s);
    await pump();
    // A lista de clientes só é pedida por quem tem clients.read.
    for (const pending of http.match((r) => r.url === `${API_BASE_URL}/clients`)) {
      pending.flush({ data: [{ id: CLIENT, legal_name: 'Cliente de Teste LTDA', trade_name: 'Cliente de Teste' }], page: { has_more: false } });
    }
    await pump();
  }

  afterEach(() => {
    fixture.destroy();
    http.verify();
  });

  it('carregando: esqueleto enquanto o estado não chega', async () => {
    await setup();
    expect(el().querySelector('hx-skeleton')).not.toBeNull();
    one('/ai/status').flush(status({ available: false, reason: 'Indisponível: provedor de IA não configurado.', provider: null, model: null }));
    await pump();
  });

  it('sem provedor: diz que está indisponível, lista as capacidades e não consulta mais nada', async () => {
    await setup();
    await boot(status({ available: false, reason: 'Indisponível: provedor de IA não configurado.', provider: null, model: null }));
    expect(text()).toContain('Indisponível: provedor de IA não configurado.');
    expect(text()).toContain('Assistente indisponível');
    expect(text()).toContain('nenhuma resposta é simulada');
    expect(text()).toContain('Classificação de transações');
    expect(el().querySelector('hx-tabs')).toBeNull();
    expect(el().querySelector('app-ai-proposals')).toBeNull();
    expect(el().querySelector('form')).toBeNull();
    http.expectNone(() => true); // nem propostas, nem clientes, nem consentimentos
  });

  it('erro ao ler o estado: mostra o detalhe e deixa tentar de novo', async () => {
    await setup();
    one('/ai/status').flush({ status: 500, title: 'Falha no servidor', detail: 'Estado indisponível agora.' }, { status: 500, statusText: 'x' });
    await pump();
    expect(text()).toContain('Estado indisponível agora.');
    button('Tentar de novo').click();
    fixture.detectChanges();
    await boot();
    one('/ai/proposals').flush({ data: [], page: { has_more: false } });
    await pump();
    expect(text()).toContain('anthropic');
  });

  it('fila de propostas: os cinco blocos estão sempre visíveis, com o aviso de revisão humana', async () => {
    await setup();
    await boot();
    const request = one('/ai/proposals');
    expect(request.request.params.get('status')).toBe('proposed');
    request.flush({ data: [proposal()], page: { has_more: false } });
    await pump();
    const card = el().querySelector('[data-proposal="p1"]') as HTMLElement;
    for (const block of ['Origem', 'Evidências', 'Critérios', 'Confiança', 'Limitações']) {
      expect(card.querySelector(`section[aria-label="${block}"]`), block).not.toBeNull();
    }
    const cardText = (card.textContent ?? '').replace(/\s+/g, ' ');
    expect(cardText).toContain('Análise da transação enviada.');
    expect(cardText).toContain('VENDA CARTAO');
    expect(cardText).toContain('Palavras da descrição.');
    expect(cardText).toContain('Média');
    expect(cardText).toContain('Só a descrição foi analisada.');
    expect(cardText).toContain('Proposta de IA, sujeita a revisão humana.');
    expect(cardText).toContain('a transação não é alterada');
    expect(cardText).toContain('claude-sonnet-5-5');
    expect(cardText).toContain('1 elemento(s) da resposta descartado(s) na conferência');
  });

  it('proposta sem algum dos cinco blocos não é exibida nem pode ser decidida', async () => {
    await setup();
    await boot();
    one('/ai/proposals').flush({ data: [proposal({ output: validOutput({ limitations: [] }) })], page: { has_more: false } });
    await pump();
    expect(text()).toContain('Proposta não exibida');
    expect(text()).toContain('Limitações');
    expect(text()).not.toContain('A descrição indica uma venda em cartão.');
    expect(() => button('Aceitar')).toThrow();
  });

  it('aceitar exige justificativa e registra a decisão; a proposta sai da fila de pendentes', async () => {
    await setup();
    await boot();
    one('/ai/proposals').flush({ data: [proposal()], page: { has_more: false } });
    await pump();
    button('Aceitar').click();
    fixture.detectChanges();
    submit();
    expect(text()).toContain('Informe a justificativa.');
    http.expectNone((r) => r.method === 'POST');

    type('hx-modal textarea', 'Classificação coerente com a descrição.');
    submit();
    const post = one('/ai/proposals/p1/accept', 'POST');
    expect(post.request.body).toEqual({ justification: 'Classificação coerente com a descrição.' });
    post.flush(proposal({ status: 'accepted', decided_by: { id: 'u1', full_name: 'Ana Analista' }, decided_at: '2026-12-21T12:00:00Z', decision_justification: 'Classificação coerente com a descrição.' }));
    await pump();
    expect(el().querySelector('[data-proposal="p1"]')).toBeNull();
    expect(el().querySelector('hx-modal')).toBeNull();
  });

  it('rejeitar chama a rota de rejeição; erro da API aparece no formulário', async () => {
    await setup();
    await boot();
    one('/ai/proposals').flush({ data: [proposal()], page: { has_more: false } });
    await pump();
    button('Rejeitar').click();
    fixture.detectChanges();
    type('hx-modal textarea', 'Não se aplica.');
    submit();
    one('/ai/proposals/p1/reject', 'POST').flush(
      { type: 'https://hermes.local/problems/ai_proposal_decided', title: 'Conflito de estado', status: 409, detail: 'Esta proposta já foi decidida.' },
      { status: 409, statusText: 'x' },
    );
    await pump();
    expect(text()).toContain('Esta proposta já foi decidida.');
    expect(el().querySelector('[data-proposal="p1"]')).not.toBeNull();
  });

  it('sem ai.review não oferece decisão; sem a permissão do módulo de destino só oferece rejeitar', async () => {
    await setup(['ai.read']);
    await boot();
    one('/ai/proposals').flush({ data: [proposal()], page: { has_more: false } });
    await pump();
    expect(() => button('Aceitar')).toThrow();
    expect(text()).toContain('Seu papel não decide propostas de IA');
    fixture.destroy();
    http.verify();
    TestBed.resetTestingModule();

    await setup(['ai.read', 'ai.review']);
    await boot();
    one('/ai/proposals').flush({
      data: [proposal({ purpose: 'reconciliation_suggestion', forward: 'reconciliation_awaiting_review', forward_permission: 'reconciliation.match' })],
      page: { has_more: false },
    });
    await pump();
    expect(button('Aceitar').disabled).toBe(true);
    expect(button('Rejeitar').disabled).toBe(false);
    expect(text()).toContain('reconciliation.match');
  });

  it('proposta decidida mostra quem decidiu, a justificativa e o encaminhamento', async () => {
    await setup(ALL, '/?situacao=accepted');
    await boot();
    const request = one('/ai/proposals');
    expect(request.request.params.get('status')).toBe('accepted');
    request.flush({
      data: [proposal({
        purpose: 'reconciliation_suggestion', status: 'accepted', decided_by: { id: 'u2', full_name: 'Rui Revisor' },
        decided_at: '2026-12-21T12:00:00Z', decision_justification: 'Mesmo valor e contraparte.', forwarded: [{ type: 'reconciliation_item', id: 'item-1' }],
      })],
      page: { has_more: false },
    });
    await pump();
    expect(text()).toContain('Aceita por Rui Revisor');
    expect(text()).toContain('Mesmo valor e contraparte.');
    expect(text()).toContain('Item aguardando revisão na conciliação');
    expect(el().querySelector('a[href="/conciliacao/itens/item-1"]')).not.toBeNull();
    expect(() => button('Aceitar')).toThrow();
  });

  it('vazio e erro da fila de propostas', async () => {
    await setup();
    await boot();
    one('/ai/proposals').flush({ data: [], page: { has_more: false } });
    await pump();
    expect(text()).toContain('Nenhuma proposta aguardando decisão');
    expect(text()).toContain('Nada é gerado sem pedido e sem consentimento do cliente.');
    button('Atualizar').click();
    fixture.detectChanges();
    one('/ai/proposals').flush({ status: 500, title: 'Falha no servidor', detail: 'Fila indisponível.' }, { status: 500, statusText: 'x' });
    await pump();
    expect(text()).toContain('Fila indisponível.');
  });

  it('solicitar análise: valida, envia só os campos da finalidade e mostra a situação do pedido', async () => {
    await setup(ALL, `/?aba=solicitar&finalidade=transaction_classification`);
    await boot();
    expect(text()).toContain('Dados enviados ao provedor: descrição da transação.');
    expect(text()).toContain('Mascarados antes do envio: CPF e CNPJ.');
    submit();
    expect(text()).toContain('Informe o identificador do registro.');
    http.expectNone((r) => r.method === 'POST');

    type('form input', ENTITY);
    await pump();
    submit();
    const post = one('/ai/analyses', 'POST');
    expect(post.request.body).toEqual({ purpose: 'transaction_classification', entity_id: ENTITY });
    post.flush(run(), { status: 202, statusText: 'Accepted' });
    await pump();
    expect(text()).toContain('Último pedido desta sessão');
    expect(text()).toContain('Na fila');

    button('Atualizar situação').click();
    fixture.detectChanges();
    one('/ai/analyses/r1').flush({ ...run({ status: 'succeeded', proposal_id: 'p1' }), sent_payload: {} });
    await pump();
    expect(text()).toContain('Proposta gerada');
    expect(button('Ver proposta')).toBeTruthy();
  });

  it('pedido sem consentimento: mostra a recusa do backend e o caminho para os consentimentos', async () => {
    await setup(ALL, `/?aba=solicitar&finalidade=transaction_classification&entidade=${ENTITY}`);
    await boot();
    submit();
    one('/ai/analyses', 'POST').flush(
      { type: 'https://hermes.local/problems/ai_consent_required', title: 'Conflito de estado', status: 409, detail: 'O cliente não tem consentimento vigente para enviar dados ao provedor de IA nesta finalidade.' },
      { status: 409, statusText: 'x' },
    );
    await pump();
    expect(text()).toContain('O cliente não tem consentimento vigente');
    expect(text()).not.toContain('Último pedido desta sessão');
    expect(button('Ver consentimentos')).toBeTruthy();
  });

  it('finalidade por empresa pede cliente, empresa e período', async () => {
    await setup(ALL, `/?aba=solicitar&finalidade=anomaly_detection&cliente=${CLIENT}`);
    await boot();
    const companies = one('/companies');
    expect(companies.request.params.get('client_id')).toBe(CLIENT);
    companies.flush({ data: [{ id: ENTITY, legal_name: 'Empresa de Teste LTDA', trade_name: null }], page: { has_more: false } });
    await pump();
    expect(el().querySelector('hx-date-range')).not.toBeNull();
    submit();
    expect(text()).toContain('Informe a empresa.');
    expect(text()).toContain('Informe o início do período.');
    http.expectNone((r) => r.method === 'POST');
  });

  it('sem ai.use a aba de pedido não é oferecida', async () => {
    await setup(['ai.read']);
    await boot();
    one('/ai/proposals').flush({ data: [], page: { has_more: false } });
    await pump();
    expect(text()).not.toContain('Solicitar análise');
  });

  it('consentimentos: uma linha por finalidade; registrar exige confirmação do termo e a evidência', async () => {
    await setup(ALL, `/?aba=consentimentos&cliente=${CLIENT}`);
    await boot();
    const list = one('/ai/consents');
    expect(list.request.params.get('client_id')).toBe(CLIENT);
    list.flush({ data: [consent()], page: { has_more: false } });
    await pump();
    const granted = el().querySelector('[data-purpose="transaction_classification"]') as HTMLElement;
    expect(granted.textContent).toContain('Consentimento vigente');
    expect(granted.textContent).toContain('Ana Analista');
    expect(granted.textContent).toContain('Aditivo de 10/12/2026.');
    const missing = el().querySelector('[data-purpose="reconciliation_suggestion"]') as HTMLElement;
    expect(missing.textContent).toContain('Sem consentimento');

    (missing.querySelector('button') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(text()).toContain('O cliente autoriza…');
    expect(text()).toContain('2026-12-v1');
    submit();
    expect(text()).toContain('Confirme a autorização do cliente para registrar.');
    http.expectNone((r) => r.method === 'POST');

    (el().querySelector('hx-modal input[type="checkbox"]') as HTMLInputElement).click();
    fixture.detectChanges();
    type('hx-modal textarea', 'Aditivo contratual de 15/12/2026, cláusula 3.');
    submit();
    const post = one('/ai/consents', 'POST');
    expect(post.request.body).toEqual({
      client_id: CLIENT, purpose: 'reconciliation_suggestion', term_version: '2026-12-v1',
      evidence_note: 'Aditivo contratual de 15/12/2026, cláusula 3.',
    });
    post.flush(consent({ id: 'c2', purpose: 'reconciliation_suggestion' }), { status: 201, statusText: 'Created' });
    await pump();
    one('/ai/consents').flush({ data: [consent(), consent({ id: 'c2', purpose: 'reconciliation_suggestion' })], page: { has_more: false } });
    await pump();
    expect(el().querySelector('[data-purpose="reconciliation_suggestion"]')?.textContent).toContain('Consentimento vigente');
  });

  it('revogar consentimento exige motivo', async () => {
    await setup(ALL, `/?aba=consentimentos&cliente=${CLIENT}`);
    await boot();
    one('/ai/consents').flush({ data: [consent()], page: { has_more: false } });
    await pump();
    button('Revogar').click();
    fixture.detectChanges();
    submit();
    expect(text()).toContain('Informe o motivo.');
    type('hx-modal textarea', 'Pedido do cliente por e-mail.');
    submit();
    const post = one('/ai/consents/c1/revoke', 'POST');
    expect(post.request.body).toEqual({ reason: 'Pedido do cliente por e-mail.' });
    post.flush(consent({ active: false, revoked_at: '2026-12-21T12:00:00Z', revoke_reason: 'Pedido do cliente por e-mail.' }));
    await pump();
    one('/ai/consents').flush({ data: [consent({ active: false, revoked_at: '2026-12-21T12:00:00Z', revoked_by: { id: 'u1', full_name: 'Ana Analista' }, revoke_reason: 'Pedido do cliente por e-mail.' })], page: { has_more: false } });
    await pump();
    const row = el().querySelector('[data-purpose="transaction_classification"]') as HTMLElement;
    expect(row.textContent).toContain('Sem consentimento');
    expect(row.textContent).toContain('Pedido do cliente por e-mail.');
  });

  it('sem ai.consent a tela mostra os consentimentos mas não oferece registrar nem revogar', async () => {
    await setup(['ai.read', 'clients.read'], `/?aba=consentimentos&cliente=${CLIENT}`);
    await boot();
    one('/ai/consents').flush({ data: [consent()], page: { has_more: false } });
    await pump();
    expect(() => button('Revogar')).toThrow();
    expect(() => button('Registrar consentimento')).toThrow();
    expect(text()).toContain('Seu papel não registra nem revoga consentimentos');
  });

  it('histórico e uso: tokens e custo desconhecidos são travessão; orçamento por cliente', async () => {
    await setup(ALL, '/?aba=historico');
    await boot();
    one('/ai/usage').flush({
      month: '2026-12', monthly_token_budget: 2000,
      rows: [{ client_id: CLIENT, client_name: 'Cliente de Teste', purpose: 'transaction_classification', purpose_label: 'Classificação de transações', analyses: 2, succeeded: 1, provider_calls: 2, input_tokens: 1000, output_tokens: 500, estimated_cost_usd: '0.007000' }],
      clients: [{ client_id: CLIENT, client_name: 'Cliente de Teste', tokens_used: 1500 }],
    });
    one('/ai/analyses').flush({
      data: [run(), run({ id: 'r2', status: 'blocked', failure_reason: 'O consentimento do cliente para esta finalidade não está vigente.' })],
      page: { has_more: false },
    });
    await pump();
    expect(text()).toContain('1.500 de 2.000 tokens do orçamento mensal');
    expect(text()).toContain('0,0070');
    expect(text()).toContain('— / —');
    expect(text()).toContain('Bloqueada');
    expect(text()).toContain('O consentimento do cliente para esta finalidade não está vigente.');
    expect(text()).toContain('Há análise na fila ou em execução');
  });

  it('uso vazio: explica a ausência sem número inventado', async () => {
    await setup(ALL, '/?aba=historico&mes=2026-11');
    await boot();
    const usage = one('/ai/usage');
    expect(usage.request.params.get('month')).toBe('2026-11');
    usage.flush({ month: '2026-11', monthly_token_budget: 2000, rows: [], clients: [] });
    one('/ai/analyses').flush({ data: [], page: { has_more: false } });
    await pump();
    expect(text()).toContain('Sem uso no mês');
    expect(text()).toContain('Nenhuma análise');
    expect(text()).not.toContain('0,00');
  });
});
