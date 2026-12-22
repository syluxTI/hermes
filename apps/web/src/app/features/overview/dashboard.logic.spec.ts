import { describe, expect, it } from 'vitest';

import { TX_FILTER_DEFAULTS, exportPlan, txFilterParams } from '../ledger/ledger.filters';
import { readFilters } from '../../ui/navigation';
import {
  CHARTS,
  DASHBOARD_DEFAULTS,
  EMPTY_INDICATOR_REASON,
  FUTURE_CHARTS,
  Indicator,
  Series,
  activeShortcut,
  categoryPanels,
  dashboardParams,
  drillLink,
  interpretIndicator,
  interpretValue,
  periodShortcut,
  timeBuckets,
  timePanels,
} from './dashboard.logic';

const indicator = (over: Partial<Indicator>): Indicator => ({
  key: 'gross_revenue',
  label: 'Receita bruta',
  definition: 'Soma do bruto das vendas.',
  available: true,
  values: [],
  reason: null,
  drilldown: null,
  components: [],
  ...over,
});

describe('interpretação dos valores: vazio × desconhecido × parcial × indisponível', () => {
  it('indisponível mostra o motivo e nenhum valor', () => {
    const view = interpretIndicator(indicator({ available: false, reason: 'Depende da auditoria (Fase 7).', values: [] }));
    expect(view.kind).toBe('unavailable');
    expect(view.reason).toBe('Depende da auditoria (Fase 7).');
    expect(view.values).toEqual([]);
  });

  it('disponível sem valores é vazio com motivo — não zero', () => {
    const view = interpretIndicator(indicator({ values: [] }));
    expect(view.kind).toBe('empty');
    expect(view.reason).toBe(EMPTY_INDICATOR_REASON);
    expect(view.values).toEqual([]);
  });

  it('amount nulo com registros é desconhecido, sem texto de valor', () => {
    const value = interpretValue({ currency: 'BRL', amount: null, record_count: 3, known_count: 0 });
    expect(value.kind).toBe('unknown');
    expect(value.text).toBeNull();
    expect(value.amount).toBeNull();
    expect(value.note).toContain('valor desconhecido nos 3 registros');
  });

  it('known_count menor que record_count é soma parcial sinalizada', () => {
    const value = interpretValue({ currency: 'BRL', amount: '150.000000', record_count: 5, known_count: 2 });
    expect(value.kind).toBe('partial');
    expect(value.text).toBe('BRL 150,00');
    expect(value.note).toBe('soma parcial: valor conhecido em 2 de 5 registros');
  });

  it('valor conhecido traz a contagem; zero conhecido é zero de verdade', () => {
    const known = interpretValue({ currency: 'BRL', amount: '1234.560000', record_count: 1, known_count: 1 });
    expect(known.kind).toBe('known');
    expect(known.text).toBe('BRL 1.234,56');
    expect(known.note).toBe('1 registro');
    expect(interpretValue({ currency: 'BRL', amount: '0.000000', record_count: 2, known_count: 2 }).text).toBe('BRL 0,00');
  });

  it('um valor por moeda, na ordem da API, nunca somados', () => {
    const view = interpretIndicator(
      indicator({
        values: [
          { currency: 'BRL', amount: '10.000000', record_count: 1, known_count: 1 },
          { currency: 'USD', amount: '7.000000', record_count: 1, known_count: 1 },
        ],
      }),
    );
    expect(view.kind).toBe('values');
    expect(view.values.map((v) => v.text)).toEqual(['BRL 10,00', 'USD 7,00']);
  });

  it('parcelas sem registro ficam de fora; as demais levam o próprio drilldown', () => {
    const view = interpretIndicator(
      indicator({
        key: 'fees',
        values: [{ currency: 'BRL', amount: '5.000000', record_count: 2, known_count: 2 }],
        components: [
          { key: 'embedded_fees', label: 'Taxas embutidas', values: [{ currency: 'BRL', amount: '5.000000', record_count: 2, known_count: 2 }], drilldown: { resource: 'transactions', filters: { has_fee: true }, amount_field: 'fee_amount' } },
          { key: 'fee_transactions', label: 'Lançamentos de taxa', values: [], drilldown: null },
        ],
      }),
    );
    expect(view.components.map((c) => c.key)).toEqual(['embedded_fees']);
    expect(view.components[0].values[0].link).toEqual({ route: '/transacoes', queryParams: { has_fee: 'true', currency: 'BRL' } });
    expect(view.values[0].link).toBeNull();
  });
});

describe('drilldown (BR-113)', () => {
  const drilldown = {
    resource: 'transactions',
    filters: { client_id: 'c-1', date_from: '2026-01-01', date_to: '2026-01-31', direction: ['inflow'], kind: ['sale', 'service'] },
    amount_field: 'gross_amount',
  };

  it('leva à tela do recurso com os filtros do indicador e a moeda do valor', () => {
    expect(drillLink(drilldown, 'BRL')).toEqual({
      route: '/transacoes',
      queryParams: { client_id: 'c-1', date_from: '2026-01-01', date_to: '2026-01-31', direction: 'inflow', kind: 'sale,service', currency: 'BRL' },
    });
    expect(drillLink({ ...drilldown, resource: 'financial_movements' })?.route).toBe('/movimentacoes');
  });

  it('não sobrescreve a moeda que já veio no filtro; recurso desconhecido não gera link', () => {
    expect(drillLink({ ...drilldown, filters: { currency: 'USD' } }, 'BRL')?.queryParams).toEqual({ currency: 'USD' });
    expect(drillLink({ ...drilldown, resource: 'audits' })).toBeNull();
    expect(drillLink(null)).toBeNull();
  });

  it('a tela de destino reconstrói os mesmos filtros (e os mesmos da exportação)', () => {
    const link = drillLink(drilldown, 'BRL');
    const state = readFilters(TX_FILTER_DEFAULTS, (key) => link?.queryParams[key] ?? null);
    // `date_field` explícito é o padrão do backend (occurred_at): mesmo recorte do indicador.
    expect(exportPlan('transactions', txFilterParams(state)).filters).toEqual({
      ...drilldown.filters,
      currency: 'BRL',
      date_field: 'occurred_at',
    });
  });
});

describe('séries por moeda, sem preencher lacunas com zero', () => {
  const point = (x: string, amount: string | null, record = 1, known = amount === null ? 0 : record) => ({ x, label: null, amount, record_count: record, known_count: known });
  const series: Series[] = [
    { key: 'inflow', label: 'Entradas', currency: 'BRL', points: [point('2026-01-01', '10.000000'), point('2026-01-04', '40.000000')] },
    { key: 'outflow', label: 'Saídas', currency: 'BRL', points: [point('2026-01-02', '5.000000'), point('2026-01-04', null, 2)] },
    { key: 'inflow', label: 'Entradas', currency: 'USD', points: [point('2026-01-03', '3.000000')] },
  ];

  it('um painel por moeda; moedas nunca dividem o eixo', () => {
    const panels = timePanels({ series, granularity: 'day' });
    expect(panels.map((p) => p.currency)).toEqual(['BRL', 'USD']);
    expect(panels[1].categories).toEqual(['03/01/2026']);
    expect(panels[1].series).toEqual([{ key: 'inflow', label: 'Entradas', values: ['3.000000'] }]);
  });

  it('período sem ponto é null (lacuna), nunca "0"', () => {
    const [brl] = timePanels({ series, granularity: 'day' });
    expect(brl.categories).toEqual(['01/01/2026', '02/01/2026', '03/01/2026', '04/01/2026']);
    expect(brl.series[0].values).toEqual(['10.000000', null, null, '40.000000']);
    expect(brl.series[1].values).toEqual([null, '5.000000', null, null]);
    for (const s of brl.series) {
      expect(s.values.some((v) => v !== null && Number(v) === 0)).toBe(false);
    }
    expect(brl.notes.some((n) => n.startsWith('1 período(s) sem nenhum registro'))).toBe(true);
    expect(brl.notes.some((n) => n.includes('Saídas: valor desconhecido em 1 ponto(s)'))).toBe(true);
  });

  it('monta a grade contínua por dia, semana e mês', () => {
    expect(timeBuckets(['2026-01-30', '2026-02-02'], 'day')).toEqual(['2026-01-30', '2026-01-31', '2026-02-01', '2026-02-02']);
    expect(timeBuckets(['2026-01-05', '2026-01-26'], 'week')).toEqual(['2026-01-05', '2026-01-12', '2026-01-19', '2026-01-26']);
    expect(timeBuckets(['2025-11-01', '2026-02-01'], 'month')).toEqual(['2025-11-01', '2025-12-01', '2026-01-01', '2026-02-01']);
    expect(timeBuckets([], 'day')).toEqual([]);
  });

  it('sem série não há painel (o gráfico mostra vazio, não eixo com zeros)', () => {
    expect(timePanels({ series: [], granularity: 'month' })).toEqual([]);
    expect(categoryPanels({ series: [] })).toEqual([]);
  });

  it('categoria com uma série vira composição; soma parcial fica na dica', () => {
    const cat = (x: string | null, label: string | null, amount: string | null, record: number, known: number) => ({ x, label, amount, record_count: record, known_count: known });
    const [panel] = categoryPanels({
      series: [{ key: 'fees', label: 'Taxas', currency: 'BRL', points: [cat('a-1', 'Conta A', '12.000000', 3, 3), cat('a-2', 'Conta B', '4.000000', 4, 1), cat(null, null, null, 2, 0)] }],
    });
    expect(panel.breakdown).toEqual([
      { label: 'Conta A', value: '12.000000', hint: '3 registros' },
      { label: 'Conta B', value: '4.000000', hint: 'soma parcial: conhecido em 1 de 4 registros' },
      { label: 'Sem categoria informada', value: null, hint: '2 registros' },
    ]);
  });

  it('categoria com várias séries alinha por categoria, com null onde a série não tem ponto', () => {
    const cat = (x: string, amount: string) => ({ x, label: x.toUpperCase(), amount, record_count: 1, known_count: 1 });
    const [panel] = categoryPanels({
      series: [
        { key: 'inflow', label: 'Entradas', currency: 'BRL', points: [cat('a', '1.000000'), cat('b', '2.000000')] },
        { key: 'outflow', label: 'Saídas', currency: 'BRL', points: [cat('b', '3.000000'), cat('c', '4.000000')] },
      ],
    });
    expect(panel.categories).toEqual(['A', 'B', 'C']);
    expect(panel.series.map((s) => s.values)).toEqual([
      ['1.000000', '2.000000', null],
      [null, '3.000000', '4.000000'],
    ]);
    expect(panel.breakdown).toEqual([]);
  });
});

describe('drilldown das fases 6 e 7: parâmetros que cada tela lê', () => {
  it('vazamento: a tela lê os mesmos filtros, o link reproduz o número', () => {
    const link = drillLink(
      { resource: 'leakage/findings', filters: { stage: ['validated'], client_id: 'c-1', company_id: 'e-1', date_from: '2026-01-01', date_to: '2026-01-31' }, amount_field: 'amount' },
      'BRL',
    );
    expect(link).toEqual({
      route: '/vazamento',
      queryParams: { stage: 'validated', client_id: 'c-1', company_id: 'e-1', date_from: '2026-01-01', date_to: '2026-01-31', currency: 'BRL' },
    });
    expect(link?.caveat).toBeUndefined();
  });

  it('conciliação: leva os estados divergentes e avisa que a fila não filtra por período nem lista os já revisados', () => {
    const link = drillLink(
      {
        resource: 'reconciliation/items',
        filters: { status: ['divergent', 'critical_inconsistency'], client_id: 'c-1', financial_account_id: 'a-1', date_from: '2026-01-01', date_to: '2026-01-31' },
        amount_field: 'amount_difference',
      },
      'USD',
    );
    expect(link?.route).toBe('/conciliacao');
    expect(link?.queryParams).toEqual({
      status: 'divergent,critical_inconsistency',
      client_id: 'c-1',
      financial_account_id: 'a-1',
      date_from: '2026-01-01',
      date_to: '2026-01-31',
      currency: 'USD',
    });
    expect(link?.caveat).toContain('não filtra por: período.');
    expect(link?.caveat).toContain('aguardam decisão');
    // Sem período, sobra só o limite fixo da fila.
    const plain = drillLink({ resource: 'reconciliation/items', filters: { status: ['divergent'] }, amount_field: 'amount_difference' }, 'BRL');
    expect(plain?.caveat).not.toContain('não filtra por');
    expect(plain?.caveat).toContain('aguardam decisão');
  });

  it('contestações: o estado vira dispute_status e os filtros que a tela não tem são declarados', () => {
    const disputed = drillLink(
      { resource: 'disputes', filters: { status: ['submitted', 'in_progress'], client_id: 'c-1', sent_from: '2026-01-01', sent_to: '2026-01-31' }, amount_field: 'claimed_amount' },
      'BRL',
    );
    expect(disputed?.route).toBe('/auditorias');
    expect(disputed?.queryParams).toEqual({ dispute_status: 'submitted,in_progress', client_id: 'c-1' });
    expect(disputed?.caveat).toBe('A tela de destino não filtra por: moeda, período de envio.');

    const recovered = drillLink({ resource: 'disputes', filters: { has_recovery: true }, amount_field: 'recovered_amount' }, 'BRL');
    expect(recovered?.queryParams).toEqual({});
    expect(recovered?.caveat).toBe('A tela de destino não filtra por: apenas contestações com recuperação, moeda.');
  });

  it('achados de auditoria: só o cliente segue; o resto é declarado, nunca enviado com outro nome', () => {
    const link = drillLink(
      { resource: 'findings', filters: { audit_status: ['approved', 'closed'], client_id: 'c-1', company_id: 'e-1', date_from: '2026-01-01' }, amount_field: 'charged_value' },
      'BRL',
    );
    expect(link?.route).toBe('/auditorias');
    // `status` da tela é o estado de UMA auditoria (valor único na API): a lista não vai nele.
    expect(link?.queryParams).toEqual({ client_id: 'c-1' });
    expect(link?.caveat).toContain('não filtra por: empresa, moeda, período, situação da auditoria.');
    expect(link?.caveat).toContain('dentro de cada auditoria');
  });

  it('o cartão recebe o aviso junto com o link', () => {
    const view = interpretIndicator(
      indicator({
        key: 'divergent_amounts',
        values: [{ currency: 'BRL', amount: '10.500000', record_count: 2, known_count: 1 }],
        drilldown: { resource: 'reconciliation/items', filters: { status: ['divergent', 'critical_inconsistency'] }, amount_field: 'amount_difference' },
      }),
    );
    expect(view.values[0].kind).toBe('partial');
    expect(view.values[0].link?.route).toBe('/conciliacao');
    expect(view.values[0].link?.queryParams).toEqual({ status: 'divergent,critical_inconsistency', currency: 'BRL' });
    expect(view.values[0].link?.caveat).toBeTruthy();
  });

  it('todo gráfico que a API calcula tem forma de desenho; nenhum fica como fase futura', () => {
    expect(FUTURE_CHARTS).toEqual([]);
    expect(CHARTS.map((c) => c.key)).toEqual(expect.arrayContaining(['divergences', 'audits', 'recovery', 'recurring_losses']));
    expect(new Set(CHARTS.map((c) => c.key)).size).toBe(CHARTS.length);
  });
});

describe('filtros e atalhos de período', () => {
  it('a granularidade não vai para o resumo', () => {
    expect(dashboardParams({ ...DASHBOARD_DEFAULTS, client_id: 'c-1', currency: ' BRL ', granularity: 'week' })).toEqual({ client_id: 'c-1', currency: 'BRL' });
  });

  it('atalhos em datas civis inclusivas', () => {
    expect(periodShortcut('this_month', '2026-02-10')).toEqual({ date_from: '2026-02-01', date_to: '2026-02-28' });
    expect(periodShortcut('this_month', '2028-02-10').date_to).toBe('2028-02-29');
    expect(periodShortcut('last_month', '2026-01-15')).toEqual({ date_from: '2025-12-01', date_to: '2025-12-31' });
    expect(periodShortcut('last_90', '2026-03-31')).toEqual({ date_from: '2026-01-01', date_to: '2026-03-31' });
    expect(periodShortcut('this_year', '2026-07-04')).toEqual({ date_from: '2026-01-01', date_to: '2026-12-31' });
  });

  it('reconhece o atalho ativo', () => {
    expect(activeShortcut('2026-02-01', '2026-02-28', '2026-02-10')).toBe('this_month');
    expect(activeShortcut('2026-02-02', '2026-02-28', '2026-02-10')).toBeNull();
    expect(activeShortcut('', '', '2026-02-10')).toBeNull();
  });
});
