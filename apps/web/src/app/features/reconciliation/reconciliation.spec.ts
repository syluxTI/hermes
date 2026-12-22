import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, TestRequest, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { Reconciliation } from './reconciliation';
import { Item, Run, Summary } from './reconciliation.model';

const BASE = `${API_BASE_URL}/reconciliation`;
const ALL = ['reconciliation.read', 'reconciliation.run', 'reconciliation.match', 'reconciliation.approve'];

// Dados de exemplo: existem só neste teste.
const run: Run = {
  id: 'run-1',
  client_id: 'c1',
  client_name: 'Cliente de Teste',
  company_id: null,
  company_name: null,
  financial_account_id: null,
  account_name: null,
  period_start: '2026-03-01',
  period_end: '2026-03-31',
  engine_version: '1.0.0',
  ruleset_version: '1.0.0',
  ruleset: null,
  input_hash: null,
  result_hash: null,
  status: 'queued',
  counts: null,
  failure_reason: null,
  requested_by: { id: 'u1', full_name: 'Pessoa Operadora' },
  requested_at: '2026-03-31T12:00:00Z',
  started_at: null,
  finished_at: null,
  duration_ms: null,
};

const queued = {
  id: 'item-1',
  client_id: 'c1',
  client_name: 'Cliente de Teste',
  status: 'divergent',
  match_type: 'approximate',
  reason_code: 'amount_mismatch',
  confidence: '0.8125',
  currency: 'BRL',
  transaction_amount: '100.000000',
  movement_amount: '98.500000',
  amount_difference: '-1.500000',
  review_state: 'pending',
  active: true,
  transactions: [{ id: 't1', kind: 'transaction', description: 'Venda 123', counterparty_name: null }],
  movements: [{ id: 'm1', kind: 'movement', description: 'PIX recebido', counterparty_name: null }],
  candidate_count: 0,
} as unknown as Item;

const emptySummary: Summary = { transactions: [], movements: [], accounts: [], review_pending: 0 };

describe('Reconciliation · painel', () => {
  let fixture: ComponentFixture<Reconciliation>;
  let http: HttpTestingController;
  let router: Router;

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
    router = TestBed.inject(Router);
    await router.navigateByUrl(url);
    fixture = TestBed.createComponent(Reconciliation);
    fixture.detectChanges();
  }

  const el = (): HTMLElement => fixture.nativeElement as HTMLElement;
  const text = (): string => el().textContent ?? '';
  const one = (path: string): TestRequest => http.expectOne((r) => r.url === `${BASE}${path}`);
  const options = (): TestRequest => http.expectOne((r) => r.url === `${API_BASE_URL}/dashboard/filters`);

  async function settle(): Promise<void> {
    await fixture.whenStable();
    fixture.detectChanges();
  }

  /** Responde as quatro cargas iniciais. */
  async function answer(parts: { summary?: Summary; runs?: Run[]; queue?: Item[] } = {}): Promise<void> {
    options().flush({ clients: [{ id: 'c1', name: 'Cliente de Teste' }], companies: [], accounts: [], currencies: ['BRL', 'USD'] });
    one('/summary').flush(parts.summary ?? emptySummary);
    one('/runs').flush({ data: parts.runs ?? [], page: { has_more: false } });
    one('/review-queue').flush({ data: parts.queue ?? [], page: { has_more: false } });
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
    expect(text()).not.toContain('Iniciar execução');
    http.expectNone(() => true);
  });

  it('carregando: esqueleto enquanto as respostas não chegam', async () => {
    await setup();
    expect(el().querySelector('hx-skeleton')).not.toBeNull();
    await answer();
  });

  it('vazio: cada bloco explica a ausência, sem número inventado', async () => {
    await setup();
    await answer();
    expect(text()).toContain('Nada a resumir');
    expect(text()).toContain('Nenhuma movimentação por conta');
    expect(text()).toContain('Nenhuma execução');
    expect(text()).toContain('Fila de revisão vazia');
    expect(el().querySelector('[data-test="review-pending"]')?.textContent).toBe('0');
  });

  it('erro: resumo, execuções e fila mostram a falha com o detalhe do backend', async () => {
    await setup();
    options().flush({}, { status: 500, statusText: 'x' });
    one('/summary').flush({ status: 500, title: 'Falha no servidor', detail: 'Resumo indisponível agora.' }, { status: 500, statusText: 'x' });
    one('/runs').flush({ status: 500, detail: 'Execuções indisponíveis.' }, { status: 500, statusText: 'x' });
    one('/review-queue').flush({ status: 403, detail: 'Sem permissão para a fila.' }, { status: 403, statusText: 'x' });
    await settle();
    expect(text()).toContain('Resumo indisponível agora.');
    expect(text()).toContain('Tentar de novo');
    expect(text()).toContain('Execuções indisponíveis.');
    expect(text()).toContain('Sem permissão para a fila.');
  });

  it('resumo: uma tabela por moeda, valores nunca somados entre moedas', async () => {
    await setup();
    await answer({
      summary: {
        transactions: [
          { status: 'auto_reconciled', currency: 'BRL', count: 10, amount: '1000.000000' },
          { status: 'auto_reconciled', currency: 'USD', count: 2, amount: '50.000000' },
          { status: 'unreconciled', currency: 'BRL', count: 3, amount: '30.000000' },
        ],
        movements: [{ status: 'auto_reconciled', currency: 'BRL', count: 9, amount: '990.000000' }],
        accounts: [{ financial_account_id: 'a1', account_name: 'Conta movimento', institution_name: 'Banco de Teste', status: 'unmatched', currency: 'BRL', count: 4, amount: '40.000000' }],
        review_pending: 7,
      },
    });
    const brl = el().querySelector('[data-currency="BRL"]')?.textContent ?? '';
    const usd = el().querySelector('[data-currency="USD"]')?.textContent ?? '';
    expect(el().querySelectorAll('[data-currency]')).toHaveLength(2);
    expect(brl).toContain('1.000,00');
    expect(brl).toContain('990,00');
    expect(brl).toContain('Ainda não conciliada');
    expect(brl).not.toContain('50,00');
    expect(usd).toContain('50,00');
    expect(usd).not.toContain('1.000,00');
    // BRL 1000 + USD 50 não vira 1050 em lugar nenhum.
    expect(text()).not.toContain('1.050');
    expect(text()).toContain('nunca são somados entre moedas');
    expect(el().querySelector('[data-test="review-pending"]')?.textContent).toBe('7');
    expect(text()).toContain('Conta movimento');
    expect(text()).toContain('40,00');
  });

  it('execução na fila: counts null aparece como travessão, nunca zero', async () => {
    await setup();
    await answer({ runs: [run] });
    const row = [...el().querySelectorAll('hx-data-table tbody tr')].find((tr) => tr.textContent?.includes('Na fila'));
    expect(row).toBeDefined();
    const cells = [...(row as Element).querySelectorAll('td')].map((td) => td.textContent?.trim());
    // Resultados, Para revisão, Críticos e Duração: desconhecidos.
    expect(cells.filter((cell) => cell === '—')).toHaveLength(4);
    expect(cells).not.toContain('0');
    expect(text()).toContain('01/03/2026 a 31/03/2026');
    expect(text()).toContain('Pessoa Operadora');
    expect(text()).toContain('a lista é atualizada sozinha');
  });

  it('execução pendente é relida até terminar; ao concluir, resumo e fila recarregam', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    await setup();
    await answer({ runs: [run] });
    vi.advanceTimersByTime(2600);
    one('/runs/run-1').flush({
      ...run,
      status: 'completed',
      duration_ms: 1500,
      counts: { transactions: 12, movements: 9, items: 14, auto_reconciled: 8, reconciled_with_remarks: 0, divergent: 1, duplicate: 0, unmatched: 4, awaiting_review: 1, critical_inconsistency: 0, requires_review: 2, preserved: 0, superseded: 0 },
    });
    fixture.detectChanges();
    one('/summary').flush({ ...emptySummary, review_pending: 2 });
    one('/review-queue').flush({ data: [queued], page: { has_more: false } });
    await settle();
    expect(text()).toContain('Concluída');
    expect(text()).toContain('1,5 s');
    expect(el().querySelector('[data-test="review-pending"]')?.textContent).toBe('2');
    // Nada mais pendente: a sondagem para.
    vi.advanceTimersByTime(5200);
    http.expectNone((r) => r.url === `${BASE}/runs/run-1`);
  });

  it('fila de revisão lista os pendentes e cada linha leva ao detalhe', async () => {
    await setup();
    await answer({ queue: [queued] });
    expect(text()).toContain('Divergente');
    expect(text()).toContain('Valor não confere');
    expect(text()).toContain('81,25%');
    expect(text()).toContain('-1,50');
    const navigate = vi.spyOn(router, 'navigate').mockResolvedValue(true);
    const row = [...el().querySelectorAll('hx-data-table tbody tr')].find((tr) => tr.textContent?.includes('Venda 123')) as HTMLElement;
    row.click();
    expect(navigate).toHaveBeenCalledWith(['/conciliacao/itens', 'item-1']);
  });

  it('query string → filtros: cada bloco recebe só os parâmetros que o afetam', async () => {
    await setup(ALL, '/?client_id=c1&status=critical_inconsistency&date_from=2026-03-01&currency=BRL');
    options().flush({ clients: [], companies: [], accounts: [], currencies: [] });
    const summary = one('/summary');
    expect(summary.request.params.keys().sort()).toEqual(['client_id', 'date_from']);
    summary.flush(emptySummary);
    const runs = one('/runs');
    expect(runs.request.params.get('client_id')).toBe('c1');
    expect(runs.request.params.get('limit')).toBe('10');
    expect(runs.request.params.has('status')).toBe(false);
    runs.flush({ data: [] });
    const queue = one('/review-queue');
    expect(queue.request.params.get('status')).toBe('critical_inconsistency');
    expect(queue.request.params.get('client_id')).toBe('c1');
    expect(queue.request.params.get('currency')).toBe('BRL');
    expect(queue.request.params.has('date_from')).toBe(false);
    queue.flush({ data: [] });
    await settle();
    expect(text()).toContain('Nenhum resultado pendente de revisão corresponde aos filtros aplicados.');
  });

  it('filtro → query string: mudar o estado escreve na URL e recarrega só a fila', async () => {
    await setup();
    await answer();
    (fixture.componentInstance as unknown as { filters: { set(patch: Record<string, string>): void } }).filters.set({ status: 'duplicate' });
    await vi.waitFor(() => expect(router.url).toContain('status=duplicate'));
    fixture.detectChanges();
    const queue = one('/review-queue');
    expect(queue.request.params.get('status')).toBe('duplicate');
    queue.flush({ data: [] });
    http.expectNone((r) => r.url === `${BASE}/summary`);
    http.expectNone((r) => r.url === `${BASE}/runs`);
    await settle();
  });

  it('sem reconciliation.run o botão "Iniciar execução" não existe', async () => {
    await setup(['reconciliation.read']);
    await answer();
    expect(text()).not.toContain('Iniciar execução');
  });

  describe('iniciar execução', () => {
    const instance = () =>
      fixture.componentInstance as unknown as Record<'runClient' | 'runStart' | 'runEnd', { set(value: string): void }>;

    async function openForm(): Promise<HTMLFormElement> {
      await setup();
      await answer();
      const button = [...el().querySelectorAll('button')].find((b) => b.textContent?.includes('Iniciar execução')) as HTMLButtonElement;
      button.click();
      fixture.detectChanges();
      return el().querySelector('hx-modal form') as HTMLFormElement;
    }

    function submit(form: HTMLFormElement): void {
      form.dispatchEvent(new Event('submit', { cancelable: true }));
      fixture.detectChanges();
    }

    it('formulário incompleto não envia e aponta os campos', async () => {
      const form = await openForm();
      submit(form);
      http.expectNone((r) => r.method === 'POST');
      expect(text()).toContain('Escolha o cliente.');
      expect(text()).toContain('Informe o início do período.');
    });

    it('envia cliente e período; 202 fecha o formulário e recarrega as execuções', async () => {
      const form = await openForm();
      instance().runClient.set('c1');
      instance().runStart.set('2026-03-01');
      instance().runEnd.set('2026-03-31');
      submit(form);
      const post = http.expectOne((r) => r.method === 'POST' && r.url === `${BASE}/runs`);
      expect(post.request.body).toEqual({ client_id: 'c1', period_start: '2026-03-01', period_end: '2026-03-31' });
      post.flush(run, { status: 202, statusText: 'Accepted' });
      fixture.detectChanges();
      one('/runs').flush({ data: [run], page: { has_more: false } });
      await settle();
      expect(el().querySelector('hx-modal')).toBeNull();
      expect(text()).toContain('Na fila');
    });

    it('422 do backend aparece no campo, com a mensagem do código', async () => {
      const form = await openForm();
      instance().runClient.set('c1');
      instance().runStart.set('2026-03-01');
      instance().runEnd.set('2026-03-31');
      submit(form);
      http
        .expectOne((r) => r.method === 'POST' && r.url === `${BASE}/runs`)
        .flush({ status: 422, detail: 'A requisição tem campos inválidos', errors: [{ field: 'client_id', code: 'not_found' }] }, { status: 422, statusText: 'x' });
      fixture.detectChanges();
      expect(el().querySelector('hx-modal')).not.toBeNull();
      expect(text()).toContain('Registro não encontrado ou fora do seu escopo.');
    });
  });
});
