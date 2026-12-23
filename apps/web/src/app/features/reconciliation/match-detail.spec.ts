import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, TestRequest, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { MatchDetail } from './match-detail';
import { CRITERION_KEYS, Candidate, Criterion, ItemDetail, RecordRef } from './reconciliation.model';

const BASE = `${API_BASE_URL}/reconciliation`;
const ITEM_URL = `${BASE}/items/item-1`;
const ALL = ['reconciliation.read', 'reconciliation.run', 'reconciliation.match', 'reconciliation.approve'];

// Dados de exemplo: existem só neste teste.
function record(kind: 'transaction' | 'movement', overrides: Partial<RecordRef> = {}): RecordRef {
  return {
    kind,
    id: kind === 'transaction' ? 't1' : 'm1',
    company_id: 'e1',
    company_name: 'Empresa de Teste Ltda',
    financial_account_id: 'conta-1',
    account_name: 'Conta movimento',
    institution_name: 'Banco de Teste',
    direction: 'inflow',
    currency: 'BRL',
    amount: '100.000000',
    net_amount: null,
    fee_amount: null,
    occurred_at: '2026-03-10T15:00:00Z',
    settled_at: null,
    description: 'Venda 123',
    counterparty_name: 'Cliente de Teste',
    counterparty_tax_id: '11222333000181',
    source_system: 'teste',
    source_record_id: `${kind}-origem`,
    external_reference: 'REF-1',
    document_number: null,
    installment_number: null,
    installment_total: null,
    transaction_kind: null,
    status: null,
    reconciliation_status: null,
    raw_record_id: `raw-${kind}`,
    ingestion_id: 'ing-1',
    ...overrides,
  };
}

const WEIGHTS = ['0.40', '0.35', '0.25', '0.20', '0.15', '0.15', '0.10', '0.15', '0.10', '0.08', '0.05', '0.05', '0.05'];

function criteria(): Criterion[] {
  return CRITERION_KEYS.map((key, index) => {
    if (key === 'gross_amount') {
      return { key, weight: WEIGHTS[index], outcome: 'not_met', contribution: '0.0000', transaction_value: '100.000000', movement_value: '98.500000', note: 'diferença de 1,50 acima da tolerância' };
    }
    if (key === 'occurred_date') {
      return { key, weight: WEIGHTS[index], outcome: 'partial', contribution: '0.0750', transaction_value: '2026-03-10', movement_value: '2026-03-12', note: '2 dias de diferença' };
    }
    if (key === 'counterparty_tax_id') {
      return { key, weight: WEIGHTS[index], outcome: 'met', contribution: '0.1500', transaction_value: '11222333000181', movement_value: '11222333000181', note: '' };
    }
    return { key, weight: WEIGHTS[index], outcome: 'not_applicable', contribution: '0.0000', transaction_value: null, movement_value: null, note: '' };
  });
}

function detail(overrides: Partial<ItemDetail> = {}): ItemDetail {
  return {
    id: 'item-1',
    client_id: 'c1',
    client_name: 'Cliente de Teste',
    run_id: 'run-1',
    seq: 1,
    origin: 'engine',
    status: 'divergent',
    match_type: 'approximate',
    cardinality: '1:1',
    reason_code: 'amount_mismatch',
    confidence: '0.8125',
    criteria: criteria(),
    matched_criteria: ['counterparty_tax_id'],
    currency: 'BRL',
    transaction_amount: '100.000000',
    movement_amount: '98.500000',
    amount_basis: 'gross',
    amount_difference: '-1.500000',
    date_difference_days: 2,
    justification: 'Valor da movimentação difere do esperado em 1,50.',
    remarks: 'Diferença acima da tolerância configurada.',
    duplicate_of_transaction_id: null,
    duplicate_of_movement_id: null,
    review_state: 'pending',
    reviewed_by: null,
    reviewed_at: null,
    review_notes: null,
    active: true,
    ended_at: null,
    ended_by: null,
    end_kind: null,
    end_reason: null,
    superseded_by_run_id: null,
    replaced_by_item_id: null,
    previous_item_id: null,
    created_by: null,
    created_at: '2026-03-31T12:00:02Z',
    transactions: [record('transaction')],
    movements: [record('movement', { amount: '98.500000', occurred_at: '2026-03-12T15:00:00Z', description: 'PIX recebido', external_reference: null })],
    candidate_count: 0,
    candidates: [],
    events: [],
    ...overrides,
  };
}

function candidate(overrides: Partial<Candidate> = {}): Candidate {
  return {
    id: 'cand-1',
    rank: 1,
    record: record('movement', { id: 'm7', description: 'PIX candidato' }),
    match_type: 'approximate',
    confidence: '0.7800',
    criteria: criteria(),
    matched_criteria: [],
    value_agrees: true,
    amount_basis: 'gross',
    amount_difference: '0.000000',
    date_difference_days: 1,
    decision: 'pending',
    decided_by: null,
    decided_at: null,
    decision_notes: null,
    active_item: null,
    available: true,
    rejected: false,
    ...overrides,
  };
}

const awaiting = (): ItemDetail =>
  detail({
    status: 'awaiting_review',
    match_type: 'none',
    cardinality: 'none',
    reason_code: 'ambiguous',
    confidence: null,
    criteria: [],
    movements: [],
    movement_amount: null,
    amount_difference: null,
    date_difference_days: null,
    candidate_count: 2,
    candidates: [candidate(), candidate({ id: 'cand-2', rank: 2, record: record('movement', { id: 'm8', description: 'TED candidato' }), confidence: '0.7400' })],
  });

const unmatched = (): ItemDetail =>
  detail({
    status: 'unmatched',
    match_type: 'none',
    cardinality: 'none',
    reason_code: 'missing_movement',
    confidence: null,
    criteria: [],
    movements: [],
    movement_amount: null,
    amount_difference: null,
    date_difference_days: null,
    review_state: 'none',
  });

describe('MatchDetail · resultado da conciliação', () => {
  let fixture: ComponentFixture<MatchDetail>;
  let http: HttpTestingController;
  let router: Router;

  function setup(permissions: string[] = ALL): void {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: AuthService, useValue: { principal: signal({ permissions }), can: (p: string) => permissions.includes(p) } },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    router = TestBed.inject(Router);
    fixture = TestBed.createComponent(MatchDetail);
    fixture.componentRef.setInput('id', 'item-1');
    fixture.detectChanges();
  }

  const el = (): HTMLElement => fixture.nativeElement as HTMLElement;
  const text = (): string => el().textContent ?? '';
  const actions = (): string[] => [...el().querySelectorAll('[data-action]')].map((node) => node.getAttribute('data-action') ?? '');

  /** Requisição que nasce de um recurso reativo: espera os efeitos pendentes até ela ser emitida. */
  async function request(url: string): Promise<TestRequest> {
    for (let attempt = 0; attempt < 20; attempt++) {
      fixture.detectChanges();
      const found = http.match(url);
      if (found.length > 0) {
        expect(found).toHaveLength(1);
        return found[0];
      }
      await new Promise((resolve) => setTimeout(resolve, 0));
    }
    throw new Error(`Nenhuma requisição para ${url}`);
  }

  const historyRequest = (kind = 'transactions', id = 't1'): Promise<TestRequest> => request(`${BASE}/records/${kind}/${id}/history`);

  async function settle(): Promise<void> {
    await fixture.whenStable();
    fixture.detectChanges();
  }

  /** Carrega o resultado e o histórico do primeiro registro. */
  async function load(item: ItemDetail, history: ItemDetail[] | null = null): Promise<void> {
    http.expectOne(ITEM_URL).flush(item);
    fixture.detectChanges();
    const first = item.transactions?.[0] ?? item.movements?.[0];
    if (first) {
      (await historyRequest(first.kind === 'transaction' ? 'transactions' : 'movements', first.id)).flush({ record: first, items: history ?? [item] });
    }
    await settle();
  }

  function click(action: string, within: ParentNode = el()): void {
    (within.querySelector(`[data-action="${action}"]`) as HTMLButtonElement).click();
    fixture.detectChanges();
  }

  function justify(value: string): void {
    const area = el().querySelector('hx-modal textarea') as HTMLTextAreaElement;
    area.value = value;
    area.dispatchEvent(new Event('input'));
    fixture.detectChanges();
  }

  function submit(): void {
    (el().querySelector('hx-modal form') as HTMLFormElement).dispatchEvent(new Event('submit', { cancelable: true }));
    fixture.detectChanges();
  }

  afterEach(() => {
    fixture.destroy();
    http.verify();
  });

  describe('estados da tela', () => {
    it('sem reconciliation.read: avisa e não chama a API', () => {
      setup([]);
      expect(text()).toContain('Sem permissão');
      http.expectNone(() => true);
    });

    it('carregando: esqueleto antes da resposta', async () => {
      setup();
      expect(el().querySelector('hx-skeleton')).not.toBeNull();
      await load(detail());
    });

    it('404: resultado não encontrado, sem "tentar de novo"', async () => {
      setup();
      http.expectOne(ITEM_URL).flush({ status: 404, detail: 'Resultado de conciliação inexistente' }, { status: 404, statusText: 'x' });
      await settle();
      expect(text()).toContain('Resultado não encontrado');
      expect(text()).not.toContain('Tentar de novo');
    });

    it('erro do servidor: detalhe do backend e "tentar de novo"', async () => {
      setup();
      http.expectOne(ITEM_URL).flush({ status: 500, title: 'Falha no servidor', detail: 'Banco indisponível.' }, { status: 500, statusText: 'x' });
      await settle();
      expect(text()).toContain('Banco indisponível.');
      expect(text()).toContain('Tentar de novo');
    });

    it('vazio: sem candidatos, sem decisões e sem histórico, cada bloco explica a ausência', async () => {
      setup();
      await load(detail(), []);
      expect(text()).toContain('Nenhum candidato gravado');
      expect(text()).toContain('Sem decisões humanas');
      expect(text()).toContain('Sem histórico');
    });

    it('resultado de um lado só: sem pontuação nem diferença inventadas', async () => {
      setup();
      await load(unmatched());
      expect(el().querySelector('[data-test="confidence"]')?.textContent).toBe('—');
      expect(el().querySelector('[data-test="difference"]')?.textContent?.trim()).toBe('—');
      expect(text()).toContain('Sem pontuação por critério');
      expect(text()).toContain('Sem movimentação associada');
      expect(el().querySelectorAll('tr.different')).toHaveLength(0);
    });
  });

  describe('lado a lado e pontuação', () => {
    it('destaca os campos diferentes e não marca os iguais', async () => {
      setup();
      await load(detail());
      const row = (key: string): Element => el().querySelector(`tr[data-field="${key}"]`) as Element;
      for (const key of ['amount', 'date', 'description']) {
        expect(row(key).getAttribute('data-diff')).toBe('different');
        expect(row(key).classList.contains('different')).toBe(true);
        expect(row(key).textContent).toContain('Diferente');
      }
      for (const key of ['counterparty', 'tax_id', 'account']) {
        expect(row(key).getAttribute('data-diff')).toBe('equal');
        expect(row(key).classList.contains('different')).toBe(false);
        expect(row(key).textContent).toContain('Igual');
      }
      expect(row('amount').textContent).toContain('BRL 100,00');
      expect(row('amount').textContent).toContain('BRL 98,50');
      expect(row('tax_id').textContent).toContain('11.222.333/0001-81');
      // Diferença exata, com as seis casas e o sinal.
      expect(el().querySelector('[data-test="difference"]')?.textContent).toContain('-1,500000');
      expect(el().querySelector('[data-test="justification"]')?.textContent).toContain('difere do esperado');
      expect(el().querySelector('[data-test="remarks"]')?.textContent).toContain('acima da tolerância');
    });

    it('mostra a contribuição de cada um dos 13 critérios', async () => {
      setup();
      await load(detail());
      const table = el().querySelector('app-criteria-table') as Element;
      expect(table.querySelectorAll('tr[data-criterion]')).toHaveLength(13);
      const gross = table.querySelector('tr[data-criterion="gross_amount"]') as Element;
      expect(gross.getAttribute('data-outcome')).toBe('not_met');
      const cells = [...gross.querySelectorAll('td')].map((td) => td.textContent?.trim());
      expect(cells).toEqual(['Valor bruto', '0,20', 'Não atendido', '0,0000', '100.000000', '98.500000', 'diferença de 1,50 acima da tolerância']);
      const date = table.querySelector('tr[data-criterion="occurred_date"]') as Element;
      expect(date.textContent).toContain('Parcial');
      expect(date.textContent).toContain('0,0750');
      expect(table.querySelector('tr[data-criterion="counterparty_tax_id"]')?.textContent).toContain('Atendido');
      expect(table.querySelector('tr[data-criterion="charge_id"]')?.textContent).toContain('Não se aplica');
      expect(el().querySelector('[data-test="confidence"]')?.textContent).toBe('81,25%');
    });

    it('liga cada transação à tela dela (prova de origem) e à importação quando há permissão', async () => {
      setup([...ALL, 'ingestion.read']);
      await load(detail());
      const hrefs = [...el().querySelectorAll('app-record-links a')].map((a) => a.getAttribute('href'));
      expect(hrefs).toContain('/transacoes/t1');
      expect(hrefs.filter((href) => href === '/importacao/ing-1')).toHaveLength(2);
      expect(hrefs).not.toContain('/transacoes/m1');
    });
  });

  describe('permissões e estado decidem as ações', () => {
    it('com todas as permissões e resultado pendente: aprovar, rejeitar e desassociar', async () => {
      setup();
      await load(detail());
      expect(actions()).toEqual(['approve', 'reject', 'unmatch']);
    });

    it('só leitura: nenhuma ação, e o aviso de que a decisão exige permissão', async () => {
      setup(['reconciliation.read']);
      await load(awaiting());
      expect(actions()).toEqual([]);
      expect(text()).toContain('reconciliation.approve');
      expect(text()).not.toContain('Associação manual');
    });

    it('só reconciliation.match: desassociar sim, aprovar e rejeitar não', async () => {
      setup(['reconciliation.read', 'reconciliation.match']);
      await load(detail());
      expect(actions()).toEqual(['unmatch']);
    });

    it('resultado já decidido ou encerrado não oferece aprovação', async () => {
      setup();
      await load(detail({ review_state: 'approved' }));
      expect(actions()).toEqual(['unmatch']);
    });

    it('resultado encerrado: nenhuma ação e explicação de quem encerrou e por quê', async () => {
      setup();
      await load(detail({ active: false, end_kind: 'unmatched', ended_at: '2026-04-01T12:00:00Z', ended_by: { id: 'u2', full_name: 'Pessoa Revisora' }, end_reason: 'par errado', replaced_by_item_id: 'item-2' }));
      expect(actions()).toEqual([]);
      expect(text()).toContain('Resultado encerrado.');
      expect(text()).toContain('Desassociado por uma pessoa');
      expect(text()).toContain('Pessoa Revisora');
      expect(text()).toContain('par errado');
      expect(el().querySelector('a[href="/conciliacao/itens/item-2"]')).not.toBeNull();
    });
  });

  describe('justificativa obrigatória', () => {
    it('vazia ou curta demais bloqueia o envio: nenhuma requisição sai', async () => {
      setup();
      await load(detail());
      click('approve');
      expect(text()).toContain('Aprovar resultado');
      submit();
      expect(text()).toContain('Informe a justificativa.');
      justify('abc');
      submit();
      expect(text()).toContain('A justificativa precisa de ao menos 5 caracteres.');
      http.expectNone((r) => r.method === 'POST');
      expect(el().querySelector('hx-modal')).not.toBeNull();
    });

    it('com justificativa válida aprova o resultado e mostra o que voltou', async () => {
      setup();
      await load(detail());
      click('approve');
      justify('  Conferido com o extrato.  ');
      submit();
      const post = http.expectOne(`${ITEM_URL}/approve`);
      expect(post.request.method).toBe('POST');
      expect(post.request.body).toEqual({ justification: 'Conferido com o extrato.' });
      const approved = detail({
        review_state: 'approved',
        reviewed_by: { id: 'u2', full_name: 'Pessoa Revisora' },
        review_notes: 'Conferido com o extrato.',
        events: [{ id: 'ev1', item_id: 'item-1', event_type: 'approved', actor: { id: 'u2', full_name: 'Pessoa Revisora' }, justification: 'Conferido com o extrato.', details: {}, created_at: '2026-04-01T12:00:00Z' }],
      });
      post.flush(approved);
      fixture.detectChanges();
      (await historyRequest()).flush({ record: approved.transactions?.[0], items: [approved] });
      await settle();
      expect(el().querySelector('hx-modal')).toBeNull();
      expect(actions()).toEqual(['unmatch']);
      expect(text()).toContain('Aprovada');
      expect(text()).toContain('Resultado aprovado');
      expect(text()).toContain('Pessoa Revisora');
    });
  });

  describe('aguardando revisão: decisão por candidato', () => {
    it('lista os candidatos em ordem, com explicação por critério, e não oferece aprovar o resultado inteiro', async () => {
      setup();
      await load(awaiting());
      // Um lado só e vigente: a associação manual ("search") também fica disponível.
      expect(actions()).toEqual(['reject_all', 'approve_candidate', 'reject_candidate', 'approve_candidate', 'reject_candidate', 'search']);
      const cards = [...el().querySelectorAll('[data-candidate]')];
      expect(cards.map((card) => card.getAttribute('data-candidate'))).toEqual(['cand-1', 'cand-2']);
      expect(cards[0].textContent).toContain('PIX candidato');
      expect(cards[0].textContent).toContain('78%');
      expect(cards[0].querySelectorAll('details tr[data-criterion]')).toHaveLength(13);
    });

    it('aprovar candidato chama /approve com candidate_id e navega para o NOVO resultado', async () => {
      setup();
      await load(awaiting());
      const navigate = vi.spyOn(router, 'navigate').mockResolvedValue(true);
      click('approve_candidate', el().querySelector('[data-candidate="cand-2"]') as Element);
      expect(text()).toContain('TED candidato');
      justify('É o TED do dia 12.');
      submit();
      const post = http.expectOne(`${ITEM_URL}/approve`);
      expect(post.request.body).toEqual({ justification: 'É o TED do dia 12.', candidate_id: 'cand-2' });
      post.flush(detail({ id: 'item-2', origin: 'manual', status: 'reconciled_with_remarks', review_state: 'approved', previous_item_id: 'item-1' }));
      fixture.detectChanges();
      expect(navigate).toHaveBeenCalledWith(['/conciliacao/itens', 'item-2']);
    });

    it('rejeitar um candidato manda candidate_id; rejeitar todos não manda', async () => {
      setup();
      await load(awaiting());
      click('reject_candidate', el().querySelector('[data-candidate="cand-1"]') as Element);
      justify('Valor de outra venda.');
      submit();
      const one = http.expectOne(`${ITEM_URL}/reject`);
      expect(one.request.body).toEqual({ justification: 'Valor de outra venda.', candidate_id: 'cand-1' });
      const after = awaiting();
      after.candidates = [candidate({ decision: 'rejected', available: false, rejected: true }), (after.candidates as Candidate[])[1]];
      one.flush(after);
      fixture.detectChanges();
      (await historyRequest()).flush({ record: after.transactions?.[0], items: [after] });
      await settle();
      // O candidato decidido perde os botões; o outro continua pendente.
      expect(actions()).toEqual(['reject_all', 'approve_candidate', 'reject_candidate', 'search']);

      click('reject_all');
      justify('Nenhum corresponde.');
      submit();
      const all = http.expectOne(`${ITEM_URL}/reject`);
      expect(all.request.body).toEqual({ justification: 'Nenhum corresponde.' });
      all.flush(unmatched());
      fixture.detectChanges();
      (await historyRequest()).flush({ record: after.transactions?.[0], items: [] });
      await settle();
    });
  });

  describe('erros da API na decisão', () => {
    it('409: mostra o detail do backend e oferece recarregar', async () => {
      setup();
      await load(detail());
      click('reject');
      justify('Par incorreto.');
      submit();
      http.expectOne(`${ITEM_URL}/reject`).flush(
        { type: 'https://hermes.sylux.com/errors/reconciliation_item_inactive', title: 'Conflito de estado', status: 409, detail: 'Este resultado já foi encerrado e não aceita decisão.' },
        { status: 409, statusText: 'Conflict' },
      );
      fixture.detectChanges();
      expect(el().querySelector('hx-modal [role="alert"]')?.textContent).toContain('Este resultado já foi encerrado e não aceita decisão.');
      const reload = [...el().querySelectorAll('hx-modal button')].find((b) => b.textContent?.includes('Recarregar o resultado')) as HTMLButtonElement;
      reload.click();
      fixture.detectChanges();
      const ended = detail({ active: false, end_kind: 'rejected' });
      (await request(ITEM_URL)).flush(ended);
      fixture.detectChanges();
      (await historyRequest()).flush({ record: ended.transactions?.[0], items: [ended] });
      await settle();
      expect(el().querySelector('hx-modal')).toBeNull();
      expect(actions()).toEqual([]);
    });

    it('409 que recarregar não resolve (par já rejeitado) não oferece recarregar', async () => {
      setup();
      await load(awaiting());
      click('approve_candidate', el().querySelector('[data-candidate="cand-1"]') as Element);
      justify('Tentativa de aprovar.');
      submit();
      http.expectOne(`${ITEM_URL}/approve`).flush(
        { type: 'https://hermes.sylux.com/errors/reconciliation_pair_rejected', status: 409, detail: 'Uma pessoa já declarou que este par não se corresponde.' },
        { status: 409, statusText: 'Conflict' },
      );
      fixture.detectChanges();
      expect(text()).toContain('Uma pessoa já declarou que este par não se corresponde.');
      expect(text()).not.toContain('Recarregar o resultado');
    });

    it('422 de justificativa aparece no campo; 422 de candidato, na mensagem do formulário', async () => {
      setup();
      await load(awaiting());
      click('approve_candidate', el().querySelector('[data-candidate="cand-1"]') as Element);
      justify('cinco');
      submit();
      http.expectOne(`${ITEM_URL}/approve`).flush(
        { status: 422, detail: 'A requisição tem campos inválidos', errors: [{ field: 'justification', code: 'too_short' }] },
        { status: 422, statusText: 'x' },
      );
      fixture.detectChanges();
      expect(el().querySelector('hx-modal hx-field')?.textContent).toContain('A justificativa precisa de ao menos 5 caracteres.');
      expect(el().querySelector('hx-modal [role="alert"]')).toBeNull();

      submit();
      http.expectOne(`${ITEM_URL}/approve`).flush(
        { status: 422, detail: 'A requisição tem campos inválidos', errors: [{ field: 'candidate_id', code: 'currency_mismatch' }] },
        { status: 422, statusText: 'x' },
      );
      fixture.detectChanges();
      expect(el().querySelector('hx-modal [role="alert"]')?.textContent).toContain('outra moeda');
      expect(el().querySelector('hx-modal')).not.toBeNull();
    });
  });

  describe('desassociar e associar manualmente', () => {
    it('desassociar envia só a justificativa para /unmatch', async () => {
      setup();
      await load(detail({ review_state: 'approved' }));
      click('unmatch');
      justify('Associação feita por engano.');
      submit();
      const post = http.expectOne(`${ITEM_URL}/unmatch`);
      expect(post.request.body).toEqual({ justification: 'Associação feita por engano.' });
      const ended = detail({ active: false, end_kind: 'unmatched', review_state: 'approved' });
      post.flush(ended);
      fixture.detectChanges();
      (await historyRequest()).flush({ record: ended.transactions?.[0], items: [ended] });
      await settle();
      expect(text()).toContain('Desassociado por uma pessoa');
    });

    it('a partir de um resultado de um lado só: busca candidatos ao vivo, escolhe e envia POST /matches', async () => {
      setup();
      await load(unmatched());
      expect(actions()).toEqual(['search']);
      click('search');
      const blocked = candidate({ id: null, rank: 2, record: record('movement', { id: 'm8', description: 'TED ocupado' }), available: false, active_item: { id: 'item-7', status: 'divergent', origin: 'engine', review_state: 'none', two_sided: true } });
      (await request(`${BASE}/records/transactions/t1/candidates`)).flush({
        record: record('transaction'),
        active_item: null,
        engine_version: '1.0.0',
        ruleset_version: '1.0.0',
        ruleset: null,
        truncated: true,
        candidates: [candidate({ id: null }), blocked],
      });
      await settle();
      expect(text()).toContain('a lista pode não trazer todas');
      expect(text()).toContain('desassocie-a antes');
      const boxes = [...el().querySelectorAll('[data-live] input[type="checkbox"]')] as HTMLInputElement[];
      expect(boxes).toHaveLength(2);
      expect(boxes[1].disabled).toBe(true);
      const send = el().querySelector('[data-action="match"]') as HTMLButtonElement;
      expect(send.disabled).toBe(true);

      boxes[0].click();
      fixture.detectChanges();
      expect(send.disabled).toBe(false);
      click('match');
      submit();
      http.expectNone((r) => r.method === 'POST');
      justify('Mesmo pagador e mesmo valor.');
      submit();
      const navigate = vi.spyOn(router, 'navigate').mockResolvedValue(true);
      const post = http.expectOne(`${BASE}/matches`);
      expect(post.request.method).toBe('POST');
      expect(post.request.body).toEqual({ transaction_ids: ['t1'], movement_ids: ['m7'], justification: 'Mesmo pagador e mesmo valor.' });
      post.flush(detail({ id: 'item-3', origin: 'manual', match_type: 'manual', review_state: 'approved' }), { status: 201, statusText: 'Created' });
      fixture.detectChanges();
      expect(navigate).toHaveBeenCalledWith(['/conciliacao/itens', 'item-3']);
    });

    it('422 de POST /matches explica a recusa (sentidos diferentes)', async () => {
      setup();
      await load(unmatched());
      click('search');
      (await request(`${BASE}/records/transactions/t1/candidates`)).flush({ record: record('transaction'), active_item: null, engine_version: '1.0.0', ruleset_version: '1.0.0', ruleset: null, truncated: false, candidates: [candidate({ id: null })] });
      await settle();
      (el().querySelector('[data-live] input[type="checkbox"]') as HTMLInputElement).click();
      fixture.detectChanges();
      click('match');
      justify('Tentativa de associação.');
      submit();
      http.expectOne(`${BASE}/matches`).flush(
        { status: 422, detail: 'A requisição tem campos inválidos', errors: [{ field: 'movement_ids', code: 'direction_mismatch' }] },
        { status: 422, statusText: 'x' },
      );
      fixture.detectChanges();
      expect(el().querySelector('hx-modal [role="alert"]')?.textContent).toContain('sentido diferente');
    });
  });

  describe('histórico', () => {
    it('eventos do resultado e resultados anteriores do registro, com quem encerrou e por quê', async () => {
      setup();
      const current = detail({
        origin: 'manual',
        events: [{ id: 'ev2', item_id: 'item-1', event_type: 'manual_matched', actor: { id: 'u2', full_name: 'Pessoa Revisora' }, justification: 'Mesmo pagador.', details: {}, created_at: '2026-04-02T12:00:00Z' }],
      });
      const previous = detail({
        id: 'item-0',
        status: 'unmatched',
        active: false,
        end_kind: 'replaced',
        ended_at: '2026-04-02T12:00:00Z',
        ended_by: { id: 'u2', full_name: 'Pessoa Revisora' },
        end_reason: 'Mesmo pagador.',
        events: [{ id: 'ev1', item_id: 'item-0', event_type: 'replaced', actor: { id: 'u2', full_name: 'Pessoa Revisora' }, justification: 'Mesmo pagador.', details: {}, created_at: '2026-04-02T12:00:00Z' }],
      });
      await load(current, [current, previous]);
      expect(text()).toContain('Associação manual criada');
      const entries = [...el().querySelectorAll('[data-history]')];
      expect(entries.map((entry) => entry.getAttribute('data-history'))).toEqual(['item-1', 'item-0']);
      expect(entries[0].textContent).toContain('este resultado');
      expect(entries[0].textContent).toContain('Vigente.');
      expect(entries[1].textContent).toContain('Substituído por decisão de uma pessoa');
      expect(entries[1].textContent).toContain('Pessoa Revisora');
      expect(entries[1].textContent).toContain('Motivo: Mesmo pagador.');
      expect(entries[1].querySelector('a')?.getAttribute('href')).toBe('/conciliacao/itens/item-0');
    });

    it('histórico indisponível não derruba a tela', async () => {
      setup();
      http.expectOne(ITEM_URL).flush(detail());
      fixture.detectChanges();
      (await historyRequest()).flush({ status: 500, detail: 'Histórico fora do ar.' }, { status: 500, statusText: 'x' });
      await settle();
      expect(text()).toContain('Histórico indisponível');
      expect(text()).toContain('Histórico fora do ar.');
      expect(el().querySelector('app-side-by-side')).not.toBeNull();
    });
  });
});
