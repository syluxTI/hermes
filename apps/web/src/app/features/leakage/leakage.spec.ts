import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, TestRequest, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { Leakage } from './leakage';
import { DETECTOR_LABELS } from './leakage.logic';
import { DETECTOR_KEYS, DetectorSummary, Finding, Run, STAGES, StageSummary, StageValue, Summary } from './leakage.model';

const BASE = `${API_BASE_URL}/leakage`;
const ALL = ['leakage.read', 'audits.run', 'audits.classify'];
const NOTICE =
  'Cada estágio tem seu próprio total, por moeda e por natureza do valor (apurado ou estimado). Não existe total geral: valores de estágios ou de moedas diferentes não são somados.';
const STAGE_LABELS: Record<string, string> = {
  identified: 'Identificado',
  estimated: 'Estimado',
  under_analysis: 'Em análise',
  validated: 'Validado',
  disputed: 'Em contestação',
  recovered: 'Recuperado',
  dismissed: 'Descartado',
};

// Dados de exemplo: existem só neste teste.
function value(overrides: Partial<StageValue> = {}): StageValue {
  return { currency: 'BRL', estimated: false, amount: '100.000000', count: 1, unknown_amount_count: 0, amount_basis: 'amount', ...overrides };
}

function stages(filled: Record<string, { count: number; values: StageValue[] }> = {}): StageSummary[] {
  return STAGES.map((stage) => ({ stage, label: STAGE_LABELS[stage], count: filled[stage]?.count ?? 0, values: filled[stage]?.values ?? [] }));
}

function summary(filled: Record<string, { count: number; values: StageValue[] }> = {}, recurring: Record<string, { count: number; values: StageValue[] }> = {}): Summary {
  return {
    stages: stages(filled),
    recurring: stages(recurring),
    meta: { filters: {}, generated_at: '2026-03-31T12:00:00Z', last_run_at: null, notice: NOTICE },
  };
}

function detectors(overrides: Record<string, Partial<DetectorSummary>> = {}): DetectorSummary[] {
  return DETECTOR_KEYS.map((key) => ({
    key,
    label: DETECTOR_LABELS[key],
    description: `Descrição de ${key}.`,
    method: `Método de ${key}.`,
    limitations: `Limitações de ${key}.`,
    version: '1.0.0',
    requires: 'ledger',
    availability: { status: 'available', reason: null },
    stages: stages(),
    ...overrides[key],
  }));
}

const finding: Finding = {
  id: 'f1',
  client_id: 'c1',
  client_name: 'Cliente de Teste',
  company_id: 'e1',
  company_name: 'Empresa de Teste',
  detector_key: 'sale_without_receipt',
  detector_version: '1.0.0',
  transaction_ids: ['t1'],
  movement_ids: [],
  occurred_on: '2026-03-10',
  stage: 'identified',
  amount: '120.500000',
  currency: 'BRL',
  amount_is_estimate: false,
  estimation_method: null,
  confidence: '0.8',
  rationale: 'Venda sem recebimento correspondente.',
  is_recurring: false,
  audit_finding_id: null,
  audit_id: null,
  condition_cleared: false,
  dismiss_kind: null,
  recovered_amount: null,
  recovery_transaction_id: null,
  recovery_movement_id: null,
  recovery_document_id: null,
  recovery_dispute_id: null,
  correlated_detectors: ['sale_without_receipt'],
  stage_changed_at: '2026-03-11T12:00:00Z',
  stage_changed_by: null,
  detected_at: '2026-03-11T12:00:00Z',
  updated_at: '2026-03-11T12:00:00Z',
};

const run: Run = {
  id: 'run-1',
  client_id: 'c1',
  client_name: 'Cliente de Teste',
  company_id: null,
  company_name: null,
  period_start: '2026-03-01',
  period_end: '2026-03-31',
  engine_version: '1.0.0',
  ruleset: null,
  status: 'queued',
  detectors: null,
  created_count: null,
  updated_count: null,
  unchanged_count: null,
  merged_count: null,
  cleared_count: null,
  result_hash: null,
  failure_reason: null,
  requested_by: { id: 'u1', full_name: 'Pessoa Auditora' },
  requested_at: '2026-03-31T12:00:00Z',
  started_at: null,
  finished_at: null,
};

const completed: Run = {
  ...run,
  status: 'completed',
  created_count: 3,
  updated_count: 1,
  unchanged_count: 2,
  merged_count: 1,
  cleared_count: 0,
  detectors: [
    { key: 'withheld_amount', version: '1.0.0', available: true, candidates: 6, created: 3, updated: 1, unchanged: 2, merged: 1, cleared: 0 },
    { key: 'excess_fee', version: '1.0.0', available: false, reason: 'indisponível: nenhuma auditoria executada cobre o período; sem auditoria não há valor esperado nem vigência de contrato apurados', candidates: 0, created: 0, updated: 0, unchanged: 0, merged: 0, cleared: 0 },
  ],
};

describe('Leakage · vazamento de receita', () => {
  let fixture: ComponentFixture<Leakage>;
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
    fixture = TestBed.createComponent(Leakage);
    fixture.detectChanges();
  }

  const el = (): HTMLElement => fixture.nativeElement as HTMLElement;
  const clean = (raw: string | null | undefined): string => (raw ?? '').replace(/\s+/g, ' ').trim();
  const text = (): string => clean(el().textContent);
  const one = (path: string): TestRequest => http.expectOne((r) => r.url === `${BASE}${path}`);
  const options = (): TestRequest => http.expectOne((r) => r.url === `${API_BASE_URL}/dashboard/filters`);
  const amountAt = (scope: string, stage: string, currency: string, nature: string): string =>
    clean(el().querySelector(`[data-test="${scope}"] [data-stage="${stage}"] [data-currency="${currency}"][data-nature="${nature}"] [data-cell="amount"]`)?.textContent);

  async function settle(): Promise<void> {
    await fixture.whenStable();
    fixture.detectChanges();
  }

  /** Responde as cinco cargas iniciais. */
  async function answer(parts: { summary?: Summary; detectors?: DetectorSummary[]; findings?: Finding[]; runs?: Run[] } = {}): Promise<void> {
    options().flush({ clients: [{ id: 'c1', name: 'Cliente de Teste' }], companies: [], accounts: [], currencies: ['BRL', 'USD'] });
    one('/summary').flush(parts.summary ?? summary());
    one('/detectors').flush({ data: parts.detectors ?? detectors(), meta: { notice: NOTICE } });
    one('/findings').flush({ data: parts.findings ?? [], page: { has_more: false } });
    one('/runs').flush({ data: parts.runs ?? [], page: { has_more: false } });
    await settle();
  }

  afterEach(() => {
    fixture.destroy();
    http.verify();
    vi.useRealTimers();
  });

  it('sem leakage.read: avisa e não chama a API', async () => {
    await setup([]);
    expect(text()).toContain('Sem permissão');
    expect(text()).not.toContain('Executar detecção');
    http.expectNone(() => true);
  });

  it('carregando: esqueleto enquanto as respostas não chegam', async () => {
    await setup();
    expect(el().querySelectorAll('hx-skeleton').length).toBeGreaterThan(0);
    await answer();
  });

  it('vazio: os sete estágios aparecem vazios e cada bloco explica a ausência, sem número inventado', async () => {
    await setup();
    await answer();
    expect(el().querySelectorAll('[data-test="stages"] [data-stage]')).toHaveLength(7);
    expect(el().querySelectorAll('[data-test="stages"] [data-cell="amount"]')).toHaveLength(0);
    expect(text()).toContain('Nenhum achado no recorte.');
    expect(text()).toContain('Nenhuma perda recorrente');
    expect(text()).toContain('Nenhum achado de vazamento foi detectado ainda.');
    expect(text()).toContain('Nenhuma execução');
    expect(text()).not.toContain('0,00');
  });

  it('erro: indicadores, detectores, achados e execuções mostram a falha com o detalhe do backend', async () => {
    await setup();
    options().flush({}, { status: 500, statusText: 'x' });
    one('/summary').flush({ status: 500, title: 'Falha no servidor', detail: 'Indicadores indisponíveis agora.' }, { status: 500, statusText: 'x' });
    one('/detectors').flush({ status: 500, detail: 'Detectores indisponíveis agora.' }, { status: 500, statusText: 'x' });
    one('/findings').flush({ status: 404, detail: 'Cliente fora do seu escopo.' }, { status: 404, statusText: 'x' });
    one('/runs').flush({ status: 500, detail: 'Execuções indisponíveis.' }, { status: 500, statusText: 'x' });
    await settle();
    expect(text()).toContain('Indicadores indisponíveis agora.');
    expect(text()).toContain('Detectores indisponíveis agora.');
    expect(text()).toContain('Cliente fora do seu escopo.');
    expect(text()).toContain('Execuções indisponíveis.');
    expect(text()).toContain('Tentar de novo');
    expect(el().querySelectorAll('[data-stage]')).toHaveLength(0);
  });

  it('sete estágios; multi-moeda e apurado × estimado separados; NENHUM total geral nem soma', async () => {
    await setup();
    await answer({
      summary: summary({
        identified: {
          count: 4,
          values: [
            value({ amount: '100.000000', count: 2 }),
            value({ estimated: true, amount: '40.000000' }),
            value({ currency: 'USD', amount: '7.000000' }),
          ],
        },
        estimated: { count: 1, values: [value({ estimated: true, amount: '300.000000' })] },
        validated: { count: 3, values: [value({ amount: '1000.000000', count: 3, unknown_amount_count: 1 })] },
        disputed: { count: 1, values: [value({ currency: 'EUR', amount: null, unknown_amount_count: 1 })] },
        recovered: { count: 1, values: [value({ amount: '250.000000', amount_basis: 'recovered_amount' })] },
      }),
    });

    // Sete cartões, na ordem dos estágios.
    const cards = [...el().querySelectorAll('[data-test="stages"] [data-stage]')];
    expect(cards.map((card) => card.getAttribute('data-stage'))).toEqual([...STAGES]);
    expect(cards.map((card) => clean(card.querySelector('hx-badge')?.textContent))).toEqual([
      'Identificado', 'Estimado', 'Em análise', 'Validado', 'Em contestação', 'Recuperado', 'Descartado',
    ]);

    // Cada valor exibido é exatamente um dos que a API mandou, no seu estágio, moeda e natureza.
    expect(amountAt('stages', 'identified', 'BRL', 'measured')).toBe('BRL100,00');
    expect(amountAt('stages', 'identified', 'BRL', 'estimated')).toBe('BRL40,00');
    expect(amountAt('stages', 'identified', 'USD', 'measured')).toBe('USD7,00');
    expect(amountAt('stages', 'estimated', 'BRL', 'estimated')).toBe('BRL300,00');
    expect(amountAt('stages', 'validated', 'BRL', 'measured')).toBe('BRL1.000,00');
    expect(amountAt('stages', 'disputed', 'EUR', 'measured')).toBe('não quantificado');
    expect(amountAt('stages', 'recovered', 'BRL', 'recovered')).toBe('BRL250,00');
    // São sete valores e nada além deles: nenhum elemento a mais com dinheiro.
    expect(el().querySelectorAll('[data-test="stages"] [data-cell="amount"]')).toHaveLength(7);
    expect(el().querySelectorAll('[data-test="stages"] hx-money')).toHaveLength(6);

    // Rótulos: estimado sempre rotulado; no recuperado, "valor recuperado" e nunca "estimado".
    const label = (stage: string, nature: string): string =>
      clean(el().querySelector(`[data-test="stages"] [data-stage="${stage}"] [data-nature="${nature}"] .eyebrow`)?.textContent);
    expect(label('identified', 'measured')).toBe('Apurado · BRL');
    expect(label('identified', 'estimated')).toBe('Estimado · BRL');
    expect(label('recovered', 'recovered')).toBe('Valor recuperado · BRL');
    expect(el().querySelector('[data-stage="recovered"] [data-nature="estimated"]')).toBeNull();
    expect(clean(el().querySelector('[data-stage="recovered"]')?.textContent)).not.toContain('Estimado');
    expect(clean(el().querySelector('[data-stage="validated"]')?.textContent)).toContain('1 não quantificado(s)');

    // Estágios sem achado continuam aparecendo, vazios — sem zero monetário.
    for (const stage of ['under_analysis', 'dismissed']) {
      const card = clean(el().querySelector(`[data-test="stages"] [data-stage="${stage}"]`)?.textContent);
      expect(card).toContain('Nenhum achado neste estágio.');
      expect(card).not.toContain('0,00');
    }

    // Nenhuma soma aparece em lugar nenhum da tela:
    const forbidden = [
      '140,00', // identificado BRL apurado + estimado
      '107,00', // identificado BRL + USD
      '147,00', // identificado inteiro
      '340,00', // estimados de estágios diferentes
      '440,00', // identificado BRL + estimado
      '1.100,00', // identificado + validado
      '1.140,00',
      '1.250,00', // validado + recuperado
      '1.300,00',
      '1.440,00', // tudo BRL sem o recuperado
      '1.447,00',
      '1.690,00', // tudo BRL
      '1.697,00', // tudo, misturando moedas
      '350,00', // identificado + recuperado
      '290,00', // estimado + recuperado
      '550,00',
    ];
    for (const sum of forbidden) {
      expect(text()).not.toContain(sum);
    }

    // Não há elemento de total: o único "total" na tela é o aviso do servidor dizendo que ele não existe.
    const notice = el().querySelector('[data-test="notice"]') as HTMLElement;
    expect(clean(notice.textContent)).toBe(NOTICE);
    expect(text().replace(NOTICE, '')).not.toMatch(/\btota(l|is)\b/i);
    expect(el().querySelector('tfoot, [data-cell="total"], [data-test*="total"]')).toBeNull();
    // A contagem de cada cartão é a do servidor (4, 1, 0, 3, 1, 1, 0) — não há contagem geral (10).
    expect(cards.map((card) => clean(card.querySelector('[data-cell="count"]')?.textContent))).toEqual([
      '4 achado(s)', '1 achado(s)', '0 achado(s)', '3 achado(s)', '1 achado(s)', '1 achado(s)', '0 achado(s)',
    ]);
    expect(text()).not.toContain('10 achado(s)');
  });

  it('perdas recorrentes: bloco próprio, também por estágio, moeda e natureza', async () => {
    await setup();
    await answer({
      summary: summary(
        { identified: { count: 2, values: [value({ amount: '500.000000', count: 2 })] } },
        { identified: { count: 1, values: [value({ amount: '90.000000' }), value({ currency: 'USD', estimated: true, amount: '12.000000' })] } },
      ),
    });
    expect(el().querySelectorAll('[data-test="recurring"] [data-stage]')).toHaveLength(7);
    expect(amountAt('recurring', 'identified', 'BRL', 'measured')).toBe('BRL90,00');
    expect(amountAt('recurring', 'identified', 'USD', 'estimated')).toBe('USD12,00');
    expect(amountAt('stages', 'identified', 'BRL', 'measured')).toBe('BRL500,00');
    // Recorrentes não se somam aos indicadores (500 + 90) nem entre moedas (90 + 12).
    expect(text()).not.toContain('590,00');
    expect(text()).not.toContain('102,00');
    expect(text()).toContain('não se somam a eles');
  });

  it('detectores: os treze, com método, limitações e versão; indisponível mostra o motivo, nunca zero', async () => {
    await setup(ALL, '/?client_id=c1');
    options().flush({ clients: [{ id: 'c1', name: 'Cliente de Teste' }], companies: [], accounts: [], currencies: [] });
    one('/summary').flush(summary());
    const req = one('/detectors');
    expect(req.request.params.get('client_id')).toBe('c1');
    req.flush({
      data: detectors({
        duplicate_charge: {
          requires: 'reconciliation',
          availability: { status: 'unavailable', reason: 'indisponível: nenhuma execução de conciliação concluída cobre o período; sem conciliação não há como saber o que ficou sem correspondência' },
        },
        withheld_amount: {
          stages: stages({ identified: { count: 2, values: [value({ amount: '33.000000', count: 2 })] } }),
        },
      }),
      meta: { notice: NOTICE },
    });
    one('/findings').flush({ data: [] });
    one('/runs').flush({ data: [] });
    await settle();

    const items = [...el().querySelectorAll('[data-test="detectors"] [data-detector]')];
    expect(items).toHaveLength(13);
    expect(items.map((item) => item.getAttribute('data-detector'))).toEqual([...DETECTOR_KEYS]);
    for (const item of items) {
      const key = item.getAttribute('data-detector');
      const body = clean(item.textContent);
      expect(body).toContain(`Método: Método de ${key}.`);
      expect(body).toContain(`Limitações: Limitações de ${key}.`);
      expect(body).toContain('v1.0.0');
    }
    const unavailable = el().querySelector('[data-detector="duplicate_charge"]') as HTMLElement;
    expect(unavailable.getAttribute('data-availability')).toBe('unavailable');
    expect(clean(unavailable.querySelector('[data-cell="availability"]')?.textContent)).toBe(
      'indisponível: nenhuma execução de conciliação concluída cobre o período; sem conciliação não há como saber o que ficou sem correspondência',
    );
    // Sem dados não há contagem nem valor: nada de "0 achado(s)" ou "0,00".
    expect(unavailable.querySelector('[data-cell="stage"]')).toBeNull();
    expect(clean(unavailable.textContent)).not.toMatch(/\b0 achado|0,00/);
    const available = el().querySelector('[data-detector="withheld_amount"]') as HTMLElement;
    expect(clean(available.textContent)).toContain('Disponível');
    expect(clean(available.querySelector('[data-cell="stage"]')?.textContent)).toContain('Identificado: 2 achado(s) · Apurado BRL33,00');
    expect(clean(el().querySelector('[data-detector="excess_fee"]')?.textContent)).toContain('Nenhum achado deste detector no recorte.');
  });

  it('detectores sem cliente (unknown): pede para selecionar um cliente', async () => {
    await setup();
    await answer({
      detectors: detectors(
        Object.fromEntries(
          DETECTOR_KEYS.map((key) => [key, { availability: { status: 'unknown', reason: 'selecione um cliente: a disponibilidade depende dos dados de cada cliente' } }]),
        ),
      ),
    });
    const items = [...el().querySelectorAll('[data-test="detectors"] [data-detector]')];
    expect(items).toHaveLength(13);
    for (const item of items) {
      expect(item.getAttribute('data-availability')).toBe('unknown');
      expect(clean(item.querySelector('[data-cell="availability"]')?.textContent).toLowerCase()).toContain('selecione um cliente');
      expect(clean(item.textContent)).not.toContain('Disponível');
    }
  });

  it('lista de achados: null é "não quantificado"; estimado mostra o método; recuperado mostra o valor recuperado', async () => {
    await setup();
    await answer({
      findings: [
        finding,
        { ...finding, id: 'f2', detector_key: 'unclassified_expense', amount: null },
        { ...finding, id: 'f3', detector_key: 'withheld_amount', amount: '77.000000', amount_is_estimate: true, estimation_method: 'Bruto − taxa − líquido, sem abater imposto.' },
        { ...finding, id: 'f4', detector_key: 'missing_refund', stage: 'recovered', amount: '900.000000', amount_is_estimate: true, estimation_method: 'x', recovered_amount: '60.000000' },
      ],
    });
    const row = (label: string): string => clean([...el().querySelectorAll('hx-data-table tbody tr')].find((tr) => tr.textContent?.includes(label))?.textContent);
    expect(row('Venda sem recebimento')).toContain('120,50');
    expect(row('Venda sem recebimento')).toContain('Apurado');
    expect(row('Despesa não classificada')).toContain('não quantificado');
    expect(row('Despesa não classificada')).not.toContain('0,00');
    expect(row('Valor retido')).toContain('77,00');
    expect(row('Valor retido')).toContain('Estimado');
    expect(row('Valor retido')).toContain('Método: Bruto − taxa − líquido, sem abater imposto.');
    // Recuperado: o valor exibido é o recuperado; a estimativa (900) não aparece como recuperada.
    expect(row('Estorno ausente')).toContain('60,00');
    expect(row('Estorno ausente')).toContain('Valor recuperado');
    expect(row('Estorno ausente')).not.toContain('900,00');
    expect(row('Estorno ausente')).not.toContain('Estimado');
  });

  it('query string → filtros: cada bloco recebe só os parâmetros que o afetam', async () => {
    await setup(
      ALL,
      '/?client_id=c1&detector_key=excess_fee&currency=BRL&date_from=2026-03-01&date_to=2026-03-31&stage=validated&is_recurring=true&amount_is_estimate=false',
    );
    options().flush({ clients: [], companies: [], accounts: [], currencies: [] });
    const shared = ['client_id', 'currency', 'date_from', 'date_to', 'detector_key'];
    const sum = one('/summary');
    expect(sum.request.params.keys().sort()).toEqual(shared);
    sum.flush(summary());
    const det = one('/detectors');
    expect(det.request.params.keys().sort()).toEqual(shared);
    det.flush({ data: detectors() });
    const list = one('/findings');
    expect(list.request.params.get('stage')).toBe('validated');
    expect(list.request.params.get('is_recurring')).toBe('true');
    expect(list.request.params.get('amount_is_estimate')).toBe('false');
    expect(list.request.params.get('detector_key')).toBe('excess_fee');
    expect(list.request.params.get('currency')).toBe('BRL');
    expect(list.request.params.get('date_from')).toBe('2026-03-01');
    expect(list.request.params.get('date_to')).toBe('2026-03-31');
    expect(list.request.params.get('limit')).toBe('50');
    list.flush({ data: [] });
    const runs = one('/runs');
    expect(runs.request.params.get('client_id')).toBe('c1');
    expect(runs.request.params.get('limit')).toBe('10');
    expect(runs.request.params.has('stage')).toBe(false);
    runs.flush({ data: [] });
    await settle();
    expect(text()).toContain('Nenhum achado corresponde aos filtros aplicados.');
    // Mesmo filtrando por estágio, os sete cartões continuam lá.
    expect(el().querySelectorAll('[data-test="stages"] [data-stage]')).toHaveLength(7);
  });

  it('filtro de estágio recarrega só a lista de achados', async () => {
    await setup();
    await answer();
    (fixture.componentInstance as unknown as { filters: { set(patch: Record<string, string>): void } }).filters.set({ stage: 'dismissed' });
    await vi.waitFor(() => expect(router.url).toContain('stage=dismissed'));
    fixture.detectChanges();
    const list = one('/findings');
    expect(list.request.params.get('stage')).toBe('dismissed');
    list.flush({ data: [] });
    http.expectNone((r) => r.url === `${BASE}/summary`);
    http.expectNone((r) => r.url === `${BASE}/detectors`);
    http.expectNone((r) => r.url === `${BASE}/runs`);
    await settle();
  });

  it('paginação: "carregar mais" pede a página seguinte pelo cursor', async () => {
    await setup();
    options().flush({ clients: [], companies: [], accounts: [], currencies: [] });
    one('/summary').flush(summary());
    one('/detectors').flush({ data: detectors() });
    one('/findings').flush({ data: [finding], page: { has_more: true, next_cursor: 'abc' } });
    one('/runs').flush({ data: [] });
    await settle();
    ([...el().querySelectorAll('button')].find((b) => b.textContent?.includes('Carregar mais')) as HTMLButtonElement).click();
    fixture.detectChanges();
    const next = one('/findings');
    expect(next.request.params.get('cursor')).toBe('abc');
    next.flush({ data: [{ ...finding, id: 'f9', detector_key: 'missing_refund' }], page: { has_more: false } });
    await settle();
    expect(text()).toContain('Estorno ausente');
    expect(el().querySelectorAll('hx-data-table tbody tr')).toHaveLength(2);
  });

  it('clicar em um achado abre o painel de detalhe na mesma rota (query param)', async () => {
    await setup();
    await answer({ findings: [finding] });
    const row = [...el().querySelectorAll('hx-data-table tbody tr')].find((tr) => tr.textContent?.includes('Venda sem recebimento')) as HTMLElement;
    row.click();
    await vi.waitFor(() => expect(router.url).toContain('achado=f1'));
    fixture.detectChanges();
    one('/findings/f1').flush({ ...finding, signals: [], events: [], transitions: [{ target_stage: 'under_analysis', label: 'Em análise', requires: ['justification'] }] });
    await settle();
    expect(el().querySelector('app-leakage-finding-panel')).not.toBeNull();
    expect(clean(el().querySelector('[data-test="rationale"]')?.textContent)).toBe('Venda sem recebimento correspondente.');
    expect([...el().querySelectorAll('[data-target]')].map((b) => b.getAttribute('data-target'))).toEqual(['under_analysis']);
    // Abrir o painel não refaz as outras cargas.
    http.expectNone((r) => r.url === `${BASE}/summary`);
    http.expectNone((r) => r.url === `${BASE}/findings`);
  });

  it('link direto com ?achado= abre o painel; sem audits.classify não há mudança de estágio', async () => {
    await setup(['leakage.read'], '/?achado=f1');
    options().flush({ clients: [], companies: [], accounts: [], currencies: [] });
    one('/summary').flush(summary());
    one('/detectors').flush({ data: detectors() });
    const list = one('/findings');
    // O achado aberto não é filtro da lista.
    expect(list.request.params.has('achado')).toBe(false);
    list.flush({ data: [finding] });
    one('/runs').flush({ data: [] });
    one('/findings/f1').flush({ ...finding, signals: [], events: [], transitions: [{ target_stage: 'under_analysis', label: 'Em análise', requires: ['justification'] }] });
    await settle();
    expect(el().querySelector('app-leakage-finding-panel')).not.toBeNull();
    expect(el().querySelector('[data-test="promote"]')).toBeNull();
    expect(el().querySelector('[data-target]')).toBeNull();
    expect(text()).not.toContain('Executar detecção');
  });

  it('mudança de estágio no painel recarrega indicadores, detectores e lista', async () => {
    await setup(ALL, '/?achado=f1');
    const transitions = [{ target_stage: 'under_analysis', label: 'Em análise', requires: ['justification'] }];
    one('/findings/f1').flush({ ...finding, signals: [], events: [], transitions });
    await answer({ findings: [finding] });
    (el().querySelector('[data-target="under_analysis"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    const field = el().querySelector('[data-test="promote-form"] textarea') as HTMLTextAreaElement;
    field.value = 'Vou conferir contra o extrato';
    field.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    (el().querySelector('[data-test="promote-form"]') as HTMLFormElement).dispatchEvent(new Event('submit', { cancelable: true }));
    fixture.detectChanges();
    const post = http.expectOne((r) => r.method === 'POST' && r.url === `${BASE}/findings/f1/promote`);
    expect(post.request.body).toEqual({ target_stage: 'under_analysis', justification: 'Vou conferir contra o extrato' });
    post.flush({ ...finding, stage: 'under_analysis', signals: [], events: [], transitions: [] });
    fixture.detectChanges();
    one('/summary').flush(summary({ under_analysis: { count: 1, values: [value({ amount: '120.500000' })] } }));
    one('/detectors').flush({ data: detectors() });
    one('/findings').flush({ data: [{ ...finding, stage: 'under_analysis' }] });
    await settle();
    expect(amountAt('stages', 'under_analysis', 'BRL', 'measured')).toBe('BRL120,50');
  });

  it('sem audits.run o botão "Executar detecção" não existe', async () => {
    await setup(['leakage.read', 'audits.classify']);
    await answer();
    expect(text()).not.toContain('Executar detecção');
    expect(el().querySelector('hx-modal')).toBeNull();
  });

  it('execuções: resultado por detector com disponível/indisponível + motivo; contagens nulas são travessão', async () => {
    await setup();
    await answer({ runs: [completed, { ...run, id: 'run-2' }] });
    const done = el().querySelector('[data-run="run-1"]') as HTMLElement;
    expect(clean(done.textContent)).toContain('Concluída');
    expect(clean(done.querySelector('[data-cell="counts"]')?.textContent)).toBe('Criados 3 · Atualizados 1 · Agrupados 1 · Inalterados 2 · Condição desfeita 0');
    const cells = (key: string): string[] => [...done.querySelectorAll(`[data-run-detector="${key}"] td`)].map((td) => clean(td.textContent));
    expect(cells('withheld_amount')).toEqual(['Valor retido v1.0.0', 'Disponível', '6', '3', '1', '1', '2', '0']);
    const unavailable = cells('excess_fee');
    expect(unavailable[1]).toBe('indisponível: nenhuma auditoria executada cobre o período; sem auditoria não há valor esperado nem vigência de contrato apurados');
    // Detector que não rodou não tem contagem: travessão, nunca zero.
    expect(unavailable.slice(2)).toEqual(['—', '—', '—', '—', '—', '—']);
    const pending = el().querySelector('[data-run="run-2"]') as HTMLElement;
    expect(clean(pending.textContent)).toContain('Na fila');
    expect(pending.querySelector('[data-cell="counts"]')).toBeNull();
    expect(pending.querySelector('table')).toBeNull();
    expect(clean(pending.textContent)).toContain('só existe quando a execução termina');
    expect(text()).toContain('01/03/2026 a 31/03/2026');
    expect(text()).toContain('Pessoa Auditora');
  });

  it('execução pendente é relida até terminar; ao concluir tudo recarrega e a sondagem para', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    await setup();
    await answer({ runs: [run] });
    vi.advanceTimersByTime(2600);
    one('/runs/run-1').flush(completed);
    fixture.detectChanges();
    one('/summary').flush(summary({ identified: { count: 3, values: [value({ amount: '33.000000', count: 3 })] } }));
    one('/detectors').flush({ data: detectors() });
    one('/findings').flush({ data: [finding], page: { has_more: false } });
    await settle();
    expect(text()).toContain('Concluída');
    expect(amountAt('stages', 'identified', 'BRL', 'measured')).toBe('BRL33,00');
    // Nada mais pendente: a sondagem para.
    vi.advanceTimersByTime(5200);
    http.expectNone((r) => r.url === `${BASE}/runs/run-1`);
  });

  it('a sondagem para quando a tela é destruída', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    await setup();
    await answer({ runs: [run] });
    fixture.destroy();
    vi.advanceTimersByTime(10000);
    http.expectNone((r) => r.url === `${BASE}/runs/run-1`);
  });

  describe('executar detecção', () => {
    const instance = () =>
      fixture.componentInstance as unknown as Record<'runClient' | 'runCompany' | 'runStart' | 'runEnd', { set(value: string): void }>;

    async function openForm(): Promise<HTMLFormElement> {
      await setup();
      await answer();
      const button = [...el().querySelectorAll('button')].find((b) => b.textContent?.includes('Executar detecção')) as HTMLButtonElement;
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

    it('envia cliente, empresa opcional e período; 202 fecha o formulário e recarrega as execuções', async () => {
      const form = await openForm();
      instance().runClient.set('c1');
      instance().runCompany.set('e1');
      instance().runStart.set('2026-03-01');
      instance().runEnd.set('2026-03-31');
      submit(form);
      const post = http.expectOne((r) => r.method === 'POST' && r.url === `${BASE}/runs`);
      expect(post.request.body).toEqual({ client_id: 'c1', company_id: 'e1', period_start: '2026-03-01', period_end: '2026-03-31' });
      post.flush(run, { status: 202, statusText: 'Accepted' });
      fixture.detectChanges();
      one('/runs').flush({ data: [run], page: { has_more: false } });
      await settle();
      expect(el().querySelector('hx-modal')).toBeNull();
      expect(text()).toContain('Na fila');
    });

    it('422 do backend aparece no campo; 404/403 aparecem como mensagem', async () => {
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
      submit(form);
      http
        .expectOne((r) => r.method === 'POST' && r.url === `${BASE}/runs`)
        .flush({ status: 404, detail: 'Cliente não encontrado ou fora do seu escopo.' }, { status: 404, statusText: 'x' });
      fixture.detectChanges();
      expect(text()).toContain('Cliente não encontrado ou fora do seu escopo.');
    });
  });
});
