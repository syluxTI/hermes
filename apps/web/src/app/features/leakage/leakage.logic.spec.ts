import { HttpErrorResponse } from '@angular/common/http';
import { describe, expect, it } from 'vitest';

import { problemOf } from '../../core/api';
import {
  DETECTOR_OPTIONS,
  FINDING_FILTER_KEYS,
  STAGE_OPTIONS,
  SUMMARY_FILTER_KEYS,
  availabilityView,
  buildPromoteBody,
  buildRunBody,
  correlatedLabels,
  detectorRunViews,
  emptyPromoteForm,
  eventTimeline,
  findingAmount,
  formatConfidence,
  hasAnyFinding,
  promoteFailure,
  promoteFields,
  queryOf,
  runCount,
  stageCards,
  validatePromote,
  validateRunForm,
  valueNature,
} from './leakage.logic';
import { LeakageEvent, STAGES, StageSummary, StageValue } from './leakage.model';

// Dados de exemplo: existem só neste teste.
function value(overrides: Partial<StageValue> = {}): StageValue {
  return { currency: 'BRL', estimated: false, amount: '100.000000', count: 1, unknown_amount_count: 0, amount_basis: 'amount', ...overrides };
}

function httpError(status: number, body: unknown): HttpErrorResponse {
  return new HttpErrorResponse({ status, error: body });
}

describe('leakage.logic · cartões por estágio', () => {
  it('sempre sete cartões, na ordem de BR-061, mesmo com resposta vazia ou parcial', () => {
    expect(stageCards(null).map((card) => card.stage)).toEqual([...STAGES]);
    expect(stageCards([]).every((card) => card.count === 0 && card.values.length === 0)).toBe(true);
    const cards = stageCards([{ stage: 'validated', label: 'Validado', count: 3, values: [value()] }]);
    expect(cards).toHaveLength(7);
    expect(cards.map((card) => card.label)).toEqual(['Identificado', 'Estimado', 'Em análise', 'Validado', 'Em contestação', 'Recuperado', 'Descartado']);
    expect(cards[3].count).toBe(3);
  });

  it('cada valor fica separado por moeda e natureza; nada é somado', () => {
    const stages: StageSummary[] = [
      {
        stage: 'identified',
        label: 'Identificado',
        count: 4,
        values: [
          value({ currency: 'USD', amount: '7.000000' }),
          value({ estimated: true, amount: '40.000000' }),
          value({ amount: '100.000000', count: 2 }),
        ],
      },
      { stage: 'validated', label: 'Validado', count: 1, values: [value({ amount: '1000.000000' })] },
    ];
    const cards = stageCards(stages);
    const identified = cards[0];
    expect(identified.values.map((v) => [v.currency, v.nature, v.amount])).toEqual([
      ['BRL', 'measured', '100.000000'],
      ['BRL', 'estimated', '40.000000'],
      ['USD', 'measured', '7.000000'],
    ]);
    // Nenhum valor derivado: todo `amount` exibido é um dos que a API mandou.
    const sent = new Set(stages.flatMap((stage) => (stage.values ?? []).map((v) => v.amount)));
    const shown = cards.flatMap((card) => card.values.map((v) => v.amount));
    expect(shown).toHaveLength(4);
    expect(shown.every((amount) => sent.has(amount))).toBe(true);
    // O cartão não tem campo de total; só a contagem que o servidor mandou.
    expect(Object.keys(identified).sort()).toEqual(['count', 'label', 'stage', 'state', 'values']);
    expect(identified.count).toBe(4);
  });

  it('valor estimado é sempre rotulado e nunca vira recuperado', () => {
    expect(valueNature('identified', { estimated: true, amount_basis: 'amount' })).toBe('estimated');
    expect(valueNature('validated', { estimated: false, amount_basis: 'amount' })).toBe('measured');
    expect(valueNature('recovered', { estimated: false, amount_basis: 'recovered_amount' })).toBe('recovered');
    // Mesmo que a API marcasse `estimated` no estágio recuperado, o rótulo nunca seria "estimado".
    expect(valueNature('recovered', { estimated: true, amount_basis: 'recovered_amount' })).toBe('recovered');
    // E a base "recovered_amount" fora do estágio recuperado não transforma um estimado em recuperado.
    expect(valueNature('estimated', { estimated: true, amount_basis: 'recovered_amount' })).toBe('estimated');
    const cards = stageCards([
      { stage: 'estimated', label: 'Estimado', count: 1, values: [value({ estimated: true })] },
      { stage: 'recovered', label: 'Recuperado', count: 1, values: [value({ amount: '250.000000', amount_basis: 'recovered_amount' })] },
    ]);
    expect(cards[1].values[0].natureLabel).toBe('Estimado');
    expect(cards[5].values[0].natureLabel).toBe('Valor recuperado');
    expect(cards[5].values.some((v) => v.nature === 'estimated')).toBe(false);
  });

  it('amount null continua null (não quantificado), nunca zero', () => {
    const [card] = stageCards([{ stage: 'identified', label: 'Identificado', count: 2, values: [value({ amount: null, count: 2, unknown_amount_count: 2 })] }]);
    expect(card.values[0].amount).toBeNull();
    expect(card.values[0].unknownCount).toBe(2);
    expect(card.values[0].absentReason.toLowerCase()).toContain('não quantificado');
  });

  it('hasAnyFinding olha só as contagens do servidor', () => {
    expect(hasAnyFinding(null)).toBe(false);
    expect(hasAnyFinding([{ stage: 'identified', label: '', count: 0, values: [] }])).toBe(false);
    expect(hasAnyFinding([{ stage: 'identified', label: '', count: 1, values: [] }])).toBe(true);
  });
});

describe('leakage.logic · detectores', () => {
  it('são treze detectores e sete estágios nos filtros', () => {
    expect(DETECTOR_OPTIONS).toHaveLength(13);
    expect(new Set(DETECTOR_OPTIONS.map((o) => o.label)).size).toBe(13);
    expect(DETECTOR_OPTIONS.every((o) => o.label !== o.value)).toBe(true);
    expect(STAGE_OPTIONS).toHaveLength(7);
  });

  it('indisponível mostra "indisponível: <motivo>"; unknown pede um cliente', () => {
    expect(availabilityView({ status: 'available', reason: null })).toMatchObject({ status: 'available', label: 'Disponível', text: null });
    expect(availabilityView({ status: 'unavailable', reason: 'indisponível: nenhuma auditoria executada cobre o período' }).text).toBe(
      'indisponível: nenhuma auditoria executada cobre o período',
    );
    // Motivo sem o prefixo ganha o prefixo; motivo ausente é dito como ausente.
    expect(availabilityView({ status: 'unavailable', reason: 'sem conciliação' }).text).toBe('indisponível: sem conciliação');
    expect(availabilityView({ status: 'unavailable', reason: null }).text).toBe('indisponível: o servidor não informou o motivo');
    const unknown = availabilityView({ status: 'unknown', reason: 'selecione um cliente: a disponibilidade depende dos dados de cada cliente' });
    expect(unknown.status).toBe('unknown');
    expect(unknown.text?.toLowerCase()).toContain('selecione um cliente');
    expect(availabilityView(null).status).toBe('unknown');
  });

  it('resultado por detector: indisponível traz o motivo e travessões, nunca zeros', () => {
    const views = detectorRunViews([
      { key: 'withheld_amount', version: '1.0.0', available: true, candidates: 5, created: 2, updated: 1, unchanged: 2, merged: 0, cleared: 0 },
      { key: 'excess_fee', version: '1.0.0', available: false, reason: 'indisponível: nenhuma auditoria executada cobre o período', candidates: 0, created: 0, updated: 0, unchanged: 0, merged: 0, cleared: 0 },
    ]);
    expect(views[0]).toMatchObject({ label: 'Valor retido', availability: 'Disponível', candidates: '5', created: '2', updated: '1', merged: '0' });
    expect(views[1].availability).toBe('indisponível: nenhuma auditoria executada cobre o período');
    for (const key of ['candidates', 'created', 'updated', 'merged', 'unchanged', 'cleared'] as const) {
      expect(views[1][key]).toBe('—');
    }
    expect(detectorRunViews(null)).toEqual([]);
    expect(detectorRunViews('x')).toEqual([]);
  });

  it('contagem de execução nula é travessão', () => {
    expect(runCount(null)).toBe('—');
    expect(runCount(0)).toBe('0');
    expect(runCount(1234)).toBe('1.234');
  });
});

describe('leakage.logic · achados', () => {
  const base = { stage: 'identified', amount: '120.500000', currency: 'BRL', amount_is_estimate: false, estimation_method: null, recovered_amount: null };

  it('valor null é "não quantificado", nunca 0', () => {
    const amount = findingAmount({ ...base, amount: null });
    expect(amount.value).toBeNull();
    expect(amount.text).toBe('não quantificado');
    expect(amount.natureLabel).toBe('não quantificado');
    expect(amount.text).not.toContain('0');
  });

  it('estimado mostra o rótulo e o método', () => {
    const amount = findingAmount({ ...base, amount_is_estimate: true, estimation_method: 'Valor bruto da venda' });
    expect(amount.nature).toBe('estimated');
    expect(amount.natureLabel).toBe('Estimado');
    expect(amount.text).toBe('BRL 120,50 (estimado)');
    expect(amount.method).toBe('Valor bruto da venda');
    expect(findingAmount({ ...base, amount_is_estimate: true }).method).toBe('método de estimativa não informado');
    expect(findingAmount(base).method).toBeNull();
    expect(findingAmount(base).natureLabel).toBe('Apurado');
  });

  it('no estágio recuperado o valor exibido é o recuperado, nunca a estimativa', () => {
    const amount = findingAmount({ ...base, stage: 'recovered', amount: '500.000000', amount_is_estimate: true, estimation_method: 'x', recovered_amount: '80.000000' });
    expect(amount.value).toBe('80.000000');
    expect(amount.nature).toBe('recovered');
    expect(amount.text).toBe('BRL 80,00');
    expect(amount.text).not.toContain('estimado');
    expect(amount.method).toBeNull();
    expect(findingAmount({ ...base, stage: 'recovered', recovered_amount: null }).value).toBeNull();
  });

  it('confiança por deslocamento de vírgula; correlatos sem repetir o principal', () => {
    expect(formatConfidence('0.9')).toBe('90%');
    expect(formatConfidence('0.725')).toBe('72,5%');
    expect(formatConfidence(null)).toBe('—');
    expect(correlatedLabels({ detector_key: 'excess_fee', correlated_detectors: ['excess_fee', 'recurring_tariff'] })).toEqual(['Tarifa recorrente']);
    expect(correlatedLabels({ detector_key: 'excess_fee', correlated_detectors: null })).toEqual([]);
  });

  it('filtros: o resumo não recebe estágio; a lista recebe todos', () => {
    const filters = { client_id: 'c1', company_id: '', detector_key: 'excess_fee', currency: 'BRL', date_from: '2026-01-01', date_to: '', stage: 'validated', is_recurring: 'true', amount_is_estimate: 'false', achado: 'f1' };
    expect(queryOf(filters, SUMMARY_FILTER_KEYS)).toEqual({ client_id: 'c1', detector_key: 'excess_fee', currency: 'BRL', date_from: '2026-01-01' });
    expect(queryOf(filters, FINDING_FILTER_KEYS)).toEqual({
      client_id: 'c1',
      detector_key: 'excess_fee',
      currency: 'BRL',
      date_from: '2026-01-01',
      stage: 'validated',
      is_recurring: 'true',
      amount_is_estimate: 'false',
    });
  });
});

describe('leakage.logic · execução', () => {
  it('valida cliente e período (até 731 dias)', () => {
    expect(validateRunForm({ client_id: '', company_id: '', period_start: '', period_end: '' })).toEqual({
      client_id: 'Escolha o cliente.',
      period_start: 'Informe o início do período.',
      period_end: 'Informe o fim do período.',
    });
    expect(validateRunForm({ client_id: 'c1', company_id: '', period_start: '2026-03-31', period_end: '2026-03-01' })['period_end']).toContain('anterior');
    expect(validateRunForm({ client_id: 'c1', company_id: '', period_start: '2024-01-01', period_end: '2025-12-31' })).toEqual({});
    expect(validateRunForm({ client_id: 'c1', company_id: '', period_start: '2024-01-01', period_end: '2026-01-01' })['period_end']).toContain('731');
  });

  it('corpo: empresa só quando escolhida', () => {
    expect(buildRunBody({ client_id: 'c1', company_id: '', period_start: '2026-03-01', period_end: '2026-03-31' })).toEqual({ client_id: 'c1', period_start: '2026-03-01', period_end: '2026-03-31' });
    expect(buildRunBody({ client_id: 'c1', company_id: 'e1', period_start: '2026-03-01', period_end: '2026-03-31' }).company_id).toBe('e1');
  });
});

describe('leakage.logic · mudança de estágio', () => {
  const PROOF = '11111111-2222-3333-4444-555555555555';
  const to = (target_stage: string, requires: string[]) => ({ target_stage, requires });

  it('campos exibidos seguem requires', () => {
    expect(promoteFields(to('under_analysis', ['justification']))).toEqual({
      justification: true, amount: false, amountRequired: false, estimationMethod: false, dismissKind: false, recovered: false, proof: false,
    });
    expect(promoteFields(to('estimated', ['justification', 'amount', 'estimation_method']))).toMatchObject({ amount: true, amountRequired: true, estimationMethod: true });
    expect(promoteFields(to('dismissed', ['justification', 'dismiss_kind']))).toMatchObject({ dismissKind: true, amount: false });
    expect(promoteFields(to('recovered', ['justification', 'recovered_amount', 'proof']))).toMatchObject({ recovered: true, proof: true });
    // Ao validar, o valor apurado é opcional.
    expect(promoteFields(to('validated', ['justification']))).toMatchObject({ amount: true, amountRequired: false });
  });

  it('justificativa precisa de ao menos 10 caracteres', () => {
    const target = to('under_analysis', ['justification']);
    expect(validatePromote(emptyPromoteForm(), target)['justification']).toBe('Informe a justificativa.');
    expect(validatePromote({ ...emptyPromoteForm(), justification: 'curta' }, target)['justification']).toContain('10');
    expect(validatePromote({ ...emptyPromoteForm(), justification: '  123456789  ' }, target)['justification']).toContain('10');
    expect(validatePromote({ ...emptyPromoteForm(), justification: 'dez letras' }, target)).toEqual({});
  });

  it('"estimado" exige valor e método', () => {
    const target = to('estimated', ['justification', 'amount', 'estimation_method']);
    const form = { ...emptyPromoteForm(), justification: 'Estimativa pela média' };
    expect(Object.keys(validatePromote(form, target)).sort()).toEqual(['amount', 'estimation_method']);
    const filled = { ...form, amount: '150.000000', estimation_method: 'Média dos três meses' };
    expect(validatePromote(filled, target)).toEqual({});
    expect(buildPromoteBody(filled, target)).toEqual({
      target_stage: 'estimated', justification: 'Estimativa pela média', amount: '150.000000', estimation_method: 'Média dos três meses',
    });
  });

  it('descarte exige o tipo, e só os três tipos humanos', () => {
    const target = to('dismissed', ['justification', 'dismiss_kind']);
    const form = { ...emptyPromoteForm(), justification: 'Transferência entre contas próprias' };
    expect(validatePromote(form, target)['dismiss_kind']).toBe('Escolha o tipo de descarte.');
    expect(validatePromote({ ...form, dismiss_kind: 'condition_cleared' }, target)['dismiss_kind']).toBeDefined();
    expect(buildPromoteBody({ ...form, dismiss_kind: 'not_a_loss' }, target)).toEqual({
      target_stage: 'dismissed', justification: 'Transferência entre contas próprias', dismiss_kind: 'not_a_loss',
    });
  });

  it('"recuperado" exige valor recuperado positivo e comprovação', () => {
    const target = to('recovered', ['justification', 'recovered_amount', 'proof']);
    const form = { ...emptyPromoteForm(), justification: 'Crédito recebido em conta' };
    expect(Object.keys(validatePromote(form, target)).sort()).toEqual(['proof', 'recovered_amount']);
    expect(validatePromote({ ...form, recovered_amount: '0.000000', proof_id: PROOF }, target)['recovered_amount']).toContain('maior que zero');
    expect(validatePromote({ ...form, recovered_amount: '80.000000', proof_id: 'abc' }, target)['proof']).toContain('inválido');
    const filled = { ...form, recovered_amount: '80.000000', proof_id: PROOF };
    expect(validatePromote(filled, target)).toEqual({});
    expect(buildPromoteBody(filled, target)).toEqual({
      target_stage: 'recovered', justification: 'Crédito recebido em conta', recovered_amount: '80.000000', proof_transaction_id: PROOF,
    });
    expect(buildPromoteBody({ ...filled, proof_kind: 'movement' }, target).proof_movement_id).toBe(PROOF);
    expect(buildPromoteBody({ ...filled, proof_kind: 'document' }, target).proof_document_id).toBe(PROOF);
    // O valor estimado do formulário nunca vai como recuperado.
    expect(buildPromoteBody({ ...filled, amount: '999.000000' }, target).amount).toBeUndefined();
  });

  it('validar: valor apurado só vai quando informado', () => {
    const target = to('validated', ['justification']);
    const form = { ...emptyPromoteForm(), justification: 'Conferido contra o extrato' };
    expect(buildPromoteBody(form, target)).toEqual({ target_stage: 'validated', justification: 'Conferido contra o extrato' });
    expect(buildPromoteBody({ ...form, amount: '42.000000' }, target).amount).toBe('42.000000');
  });

  it('409 mostra a mensagem do servidor, com o código', () => {
    for (const [code, detail] of [
      ['managed_by_dispute', 'Este achado integra uma contestação: o estágio é conduzido pela contestação.'],
      ['use_dispute_flow', 'Este achado vem de uma auditoria: a contestação é aberta no módulo de contestações, a partir do achado aprovado.'],
      ['invalid_transition', 'Não é possível passar de "Recuperado" para "Descartado".'],
    ]) {
      const error = httpError(409, { type: `https://hermes.local/problems/${code}`, title: 'Conflito de estado', status: 409, detail });
      const failure = promoteFailure(error, problemOf(error));
      expect(failure).toEqual({ fields: {}, message: detail, code, conflict: true });
    }
  });

  it('422 vai para os campos; comprovação cai em "proof"; regra de negócio mantém o detalhe', () => {
    const fieldsError = httpError(422, {
      status: 422,
      detail: 'A requisição tem campos inválidos',
      errors: [
        { field: 'justification', code: 'required' },
        { field: 'proof_transaction_id', code: 'proof_required' },
      ],
    });
    const failure = promoteFailure(fieldsError, problemOf(fieldsError));
    expect(failure.message).toBeNull();
    expect(failure.conflict).toBe(false);
    expect(failure.fields['justification']).toContain('10 caracteres');
    expect(failure.fields['proof']).toContain('comprovação');

    const ruleError = httpError(422, {
      type: 'https://hermes.local/problems/recovered_exceeds_amount',
      status: 422,
      detail: 'O valor recuperado não pode ser maior que o valor apurado do achado.',
      errors: [{ field: 'recovered_amount', code: 'recovered_exceeds_amount' }],
    });
    const rule = promoteFailure(ruleError, problemOf(ruleError));
    expect(rule.fields['recovered_amount']).toContain('não pode ser maior');
    expect(rule.message).toBe('O valor recuperado não pode ser maior que o valor apurado do achado.');

    const notFound = httpError(422, { status: 422, detail: 'A requisição tem campos inválidos', errors: [{ field: 'proof_document_id', code: 'not_found' }] });
    expect(promoteFailure(notFound, problemOf(notFound)).fields['proof']).toContain('não encontrada');
  });
});

describe('leakage.logic · histórico', () => {
  it('eventos viram linha do tempo com estágios, autor e justificativa', () => {
    const events: LeakageEvent[] = [
      { id: 'e2', event_type: 'stage_changed', from_stage: 'identified', to_stage: 'under_analysis', justification: 'Vou conferir o extrato', details: {}, actor: { id: 'u1', full_name: 'Pessoa Auditora' }, actor_type: 'user', created_at: '2026-03-02T10:00:00Z' },
      { id: 'e1', event_type: 'detected', from_stage: null, to_stage: 'identified', justification: null, details: null, actor: null, actor_type: 'system', created_at: '2026-03-01T10:00:00Z' },
      { id: 'e3', event_type: 'condition_cleared', from_stage: null, to_stage: null, justification: null, details: null, actor: null, actor_type: 'system', created_at: '2026-03-03T10:00:00Z' },
    ];
    const timeline = eventTimeline(events);
    expect(timeline[0]).toMatchObject({ actor: 'Pessoa Auditora', action: 'Mudança de estágio: Em análise' });
    expect(timeline[0].detail).toBe('De “Identificado” para “Em análise”. Justificativa: Vou conferir o extrato');
    expect(timeline[1]).toMatchObject({ actor: 'Motor de detecção', action: 'Achado detectado' });
    expect(timeline[2]).toMatchObject({ action: 'A condição deixou de existir nos dados', state: 'warn', detail: null });
    expect(eventTimeline(null)).toEqual([]);
  });
});
