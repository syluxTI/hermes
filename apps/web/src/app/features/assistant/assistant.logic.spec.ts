import { describe, expect, it } from 'vitest';

import {
  MAX_PERIOD_DAYS,
  RequestForm,
  budgetViews,
  consentRows,
  costLabel,
  extractionValue,
  forwardedViews,
  hasOpenRuns,
  isMonth,
  itemView,
  justificationError,
  proposalStatus,
  readOutput,
  refLabel,
  requestBody,
  runStatus,
  tokensLabel,
  validateRequest,
} from './assistant.logic';
import { Consent, Proposal, PurposeInfo, Run, Usage } from './assistant.model';

// Dados de exemplo: existem só neste teste.
const TX = 'transaction:1a2b3c4d-0000-4000-8000-000000000001';

export function validOutput(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    summary: 'A descrição indica uma venda em cartão.',
    origin: {
      description: 'Análise da transação enviada.',
      sources: [TX],
      provider: 'anthropic',
      model: 'claude-sonnet-5-5',
      prompt_version: 'transaction_classification/v1',
      data_categories: ['descrição da transação'],
    },
    evidence: [{ ref: TX, excerpt: 'VENDA CARTAO', note: 'Descrição da transação.' }],
    criteria: ['Palavras da descrição.'],
    confidence: { level: 'medium', rationale: 'A descrição é curta.' },
    limitations: ['Só a descrição foi analisada.'],
    items: [{ transaction_ref: TX, proposed_kind: 'sale', proposed_category: 'Venda em cartão', rationale: 'Descrição.' }],
    discarded: [{ kind: 'evidence', reason: 'unknown_ref', detail: 'transaction:x' }],
    ...overrides,
  };
}

export function purposeInfo(overrides: Partial<PurposeInfo> = {}): PurposeInfo {
  return {
    key: 'transaction_classification',
    label: 'Classificação de transações',
    description: 'propor o tipo e a categoria de uma transação',
    entity_type: 'transaction',
    entity_label: 'Transação',
    prompt_version: 'transaction_classification/v1',
    data_sent: ['descrição da transação'],
    data_masked: ['CPF e CNPJ'],
    destination: 'A proposta fica registrada para consulta; a transação não é alterada.',
    forward: null,
    forward_permission: null,
    needs_period: false,
    accepts_pages: false,
    consent_term: 'O cliente autoriza…',
    ...overrides,
  };
}

describe('readOutput · os cinco blocos são obrigatórios (BR-102)', () => {
  it('lê uma saída completa e traduz referências e descartes', () => {
    const result = readOutput(validOutput(), 'transaction_classification');
    expect(result.ok).toBe(true);
    if (!result.ok) {
      return;
    }
    expect(result.view.origin.sources).toEqual(['Transação 1a2b3c4d']);
    expect(result.view.origin.model).toBe('claude-sonnet-5-5');
    expect(result.view.evidence[0]).toMatchObject({ refLabel: 'Transação 1a2b3c4d', excerpt: 'VENDA CARTAO' });
    expect(result.view.confidence).toMatchObject({ label: 'Média', state: 'neutral' });
    expect(result.view.limitations).toEqual(['Só a descrição foi analisada.']);
    expect(result.view.items[0].title).toBe('Venda · Venda em cartão');
    expect(result.view.discarded[0]).toEqual({ what: 'Evidência', reason: 'aponta um registro que não foi enviado', detail: 'transaction:x' });
  });

  it.each([
    ['origin', { origin: { description: '', sources: [TX] } }],
    ['origin', { origin: { description: 'x', sources: [] } }],
    ['evidence', { evidence: [] }],
    ['evidence', { evidence: [{ ref: '' }] }],
    ['criteria', { criteria: ['   '] }],
    ['confidence', { confidence: { level: 'certeza', rationale: 'x' } }],
    ['confidence', { confidence: { level: 'high', rationale: '' } }],
    ['limitations', { limitations: [] }],
  ])('sem o bloco %s a saída não é exibível', (block, overrides) => {
    const result = readOutput(validOutput(overrides), 'transaction_classification');
    expect(result).toEqual({ ok: false, missing: [block] });
  });

  it('saída que não é objeto falha com os cinco blocos ausentes, sem lançar erro', () => {
    for (const bad of [null, undefined, 'texto', 42, []]) {
      const result = readOutput(bad, 'audit_summary');
      expect(result.ok).toBe(false);
      if (!result.ok) {
        expect(result.missing).toEqual(['origin', 'evidence', 'criteria', 'confidence', 'limitations']);
      }
    }
  });

  it('sem itens e sem descartes continua válida: listas vazias', () => {
    const result = readOutput(validOutput({ items: [], discarded: undefined }), 'anomaly_detection');
    expect(result.ok && result.view.items).toEqual([]);
    expect(result.ok && result.view.discarded).toEqual([]);
  });
});

describe('itens por finalidade', () => {
  it('extração de documento: trecho literal e valor só formatado', () => {
    const view = itemView('document_interpretation', {
      page_number: 3, kind: 'penalty', unit: 'currency', value_amount: '1500.00', value_currency: 'BRL',
      excerpt: 'A multa é de R$ 1.500,00.', note: 'Multa contratual.',
    });
    expect(view.title).toBe('Multa · página 3');
    expect(view.lines.find((l) => l.label === 'Trecho do documento')?.value).toBe('A multa é de R$ 1.500,00.');
    expect(view.lines.find((l) => l.label === 'Valor proposto')?.value).toContain('1.500,00');
  });

  it('valor de extração por unidade; sem valor estruturado não inventa nada', () => {
    expect(extractionValue({ unit: 'percent_per_month', value_rate: '2.5' })).toBe('2,5% ao mês');
    expect(extractionValue({ unit: 'days', value_quantity: 30 })).toBe('30 dia(s)');
    expect(extractionValue({ unit: 'date', value_date: '2026-03-10' })).toBe('10/03/2026');
    expect(extractionValue({ unit: 'text' })).toBeNull();
    expect(extractionValue({ unit: 'currency', value_amount: null })).toBeNull();
  });

  it('conciliação, anomalia, evidências e seções', () => {
    expect(itemView('reconciliation_suggestion', { movement_ref: 'movement:9f8e7d6c-0000-4000-8000-000000000002', rationale: 'Mesmo valor.' }))
      .toEqual({ title: 'Movimentação 9f8e7d6c', lines: [{ label: 'Por que pode corresponder', value: 'Mesmo valor.' }] });
    const anomaly = itemView('anomaly_detection', { title: 'Valor atípico', description: 'Destoa.', attention: 'high', transaction_refs: [TX] });
    expect(anomaly.lines).toContainEqual({ label: 'Atenção sugerida', value: 'Alta' });
    expect(anomaly.lines).toContainEqual({ label: 'Transações', value: 'Transação 1a2b3c4d' });
    const order = itemView('evidence_organization', { finding_ref: 'finding:aaaaaaaa-0000-4000-8000-000000000003', evidence_refs: ['evidence:bbbbbbbb-0000-4000-8000-000000000004'], note: '' });
    expect(order.lines).toEqual([{ label: 'Ordem proposta das evidências', value: 'Evidência bbbbbbbb' }]);
    const section = itemView('audit_summary', { title: 'Visão geral', text: 'Texto.', source_refs: ['total:regular:BRL'] });
    expect(section).toEqual({ title: 'Visão geral', lines: [{ label: 'Texto', value: 'Texto.' }, { label: 'Fontes', value: 'Total regular:BRL' }] });
  });

  it('refLabel mantém formato desconhecido como veio', () => {
    expect(refLabel('page:12')).toBe('Página 12');
    expect(refLabel('coisa:1')).toBe('coisa:1');
    expect(refLabel('semprefixo')).toBe('semprefixo');
  });
});

describe('rótulos de situação', () => {
  it('análise e proposta; situação desconhecida aparece como veio', () => {
    expect(runStatus('blocked')).toEqual({ label: 'Bloqueada', state: 'warn' });
    expect(runStatus('queued').label).toBe('Na fila');
    expect(runStatus('novo')).toEqual({ label: 'novo', state: 'neutral' });
    expect(proposalStatus('proposed').label).toBe('Aguardando decisão');
    expect(proposalStatus('x')).toEqual({ label: 'x', state: 'neutral' });
  });

  it('há análise em aberto', () => {
    expect(hasOpenRuns([{ status: 'succeeded' }, { status: 'running' }] as Run[])).toBe(true);
    expect(hasOpenRuns([{ status: 'failed' }] as Run[])).toBe(false);
  });

  it('encaminhamentos da aceitação levam à fila de revisão do módulo de destino', () => {
    const proposal = { entity_id: 'doc-1', forwarded: [{ type: 'document_extraction', id: 'e1' }, { type: 'reconciliation_item', id: 'i1' }, { type: 'novo', id: 'n1' }] } as Proposal;
    expect(forwardedViews(proposal)).toEqual([
      { label: 'Extração sugerida na biblioteca de documentos', id: 'e1', route: ['/documentos', 'doc-1'] },
      { label: 'Item aguardando revisão na conciliação', id: 'i1', route: ['/conciliacao/itens', 'i1'] },
      { label: 'novo', id: 'n1', route: null },
    ]);
    expect(forwardedViews({ forwarded: null } as Proposal)).toEqual([]);
  });
});

describe('consentimentos por finalidade', () => {
  const consent = (overrides: Partial<Consent>): Consent => ({
    id: 'c', client_id: 'cl', client_name: 'Cliente', purpose: 'transaction_classification', purpose_label: 'Classificação',
    term_version: '2026-12-v1', term_text: 't', evidence_note: 'e', active: true, granted_by: null, granted_at: '2026-12-01T10:00:00Z',
    revoked_by: null, revoked_at: null, revoke_reason: null, ...overrides,
  });

  it('uma linha por finalidade, com o vigente ou o último revogado', () => {
    const purposes = [purposeInfo(), purposeInfo({ key: 'audit_summary', label: 'Resumo' }), purposeInfo({ key: 'anomaly_detection', label: 'Anomalias' })];
    const rows = consentRows(purposes, [
      consent({ id: 'old', active: false, revoked_at: '2026-12-02T10:00:00Z' }),
      consent({ id: 'now' }),
      consent({ id: 'r1', purpose: 'audit_summary', active: false, revoked_at: '2026-12-03T10:00:00Z' }),
      consent({ id: 'r2', purpose: 'audit_summary', active: false, revoked_at: '2026-12-05T10:00:00Z' }),
    ]);
    expect(rows.map((row) => [row.purpose.key, row.active?.id ?? null, row.lastRevoked?.id ?? null])).toEqual([
      ['transaction_classification', 'now', 'old'],
      ['audit_summary', null, 'r2'],
      ['anomaly_detection', null, null],
    ]);
  });
});

describe('pedido de análise', () => {
  const ID = '1a2b3c4d-0000-4000-8000-000000000001';
  const form = (overrides: Partial<RequestForm> = {}): RequestForm => ({
    purpose: purposeInfo(), entityId: ID, periodStart: '', periodEnd: '', pageStart: '', pageEnd: '', ...overrides,
  });

  it('exige finalidade e identificador válido', () => {
    expect(validateRequest(form({ purpose: null }))).toEqual({ purpose: 'Escolha a finalidade.' });
    expect(validateRequest(form({ entityId: ' ' })).entity_id).toBe('Informe o identificador do registro.');
    expect(validateRequest(form({ entityId: 'abc' })).entity_id).toBe('Identificador inválido.');
    expect(validateRequest(form({ purpose: purposeInfo({ entity_type: 'company' }), entityId: '' })).entity_id).toBe('Informe a empresa.');
    expect(validateRequest(form())).toEqual({});
  });

  it('período: obrigatório quando a finalidade pede, ordenado e limitado', () => {
    const purpose = purposeInfo({ key: 'anomaly_detection', entity_type: 'company', needs_period: true });
    expect(validateRequest(form({ purpose }))).toEqual({ period_start: 'Informe o início do período.', period_end: 'Informe o fim do período.' });
    expect(validateRequest(form({ purpose, periodStart: '2026-03-31', periodEnd: '2026-03-01' })).period_end).toContain('anterior');
    expect(validateRequest(form({ purpose, periodStart: '2024-01-01', periodEnd: '2026-03-01' })).period_end).toContain(String(MAX_PERIOD_DAYS));
    expect(validateRequest(form({ purpose, periodStart: '2026-03-01', periodEnd: '2026-03-31' }))).toEqual({});
    expect(requestBody(form({ purpose, periodStart: '2026-03-01', periodEnd: '2026-03-31' }))).toEqual({
      purpose: 'anomaly_detection', entity_id: ID, period_start: '2026-03-01', period_end: '2026-03-31',
    });
  });

  it('páginas: opcionais, inteiras e em ordem; o corpo só leva o que a finalidade usa', () => {
    const purpose = purposeInfo({ key: 'document_interpretation', entity_type: 'document', accepts_pages: true });
    expect(validateRequest(form({ purpose, pageStart: '0' })).page_start).toBe('Página inválida.');
    expect(validateRequest(form({ purpose, pageStart: '2', pageEnd: 'x' })).page_end).toBe('Página inválida.');
    expect(validateRequest(form({ purpose, pageStart: '5', pageEnd: '2' })).page_end).toContain('anterior');
    expect(requestBody(form({ purpose, pageStart: ' 2 ', pageEnd: '4' }))).toEqual({ purpose: 'document_interpretation', entity_id: ID, page_start: 2, page_end: 4 });
    expect(requestBody(form({ purpose }))).toEqual({ purpose: 'document_interpretation', entity_id: ID });
    // Finalidade sem período nem páginas ignora o que estiver preenchido nesses campos.
    expect(requestBody(form({ periodStart: '2026-01-01', pageStart: '3' }))).toEqual({ purpose: 'transaction_classification', entity_id: ID });
  });

  it('justificativa obrigatória e limitada', () => {
    expect(justificationError('  ')).toBe('Informe a justificativa.');
    expect(justificationError(' ', 'o motivo')).toBe('Informe o motivo.');
    expect(justificationError('x'.repeat(2001))).toContain('longo');
    expect(justificationError('Conferido.')).toBeNull();
  });
});

describe('uso e custo', () => {
  it('desconhecido é travessão, nunca zero', () => {
    expect(tokensLabel(null)).toBe('—');
    expect(tokensLabel(0)).toBe('0');
    expect(tokensLabel(12345)).toBe('12.345');
    expect(costLabel(null)).toBe('—');
    expect(costLabel('0.007000')).toContain('0,0070');
  });

  it('orçamento mensal por cliente', () => {
    const usage: Usage = {
      month: '2026-12', monthly_token_budget: 2000, rows: [],
      clients: [
        { client_id: 'a', client_name: 'A', tokens_used: 500 },
        { client_id: 'b', client_name: 'B', tokens_used: 2500 },
      ],
    };
    expect(budgetViews(usage)).toEqual([
      { clientId: 'a', clientName: 'A', used: '500', budget: '2.000', percent: 25, exceeded: false },
      { clientId: 'b', clientName: 'B', used: '2.500', budget: '2.000', percent: 100, exceeded: true },
    ]);
    expect(budgetViews({ ...usage, monthly_token_budget: 0 })[1]).toMatchObject({ budget: null, percent: null, exceeded: false });
  });

  it('mês no formato AAAA-MM', () => {
    expect(isMonth('2026-12')).toBe(true);
    expect(isMonth('2026-13')).toBe(false);
    expect(isMonth('dez/2026')).toBe(false);
  });
});
