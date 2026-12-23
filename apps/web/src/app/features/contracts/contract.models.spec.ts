import { describe, expect, it } from 'vitest';

import { ApiProblem } from '../../core/api';
import { filterParams, readFilters } from '../../ui';
import { clauseFailureMessage, sourceDocuments } from './clause-form';
import { clauseActions } from './clause-timeline';
import { amendmentErrors, terminationErrors } from './contract-detail';
import { documentOptions } from './contract-form';
import {
  CONTRACT_FILTER_DEFAULTS,
  Clause,
  ClauseDraft,
  Contract,
  EMPTY_CLAUSE_DRAFT,
  EMPTY_CONTRACT_DRAFT,
  Extraction,
  clauseAtErrors,
  clauseAtParams,
  clauseBody,
  clauseDraftErrors,
  clauseDraftOf,
  clauseValueLabel,
  clientFilterPatch,
  contractCreateBody,
  contractDraftErrors,
  contractDraftOf,
  contractPatchBody,
  criteriaLabel,
  diffVersions,
  draftFromExtraction,
  extractionLabel,
  formatRate,
  groupTimeline,
  outcomeTitle,
  parseRateInput,
  periodLabel,
  toRateInput,
  unitFamily,
} from './contract.models';
import { pendingLabel } from './contracts';

function clause(patch: Partial<Clause> = {}): Clause {
  return {
    id: 'k1',
    contract_id: 'c1',
    lineage_id: 'l1',
    version: 1,
    previous_version_id: null,
    change_kind: 'created',
    change_reason: null,
    amendment_id: null,
    amendment_number: null,
    clause_type: 'fee_rate',
    label: 'Taxa de crédito à vista',
    modality: 'credit',
    brand: '',
    installments_min: null,
    installments_max: null,
    value_amount: null,
    value_currency: null,
    value_rate: '2.49000000',
    value_quantity: null,
    unit: 'percent',
    terms: null,
    valid_from: '2025-01-01',
    valid_to: null,
    extraction_id: null,
    document_id: 'd1',
    document_title: 'Contrato de credenciamento',
    page_number: 3,
    text_excerpt: 'taxa de 2,49% sobre o valor bruto',
    extraction_method: 'manual',
    confidence: null,
    validation_status: 'validated',
    validated: true,
    validated_by: { id: 'u1', full_name: 'Ana Revisora' },
    validated_at: '2025-01-02T12:00:00Z',
    validation_note: null,
    replaced_at: null,
    replaced_by_id: null,
    state: 'current',
    stale_dependent_count: 0,
    created_by: null,
    created_at: '2025-01-01T12:00:00Z',
    ...patch,
  };
}

const contract: Contract = {
  id: 'c1',
  client_id: 'cl1',
  client_name: 'Aurora',
  company_id: 'e1',
  company_name: 'Aurora Matriz Ltda',
  title: 'Credenciamento',
  counterparty_name: 'Adquirente Exemplo',
  counterparty_tax_id: null,
  counterparty_kind: 'acquirer',
  contract_type: null,
  financial_account_id: null,
  financial_account: null,
  document_id: 'd1',
  document: { id: 'd1', title: 'Contrato assinado', doc_type: 'contract', current_version: 1, purged_at: null },
  signed_at: null,
  effective_from: '2025-01-01',
  effective_to: null,
  renewal_rule: null,
  termination_rule: null,
  status: 'active',
  terminated_at: null,
  termination_reason: null,
  termination_document_id: null,
  termination_document: null,
  notes: null,
  clause_count: 1,
  pending_clause_count: 0,
  stale_dependent_count: 0,
  created_by: null,
  created_at: '2025-01-01T12:00:00Z',
  updated_at: '2025-01-01T12:00:00Z',
  amendments: [
    {
      id: 'a1', contract_id: 'c1', number: 1, title: 'Redução de taxa', summary: null, document_id: 'd2',
      document: { id: 'd2', title: 'Aditivo assinado', doc_type: 'amendment', current_version: 1, purged_at: null },
      signed_at: null, effective_from: '2025-07-01', created_by: null, created_at: '2025-06-20T12:00:00Z',
    },
    {
      id: 'a2', contract_id: 'c1', number: 2, title: 'Mesmo arquivo', summary: null, document_id: 'd2', document: null,
      signed_at: null, effective_from: '2025-09-01', created_by: null, created_at: '2025-08-20T12:00:00Z',
    },
  ],
};

function extraction(patch: Partial<Extraction> = {}): Extraction {
  return {
    id: 'x1',
    document_id: 'd2',
    version: 1,
    page_number: 2,
    excerpt: 'a taxa passa a ser de 1,99% ao mês sobre o saldo',
    matched_text: '1,99% ao mês',
    kind: 'interest',
    value_amount: null,
    value_currency: null,
    value_rate: '1.99000000',
    value_quantity: null,
    value_date: null,
    unit: 'percent_per_month',
    extraction_method: 'parser',
    confidence: '0.9000',
    from_ocr: false,
    status: 'confirmed',
    ...patch,
  };
}

const draft = (patch: Partial<ClauseDraft> = {}): ClauseDraft => ({
  ...EMPTY_CLAUSE_DRAFT,
  clauseType: 'fee_rate',
  label: 'Taxa',
  unit: 'percent',
  rate: '2,49',
  validFrom: '2025-01-01',
  ...patch,
});

describe('percentual sem ponto flutuante', () => {
  it('formata pontos percentuais só com texto, sem arredondar', () => {
    expect(formatRate('2.49000000')).toBe('2,49%');
    expect(formatRate('0.12345678')).toBe('0,12345678%');
    expect(formatRate('10.00000000')).toBe('10%');
    expect(formatRate('0.00000000')).toBe('0%');
    expect(formatRate('0.10000000')).toBe('0,1%');
    // 0,1 + 0,2 em float daria 0,30000000000000004: o texto é preservado como veio.
    expect(formatRate('0.30000000')).toBe('0,3%');
  });

  it('valor desconhecido ou malformado é travessão, nunca zero', () => {
    expect(formatRate(null)).toBe('—');
    expect(formatRate(undefined)).toBe('—');
    expect(formatRate('abc')).toBe('—');
    expect(formatRate('-1.5')).toBe('—');
  });

  it('lê o percentual digitado com vírgula, ponto ou símbolo', () => {
    expect(parseRateInput('2,49')).toBe('2.49');
    expect(parseRateInput(' 2.49 % ')).toBe('2.49');
    expect(parseRateInput('3')).toBe('3');
    expect(parseRateInput('0,12345678')).toBe('0.12345678');
    expect(parseRateInput('')).toBeNull();
  });

  it('recusa sinal, texto e precisão além da coluna', () => {
    expect(parseRateInput('-2')).toBeUndefined();
    expect(parseRateInput('2,4,9')).toBeUndefined();
    expect(parseRateInput('0,123456789')).toBeUndefined();
    expect(parseRateInput('12345')).toBeUndefined();
    expect(parseRateInput('dois')).toBeUndefined();
  });

  it('ida e volta do valor armazenado para o campo', () => {
    expect(toRateInput('2.49000000')).toBe('2,49');
    expect(toRateInput(null)).toBe('');
    expect(parseRateInput(toRateInput('0.12345678'))).toBe('0.12345678');
  });
});

describe('rótulos de cláusula', () => {
  it('valor com unidade explícita', () => {
    expect(clauseValueLabel(clause())).toBe('2,49%');
    expect(clauseValueLabel(clause({ unit: 'percent_per_month', value_rate: '1.00000000' }))).toBe('1% ao mês');
    expect(clauseValueLabel(clause({ unit: 'business_days', value_rate: null, value_quantity: 2 }))).toBe('2 dias úteis');
    expect(clauseValueLabel(clause({ unit: 'days', value_rate: null, value_quantity: 1 }))).toBe('1 dia');
    expect(clauseValueLabel(clause({ unit: 'text', value_rate: null, terms: 'Aviso prévio por escrito' }))).toBe('Aviso prévio por escrito');
  });

  it('valor em moeda usa o formatador monetário e mantém os centavos', () => {
    const text = clauseValueLabel(clause({ unit: 'currency_per_month', value_rate: null, value_amount: '89.900000', value_currency: 'BRL' }));
    expect(text).toContain('89,90');
    expect(text.endsWith(' por mês')).toBe(true);
  });

  it('valor ausente é travessão', () => {
    expect(clauseValueLabel(clause({ value_rate: null }))).toBe('—');
    expect(clauseValueLabel(clause({ unit: 'currency', value_rate: null, value_amount: null }))).toBe('—');
    expect(clauseValueLabel(clause({ unit: 'days', value_rate: null, value_quantity: null }))).toBe('—');
  });

  it('critérios por extenso', () => {
    expect(criteriaLabel(clause({ modality: '', brand: '' }))).toBe('Qualquer operação');
    expect(criteriaLabel(clause({ modality: 'credit', brand: 'visa', installments_min: 2, installments_max: 6 }))).toBe(
      'modalidade credit · bandeira visa · 2x a 6x',
    );
    expect(criteriaLabel(clause({ modality: '', installments_min: 1, installments_max: 1 }))).toBe('1x');
    expect(criteriaLabel(clause({ modality: '', installments_min: 7 }))).toBe('a partir de 7x');
    expect(criteriaLabel(clause({ modality: '', installments_max: 3 }))).toBe('até 3x');
  });

  it('vigência aberta e fechada', () => {
    expect(periodLabel('2025-01-01', null)).toBe('desde 01/01/2025');
    expect(periodLabel('2025-01-01', '2025-06-30')).toBe('01/01/2025 a 30/06/2025');
  });

  it('família da unidade', () => {
    expect(unitFamily('percent_per_year')).toBe('percent');
    expect(unitFamily('currency_per_month')).toBe('currency');
    expect(unitFamily('months')).toBe('quantity');
    expect(unitFamily('text')).toBe('text');
    expect(unitFamily('')).toBeNull();
    expect(unitFamily('years')).toBeNull();
  });
});

describe('linha do tempo por linhagem', () => {
  const v1 = clause({ id: 'k1', version: 1, valid_to: '2025-06-30', state: 'ended' });
  const v2 = clause({ id: 'k2', version: 2, previous_version_id: 'k1', change_kind: 'superseded', valid_from: '2025-07-01', value_rate: '1.99000000', state: 'current' });
  const v3 = clause({ id: 'k3', version: 3, previous_version_id: 'k2', change_kind: 'superseded', valid_from: '2026-01-01', value_rate: '1.79000000', state: 'future', validation_status: 'pending', validated: false });
  const other = clause({ id: 'm1', lineage_id: 'l2', clause_type: 'penalty', label: 'Multa', state: 'replaced', replaced_at: '2025-02-01T00:00:00Z', stale_dependent_count: 2 });
  const otherFix = clause({ id: 'm2', lineage_id: 'l2', clause_type: 'penalty', label: 'Multa', version: 2, previous_version_id: 'm1', change_kind: 'corrected', state: 'current', stale_dependent_count: 1 });

  it('agrupa por linhagem, preservando a ordem de chegada dos grupos', () => {
    const groups = groupTimeline([v1, v2, v3, other, otherFix]);
    expect(groups.map((g) => g.lineageId)).toEqual(['l1', 'l2']);
    expect(groups[0].versions.map((v) => v.id)).toEqual(['k3', 'k2', 'k1']);
  });

  it('destaca a versão em vigor, mesmo havendo versão futura mais nova', () => {
    const [first, second] = groupTimeline([v1, v2, v3, other, otherFix]);
    expect(first.head.id).toBe('k2');
    expect(second.head.id).toBe('m2');
  });

  it('sem versão em vigor, a cabeça é a futura; depois a mais recente encerrada', () => {
    expect(groupTimeline([v1, v3])[0].head.id).toBe('k3');
    expect(groupTimeline([v1])[0].head.id).toBe('k1');
    expect(groupTimeline([other])[0].head.id).toBe('m1');
  });

  it('soma os dependentes desatualizados de todas as versões', () => {
    const groups = groupTimeline([v1, v2, v3, other, otherFix]);
    expect(groups[0].staleDependents).toBe(0);
    expect(groups[1].staleDependents).toBe(3);
  });

  it('lista vazia não inventa grupo', () => {
    expect(groupTimeline([])).toEqual([]);
  });

  it('ações por estado da versão', () => {
    expect(clauseActions(v2)).toEqual({ supersede: true, correct: true, validate: false, reject: true });
    expect(clauseActions(v3)).toEqual({ supersede: true, correct: true, validate: true, reject: true });
    expect(clauseActions(v1)).toEqual({ supersede: false, correct: true, validate: false, reject: true });
    expect(clauseActions(other)).toEqual({ supersede: false, correct: false, validate: false, reject: false });
    const rejected = clause({ validation_status: 'rejected', state: 'rejected' });
    expect(clauseActions(rejected)).toEqual({ supersede: false, correct: true, validate: false, reject: false });
  });
});

describe('comparação entre versões', () => {
  const before = clause();
  const after = clause({
    id: 'k2', version: 2, previous_version_id: 'k1', change_kind: 'superseded', value_rate: '1.99000000',
    valid_from: '2025-07-01', amendment_id: 'a1', amendment_number: 1, document_id: 'd2', document_title: 'Aditivo assinado',
    page_number: 1, text_excerpt: 'a taxa passa a ser de 1,99%', validation_status: 'pending', validated: false,
  });

  it('marca só os campos que mudaram', () => {
    const rows = diffVersions(before, after);
    const changed = rows.filter((r) => r.changed).map((r) => r.field);
    expect(changed).toEqual(['Valor', 'Vigência', 'Aditivo', 'Fonte', 'Trecho', 'Validação']);
    expect(rows.find((r) => r.field === 'Valor')).toEqual({ field: 'Valor', before: '2,49%', after: '1,99%', changed: true });
    expect(rows.find((r) => r.field === 'Fonte')?.after).toBe('Aditivo assinado, página 1');
    expect(rows.find((r) => r.field === 'Aditivo')).toMatchObject({ before: '—', after: 'Aditivo nº 1' });
  });

  it('versões idênticas não acusam mudança', () => {
    expect(diffVersions(before, { ...before, id: 'kx', version: 2 }).some((r) => r.changed)).toBe(false);
  });

  it('diferença só de casas não significativas não é mudança de valor; diferença real é', () => {
    expect(diffVersions(before, clause({ value_rate: '2.49' })).find((r) => r.field === 'Valor')?.changed).toBe(false);
    expect(diffVersions(before, clause({ value_rate: '2.49000001' })).find((r) => r.field === 'Valor')?.changed).toBe(true);
  });

  it('mudança de unidade aparece em valor e em unidade', () => {
    const rows = diffVersions(before, clause({ unit: 'percent_per_month' }));
    expect(rows.filter((r) => r.changed).map((r) => r.field)).toEqual(['Valor', 'Unidade']);
  });
});

describe('formulário de cláusula: unidade × valor', () => {
  it('percentual exige percentual válido', () => {
    expect(clauseDraftErrors(draft(), 'create')).toEqual({});
    expect(clauseDraftErrors(draft({ rate: '' }), 'create')['value_rate']).toBe('Informe o percentual.');
    expect(clauseDraftErrors(draft({ rate: '2,4x' }), 'create')['value_rate']).toContain('Percentual inválido');
  });

  it('moeda exige valor e código de moeda', () => {
    const errors = clauseDraftErrors(draft({ unit: 'currency', rate: '', amount: null, currency: 'R$' }), 'create');
    expect(errors['value_amount']).toBe('Informe o valor.');
    expect(errors['value_currency']).toBeDefined();
    expect(clauseDraftErrors(draft({ unit: 'currency', amount: '12.500000', currency: 'brl' }), 'create')).toEqual({});
  });

  it('prazo exige quantidade inteira; texto exige a condição', () => {
    expect(clauseDraftErrors(draft({ unit: 'business_days', quantity: '' }), 'create')['value_quantity']).toBe('Informe a quantidade.');
    expect(clauseDraftErrors(draft({ unit: 'business_days', quantity: '1,5' }), 'create')['value_quantity']).toBe('Informe um número inteiro.');
    expect(clauseDraftErrors(draft({ unit: 'business_days', quantity: '2' }), 'create')).toEqual({});
    expect(clauseDraftErrors(draft({ unit: 'text', terms: ' ' }), 'create')['terms']).toBe('Descreva a condição.');
  });

  it('sem unidade não há valor a validar: pede a unidade', () => {
    const errors = clauseDraftErrors(draft({ unit: '' }), 'create');
    expect(errors['unit']).toBe('Escolha a unidade.');
    expect(errors['value_rate']).toBeUndefined();
  });

  it('vigência, parcelas e página', () => {
    expect(clauseDraftErrors(draft({ validFrom: '' }), 'create')['valid_from']).toBeDefined();
    expect(clauseDraftErrors(draft({ validTo: '2024-12-31' }), 'create')['valid_to']).toContain('anterior');
    expect(clauseDraftErrors(draft({ installmentsMin: '0' }), 'create')['installments_min']).toBeDefined();
    expect(clauseDraftErrors(draft({ installmentsMin: '6', installmentsMax: '2' }), 'create')['installments_max']).toContain('menor');
    expect(clauseDraftErrors(draft({ pageNumber: '0' }), 'create')['page_number']).toBeDefined();
  });

  it('nova versão exige motivo; sucessão exige data posterior ao início da versão atual', () => {
    const current = clause();
    expect(clauseDraftErrors(draft({ validFrom: '2025-07-01' }), 'supersede', current)['change_reason']).toBeDefined();
    expect(clauseDraftErrors(draft({ validFrom: '2025-01-01', changeReason: 'Aditivo 1' }), 'supersede', current)['valid_from']).toContain('depois de 01/01/2025');
    expect(clauseDraftErrors(draft({ validFrom: '2025-07-01', changeReason: 'Aditivo 1' }), 'supersede', current)).toEqual({});
    // Correção pode manter a mesma data de início.
    expect(clauseDraftErrors(draft({ changeReason: 'Erro de digitação' }), 'correct', current)).toEqual({});
  });

  it('o corpo envia só o valor que a unidade comporta, como texto decimal', () => {
    const body = clauseBody(draft({ amount: '5.000000', quantity: '3', modality: ' credit ' }), 'create');
    expect(body).toMatchObject({
      clause_type: 'fee_rate', unit: 'percent', value_rate: '2.49', value_amount: null, value_currency: null,
      value_quantity: null, modality: 'credit', valid_from: '2025-01-01', valid_to: null, amendment_id: null,
    });
    expect(typeof body['value_rate']).toBe('string');
    expect('mode' in body).toBe(false);

    const money = clauseBody(draft({ unit: 'currency', amount: '12.500000', currency: 'brl' }), 'create');
    expect(money).toMatchObject({ value_amount: '12.500000', value_currency: 'BRL', value_rate: null });
    expect(typeof money['value_amount']).toBe('string');
  });

  it('com extração, a fonte é a extração; sem ela, documento, página e trecho', () => {
    const fromExtraction = clauseBody(draft({ extractionId: 'x1', documentId: 'd9', pageNumber: '4', textExcerpt: 'ignorado' }), 'create');
    expect(fromExtraction['extraction_id']).toBe('x1');
    expect('document_id' in fromExtraction).toBe(false);
    expect('text_excerpt' in fromExtraction).toBe(false);

    const manual = clauseBody(draft({ documentId: 'd1', pageNumber: '3', textExcerpt: ' trecho ' }), 'create');
    expect(manual).toMatchObject({ extraction_id: null, document_id: 'd1', page_number: 3, text_excerpt: 'trecho' });
  });

  it('nova versão leva modo e motivo, e nunca o tipo', () => {
    const body = clauseBody(draft({ changeReason: ' Aditivo 1 ', amendmentId: 'a1' }), 'supersede');
    expect(body).toMatchObject({ mode: 'supersede', change_reason: 'Aditivo 1', amendment_id: 'a1' });
    expect('clause_type' in body).toBe(false);
  });

  it('rascunho de nova versão: sucessão não herda datas; correção herda', () => {
    const current = clause({ valid_to: '2025-12-31', installments_min: 2 });
    expect(clauseDraftOf(current, 'supersede')).toMatchObject({ validFrom: '', validTo: '', rate: '2,49', installmentsMin: '2', changeReason: '' });
    expect(clauseDraftOf(current, 'correct')).toMatchObject({ validFrom: '2025-01-01', validTo: '2025-12-31', documentId: 'd1', pageNumber: '3' });
  });
});

describe('cláusula a partir de extração validada', () => {
  it('pré-preenche tipo, unidade e valor; página e trecho ficam com o servidor', () => {
    const result = draftFromExtraction(extraction());
    expect(result).toMatchObject({
      clauseType: 'interest', unit: 'percent_per_month', rate: '1,99', amount: null, extractionId: 'x1', documentId: 'd2',
      pageNumber: '', textExcerpt: '',
    });
  });

  it('valor monetário e prazo', () => {
    expect(draftFromExtraction(extraction({ kind: 'monetary_value', unit: 'currency', value_rate: null, value_amount: '150.000000', value_currency: 'BRL' }))).toMatchObject({
      clauseType: 'fixed_fee', unit: 'currency', amount: '150.000000', currency: 'BRL', rate: '',
    });
    expect(draftFromExtraction(extraction({ kind: 'deadline', unit: 'business_days', value_rate: null, value_quantity: 2 }))).toMatchObject({
      clauseType: 'settlement_deadline', unit: 'business_days', quantity: '2',
    });
  });

  it('unidade que a cláusula não comporta fica em branco para decisão humana', () => {
    const result = draftFromExtraction(extraction({ kind: 'date', unit: 'date', value_rate: null, value_date: '2025-07-01' }));
    expect(result.unit).toBe('');
    expect(result.clauseType).toBe('');
    expect(clauseDraftErrors({ ...result, label: 'x', validFrom: '2025-01-01' }, 'create')['unit']).toBeDefined();
  });

  it('em nova versão, mantém o tipo e o que a pessoa já preencheu', () => {
    const base = draft({ clauseType: 'fee_rate', label: 'Taxa', validFrom: '2025-07-01', changeReason: 'Aditivo' });
    expect(draftFromExtraction(extraction(), base)).toMatchObject({ clauseType: 'fee_rate', label: 'Taxa', validFrom: '2025-07-01', changeReason: 'Aditivo', rate: '1,99' });
  });

  it('resumo da extração no seletor', () => {
    expect(extractionLabel(extraction())).toBe('1,99% ao mês · p. 2 · a taxa passa a ser de 1,99% ao mês sobre o saldo');
    expect(extractionLabel(extraction({ page_number: null, excerpt: 'x'.repeat(80) }))).toBe(`1,99% ao mês · sem página · ${'x'.repeat(70)}…`);
  });

  it('documentos de origem: contrato e aditivos, sem repetir arquivo', () => {
    expect(sourceDocuments(contract)).toEqual([
      { value: 'd1', label: 'Contrato · Contrato assinado' },
      { value: 'd2', label: 'Aditivo nº 1 · Aditivo assinado' },
    ]);
    expect(sourceDocuments({ ...contract, document_id: null, document: null, amendments: [] })).toEqual([]);
  });

  it('documento expurgado não é oferecido', () => {
    const docs = [
      { id: 'd1', client_id: 'cl1', company_id: null, doc_type: 'contract', title: 'A', current_version: 2, purged_at: null },
      { id: 'd2', client_id: 'cl1', company_id: null, doc_type: 'contract', title: 'B', current_version: 1, purged_at: '2026-01-01T00:00:00Z' },
    ];
    expect(documentOptions(docs)).toEqual([{ value: 'd1', label: 'A · v2' }]);
  });
});

describe('filtros da lista', () => {
  it('lê os filtros da query string e ignora chave desconhecida', () => {
    const query: Record<string, string> = { status: 'active', counterparty_kind: 'acquirer', q: 'cielo', outro: 'x' };
    const filters = readFilters(CONTRACT_FILTER_DEFAULTS, (key) => query[key] ?? null);
    expect(filters).toEqual({ q: 'cielo', client_id: '', company_id: '', status: 'active', counterparty_kind: 'acquirer' });
  });

  it('só envia à API os filtros preenchidos, com os nomes que o backend espera', () => {
    const params = filterParams({ ...CONTRACT_FILTER_DEFAULTS, company_id: 'e1', counterparty_kind: 'bank' });
    expect(params).toEqual({ company_id: 'e1', counterparty_kind: 'bank' });
  });

  it('trocar o cliente limpa a empresa', () => {
    expect(clientFilterPatch('cl2')).toEqual({ client_id: 'cl2', company_id: '' });
  });

  it('pendências da linha', () => {
    expect(pendingLabel({ pending_clause_count: 0, stale_dependent_count: 0 })).toBe('');
    expect(pendingLabel({ pending_clause_count: 2, stale_dependent_count: 1 })).toBe('2 cláusula(s) sem validação · 1 dependente(s) desatualizado(s)');
  });
});

describe('formulário de contrato', () => {
  const valid = { ...EMPTY_CONTRACT_DRAFT, companyId: 'e1', title: 'Credenciamento', counterpartyName: 'Adquirente', counterpartyKind: 'acquirer', effectiveFrom: '2025-01-01' };

  it('exige empresa, título, contraparte, tipo e início', () => {
    expect(Object.keys(contractDraftErrors(EMPTY_CONTRACT_DRAFT, true)).sort()).toEqual(
      ['company_id', 'counterparty_kind', 'counterparty_name', 'effective_from', 'title'],
    );
    expect(contractDraftErrors(valid, true)).toEqual({});
    expect(contractDraftErrors({ ...valid, companyId: '' }, false)).toEqual({});
  });

  it('fim da vigência não antecede o início', () => {
    expect(contractDraftErrors({ ...valid, effectiveTo: '2024-12-31' }, true)['effective_to']).toContain('anterior');
    expect(contractDraftErrors({ ...valid, effectiveTo: '2025-01-01' }, true)).toEqual({});
  });

  it('criação: opcionais vazios vão como null', () => {
    expect(contractCreateBody({ ...valid, documentId: 'd1', notes: '  ' })).toEqual({
      company_id: 'e1', title: 'Credenciamento', counterparty_name: 'Adquirente', counterparty_tax_id: null,
      counterparty_kind: 'acquirer', contract_type: null, financial_account_id: null, document_id: 'd1', signed_at: null,
      effective_from: '2025-01-01', effective_to: null, renewal_rule: null, termination_rule: null, notes: null,
    });
  });

  it('edição envia só o que mudou', () => {
    const original = contractDraftOf(contract);
    expect(contractPatchBody(contract, original)).toEqual({});
    expect(contractPatchBody(contract, { ...original, effectiveTo: '2026-12-31', documentId: '', status: 'suspended' })).toEqual({
      effective_to: '2026-12-31', document_id: null, status: 'suspended',
    });
  });
});

describe('aditivo e encerramento', () => {
  it('aditivo exige título e data não anterior ao contrato', () => {
    expect(amendmentErrors('', '', contract)).toEqual({
      title: 'Informe o título do aditivo.', effective_from: 'Informe a data em que o aditivo passa a valer.',
    });
    expect(amendmentErrors('Aditivo', '2024-12-31', contract)['effective_from']).toContain('01/01/2025');
    expect(amendmentErrors('Aditivo', '2025-01-01', contract)).toEqual({});
  });

  it('encerramento exige data e motivo', () => {
    expect(Object.keys(terminationErrors('', ' ', contract)).sort()).toEqual(['reason', 'terminated_at']);
    expect(terminationErrors('2024-06-01', 'Rescisão', contract)['terminated_at']).toContain('anterior');
    expect(terminationErrors('2025-12-31', 'Rescisão', contract)).toEqual({});
  });
});

describe('consulta "qual cláusula valia em"', () => {
  const query = { type: 'fee_rate', date: '2025-03-15', modality: '', brand: '', installments: '', onlyValidated: false };

  it('exige tipo e data', () => {
    expect(clauseAtErrors({ ...query, type: '', date: '' })).toEqual({ type: 'Escolha o tipo de cláusula.', date: 'Informe a data do fato.' });
    expect(clauseAtErrors({ ...query, installments: 'x' })['installments']).toBeDefined();
    expect(clauseAtErrors(query)).toEqual({});
  });

  it('monta só os parâmetros informados', () => {
    expect(clauseAtParams(query)).toEqual({ type: 'fee_rate', date: '2025-03-15' });
    expect(clauseAtParams({ ...query, modality: ' credit ', brand: 'visa', installments: '3', onlyValidated: true })).toEqual({
      type: 'fee_rate', date: '2025-03-15', modality: 'credit', brand: 'visa', installments: '3', only_validated: 'true',
    });
  });

  it('desfechos têm título; desfecho desconhecido aparece como veio', () => {
    expect(outcomeTitle('clause_not_validated')).toBe('Cláusula vigente sem validação humana');
    expect(outcomeTitle('novo_desfecho')).toBe('novo_desfecho');
  });
});

describe('recusa do servidor', () => {
  const problem = (patch: Partial<ApiProblem>): ApiProblem => ({
    status: 422, title: 'Dados inválidos', detail: 'Revise.', fields: {}, codes: [], requestId: null, ...patch,
  });

  it('sobreposição de vigência (409) mostra o motivo do servidor', () => {
    expect(clauseFailureMessage(problem({ status: 409, detail: 'Já existe cláusula vigente no período.' }))).toBe('Já existe cláusula vigente no período.');
  });

  it('erro de campo pede revisão; sem campo, mostra o detalhe', () => {
    expect(clauseFailureMessage(problem({ fields: { valid_from: 'Data inválida.' } }))).toBe('Revise os campos destacados.');
    expect(clauseFailureMessage(problem({ detail: 'Falha.' }))).toBe('Falha.');
  });
});
