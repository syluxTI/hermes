import { describe, expect, it } from 'vitest';

import {
  AnalysisLine,
  RULE_FILTER_DEFAULTS,
  TAX_DISCLAIMER,
  TaxProfile,
  TaxRule,
  analysisErrors,
  diffRules,
  emptyProfileDraft,
  emptyRuleDraft,
  formatExactDecimal,
  formatRate,
  lineView,
  parseRateInput,
  profileBody,
  profileDraftErrors,
  profileDraftOf,
  ruleBody,
  ruleDraftErrors,
  ruleDraftOf,
  ruleQuery,
  tabOf,
  twelveFields,
  validityLabel,
} from './tax.models';

// Massa de teste: regra fictícia, sem correspondência com legislação real.
function rule(patch: Partial<TaxRule> = {}): TaxRule {
  return {
    id: 'r-1',
    rule_key: 'teste.regra-ficticia',
    version: 1,
    title: 'Regra fictícia de teste',
    legal_citation: 'Norma de Teste 1/2026, art. 1º',
    summary: 'Texto de teste.',
    scope: 'federal',
    scope_code: null,
    tax_type: 'other',
    source: 'dou',
    official_url: 'https://example.test/norma-1',
    published_at: '2026-01-02',
    valid_from: '2026-02-01',
    valid_to: null,
    rate: '2.49000000',
    calculation_base: 'sales_gross',
    applies_to_regimes: [],
    retroactive: false,
    retroactive_basis: null,
    rule_payload: {},
    previous_rule_id: null,
    change_kind: 'created',
    change_reason: null,
    verification_status: 'unverified',
    verified_at: null,
    verified_by: null,
    verified_by_name: null,
    verification_note: null,
    replaced_at: null,
    replaced_by_id: null,
    created_by: null,
    created_by_name: null,
    created_at: '2026-01-03T12:00:00Z',
    in_force: true,
    ...patch,
  };
}

function profile(patch: Partial<TaxProfile> = {}): TaxProfile {
  return {
    id: 'p-1',
    client_id: 'c-1',
    company_id: 'co-1',
    version: 1,
    regime: 'lucro_presumido',
    effective_from: '2026-01-01',
    effective_to: null,
    main_cnae: '6201501',
    secondary_cnaes: ['6202300'],
    state_registration: null,
    municipal_registration: '123',
    icms_state: 'SP',
    iss_municipality: '3550308',
    classifications: [],
    withholding_notes: null,
    declared_by_name: 'Pessoa de Teste',
    reason: 'Cadastro inicial',
    source_document_id: 'd-1',
    source_document_title: 'Documento de teste',
    change_kind: 'created',
    replaced_at: null,
    replaced_by_id: null,
    created_by: null,
    created_by_name: null,
    created_at: '2026-01-01T12:00:00Z',
    in_force: true,
    ...patch,
  };
}

function line(patch: Partial<AnalysisLine> = {}): AnalysisLine {
  return {
    segment_start: '2026-03-01',
    segment_end: '2026-03-31',
    status: 'calculated',
    reason: null,
    message: 'Valor indicativo de apoio.',
    regime: 'lucro_presumido',
    profile_id: 'p-1',
    rule: null,
    base: {
      key: 'sales_gross',
      label: 'Vendas',
      criteria: 'Soma.',
      amount: '1000000000000.014999',
      currency: 'BRL',
      transaction_count: 3,
      filters: {},
    },
    rate: '2.49000000',
    indicative_amount: '24900000000.0003734751',
    currency: 'BRL',
    alerts: [],
    ...patch,
  };
}

describe('ressalva', () => {
  it('é o texto exato de BR-085, igual ao que a API devolve', () => {
    expect(TAX_DISCLAIMER).toBe(
      'A plataforma é uma ferramenta de apoio à análise. Este resultado não é parecer e não substitui o contador ou o advogado responsável.',
    );
  });
});

describe('decimais exatos', () => {
  it('formata sem arredondar nem perder casas', () => {
    expect(formatExactDecimal('24900000000.0003734751')).toBe('24.900.000.000,0003734751');
    expect(formatExactDecimal('1000000000000.014999')).toBe('1.000.000.000.000,014999');
    expect(formatExactDecimal('0.005000')).toBe('0,005');
    expect(formatExactDecimal('10.000000')).toBe('10,00');
    expect(formatExactDecimal('-1234.5')).toBe('-1.234,50');
  });

  it('valor ausente ou ilegível é nulo, nunca zero', () => {
    expect(formatExactDecimal(null)).toBeNull();
    expect(formatExactDecimal(undefined)).toBeNull();
    expect(formatExactDecimal('')).toBeNull();
    expect(formatExactDecimal('abc')).toBeNull();
    expect(formatExactDecimal('1e5')).toBeNull();
  });

  it('formata alíquota como percentual', () => {
    expect(formatRate('2.49000000')).toBe('2,49%');
    expect(formatRate('0.38000000')).toBe('0,38%');
    expect(formatRate('5.00000000')).toBe('5%');
    expect(formatRate(null)).toBeNull();
  });

  it('lê alíquota digitada com vírgula ou ponto', () => {
    expect(parseRateInput('2,49')).toBe('2.49');
    expect(parseRateInput('2.49')).toBe('2.49');
    expect(parseRateInput(' 0,38 % ')).toBe('0.38');
    expect(parseRateInput('')).toBeNull();
    expect(parseRateInput('abc')).toBeUndefined();
    expect(parseRateInput('-1')).toBeUndefined();
    expect(parseRateInput('1,123456789')).toBeUndefined();
  });
});

describe('formulário de perfil', () => {
  it('nasce com regime não definido e exige vigência e motivo', () => {
    const draft = emptyProfileDraft('co-1', 'create');
    expect(draft.regime).toBe('undefined');
    const errors = profileDraftErrors(draft);
    expect(Object.keys(errors).sort()).toEqual(['effective_from', 'reason']);
  });

  it('regime definido exige declarante e documento de origem', () => {
    const draft = { ...emptyProfileDraft('co-1', 'create'), regime: 'lucro_real', effectiveFrom: '2026-01-01', reason: 'Declaração' };
    const errors = profileDraftErrors(draft);
    expect(errors['declared_by_name']).toBeDefined();
    expect(errors['source_document_id']).toBeDefined();
    expect(profileDraftErrors({ ...draft, declaredByName: 'Pessoa', sourceDocumentId: 'd-1' })).toEqual({});
  });

  it('regime não definido dispensa declarante e documento', () => {
    const draft = { ...emptyProfileDraft('co-1', 'create'), effectiveFrom: '2026-01-01', reason: 'Sem declaração ainda' };
    expect(profileDraftErrors(draft)).toEqual({});
  });

  it('recusa vigência invertida, sucessão que não avança e formatos fiscais errados', () => {
    const base = { ...emptyProfileDraft('co-1', 'supersede'), reason: 'x', effectiveFrom: '2026-01-01' };
    expect(profileDraftErrors({ ...base, effectiveTo: '2025-12-31' })['effective_to']).toBeDefined();
    expect(profileDraftErrors(base, '2026-01-01')['effective_from']).toBeDefined();
    expect(profileDraftErrors({ ...base, effectiveFrom: '2026-01-02' }, '2026-01-01')['effective_from']).toBeUndefined();
    const bad = profileDraftErrors({ ...base, mainCnae: '123', secondaryCnaes: '6201501, 12', icmsState: 'SPX', issMunicipality: '12' });
    expect(Object.keys(bad).sort()).toEqual(['icms_state', 'iss_municipality', 'main_cnae', 'secondary_cnaes']);
    expect(profileDraftErrors({ ...base, mainCnae: '6201-5/01' })['main_cnae']).toBeUndefined();
  });

  it('correção exige a versão alvo', () => {
    const draft = { ...emptyProfileDraft('co-1', 'correct'), reason: 'x', effectiveFrom: '2026-01-01' };
    expect(profileDraftErrors(draft)['target_id']).toBeDefined();
  });

  it('rascunho de correção parte da versão; o de sucessão não herda vigência; nenhum herda o motivo', () => {
    const correct = profileDraftOf(profile(), 'correct');
    expect(correct.targetId).toBe('p-1');
    expect(correct.effectiveFrom).toBe('2026-01-01');
    expect(correct.reason).toBe('');
    const supersede = profileDraftOf(profile(), 'supersede');
    expect(supersede.targetId).toBe('');
    expect(supersede.effectiveFrom).toBe('');
    expect(supersede.reason).toBe('');
  });

  it('monta o corpo com vazio como null e listas separadas', () => {
    const body = profileBody({
      ...profileDraftOf(profile(), 'correct'),
      reason: '  Erro de digitação  ',
      secondaryCnaes: '6202300; 6203100',
      icmsState: 'sp',
      withholdingNotes: '  ',
    });
    expect(body).toMatchObject({
      mode: 'correct',
      company_id: 'co-1',
      target_id: 'p-1',
      regime: 'lucro_presumido',
      effective_to: null,
      secondary_cnaes: ['6202300', '6203100'],
      icms_state: 'SP',
      withholding_notes: null,
      state_registration: null,
      reason: 'Erro de digitação',
      source_document_id: 'd-1',
    });
  });
});

describe('formulário de regra', () => {
  const valid = {
    ...emptyRuleDraft(),
    ruleKey: 'teste.regra-ficticia',
    title: 'Regra fictícia',
    legalCitation: 'Norma de Teste 1/2026',
    summary: 'Resumo',
    scope: 'federal',
    taxType: 'other',
    source: 'dou',
    officialUrl: 'https://example.test/norma',
    publishedAt: '2026-01-02',
    validFrom: '2026-02-01',
  };

  it('formulário vazio não traz nada preenchido e acusa todos os campos obrigatórios', () => {
    const errors = ruleDraftErrors(emptyRuleDraft());
    expect(Object.keys(errors).sort()).toEqual([
      'legal_citation', 'official_url', 'published_at', 'rule_key', 'scope', 'source', 'summary', 'tax_type', 'title', 'valid_from',
    ]);
  });

  it('aceita o rascunho completo', () => {
    expect(ruleDraftErrors(valid)).toEqual({});
  });

  it('exige link https, identificador no formato e código de abrangência', () => {
    expect(ruleDraftErrors({ ...valid, officialUrl: 'http://example.test' })['official_url']).toBeDefined();
    expect(ruleDraftErrors({ ...valid, ruleKey: 'Com Espaço' })['rule_key']).toBeDefined();
    expect(ruleDraftErrors({ ...valid, scope: 'state', scopeCode: '' })['scope_code']).toBeDefined();
    expect(ruleDraftErrors({ ...valid, scope: 'state', scopeCode: 'SP' })['scope_code']).toBeUndefined();
    expect(ruleDraftErrors({ ...valid, scope: 'municipal', scopeCode: 'SP' })['scope_code']).toBeDefined();
    expect(ruleDraftErrors({ ...valid, scope: 'municipal', scopeCode: '3550308' })['scope_code']).toBeUndefined();
  });

  it('base de cálculo exige alíquota; retroatividade exige fundamento; vigência não pode inverter', () => {
    expect(ruleDraftErrors({ ...valid, calculationBase: 'sales_gross' })['rate']).toBeDefined();
    expect(ruleDraftErrors({ ...valid, calculationBase: 'sales_gross', rate: '2,49' })['rate']).toBeUndefined();
    expect(ruleDraftErrors({ ...valid, rate: 'dois' })['rate']).toBeDefined();
    expect(ruleDraftErrors({ ...valid, retroactive: true })['retroactive_basis']).toBeDefined();
    expect(ruleDraftErrors({ ...valid, validTo: '2026-01-31' })['valid_to']).toBeDefined();
  });

  it('nova versão exige motivo e, na sucessão, vigência posterior à anterior', () => {
    const next = { ...valid, mode: 'supersede' as const };
    expect(ruleDraftErrors(next, '2026-02-01')['change_reason']).toBeDefined();
    expect(ruleDraftErrors(next, '2026-02-01')['valid_from']).toBeDefined();
    expect(ruleDraftErrors({ ...next, validFrom: '2026-03-01', changeReason: 'Norma nova' }, '2026-02-01')).toEqual({});
  });

  it('sucessão não herda publicação, vigência, link nem dispositivo; correção herda', () => {
    const base = rule({ valid_to: '2026-12-31', retroactive: true, retroactive_basis: 'art. 9º' });
    const supersede = ruleDraftOf(base, 'supersede');
    expect([supersede.publishedAt, supersede.validFrom, supersede.validTo, supersede.officialUrl, supersede.legalCitation]).toEqual(['', '', '', '', '']);
    expect(supersede.retroactive).toBe(false);
    expect(supersede.rate).toBe('2,49');
    const correct = ruleDraftOf(base, 'correct');
    expect(correct.validFrom).toBe('2026-02-01');
    expect(correct.validTo).toBe('2026-12-31');
    expect(correct.officialUrl).toBe('https://example.test/norma-1');
    expect(correct.changeReason).toBe('');
  });

  it('monta o corpo de criação e o de nova versão', () => {
    const created = ruleBody({ ...valid, rate: '2,49', calculationBase: 'sales_gross', regimes: ['lucro_real'] });
    expect(created).toMatchObject({
      rule_key: 'teste.regra-ficticia',
      scope_code: null,
      valid_to: null,
      rate: '2.49',
      calculation_base: 'sales_gross',
      applies_to_regimes: ['lucro_real'],
      retroactive: false,
      retroactive_basis: null,
    });
    expect('mode' in created).toBe(false);
    const version = ruleBody({ ...valid, mode: 'correct', changeReason: ' Erro ', scope: 'state', scopeCode: 'sp' });
    expect(version).toMatchObject({ mode: 'correct', change_reason: 'Erro', scope_code: 'SP', rate: null });
    expect('rule_key' in version).toBe(false);
  });
});

describe('filtros da lista de regras', () => {
  it('sem filtro não envia parâmetro', () => {
    expect(ruleQuery(RULE_FILTER_DEFAULTS)).toEqual({});
  });

  it('mapeia cada filtro para o parâmetro da API', () => {
    expect(
      ruleQuery({ q: ' iss ', tax_type: 'iss', scope: 'municipal', scope_code: 'sp', status: 'verified', valid_on: '2026-03-01', include_replaced: 'true' }),
    ).toEqual({ q: 'iss', tax_type: 'iss', scope: 'municipal', scope_code: 'SP', status: 'verified', valid_on: '2026-03-01', include_replaced: 'true' });
  });

  it('descarta data inválida e marcador desconhecido', () => {
    expect(ruleQuery({ ...RULE_FILTER_DEFAULTS, valid_on: '01/03/2026', include_replaced: 'sim' })).toEqual({});
  });

  it('aba desconhecida cai no perfil', () => {
    expect(tabOf('regras')).toBe('regras');
    expect(tabOf('analise')).toBe('analise');
    expect(tabOf('')).toBe('perfil');
    expect(tabOf('qualquer')).toBe('perfil');
    expect(tabOf(null)).toBe('perfil');
  });
});

describe('apresentação das linhas da análise', () => {
  it('linha calculada mostra valor, base e alíquota exatos', () => {
    const view = lineView(line());
    expect(view.statusLabel).toBe('Valor indicativo');
    expect(view.amount).toBe('BRL 24.900.000.000,0003734751');
    expect(view.base).toBe('BRL 1.000.000.000.000,014999');
    expect(view.rate).toBe('2,49%');
    expect(view.reasonLabel).toBeNull();
    expect(view.period).toBe('01/03/2026 a 31/03/2026');
  });

  it('linha sem conclusão mostra o motivo e nunca um número, mesmo que a resposta traga um', () => {
    const view = lineView(line({ status: 'no_conclusion', reason: 'rule_unverified', indicative_amount: '123.45', rate: '2.49' }));
    expect(view.statusLabel).toBe('Sem conclusão');
    expect(view.amount).toBeNull();
    expect(view.base).toBeNull();
    expect(view.rate).toBeNull();
    expect(view.reasonLabel).toBe('Regra não verificada');
    expect(view.state).toBe('warn');
  });

  it('traduz cada motivo de não conclusão e devolve o código quando desconhecido', () => {
    const reason = (code: string) => lineView(line({ status: 'no_conclusion', reason: code })).reasonLabel;
    expect(reason('regime_undefined')).toBe('Regime tributário não definido');
    expect(reason('no_rules_registered')).toBe('Base de regras vazia');
    expect(reason('no_applicable_rules')).toBe('Nenhuma regra alcança a empresa');
    expect(reason('rule_not_in_force')).toBe('Regra sem vigência válida no período');
    expect(reason('rule_disputed')).toBe('Regra contestada');
    expect(reason('no_data')).toBe('Sem dados no período');
    expect(reason('motivo_novo')).toBe('motivo_novo');
  });

  it('linha informativa não tem número', () => {
    const view = lineView(line({ status: 'informational', indicative_amount: null, base: null, rate: null }));
    expect(view.amount).toBeNull();
    expect(view.statusLabel).toBe('Regra citada, sem cálculo');
  });

  it('linha calculada sem valor legível fica sem número, não com zero', () => {
    expect(lineView(line({ indicative_amount: null })).amount).toBeNull();
  });

  it('trecho de um dia mostra uma data só', () => {
    expect(lineView(line({ segment_start: '2026-03-05', segment_end: '2026-03-05' })).period).toBe('05/03/2026');
  });

  it('valida empresa e período', () => {
    expect(Object.keys(analysisErrors('', '', '')).sort()).toEqual(['company_id', 'period_end', 'period_start']);
    expect(analysisErrors('co-1', '2026-03-31', '2026-03-01')['period_end']).toBeDefined();
    expect(analysisErrors('co-1', '2026-03-01', '2026-03-01')).toEqual({});
  });
});

describe('doze campos e comparação de versões', () => {
  it('lista exatamente os doze campos da especificação, em ordem', () => {
    const fields = twelveFields(rule(), null, 1);
    expect(fields.map((f) => f.label)).toEqual([
      'Identificador', 'Fonte', 'Link oficial', 'Publicação', 'Vigência inicial', 'Vigência final', 'Abrangência',
      'Regra anterior', 'Regra atual', 'Histórico de alterações', 'Data de verificação', 'Status de validação',
    ]);
    const byKey = Object.fromEntries(fields.map((f) => [f.key, f.value]));
    expect(byKey['valid_to']).toBe('Sem data final registrada');
    expect(byKey['previous_rule_id']).toBe('Não há: primeira versão');
    expect(byKey['verified_at']).toBe('Ainda não verificada');
    expect(byKey['verification_status']).toBe('Não verificada');
    expect(byKey['history']).toBe('1 registro(s)');
  });

  it('aponta a regra anterior quando existe', () => {
    const previous = rule({ id: 'r-0', valid_to: '2025-01-31', valid_from: '2025-01-01' });
    const fields = twelveFields(rule({ version: 2, previous_rule_id: 'r-0' }), previous, null);
    const byKey = Object.fromEntries(fields.map((f) => [f.key, f.value]));
    expect(byKey['previous_rule_id']).toBe('Versão 1 · 01/01/2025 a 31/01/2025');
    expect(byKey['history']).toBe('Ver a seção de histórico');
  });

  it('versões idênticas não têm diferença', () => {
    expect(diffRules(rule(), rule({ id: 'r-2', version: 2 }))).toEqual([]);
  });

  it('lista só os campos que mudaram, com antes e depois legíveis', () => {
    const before = rule({ valid_to: '2026-06-30', verification_status: 'verified' });
    const after = rule({ id: 'r-2', version: 2, valid_from: '2026-07-01', rate: '3.00000000', applies_to_regimes: ['lucro_real'] });
    const diff = diffRules(before, after);
    expect(diff.map((row) => row.field)).toEqual(['valid_from', 'valid_to', 'rate', 'applies_to_regimes', 'verification_status']);
    const rate = diff.find((row) => row.field === 'rate');
    expect(rate).toMatchObject({ before: '2,49%', after: '3%' });
    const validTo = diff.find((row) => row.field === 'valid_to');
    expect(validTo).toMatchObject({ before: '30/06/2026', after: 'Sem data final' });
    const regimes = diff.find((row) => row.field === 'applies_to_regimes');
    expect(regimes).toMatchObject({ before: 'Todos', after: 'Lucro real' });
  });

  it('ordem dos regimes não conta como diferença', () => {
    const a = rule({ applies_to_regimes: ['lucro_real', 'lucro_presumido'] });
    const b = rule({ applies_to_regimes: ['lucro_presumido', 'lucro_real'] });
    expect(diffRules(a, b)).toEqual([]);
  });

  it('vigência aberta nunca vira "até hoje"', () => {
    expect(validityLabel('2026-02-01', null)).toBe('desde 01/02/2026, sem data final');
    expect(validityLabel('2026-02-01', '2026-02-28')).toBe('01/02/2026 a 28/02/2026');
  });
});
