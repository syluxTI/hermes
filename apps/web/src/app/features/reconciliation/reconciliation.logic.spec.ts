import { HttpErrorResponse } from '@angular/common/http';
import { describe, expect, it } from 'vitest';

import { problemOf } from '../../core/api';
import {
  CRITERION_LABELS,
  REASON_LABELS,
  STATUS_LABELS,
  accountRows,
  anchorRecord,
  buildManualMatch,
  buildRunBody,
  canApproveItem,
  canManualMatch,
  canRejectItem,
  canUnmatch,
  candidateBlock,
  candidateIsPending,
  compareSides,
  countRows,
  countText,
  criteriaOf,
  criterionRows,
  decidesByCandidate,
  decisionFailure,
  decisionFieldErrors,
  emptyRunForm,
  eventTimeline,
  formatConfidence,
  formatDayDifference,
  formatDecimalText,
  formatDuration,
  historyEntries,
  isRunPending,
  justificationError,
  manualSelectionError,
  problemCode,
  queryOf,
  rulesetParameters,
  runFieldErrors,
  runScope,
  sideText,
  statusLabel,
  summaryGroups,
  validateRunForm,
  validityText,
  weightRows,
} from './reconciliation.logic';
import { CRITERION_KEYS, ITEM_STATUSES, Item, ItemDetail, RecordRef, RunCounts } from './reconciliation.model';

function record(kind: 'transaction' | 'movement', overrides: Partial<RecordRef> = {}): RecordRef {
  return {
    kind,
    id: `${kind}-1`,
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
    ingestion_id: null,
    ...overrides,
  };
}

type Sides = Pick<Item, 'transactions' | 'movements' | 'transaction_amount' | 'movement_amount' | 'amount_basis'>;

function sides(overrides: Partial<Sides> = {}): Sides {
  return {
    transactions: [record('transaction')],
    movements: [record('movement')],
    transaction_amount: '100.000000',
    movement_amount: '100.000000',
    amount_basis: 'gross',
    ...overrides,
  };
}

function state(overrides: Partial<Item> = {}): Item {
  return {
    active: true,
    review_state: 'pending',
    status: 'divergent',
    transactions: [record('transaction')],
    movements: [record('movement')],
    ...overrides,
  } as Item;
}

function httpError(status: number, body: unknown): HttpErrorResponse {
  return new HttpErrorResponse({ status, error: body });
}

describe('rótulos', () => {
  it('os sete estados, o "ainda não conciliada" e os treze critérios têm rótulo em português', () => {
    for (const status of [...ITEM_STATUSES, 'unreconciled']) {
      expect(STATUS_LABELS[status]).toBeTruthy();
    }
    expect(CRITERION_KEYS).toHaveLength(13);
    for (const key of CRITERION_KEYS) {
      expect(CRITERION_LABELS[key]).toBeTruthy();
    }
    expect(REASON_LABELS['missing_movement']).toBe('Sem movimentação correspondente');
  });

  it('código desconhecido aparece como veio; ausente vira travessão', () => {
    expect(statusLabel('estado_novo')).toBe('estado_novo');
    expect(statusLabel(null)).toBe('—');
  });
});

describe('formatação sem ponto flutuante', () => {
  it('confiança vira percentual por deslocamento da vírgula', () => {
    expect(formatConfidence('0.9545')).toBe('95,45%');
    expect(formatConfidence('1.0000')).toBe('100%');
    expect(formatConfidence('1')).toBe('100%');
    expect(formatConfidence('0.5000')).toBe('50%');
    expect(formatConfidence('0.0500')).toBe('5%');
    expect(formatConfidence('0.07')).toBe('7%');
    expect(formatConfidence('0.0001')).toBe('0,01%');
    expect(formatConfidence('0')).toBe('0%');
  });

  it('confiança desconhecida é travessão, nunca 0%', () => {
    expect(formatConfidence(null)).toBe('—');
    expect(formatConfidence(undefined)).toBe('—');
    expect(formatConfidence('abc')).toBe('—');
  });

  it('peso e contribuição só trocam o ponto pela vírgula', () => {
    expect(formatDecimalText('0.40')).toBe('0,40');
    expect(formatDecimalText('0.0750')).toBe('0,0750');
    expect(formatDecimalText(null)).toBe('—');
    expect(formatDecimalText('')).toBe('—');
  });

  it('diferença de dias e duração', () => {
    expect(formatDayDifference(0)).toBe('mesmo dia');
    expect(formatDayDifference(1)).toBe('1 dia depois');
    expect(formatDayDifference(-3)).toBe('3 dias antes');
    expect(formatDayDifference(null)).toBe('—');
    expect(formatDuration(null)).toBe('—');
    expect(formatDuration(850)).toBe('850 ms');
    expect(formatDuration(2500)).toBe('2,5 s');
    expect(formatDuration(125_000)).toBe('2 min 5 s');
  });
});

describe('execução', () => {
  const counts: RunCounts = {
    transactions: 1200, movements: 900, items: 1300, auto_reconciled: 800, reconciled_with_remarks: 20, divergent: 5,
    duplicate: 2, unmatched: 400, awaiting_review: 70, critical_inconsistency: 3, requires_review: 80, preserved: 0, superseded: 12,
  };

  it('contagem desconhecida (counts null) é travessão em todas as linhas, nunca zero', () => {
    const rows = countRows(null);
    expect(rows).toHaveLength(13);
    expect(rows.every((row) => row.value === '—')).toBe(true);
    expect(countText(null, 'items')).toBe('—');
  });

  it('contagem conhecida é exibida, inclusive o zero apurado', () => {
    expect(countText(counts, 'transactions')).toBe('1.200');
    expect(countText(counts, 'preserved')).toBe('0');
    expect(countRows(counts).find((row) => row.key === 'critical_inconsistency')?.value).toBe('3');
  });

  it('estado pendente e escopo', () => {
    expect(isRunPending('queued')).toBe(true);
    expect(isRunPending('running')).toBe(true);
    expect(isRunPending('completed')).toBe(false);
    expect(isRunPending('failed')).toBe(false);
    expect(runScope({ client_name: 'Cliente A', company_id: null, company_name: null, financial_account_id: null, account_name: null })).toBe('Cliente A');
    expect(runScope({ client_name: 'Cliente A', company_id: 'e1', company_name: 'Empresa B', financial_account_id: 'c1', account_name: 'Conta C' })).toBe('Cliente A · Empresa B · Conta C');
  });

  it('formulário: exige cliente e período; recusa período invertido e longo demais', () => {
    expect(Object.keys(validateRunForm(emptyRunForm())).sort()).toEqual(['client_id', 'period_end', 'period_start']);
    const base = { ...emptyRunForm(), client_id: 'c1', period_start: '2026-03-01', period_end: '2026-03-31' };
    expect(validateRunForm(base)).toEqual({});
    expect(validateRunForm({ ...base, period_end: '2026-02-28' })['period_end']).toContain('anterior');
    expect(validateRunForm({ ...base, period_start: '2025-01-01', period_end: '2026-01-01' })).toEqual({});
    expect(validateRunForm({ ...base, period_start: '2025-01-01', period_end: '2026-01-02' })['period_end']).toContain('366');
  });

  it('corpo do pedido: empresa e conta só quando escolhidas', () => {
    const base = { ...emptyRunForm(), client_id: 'c1', period_start: '2026-03-01', period_end: '2026-03-31' };
    expect(buildRunBody(base)).toEqual({ client_id: 'c1', period_start: '2026-03-01', period_end: '2026-03-31' });
    expect(buildRunBody({ ...base, company_id: 'e1', financial_account_id: 'a1' })).toEqual({
      client_id: 'c1', company_id: 'e1', financial_account_id: 'a1', period_start: '2026-03-01', period_end: '2026-03-31',
    });
  });

  it('422 do pedido vira mensagem por campo', () => {
    const errors = runFieldErrors(httpError(422, { errors: [{ field: 'period_end', code: 'period_too_long' }, { field: 'client_id', code: 'not_found' }, { field: 'x', code: 'novo' }] }));
    expect(errors['period_end']).toContain('366 dias');
    expect(errors['client_id']).toContain('fora do seu escopo');
    expect(errors['x']).toBe('Valor recusado (novo).');
  });
});

describe('resumo', () => {
  it('agrupa por moeda e nunca soma moedas diferentes', () => {
    const groups = summaryGroups(
      [
        { status: 'unmatched', currency: 'BRL', count: 4, amount: '400.000000' },
        { status: 'auto_reconciled', currency: 'BRL', count: 10, amount: '1000.000000' },
        { status: 'auto_reconciled', currency: 'USD', count: 2, amount: '50.000000' },
      ],
      [
        { status: 'auto_reconciled', currency: 'BRL', count: 9, amount: '990.000000' },
        { status: 'unreconciled', currency: 'USD', count: 1, amount: '7.000000' },
      ],
    );
    expect(groups.map((g) => g.currency)).toEqual(['BRL', 'USD']);
    const brl = groups[0].rows;
    // Ordem dos estados, não a de chegada.
    expect(brl.map((r) => r.status)).toEqual(['auto_reconciled', 'unmatched']);
    expect(brl[0].transactions).toEqual({ count: 10, amount: '1000.000000' });
    expect(brl[0].movements).toEqual({ count: 9, amount: '990.000000' });
    // Sem linha da API: desconhecido/ausente, não zero.
    expect(brl[1].movements).toBeNull();
    const usd = groups[1].rows;
    expect(usd.map((r) => r.status)).toEqual(['auto_reconciled', 'unreconciled']);
    expect(usd[0].transactions?.amount).toBe('50.000000');
    expect(usd[1].transactions).toBeNull();
    expect(usd[1].label).toBe('Ainda não conciliada');
    // Nenhum valor combinado (1050 = BRL + USD) aparece em lugar algum.
    expect(JSON.stringify(groups)).not.toContain('1050');
  });

  it('resumo vazio ou nulo não gera grupo', () => {
    expect(summaryGroups(null, undefined)).toEqual([]);
    expect(accountRows(null)).toEqual([]);
  });

  it('contas: uma linha por conta, moeda e estado, sem somar', () => {
    const rows = accountRows([
      { financial_account_id: 'b', account_name: 'Conta B', institution_name: null, status: 'unmatched', currency: 'BRL', count: 1, amount: '10.000000' },
      { financial_account_id: 'a', account_name: 'Conta A', institution_name: 'Banco', status: 'unmatched', currency: 'USD', count: 2, amount: '20.000000' },
      { financial_account_id: 'a', account_name: 'Conta A', institution_name: 'Banco', status: 'auto_reconciled', currency: 'BRL', count: 3, amount: '30.000000' },
    ]);
    expect(rows.map((r) => `${r.account_name}/${r.currency}/${r.status}`)).toEqual([
      'Conta A/BRL/auto_reconciled',
      'Conta A/USD/unmatched',
      'Conta B/BRL/unmatched',
    ]);
    expect(new Set(rows.map((r) => r.key)).size).toBe(3);
    expect(rows.map((r) => r.amount)).toEqual(['30.000000', '20.000000', '10.000000']);
  });
});

describe('critérios e parâmetros congelados', () => {
  const raw = [
    { key: 'gross_amount', weight: '0.20', outcome: 'met', contribution: '0.2000', transaction_value: '100.000000', movement_value: '100.000000', note: 'valores iguais' },
    { key: 'occurred_date', weight: '0.15', outcome: 'partial', contribution: '0.0750', transaction_value: '2026-03-10', movement_value: '2026-03-11', note: '1 dia de diferença' },
    { key: 'charge_id', weight: '0.35', outcome: 'not_applicable', contribution: '0.0000', transaction_value: null, movement_value: null, note: '' },
  ];

  it('linhas de pontuação trazem peso, resultado, contribuição, valores comparados e nota', () => {
    const rows = criterionRows(raw);
    expect(rows[0]).toMatchObject({ label: 'Valor bruto', weight: '0,20', outcomeLabel: 'Atendido', state: 'ok', contribution: '0,2000', transactionValue: '100.000000', note: 'valores iguais' });
    expect(rows[1]).toMatchObject({ label: 'Data do fato', outcomeLabel: 'Parcial', state: 'warn', contribution: '0,0750', movementValue: '2026-03-11' });
    expect(rows[2]).toMatchObject({ label: 'ID da cobrança', outcomeLabel: 'Não se aplica', transactionValue: '—', movementValue: '—' });
  });

  it('JSON inesperado vira lista vazia, sem quebrar', () => {
    expect(criteriaOf(null)).toEqual([]);
    expect(criteriaOf({})).toEqual([]);
    expect(criteriaOf(['x', { semChave: 1 }])).toEqual([]);
  });

  it('pesos: sempre os treze critérios na ordem; ausente no ruleset é travessão, não zero', () => {
    const rows = weightRows({ weights: [{ key: 'transaction_id', weight: '0.40' }, { key: 'description', weight: '0.05' }] });
    expect(rows.map((r) => r.key)).toEqual([...CRITERION_KEYS]);
    expect(rows[0]).toEqual({ key: 'transaction_id', label: 'ID da transação', weight: '0,40' });
    expect(rows[12].weight).toBe('0,05');
    expect(rows[1].weight).toBe('—');
    expect(weightRows(null).every((r) => r.weight === '—')).toBe(true);
  });

  it('parâmetros: tolerâncias, janelas e limiares; ausente é travessão', () => {
    const rows = rulesetParameters({
      amount_tolerance_absolute: '0.05', amount_tolerance_relative: '0.001', date_window_days: 3, settlement_window_days: 1,
      auto_match_confidence: '0.90', review_confidence_floor: '0.70', candidate_floor: '0.50', material_difference: '100.00',
      max_candidates: 5, timezone: 'America/Sao_Paulo',
    });
    const byLabel = Object.fromEntries(rows.map((r) => [r.label, r.value]));
    expect(byLabel['Tolerância absoluta de valor']).toBe('0,05');
    expect(byLabel['Janela de data']).toBe('3 dias');
    expect(byLabel['Janela de liquidação']).toBe('1 dia');
    expect(byLabel['Limiar de conciliação automática']).toBe('90%');
    expect(byLabel['Piso de revisão']).toBe('70%');
    expect(byLabel['Diferença material']).toBe('100,00');
    expect(byLabel['Candidatos por registro']).toBe('5');
    expect(rulesetParameters(null).every((r) => r.value === '—')).toBe(true);
  });
});

describe('comparação lado a lado', () => {
  const statusOf = (rows: ReturnType<typeof compareSides>, key: string) => rows.find((r) => r.key === key)?.status;

  it('registros equivalentes: tudo igual, com texto comparado sem caixa, acento e espaços', () => {
    const rows = compareSides(
      sides({
        movements: [record('movement', { description: '  VENDA   123 ', counterparty_name: 'CLIENTE  DE TÉSTE', counterparty_tax_id: '11.222.333/0001-81' })],
      }),
    );
    expect(rows.map((r) => r.key)).toEqual(['amount', 'date', 'description', 'counterparty', 'tax_id', 'account', 'identifier']);
    expect(rows.every((r) => r.status === 'equal')).toBe(true);
  });

  it('destaca valor, data, descrição, contraparte, CPF/CNPJ, conta e identificador diferentes', () => {
    const rows = compareSides(
      sides({
        movement_amount: '98.500000',
        movements: [
          record('movement', {
            amount: '98.500000',
            occurred_at: '2026-03-12T15:00:00Z',
            description: 'PIX recebido',
            counterparty_name: 'Outra Pessoa',
            counterparty_tax_id: '52998224725',
            financial_account_id: 'conta-2',
            account_name: 'Conta reserva',
            external_reference: 'REF-9',
          }),
        ],
      }),
    );
    expect(rows.every((r) => r.status === 'different')).toBe(true);
    expect(rows[0].transactions).toEqual(['BRL 100,00']);
    expect(rows[0].movements).toEqual(['BRL 98,50']);
    expect(rows[0].note).toContain('valor bruto');
  });

  it('valor: compara os totais considerados com decimal exato (0,000001 já é diferença)', () => {
    expect(statusOf(compareSides(sides({ movement_amount: '100.000001' })), 'amount')).toBe('different');
    expect(statusOf(compareSides(sides({ movement_amount: '100.0' })), 'amount')).toBe('equal');
    expect(statusOf(compareSides(sides({ movement_amount: null })), 'amount')).toBe('unknown');
  });

  it('campo desconhecido de um lado é "não comparável", nunca "diferente"', () => {
    const rows = compareSides(sides({ movements: [record('movement', { counterparty_tax_id: null, counterparty_name: null, financial_account_id: null, account_name: null })] }));
    expect(statusOf(rows, 'tax_id')).toBe('unknown');
    expect(statusOf(rows, 'counterparty')).toBe('unknown');
    expect(statusOf(rows, 'account')).toBe('unknown');
    expect(rows.find((r) => r.key === 'tax_id')?.movements).toEqual(['—']);
  });

  it('identificador: basta um em comum; sem nenhum de um lado não é comparável', () => {
    const shared = compareSides(sides({ movements: [record('movement', { external_reference: null, document_number: 'ref-1' })] }));
    expect(statusOf(shared, 'identifier')).toBe('equal');
    const none = compareSides(sides({ movements: [record('movement', { external_reference: null, document_number: null, source_record_id: '' })] }));
    expect(statusOf(none, 'identifier')).toBe('unknown');
  });

  it('resultado de um lado só: nenhuma linha afirma igualdade ou diferença', () => {
    const rows = compareSides(sides({ movements: [], movement_amount: null }));
    expect(rows.every((r) => r.status === 'one_sided')).toBe(true);
    expect(rows[0].movements).toEqual([]);
  });

  it('agrupamento 1:N lista um valor por registro e compara pelos totais', () => {
    const rows = compareSides(
      sides({
        movement_amount: '100.000000',
        movements: [record('movement', { id: 'm1', amount: '60.000000' }), record('movement', { id: 'm2', amount: '40.000000', description: 'Outra' })],
      }),
    );
    expect(rows[0].movements).toEqual(['BRL 60,00', 'BRL 40,00']);
    expect(rows[0].status).toBe('equal');
    expect(statusOf(rows, 'description')).toBe('different');
  });
});

describe('ações permitidas pelo estado do resultado', () => {
  it('aprovar/rejeitar só com resultado vigente e pendente', () => {
    expect(canApproveItem(state())).toBe(true);
    expect(canRejectItem(state())).toBe(true);
    expect(canApproveItem(state({ active: false }))).toBe(false);
    expect(canApproveItem(state({ review_state: 'approved' }))).toBe(false);
    expect(canRejectItem(state({ review_state: 'none' }))).toBe(false);
  });

  it('aguardando revisão decide por candidato, não pelo resultado inteiro', () => {
    const waiting = state({ status: 'awaiting_review', movements: [] });
    expect(decidesByCandidate(waiting)).toBe(true);
    expect(canApproveItem(waiting)).toBe(false);
    expect(canRejectItem(waiting)).toBe(false);
    expect(decidesByCandidate(state())).toBe(false);
  });

  it('rejeitar exige dois lados ou duplicidade', () => {
    expect(canRejectItem(state({ status: 'critical_inconsistency', movements: [] }))).toBe(false);
    expect(canApproveItem(state({ status: 'critical_inconsistency', movements: [] }))).toBe(true);
    expect(canRejectItem(state({ status: 'duplicate', movements: [] }))).toBe(true);
  });

  it('desassociar exige vigente com os dois lados; associar manualmente, vigente com um lado só', () => {
    expect(canUnmatch(state({ review_state: 'approved' }))).toBe(true);
    expect(canUnmatch(state({ active: false }))).toBe(false);
    expect(canUnmatch(state({ movements: [] }))).toBe(false);
    expect(canManualMatch(state({ movements: [] }))).toBe(true);
    expect(canManualMatch(state({ transactions: null }))).toBe(true);
    expect(canManualMatch(state())).toBe(false);
    expect(canManualMatch(state({ movements: [], active: false }))).toBe(false);
    expect(canManualMatch(state({ movements: [], transactions: [] }))).toBe(false);
  });

  it('candidato: pendente só se gravado e não decidido; bloqueio explica o motivo', () => {
    expect(candidateIsPending({ id: 'k1', decision: 'pending' })).toBe(true);
    expect(candidateIsPending({ id: null, decision: 'pending' })).toBe(false);
    expect(candidateIsPending({ id: 'k1', decision: 'rejected' })).toBe(false);
    expect(candidateBlock({ available: true, rejected: false, active_item: null })).toBeNull();
    expect(candidateBlock({ available: false, rejected: true, active_item: null })).toContain('não se corresponde');
    expect(candidateBlock({ available: false, rejected: false, active_item: { id: 'i9', status: 'divergent', origin: 'engine', review_state: 'none', two_sided: true } })).toContain('desassocie-a antes');
  });

  it('associação manual: corpo conforme o lado do resultado; nunca N:N', () => {
    const txOnly = { transactions: [record('transaction', { id: 't1' })], movements: [] };
    const movOnly = { transactions: null, movements: [record('movement', { id: 'm1' })] };
    expect(anchorRecord(txOnly)?.id).toBe('t1');
    expect(anchorRecord(movOnly)?.id).toBe('m1');
    expect(buildManualMatch(txOnly, ['m7', 'm8'], '  conferido no extrato ')).toEqual({ transaction_ids: ['t1'], movement_ids: ['m7', 'm8'], justification: 'conferido no extrato' });
    expect(buildManualMatch(movOnly, ['t7'], 'ok mesmo')).toEqual({ transaction_ids: ['t7'], movement_ids: ['m1'], justification: 'ok mesmo' });
    expect(manualSelectionError(txOnly, [])).toContain('ao menos um');
    expect(manualSelectionError(txOnly, ['m7', 'm8'])).toBeNull();
    const two = { transactions: [record('transaction', { id: 't1' }), record('transaction', { id: 't2' })], movements: [] };
    expect(manualSelectionError(two, ['m7', 'm8'])).toContain('vários');
    expect(manualSelectionError(two, ['m7'])).toBeNull();
  });
});

describe('justificativa e erros de decisão', () => {
  it('justificativa obrigatória com mínimo de 5 caracteres (espaços não contam)', () => {
    expect(justificationError('')).toBe('Informe a justificativa.');
    expect(justificationError('    ')).toBe('Informe a justificativa.');
    expect(justificationError(' abcd ')).toContain('ao menos 5');
    expect(justificationError('abcde')).toBeNull();
    expect(justificationError('x'.repeat(2001))).toContain('2000');
  });

  it('código do problema é o sufixo de type (RFC 7807)', () => {
    expect(problemCode(httpError(409, { type: 'https://hermes.sylux.com/errors/reconciliation_item_inactive', status: 409 }))).toBe('reconciliation_item_inactive');
    expect(problemCode(httpError(409, { type: 'about:blank#x', code: 'reconciliation_not_pending' }))).toBe('reconciliation_not_pending');
    expect(problemCode(httpError(500, null))).toBeNull();
    expect(problemCode(new Error('x'))).toBeNull();
  });

  it('422: justificativa vai para o campo; candidato e registros, para a mensagem geral', () => {
    const short = httpError(422, { status: 422, detail: 'A requisição tem campos inválidos', errors: [{ field: 'justification', code: 'too_short' }] });
    expect(decisionFailure(short, problemOf(short))).toMatchObject({ justification: 'A justificativa precisa de ao menos 5 caracteres.', message: null, stale: false });

    const candidate = httpError(422, { status: 422, errors: [{ field: 'candidate_id', code: 'required' }] });
    const failure = decisionFailure(candidate, problemOf(candidate));
    expect(failure.justification).toBeNull();
    expect(failure.message).toContain('escolha o candidato');

    const fields = decisionFieldErrors(httpError(422, { errors: [{ field: 'movement_ids', code: 'many_to_many' }, { field: 'transaction_ids', code: 'direction_mismatch' }, { field: 'candidate_id', code: 'currency_mismatch' }] }));
    expect(fields['movement_ids']).toContain('várias transações a várias movimentações');
    expect(fields['transaction_ids']).toContain('sentidos diferentes');
    expect(fields['candidate_id']).toContain('outra moeda');
  });

  it('409: mostra o detail do backend e marca estado desatualizado quando recarregar resolve', () => {
    const inactive = httpError(409, { type: 'https://hermes.sylux.com/errors/reconciliation_item_inactive', title: 'Conflito de estado', status: 409, detail: 'Este resultado já foi encerrado e não aceita decisão.' });
    expect(decisionFailure(inactive, problemOf(inactive))).toEqual({ justification: null, message: 'Este resultado já foi encerrado e não aceita decisão.', code: 'reconciliation_item_inactive', stale: true });

    const rejected = httpError(409, { type: 'https://hermes.sylux.com/errors/reconciliation_pair_rejected', status: 409, detail: 'Par já rejeitado.' });
    expect(decisionFailure(rejected, problemOf(rejected))).toMatchObject({ message: 'Par já rejeitado.', stale: false });
  });
});

describe('filtros, listas e histórico', () => {
  it('query só com filtros não vazios e, se pedido, só com as chaves do bloco', () => {
    const filters = { client_id: 'c1', status: ' divergent ', match_type: '', date_from: '2026-03-01' };
    expect(queryOf(filters)).toEqual({ client_id: 'c1', status: 'divergent', date_from: '2026-03-01' });
    expect(queryOf(filters, ['client_id', 'status', 'match_type'])).toEqual({ client_id: 'c1', status: 'divergent' });
  });

  it('resumo de um lado e vigência', () => {
    expect(sideText([], 'Sem movimentação')).toBe('Sem movimentação');
    expect(sideText(null, 'Sem transação')).toBe('Sem transação');
    expect(sideText([record('transaction')], '-')).toBe('Venda 123');
    expect(sideText([record('transaction'), record('transaction', { id: 't2' })], '-')).toBe('Venda 123 (+1)');
    expect(validityText({ active: true, end_kind: null })).toBe('Vigente');
    expect(validityText({ active: false, end_kind: 'superseded' })).toBe('Substituído por execução posterior');
  });

  it('eventos viram linha do tempo com autor, instante e justificativa', () => {
    const events = eventTimeline([
      { id: 'e1', item_id: 'i1', event_type: 'unmatched', actor: { id: 'u1', full_name: 'Pessoa Revisora' }, justification: 'par errado', details: { status: 'divergent' }, created_at: '2026-03-11T12:00:00Z' },
    ]);
    expect(events[0]).toMatchObject({ id: 'e1', at: '2026-03-11T12:00:00Z', actor: 'Pessoa Revisora', action: 'Associação desfeita', detail: 'Justificativa: par errado', state: 'warn' });
    expect(eventTimeline(null)).toEqual([]);
  });

  it('histórico do registro: marca o resultado atual e descreve o encerramento', () => {
    const items = [
      { id: 'i2', status: 'reconciled_with_remarks', origin: 'manual', active: true, end_kind: null, ended_at: null, ended_by: null, end_reason: null, review_notes: 'ok', created_at: '2026-03-12T10:00:00Z', created_by: { id: 'u1', full_name: 'Pessoa Revisora' }, events: [] },
      { id: 'i1', status: 'awaiting_review', origin: 'engine', active: false, end_kind: 'replaced', ended_at: '2026-03-12T10:00:00Z', ended_by: { id: 'u1', full_name: 'Pessoa Revisora' }, end_reason: 'sugestão aprovada', review_notes: null, created_at: '2026-03-10T10:00:00Z', created_by: null, events: null },
    ] as unknown as ItemDetail[];
    const entries = historyEntries(items, 'i2');
    expect(entries[0]).toMatchObject({ id: 'i2', current: true, ending: null, origin: 'Decisão manual', createdBy: 'Pessoa Revisora' });
    expect(entries[1]).toMatchObject({ id: 'i1', current: false, ending: 'Substituído por decisão de uma pessoa', endedBy: 'Pessoa Revisora', endReason: 'sugestão aprovada' });
  });
});
