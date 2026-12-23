import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, TestRequest, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { Item, Run } from './reconciliation.model';
import { RunDetail } from './run-detail';

const RUN_URL = `${API_BASE_URL}/reconciliation/runs/run-1`;
const ITEMS_URL = `${RUN_URL}/items`;

// Dados de exemplo: existem só neste teste.
const completed: Run = {
  id: 'run-1',
  client_id: 'c1',
  client_name: 'Cliente de Teste',
  company_id: 'e1',
  company_name: 'Empresa de Teste Ltda',
  financial_account_id: null,
  account_name: null,
  period_start: '2026-03-01',
  period_end: '2026-03-31',
  engine_version: '1.0.0',
  ruleset_version: '1.2.0',
  ruleset: {
    version: '1.2.0',
    weights: [
      { key: 'transaction_id', weight: '0.40' },
      { key: 'charge_id', weight: '0.35' },
      { key: 'external_reference', weight: '0.25' },
      { key: 'gross_amount', weight: '0.20' },
      { key: 'net_amount', weight: '0.15' },
      { key: 'occurred_date', weight: '0.15' },
      { key: 'settlement_date', weight: '0.10' },
      { key: 'counterparty_tax_id', weight: '0.15' },
      { key: 'counterparty_name', weight: '0.10' },
      { key: 'installment', weight: '0.08' },
      { key: 'fee', weight: '0.05' },
      { key: 'institution', weight: '0.05' },
      { key: 'description', weight: '0.05' },
    ],
    amount_tolerance_absolute: '0.05',
    amount_tolerance_relative: '0.001',
    date_window_days: 3,
    settlement_window_days: 2,
    auto_match_confidence: '0.90',
    review_confidence_floor: '0.70',
    candidate_floor: '0.50',
    material_difference: '100.00',
    max_candidates: 5,
    timezone: 'America/Sao_Paulo',
  },
  input_hash: 'a'.repeat(64),
  result_hash: 'b'.repeat(64),
  status: 'completed',
  counts: {
    transactions: 1200, movements: 900, items: 1300, auto_reconciled: 800, reconciled_with_remarks: 20, divergent: 5,
    duplicate: 2, unmatched: 400, awaiting_review: 70, critical_inconsistency: 3, requires_review: 80, preserved: 0, superseded: 12,
  },
  failure_reason: null,
  requested_by: { id: 'u1', full_name: 'Pessoa Operadora' },
  requested_at: '2026-03-31T12:00:00Z',
  started_at: '2026-03-31T12:00:01Z',
  finished_at: '2026-03-31T12:00:03Z',
  duration_ms: 2500,
};

const queued: Run = { ...completed, status: 'queued', counts: null, input_hash: null, result_hash: null, started_at: null, finished_at: null, duration_ms: null };

const superseded = {
  id: 'item-9',
  seq: 4,
  status: 'critical_inconsistency',
  match_type: 'none',
  reason_code: 'identity_break',
  confidence: null,
  currency: 'BRL',
  amount_difference: null,
  review_state: 'pending',
  active: false,
  end_kind: 'superseded',
  transactions: [{ id: 't1', kind: 'transaction', description: 'Venda 123', counterparty_name: null }],
  movements: [],
} as unknown as Item;

describe('RunDetail · execução', () => {
  let fixture: ComponentFixture<RunDetail>;
  let http: HttpTestingController;
  let router: Router;

  async function setup(permissions = ['reconciliation.read'], url = '/'): Promise<void> {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([{ path: '**', children: [] }]),
        { provide: AuthService, useValue: { principal: signal({ permissions }), can: (p: string) => permissions.includes(p) } },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    router = TestBed.inject(Router);
    await router.navigateByUrl(url);
    fixture = TestBed.createComponent(RunDetail);
    fixture.componentRef.setInput('id', 'run-1');
    fixture.detectChanges();
  }

  const el = (): HTMLElement => fixture.nativeElement as HTMLElement;
  const text = (): string => el().textContent ?? '';
  const items = (): TestRequest => http.expectOne((r) => r.url === ITEMS_URL);

  async function settle(): Promise<void> {
    await fixture.whenStable();
    fixture.detectChanges();
  }

  async function load(run: Run, data: Item[] = []): Promise<void> {
    http.expectOne(RUN_URL).flush(run);
    items().flush({ data, page: { has_more: false } });
    await settle();
  }

  afterEach(() => {
    fixture.destroy();
    http.verify();
    vi.useRealTimers();
  });

  it('sem reconciliation.read: avisa e não chama a API', async () => {
    await setup([]);
    expect(text()).toContain('Sem permissão');
    http.expectNone(() => true);
  });

  it('carregando: esqueleto antes da resposta', async () => {
    await setup();
    expect(el().querySelector('hx-skeleton')).not.toBeNull();
    await load(completed);
  });

  it('404 tem estado próprio; outras falhas oferecem tentar de novo', async () => {
    await setup();
    http.expectOne(RUN_URL).flush({ status: 404, detail: 'Execução de conciliação inexistente' }, { status: 404, statusText: 'x' });
    items().flush({ status: 404 }, { status: 404, statusText: 'x' });
    await settle();
    expect(text()).toContain('Execução não encontrada');
    expect(text()).not.toContain('Tentar de novo');
  });

  it('erro do servidor mostra o detalhe e o botão de tentar de novo', async () => {
    await setup();
    http.expectOne(RUN_URL).flush({ status: 500, title: 'Falha no servidor', detail: 'Banco indisponível.' }, { status: 500, statusText: 'x' });
    items().flush({ data: [] });
    await settle();
    expect(text()).toContain('Banco indisponível.');
    expect(text()).toContain('Tentar de novo');
  });

  it('execução concluída: versões, hashes, contagens e parâmetros congelados com os 13 pesos', async () => {
    await setup();
    await load(completed);
    expect(text()).toContain('Concluída');
    expect(text()).toContain('1.2.0');
    expect(text()).toContain('Empresa de Teste Ltda');
    expect(text()).toContain('Todas as contas');
    expect(el().querySelectorAll('hx-copy').length).toBeGreaterThanOrEqual(2);
    expect(el().querySelector('[data-count="transactions"] .big')?.textContent).toBe('1.200');
    expect(el().querySelector('[data-count="critical_inconsistency"] .big')?.textContent).toBe('3');
    expect(el().querySelector('[data-count="preserved"] .big')?.textContent).toBe('0');
    expect(el().querySelectorAll('[data-weight]')).toHaveLength(13);
    expect(el().querySelector('[data-weight="transaction_id"]')?.textContent).toContain('0,40');
    expect(el().querySelector('[data-weight="description"]')?.textContent).toContain('0,05');
    expect(text()).toContain('Tolerância absoluta de valor');
    expect(text()).toContain('3 dias');
    expect(text()).toContain('90%');
    expect(text()).toContain('100,00');
    expect(text()).toContain('America/Sao_Paulo');
    expect(text()).toContain('Esta execução não produziu resultados.');
  });

  it('execução na fila: counts null vira travessão em todas as contagens, nunca zero', async () => {
    await setup();
    await load(queued);
    const values = [...el().querySelectorAll('[data-count] .big')].map((node) => node.textContent);
    expect(values).toHaveLength(13);
    expect(values.every((value) => value === '—')).toBe(true);
    expect(text()).toContain('Contagem desconhecida não é zero');
    expect(text()).toContain('na fila');
    expect(text()).toContain('os resultados aparecem quando ela for concluída');
  });

  it('execução pendente é relida; ao terminar, mostra as contagens e recarrega os resultados', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    await setup();
    await load(queued);
    vi.advanceTimersByTime(2600);
    http.expectOne(RUN_URL).flush(completed);
    fixture.detectChanges();
    items().flush({ data: [superseded], page: { has_more: false } });
    await settle();
    expect(el().querySelector('[data-count="items"] .big')?.textContent).toBe('1.300');
    vi.advanceTimersByTime(5200);
    http.expectNone(RUN_URL);
  });

  it('falha: mostra o motivo informado', async () => {
    await setup();
    await load({ ...queued, status: 'failed', failure_reason: 'Entrada grande demais para uma execução.' });
    expect(text()).toContain('A execução falhou.');
    expect(text()).toContain('Entrada grande demais para uma execução.');
  });

  it('resultados: inclui os já substituídos, com a forma do encerramento, e leva ao detalhe', async () => {
    await setup();
    await load(completed, [superseded]);
    expect(text()).toContain('Inconsistência crítica');
    expect(text()).toContain('Substituído por execução posterior');
    expect(text()).toContain('Sem movimentação');
    const navigate = vi.spyOn(router, 'navigate').mockResolvedValue(true);
    const row = [...el().querySelectorAll('hx-data-table tbody tr')].find((tr) => tr.textContent?.includes('Venda 123')) as HTMLElement;
    row.click();
    expect(navigate).toHaveBeenCalledWith(['/conciliacao/itens', 'item-9']);
  });

  it('query string → filtros: ?status=critical_inconsistency (link da notificação) vai para a API', async () => {
    await setup(['reconciliation.read'], '/?status=critical_inconsistency&review_state=pending');
    http.expectOne(RUN_URL).flush(completed);
    const request = items();
    expect(request.request.params.get('status')).toBe('critical_inconsistency');
    expect(request.request.params.get('review_state')).toBe('pending');
    expect(request.request.params.has('match_type')).toBe(false);
    expect(request.request.params.get('limit')).toBe('50');
    request.flush({ data: [] });
    await settle();
    expect(text()).toContain('Nenhum resultado desta execução corresponde aos filtros aplicados.');
  });

  it('filtro → query string: escolher o tipo escreve na URL e recarrega os resultados', async () => {
    await setup();
    await load(completed);
    (fixture.componentInstance as unknown as { filters: { set(patch: Record<string, string>): void } }).filters.set({ match_type: 'manual' });
    await vi.waitFor(() => expect(router.url).toContain('match_type=manual'));
    fixture.detectChanges();
    const request = items();
    expect(request.request.params.get('match_type')).toBe('manual');
    request.flush({ data: [] });
    await settle();
  });
});
