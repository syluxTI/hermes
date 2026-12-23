import { describe, expect, it } from 'vitest';

import { readFilters } from '../../ui/navigation';
import {
  MOVEMENT_FILTER_DEFAULTS,
  TX_FILTER_DEFAULTS,
  balanceView,
  describeFilters,
  exportPlan,
  filtersToQuery,
  integritySeal,
  knownState,
  movementFilterParams,
  movementTotals,
  transactionTotals,
  txFilterParams,
  txListParams,
  unappliedFilters,
} from './ledger.filters';
import { DirectionTotals, MovementSummary, TransactionSummary } from './ledger.models';

function fromQuery<T extends Record<string, string>>(defaults: T, query: Record<string, string>): T {
  return readFilters(defaults, (key) => query[key] ?? null);
}

describe('filtros da tela ↔ query string ↔ corpo de POST /exports', () => {
  const query = {
    client_id: 'c-1',
    company_id: 'e-1',
    date_field: 'competence_date',
    date_from: '2026-01-01',
    date_to: '2026-01-31',
    direction: 'inflow',
    kind: 'sale,refund',
    status: 'settled',
    currency: 'BRL',
    min_amount: '10.50',
    q: 'pix',
    has_fee: 'true',
    sort: '-gross_amount',
  };

  it('a listagem, o resumo e a exportação partem dos mesmos filtros', () => {
    const state = fromQuery(TX_FILTER_DEFAULTS, query);
    const summaryParams = txFilterParams(state);
    const listParams = txListParams(state);

    const { sort, ...listWithoutSort } = listParams;
    expect(sort).toBe('-gross_amount');
    expect(listWithoutSort).toEqual(summaryParams);

    const plan = exportPlan('transactions', summaryParams);
    expect(plan.unsupported).toEqual([]);
    expect(plan.filters).toEqual({
      client_id: 'c-1',
      company_id: 'e-1',
      date_field: 'competence_date',
      date_from: '2026-01-01',
      date_to: '2026-01-31',
      direction: ['inflow'],
      kind: ['sale', 'refund'],
      status: ['settled'],
      currency: 'BRL',
      min_amount: '10.50',
      q: 'pix',
      has_fee: true,
    });
    // Ida e volta: o corpo exportado reconstitui exatamente os parâmetros da tela.
    expect(filtersToQuery(plan.filters)).toEqual(summaryParams);
  });

  it('a ordenação nunca entra no resumo nem na exportação', () => {
    const state = fromQuery(TX_FILTER_DEFAULTS, { sort: 'occurred_at' });
    expect(txFilterParams(state)).toEqual({});
    expect(exportPlan('transactions', txFilterParams(state)).filters).toEqual({});
  });

  it('date_field só é enviado quando há período', () => {
    expect(txFilterParams(fromQuery(TX_FILTER_DEFAULTS, { date_field: 'settled_at' }))).toEqual({});
    expect(txFilterParams(fromQuery(TX_FILTER_DEFAULTS, { date_field: 'settled_at', date_to: '2026-02-01' }))).toEqual({
      date_field: 'settled_at',
      date_to: '2026-02-01',
    });
  });

  it('ordenação desconhecida na URL cai no padrão aceito pela API', () => {
    expect(txListParams(fromQuery(TX_FILTER_DEFAULTS, { sort: 'net_amount' }))['sort']).toBe('-occurred_at');
  });

  it('valor monetário do filtro segue como texto, sem passar por número', () => {
    const state = fromQuery(TX_FILTER_DEFAULTS, { min_amount: '0.10', max_amount: '12345678901234.567890' });
    const plan = exportPlan('transactions', txFilterParams(state));
    expect(plan.filters['min_amount']).toBe('0.10');
    expect(plan.filters['max_amount']).toBe('12345678901234.567890');
  });

  it('abre corretamente a partir de um drilldown do dashboard', () => {
    const drill = { client_id: 'c-1', direction: ['inflow'], status: ['settled', 'pending'], currency: 'BRL', has_fee: true };
    const state = fromQuery(TX_FILTER_DEFAULTS, filtersToQuery(drill));
    expect(state.direction).toBe('inflow');
    expect(state.status).toBe('settled,pending');
    expect(exportPlan('transactions', txFilterParams(state)).filters).toEqual(drill);
  });

  it('movimentações: filtro que a exportação não aceita é apontado, nunca descartado em silêncio', () => {
    const state = fromQuery(MOVEMENT_FILTER_DEFAULTS, {
      financial_account_id: 'a-1',
      bank_statement_id: 's-1',
      direction: 'outflow',
      q: 'tarifa',
      linked: 'false',
      min_amount: '5',
    });
    const plan = exportPlan('financial_movements', movementFilterParams(state));
    expect(plan.unsupported).toEqual(['bank_statement_id', 'linked', 'min_amount', 'q']);
    expect(plan.filters).toEqual({ financial_account_id: 'a-1', direction: ['outflow'] });
  });

  it('movimentações: sem filtro incompatível o corpo é exatamente o da tela', () => {
    const params = movementFilterParams(
      fromQuery(MOVEMENT_FILTER_DEFAULTS, { client_id: 'c-1', date_from: '2026-03-01', date_to: '2026-03-31', direction: 'inflow' }),
    );
    const plan = exportPlan('financial_movements', params);
    expect(plan.unsupported).toEqual([]);
    expect(filtersToQuery(plan.filters)).toEqual(params);
  });

  it('detecta filtro enviado que a API não aplicou (ausente de meta.filters)', () => {
    expect(unappliedFilters({ direction: 'inflow', currency: 'BRL', source_kind: 'file' }, { direction: 'inflow' })).toEqual([
      'currency',
      'source_kind',
    ]);
    expect(unappliedFilters({ currency: 'BRL' }, null)).toEqual([]);
  });

  it('descreve os filtros em texto legível, com nomes quando conhecidos', () => {
    const lines = describeFilters(
      { client_id: 'c-1', kind: ['sale', 'fee'], has_fee: false, date_from: '2026-01-05' },
      (key, id) => (key === 'client_id' && id === 'c-1' ? 'Cliente Exemplo' : null),
    );
    expect(lines.map((l) => `${l.label}: ${l.value}`)).toEqual([
      'Cliente: Cliente Exemplo',
      'De: 05/01/2026',
      'Tipo: Venda, Taxa',
      'Taxa: Sem taxa informada',
    ]);
  });
});

describe('totais do resumo', () => {
  const direction = (over: Partial<DirectionTotals>): DirectionTotals => ({
    count: 4,
    gross_amount: '1000.000000',
    net_amount: '950.000000',
    net_amount_known_count: 4,
    fee_amount: '30.000000',
    fee_amount_known_count: 2,
    tax_amount: null,
    tax_amount_known_count: 0,
    discount_amount: '0.000000',
    discount_amount_known_count: 4,
    ...over,
  });

  it('uma linha por moeda e sentido existente, sem somar nada', () => {
    const summary = {
      count: 7,
      totals: [
        { currency: 'BRL', count: 6, inflow: direction({}), outflow: direction({ count: 2, gross_amount: '80.000000' }) },
        { currency: 'USD', count: 1, inflow: null, outflow: direction({ count: 1, gross_amount: '5.000000' }) },
      ],
    } as unknown as TransactionSummary;
    const rows = transactionTotals(summary);
    expect(rows.map((r) => `${r.currency}/${r.direction}/${r.gross}`)).toEqual([
      'BRL/inflow/1000.000000',
      'BRL/outflow/80.000000',
      'USD/outflow/5.000000',
    ]);
  });

  it('distingue conhecido, parcial e desconhecido — e zero conhecido continua zero', () => {
    const [row] = transactionTotals({ count: 4, totals: [{ currency: 'BRL', count: 4, inflow: direction({}), outflow: null }] } as unknown as TransactionSummary);
    const by = Object.fromEntries(row.components.map((c) => [c.key, c]));
    expect(by['net'].state).toBe('known');
    expect(by['fee'].state).toBe('partial');
    expect(by['fee'].note).toBe('soma parcial: conhecido em 2 de 4');
    expect(by['tax'].state).toBe('unknown');
    expect(by['tax'].amount).toBeNull();
    expect(by['discount'].state).toBe('known');
    expect(by['discount'].amount).toBe('0.000000');
  });

  it('soma sem nenhum registro conhecido é desconhecida mesmo que venha um número', () => {
    expect(knownState('0.000000', 0, 3)).toBe('unknown');
    expect(knownState(null, 2, 3)).toBe('unknown');
    expect(knownState('1.000000', 3, 3)).toBe('known');
  });

  it('resumo vazio ou ausente não gera linha alguma', () => {
    expect(transactionTotals(null)).toEqual([]);
    expect(transactionTotals({ count: 0, totals: [] } as unknown as TransactionSummary)).toEqual([]);
    expect(movementTotals(undefined)).toEqual([]);
  });

  it('movimentações: entradas e saídas por moeda, sem compensação', () => {
    const summary = {
      count: 3,
      totals: [{ currency: 'BRL', count: 3, inflow: { count: 2, amount: '300.000000' }, outflow: { count: 1, amount: '120.000000' } }],
    } as unknown as MovementSummary;
    expect(movementTotals(summary)).toEqual([
      { currency: 'BRL', direction: 'inflow', label: 'Entradas', count: 2, amount: '300.000000' },
      { currency: 'BRL', direction: 'outflow', label: 'Saídas', count: 1, amount: '120.000000' },
    ]);
  });
});

describe('selo de integridade da prova de origem', () => {
  it('verified é íntegro e não crítico', () => {
    const seal = integritySeal('verified', 'canonical_json');
    expect(seal.state).toBe('ok');
    expect(seal.critical).toBe(false);
    expect(seal.detail).toContain('JSON canônico');
  });

  it('mismatch é alerta crítico', () => {
    const seal = integritySeal('mismatch');
    expect(seal.state).toBe('hot');
    expect(seal.critical).toBe(true);
    expect(seal.label).toBe('Integridade violada');
  });

  it('valor ausente ou desconhecido nunca vira "verificada"', () => {
    for (const value of [null, undefined, '', 'ok', 'VERIFIED']) {
      const seal = integritySeal(value);
      expect(seal.state).toBe('warn');
      expect(seal.label).toBe('Integridade não informada');
    }
  });
});

describe('conferência de saldo do extrato', () => {
  it('consistent não exibe diferença', () => {
    const view = balanceView({ status: 'consistent', difference: '0.000000', reason: null });
    expect(view.state).toBe('ok');
    expect(view.difference).toBeNull();
  });

  it('divergent destaca a diferença com sinal e a magnitude', () => {
    const view = balanceView({ status: 'divergent', difference: '-12.340000', reason: null });
    expect(view.state).toBe('hot');
    expect(view.difference).toBe('-12.340000');
    expect(view.differenceMagnitude).toBe('12.340000');
  });

  it('unavailable traz o motivo e não presume saldo', () => {
    const view = balanceView({ status: 'unavailable', difference: null, reason: 'saldo inicial não informado' });
    expect(view.state).toBe('neutral');
    expect(view.detail).toBe('saldo inicial não informado');
    expect(view.difference).toBeNull();
  });

  it('resposta sem conferência ou com situação desconhecida é indisponível, nunca "conferido"', () => {
    expect(balanceView(null).state).toBe('neutral');
    expect(balanceView({ status: 'whatever', difference: '0', reason: null }).label).toBe('Conferência indisponível');
  });
});
