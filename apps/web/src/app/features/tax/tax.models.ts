import { AccentState, HxOption, formatDate, isCivilDate } from '../../ui';

/**
 * Ressalva de BR-085. A API devolve o mesmo texto em toda resposta de análise; a tela o mostra
 * também antes de qualquer resposta (carregando, vazio, erro), por isso ele existe aqui.
 */
export const TAX_DISCLAIMER =
  'A plataforma é uma ferramenta de apoio à análise. Este resultado não é parecer e não substitui o contador ou o advogado responsável.';

export const EMPTY_RULES_MESSAGE =
  'A base de regras tributárias nasce vazia: o Hermes não inventa legislação nem traz regras de exemplo. ' +
  'Cada regra é cadastrada por quem tem permissão, a partir da fonte oficial, e só produz conclusão depois de verificada.';

export type Regime = 'simples_nacional' | 'lucro_presumido' | 'lucro_real' | 'undefined';

export interface TaxProfile {
  id: string;
  client_id: string;
  company_id: string;
  version: number;
  regime: Regime;
  effective_from: string;
  effective_to: string | null;
  main_cnae: string | null;
  secondary_cnaes: string[];
  state_registration: string | null;
  municipal_registration: string | null;
  icms_state: string | null;
  iss_municipality: string | null;
  classifications: string[];
  withholding_notes: string | null;
  declared_by_name: string | null;
  reason: string;
  source_document_id: string | null;
  source_document_title: string | null;
  change_kind: 'created' | 'superseded' | 'corrected';
  replaced_at: string | null;
  replaced_by_id: string | null;
  created_by: string | null;
  created_by_name: string | null;
  created_at: string;
  in_force: boolean;
}

export interface CurrentProfile {
  company_id: string;
  on: string;
  profile: TaxProfile | null;
  regime: Regime;
  reason: string | null;
}

export interface TaxRule {
  id: string;
  rule_key: string;
  version: number;
  title: string;
  legal_citation: string;
  summary: string;
  scope: 'federal' | 'state' | 'municipal';
  scope_code: string | null;
  tax_type: string;
  source: string;
  official_url: string;
  published_at: string;
  valid_from: string;
  valid_to: string | null;
  rate: string | null;
  calculation_base: 'none' | 'sales_gross' | 'inflow_gross';
  applies_to_regimes: string[];
  retroactive: boolean;
  retroactive_basis: string | null;
  rule_payload: unknown;
  previous_rule_id: string | null;
  change_kind: 'created' | 'superseded' | 'corrected';
  change_reason: string | null;
  verification_status: 'unverified' | 'verified' | 'superseded' | 'disputed';
  verified_at: string | null;
  verified_by: string | null;
  verified_by_name: string | null;
  verification_note: string | null;
  replaced_at: string | null;
  replaced_by_id: string | null;
  created_by: string | null;
  created_by_name: string | null;
  created_at: string;
  in_force: boolean;
}

export interface TaxRuleDetailResponse extends TaxRule {
  versions: TaxRule[];
}

export interface TaxRuleHistory {
  id: string;
  rule_key: string;
  tax_rule_id: string;
  version: number;
  change_type: string;
  before: unknown;
  after: unknown;
  reason: string | null;
  changed_by: string | null;
  changed_by_name: string | null;
  changed_at: string;
}

export interface TaxUpdate {
  id: string;
  tax_rule_id: string;
  rule_key: string;
  rule_title: string;
  rule_version: number;
  change_type: 'superseded' | 'corrected' | 'expired' | 'verification_changed';
  summary: string;
  detected_at: string;
  affected_companies: { id: string; client_id: string; legal_name: string }[];
  /** Total da instância; `null` para quem tem carteira restrita. */
  affected_analysis_count: number | null;
  notification_sent_at: string | null;
  impact_assessment: string | null;
  reviewed_by: string | null;
  reviewed_by_name: string | null;
  reviewed_at: string | null;
}

export interface RuleCitation {
  rule_id: string;
  rule_key: string;
  version: number;
  title: string;
  legal_citation: string;
  tax_type: string;
  scope: string;
  scope_code: string | null;
  source: string;
  official_url: string;
  published_at: string;
  valid_from: string;
  valid_to: string | null;
  verification_status: string;
  verified_at: string | null;
}

export interface AnalysisBase {
  key: string;
  label: string;
  criteria: string;
  amount: string;
  currency: string;
  transaction_count: number;
  filters: Record<string, string>;
}

export interface AnalysisLine {
  segment_start: string;
  segment_end: string;
  status: 'calculated' | 'informational' | 'no_conclusion';
  reason: string | null;
  message: string;
  regime: Regime;
  profile_id: string | null;
  rule: RuleCitation | null;
  base: AnalysisBase | null;
  rate: string | null;
  indicative_amount: string | null;
  currency: string | null;
  alerts: string[];
}

export interface TaxAnalysis {
  id: string;
  client_id: string;
  company_id: string;
  company_name: string;
  period_start: string;
  period_end: string;
  outcome: 'concluded' | 'partial' | 'no_conclusion';
  engine_version: string;
  input_hash: string;
  disclaimer: string;
  methodology: string;
  lines: AnalysisLine[];
  stale: boolean;
  stale_at: string | null;
  stale_reason: string | null;
  requested_by: string | null;
  requested_by_name: string | null;
  created_at: string;
}

/** Contrato mínimo de `GET /documents` consumido pelo seletor de documento de origem. */
export interface DocumentRef {
  id: string;
  title: string;
  doc_type: string;
  issued_at: string | null;
  purged_at: string | null;
}

// ---------------------------------------------------------------- rótulos

export const REGIME_LABELS: Readonly<Record<string, string>> = {
  simples_nacional: 'Simples Nacional',
  lucro_presumido: 'Lucro presumido',
  lucro_real: 'Lucro real',
  undefined: 'Regime não definido',
};

export const SCOPE_LABELS: Readonly<Record<string, string>> = {
  federal: 'Federal',
  state: 'Estadual',
  municipal: 'Municipal',
};

export const TAX_TYPE_LABELS: Readonly<Record<string, string>> = {
  iss: 'ISS',
  icms: 'ICMS',
  pis: 'PIS',
  cofins: 'COFINS',
  irpj: 'IRPJ',
  csll: 'CSLL',
  inss: 'INSS',
  simples: 'Simples Nacional',
  withholding: 'Retenções',
  ancillary_obligation: 'Obrigação acessória',
  other: 'Outro',
};

export const SOURCE_LABELS: Readonly<Record<string, string>> = {
  receita_federal: 'Receita Federal',
  planalto: 'Portal do Planalto',
  dou: 'Diário Oficial da União',
  sped: 'SPED',
  state_portal: 'Portal estadual',
  city_portal: 'Portal municipal',
  bacen: 'Banco Central',
};

export const BASE_LABELS: Readonly<Record<string, string>> = {
  none: 'Sem cálculo (regra apenas citada)',
  sales_gross: 'Vendas e cobranças (valor bruto)',
  inflow_gross: 'Entradas (valor bruto)',
};

export const VERIFICATION_LABELS: Readonly<Record<string, string>> = {
  unverified: 'Não verificada',
  verified: 'Verificada',
  superseded: 'Substituída',
  disputed: 'Contestada',
};

export const CHANGE_TYPE_LABELS: Readonly<Record<string, string>> = {
  created: 'Regra cadastrada',
  superseded: 'Nova versão (vigência sucedida)',
  corrected: 'Versão corrigida',
  validity_closed: 'Vigência encerrada',
  verification_changed: 'Verificação alterada',
  expired: 'Vigência expirada sem sucessora',
};

export const REASON_LABELS: Readonly<Record<string, string>> = {
  regime_undefined: 'Regime tributário não definido',
  no_rules_registered: 'Base de regras vazia',
  no_applicable_rules: 'Nenhuma regra alcança a empresa',
  rule_not_in_force: 'Regra sem vigência válida no período',
  rule_unverified: 'Regra não verificada',
  rule_disputed: 'Regra contestada',
  no_data: 'Sem dados no período',
};

export const OUTCOME_LABELS: Readonly<Record<string, string>> = {
  concluded: 'Com resultado em todas as linhas',
  partial: 'Resultado parcial',
  no_conclusion: 'Sem conclusão',
};

function optionsOf(labels: Readonly<Record<string, string>>, skip: readonly string[] = []): readonly HxOption[] {
  return Object.entries(labels)
    .filter(([value]) => !skip.includes(value))
    .map(([value, label]) => ({ value, label }));
}

export const REGIME_OPTIONS = optionsOf(REGIME_LABELS);
export const DEFINED_REGIME_OPTIONS = optionsOf(REGIME_LABELS, ['undefined']);
export const SCOPE_OPTIONS = optionsOf(SCOPE_LABELS);
export const TAX_TYPE_OPTIONS = optionsOf(TAX_TYPE_LABELS);
export const SOURCE_OPTIONS = optionsOf(SOURCE_LABELS);
export const BASE_OPTIONS = optionsOf(BASE_LABELS);
export const VERIFICATION_OPTIONS = optionsOf(VERIFICATION_LABELS);

export function labelOf(labels: Readonly<Record<string, string>>, key: string | null | undefined): string {
  return key ? (labels[key] ?? key) : '—';
}

export function verificationState(status: string): AccentState {
  switch (status) {
    case 'verified':
      return 'ok';
    case 'disputed':
      return 'hot';
    case 'unverified':
      return 'warn';
    default:
      return 'neutral';
  }
}

/** Vigência legível; fim nulo é vigência aberta, nunca "até hoje". */
export function validityLabel(from: string, to: string | null): string {
  return to ? `${formatDate(from)} a ${formatDate(to)}` : `desde ${formatDate(from)}, sem data final`;
}

export function scopeLabel(rule: { scope: string; scope_code: string | null }): string {
  const base = labelOf(SCOPE_LABELS, rule.scope);
  return rule.scope_code ? `${base} · ${rule.scope_code}` : base;
}

// ---------------------------------------------------------------- decimais exatos (só texto)

const DECIMAL_TEXT = /^-?\d+(\.\d+)?$/;

/**
 * Formata um decimal exato em pt-BR sem arredondar e sem passar por `number`: mantém todas as casas
 * significativas, com no mínimo `minScale`. Valor ausente ou ilegível vira `null`.
 */
export function formatExactDecimal(raw: string | null | undefined, minScale = 2): string | null {
  if (raw == null || !DECIMAL_TEXT.test(raw.trim())) {
    return null;
  }
  const text = raw.trim();
  const negative = text.startsWith('-');
  const [whole, fraction = ''] = (negative ? text.slice(1) : text).split('.');
  let decimals = fraction.replace(/0+$/, '');
  if (decimals.length < minScale) {
    decimals = decimals.padEnd(minScale, '0');
  }
  const grouped = whole.replace(/^0+(?=\d)/, '').replace(/\B(?=(\d{3})+(?!\d))/g, '.');
  return `${negative ? '-' : ''}${grouped}${decimals ? `,${decimals}` : ''}`;
}

/** Alíquota como percentual: "2.49000000" → "2,49%". */
export function formatRate(rate: string | null | undefined): string | null {
  const text = formatExactDecimal(rate, 0);
  return text === null ? null : `${text}%`;
}

/** Alíquota digitada ("2,49" ou "2.49") no formato da API; vazio → `null`; inválido → `undefined`. */
export function parseRateInput(text: string): string | null | undefined {
  const trimmed = text.trim().replace('%', '').trim();
  if (trimmed === '') {
    return null;
  }
  const normalized = trimmed.includes(',') ? trimmed.replace(/\./g, '').replace(',', '.') : trimmed;
  if (!/^\d{1,4}(\.\d{1,8})?$/.test(normalized)) {
    return undefined;
  }
  return normalized;
}

// ---------------------------------------------------------------- perfil

export type ProfileMode = 'create' | 'supersede' | 'correct';

export interface ProfileDraft {
  mode: ProfileMode;
  companyId: string;
  targetId: string;
  regime: string;
  effectiveFrom: string;
  effectiveTo: string;
  mainCnae: string;
  secondaryCnaes: string;
  stateRegistration: string;
  municipalRegistration: string;
  icmsState: string;
  issMunicipality: string;
  classifications: string;
  withholdingNotes: string;
  declaredByName: string;
  reason: string;
  sourceDocumentId: string;
}

export function emptyProfileDraft(companyId: string, mode: ProfileMode): ProfileDraft {
  return {
    mode,
    companyId,
    targetId: '',
    regime: 'undefined',
    effectiveFrom: '',
    effectiveTo: '',
    mainCnae: '',
    secondaryCnaes: '',
    stateRegistration: '',
    municipalRegistration: '',
    icmsState: '',
    issMunicipality: '',
    classifications: '',
    withholdingNotes: '',
    declaredByName: '',
    reason: '',
    sourceDocumentId: '',
  };
}

/** Rascunho a partir de uma versão existente. O motivo nunca é reaproveitado: cada registro tem o seu. */
export function profileDraftOf(profile: TaxProfile, mode: ProfileMode): ProfileDraft {
  return {
    mode,
    companyId: profile.company_id,
    targetId: mode === 'correct' ? profile.id : '',
    regime: profile.regime,
    effectiveFrom: mode === 'correct' ? profile.effective_from : '',
    effectiveTo: mode === 'correct' ? (profile.effective_to ?? '') : '',
    mainCnae: profile.main_cnae ?? '',
    secondaryCnaes: profile.secondary_cnaes.join(', '),
    stateRegistration: profile.state_registration ?? '',
    municipalRegistration: profile.municipal_registration ?? '',
    icmsState: profile.icms_state ?? '',
    issMunicipality: profile.iss_municipality ?? '',
    classifications: profile.classifications.join(', '),
    withholdingNotes: profile.withholding_notes ?? '',
    declaredByName: profile.declared_by_name ?? '',
    reason: '',
    sourceDocumentId: profile.source_document_id ?? '',
  };
}

export function splitList(text: string): string[] {
  return text
    .split(/[,;\n]/)
    .map((item) => item.trim())
    .filter((item) => item !== '');
}

const cnaeDigits = (text: string): string => text.replace(/[.\-/\s]/g, '');

/** Erros de tela do perfil. `previousFrom` é o início da versão que será sucedida. */
export function profileDraftErrors(draft: ProfileDraft, previousFrom: string | null = null): Record<string, string> {
  const errors: Record<string, string> = {};
  if (draft.companyId === '') {
    errors['company_id'] = 'Escolha a empresa.';
  }
  if (!isCivilDate(draft.effectiveFrom)) {
    errors['effective_from'] = 'Informe o início da vigência.';
  } else if (draft.mode === 'supersede' && previousFrom && draft.effectiveFrom <= previousFrom) {
    errors['effective_from'] = `A nova vigência deve começar depois de ${formatDate(previousFrom)}, início da versão anterior.`;
  }
  if (draft.effectiveTo !== '') {
    if (!isCivilDate(draft.effectiveTo)) {
      errors['effective_to'] = 'Data inválida.';
    } else if (isCivilDate(draft.effectiveFrom) && draft.effectiveTo < draft.effectiveFrom) {
      errors['effective_to'] = 'O fim da vigência não pode ser anterior ao início.';
    }
  }
  if (draft.reason.trim() === '') {
    errors['reason'] = 'Informe o motivo deste registro.';
  }
  if (draft.regime !== 'undefined') {
    if (draft.declaredByName.trim() === '') {
      errors['declared_by_name'] = 'Definir o regime exige o nome de quem o declarou pelo cliente.';
    }
    if (draft.sourceDocumentId === '') {
      errors['source_document_id'] = 'Definir o regime exige o documento de origem da declaração.';
    }
  }
  if (draft.mainCnae.trim() !== '' && !/^\d{7}$/.test(cnaeDigits(draft.mainCnae))) {
    errors['main_cnae'] = 'O CNAE tem 7 dígitos.';
  }
  if (splitList(draft.secondaryCnaes).some((item) => !/^\d{7}$/.test(cnaeDigits(item)))) {
    errors['secondary_cnaes'] = 'Cada CNAE tem 7 dígitos; separe por vírgula.';
  }
  if (draft.icmsState.trim() !== '' && !/^[A-Za-z]{2}$/.test(draft.icmsState.trim())) {
    errors['icms_state'] = 'Informe a sigla da UF.';
  }
  if (draft.issMunicipality.trim() !== '' && !/^\d{7}$/.test(draft.issMunicipality.trim())) {
    errors['iss_municipality'] = 'Informe o código IBGE do município (7 dígitos).';
  }
  if (draft.mode === 'correct' && draft.targetId === '') {
    errors['target_id'] = 'Escolha a versão a corrigir.';
  }
  return errors;
}

const orNull = (text: string): string | null => (text.trim() === '' ? null : text.trim());

export function profileBody(draft: ProfileDraft): Record<string, unknown> {
  return {
    mode: draft.mode,
    company_id: draft.companyId,
    target_id: draft.mode === 'correct' ? draft.targetId : null,
    regime: draft.regime,
    effective_from: draft.effectiveFrom,
    effective_to: orNull(draft.effectiveTo),
    main_cnae: orNull(draft.mainCnae),
    secondary_cnaes: splitList(draft.secondaryCnaes),
    state_registration: orNull(draft.stateRegistration),
    municipal_registration: orNull(draft.municipalRegistration),
    icms_state: orNull(draft.icmsState)?.toUpperCase() ?? null,
    iss_municipality: orNull(draft.issMunicipality),
    classifications: splitList(draft.classifications),
    withholding_notes: orNull(draft.withholdingNotes),
    declared_by_name: orNull(draft.declaredByName),
    reason: draft.reason.trim(),
    source_document_id: orNull(draft.sourceDocumentId),
  };
}

// ---------------------------------------------------------------- regra

export type RuleMode = 'create' | 'supersede' | 'correct';

export interface RuleDraft {
  mode: RuleMode;
  ruleKey: string;
  title: string;
  legalCitation: string;
  summary: string;
  scope: string;
  scopeCode: string;
  taxType: string;
  source: string;
  officialUrl: string;
  publishedAt: string;
  validFrom: string;
  validTo: string;
  rate: string;
  calculationBase: string;
  regimes: readonly string[];
  retroactive: boolean;
  retroactiveBasis: string;
  changeReason: string;
}

export function emptyRuleDraft(): RuleDraft {
  return {
    mode: 'create',
    ruleKey: '',
    title: '',
    legalCitation: '',
    summary: '',
    scope: '',
    scopeCode: '',
    taxType: '',
    source: '',
    officialUrl: '',
    publishedAt: '',
    validFrom: '',
    validTo: '',
    rate: '',
    calculationBase: 'none',
    regimes: [],
    retroactive: false,
    retroactiveBasis: '',
    changeReason: '',
  };
}

/**
 * Rascunho de nova versão a partir de uma existente. Na sucessão, publicação e vigência ficam em
 * branco: são da norma nova e precisam ser lidos na fonte, não herdados.
 */
export function ruleDraftOf(rule: TaxRule, mode: 'supersede' | 'correct'): RuleDraft {
  const succeeding = mode === 'supersede';
  return {
    mode,
    ruleKey: rule.rule_key,
    title: rule.title,
    legalCitation: succeeding ? '' : rule.legal_citation,
    summary: rule.summary,
    scope: rule.scope,
    scopeCode: rule.scope_code ?? '',
    taxType: rule.tax_type,
    source: rule.source,
    officialUrl: succeeding ? '' : rule.official_url,
    publishedAt: succeeding ? '' : rule.published_at,
    validFrom: succeeding ? '' : rule.valid_from,
    validTo: succeeding ? '' : (rule.valid_to ?? ''),
    rate: rule.rate === null ? '' : (formatExactDecimal(rule.rate, 0) ?? ''),
    calculationBase: rule.calculation_base,
    regimes: [...rule.applies_to_regimes],
    retroactive: succeeding ? false : rule.retroactive,
    retroactiveBasis: succeeding ? '' : (rule.retroactive_basis ?? ''),
    changeReason: '',
  };
}

/** Erros de tela da regra. `previousFrom` é o início da versão que será sucedida. */
export function ruleDraftErrors(draft: RuleDraft, previousFrom: string | null = null): Record<string, string> {
  const errors: Record<string, string> = {};
  const required = (field: string, value: string, message: string): void => {
    if (value.trim() === '') {
      errors[field] = message;
    }
  };
  if (draft.mode === 'create' && !/^[a-z0-9][a-z0-9._-]{2,79}$/.test(draft.ruleKey.trim())) {
    errors['rule_key'] = 'De 3 a 80 caracteres: letras minúsculas, dígitos, ponto, hífen ou sublinhado.';
  }
  required('title', draft.title, 'Informe o título da regra.');
  required('legal_citation', draft.legalCitation, 'Cite o dispositivo legal (norma e artigo).');
  required('summary', draft.summary, 'Resuma o que a regra determina, como está na fonte.');
  required('scope', draft.scope, 'Escolha a abrangência.');
  required('tax_type', draft.taxType, 'Escolha o tributo.');
  required('source', draft.source, 'Escolha a fonte oficial.');
  if (draft.scope === 'state' && !/^[A-Za-z]{2}$/.test(draft.scopeCode.trim())) {
    errors['scope_code'] = 'Regra estadual exige a sigla da UF.';
  }
  if (draft.scope === 'municipal' && !/^\d{7}$/.test(draft.scopeCode.trim())) {
    errors['scope_code'] = 'Regra municipal exige o código IBGE do município (7 dígitos).';
  }
  if (!/^https:\/\/\S+$/.test(draft.officialUrl.trim())) {
    errors['official_url'] = 'Informe o endereço https da publicação na fonte oficial.';
  }
  if (!isCivilDate(draft.publishedAt)) {
    errors['published_at'] = 'Informe a data de publicação.';
  }
  if (!isCivilDate(draft.validFrom)) {
    errors['valid_from'] = 'Informe o início da vigência.';
  } else if (draft.mode === 'supersede' && previousFrom && draft.validFrom <= previousFrom) {
    errors['valid_from'] = `A nova vigência deve começar depois de ${formatDate(previousFrom)}, início da versão anterior.`;
  }
  if (draft.validTo !== '') {
    if (!isCivilDate(draft.validTo)) {
      errors['valid_to'] = 'Data inválida.';
    } else if (isCivilDate(draft.validFrom) && draft.validTo < draft.validFrom) {
      errors['valid_to'] = 'O fim da vigência não pode ser anterior ao início.';
    }
  }
  const rate = parseRateInput(draft.rate);
  if (rate === undefined) {
    errors['rate'] = 'Percentual inválido. Use até 8 casas decimais, por exemplo 2,49.';
  } else if (rate === null && draft.calculationBase !== 'none') {
    errors['rate'] = 'Regra com base de cálculo exige a alíquota.';
  }
  if (draft.retroactive && draft.retroactiveBasis.trim() === '') {
    errors['retroactive_basis'] = 'Cite o dispositivo da própria norma que determina a retroatividade.';
  }
  if (draft.mode !== 'create' && draft.changeReason.trim() === '') {
    errors['change_reason'] = 'Informe o motivo da alteração.';
  }
  return errors;
}

export function ruleBody(draft: RuleDraft): Record<string, unknown> {
  const body: Record<string, unknown> = {
    title: draft.title.trim(),
    legal_citation: draft.legalCitation.trim(),
    summary: draft.summary.trim(),
    scope: draft.scope,
    scope_code: draft.scope === 'federal' ? null : orNull(draft.scopeCode)?.toUpperCase() ?? null,
    tax_type: draft.taxType,
    source: draft.source,
    official_url: draft.officialUrl.trim(),
    published_at: draft.publishedAt,
    valid_from: draft.validFrom,
    valid_to: orNull(draft.validTo),
    rate: parseRateInput(draft.rate) ?? null,
    calculation_base: draft.calculationBase,
    applies_to_regimes: [...draft.regimes],
    retroactive: draft.retroactive,
    retroactive_basis: draft.retroactive ? orNull(draft.retroactiveBasis) : null,
  };
  if (draft.mode === 'create') {
    body['rule_key'] = draft.ruleKey.trim();
  } else {
    body['mode'] = draft.mode;
    body['change_reason'] = draft.changeReason.trim();
  }
  return body;
}

// ---------------------------------------------------------------- os doze campos e o diff de versões

export interface RuleField {
  readonly key: string;
  readonly label: string;
  readonly value: string;
}

/**
 * Os doze campos que toda regra registra (Seção 13 da especificação), na ordem da especificação.
 * `historyCount` é o número de registros do histórico de alterações, quando já carregado.
 */
export function twelveFields(rule: TaxRule, previous: TaxRule | null, historyCount: number | null): readonly RuleField[] {
  return [
    { key: 'rule_key', label: 'Identificador', value: rule.rule_key },
    { key: 'source', label: 'Fonte', value: labelOf(SOURCE_LABELS, rule.source) },
    { key: 'official_url', label: 'Link oficial', value: rule.official_url },
    { key: 'published_at', label: 'Publicação', value: formatDate(rule.published_at) },
    { key: 'valid_from', label: 'Vigência inicial', value: formatDate(rule.valid_from) },
    { key: 'valid_to', label: 'Vigência final', value: rule.valid_to ? formatDate(rule.valid_to) : 'Sem data final registrada' },
    { key: 'scope', label: 'Abrangência', value: scopeLabel(rule) },
    {
      key: 'previous_rule_id',
      label: 'Regra anterior',
      value: previous ? `Versão ${previous.version} · ${validityLabel(previous.valid_from, previous.valid_to)}` : 'Não há: primeira versão',
    },
    { key: 'current', label: 'Regra atual', value: `Versão ${rule.version} · ${rule.legal_citation}` },
    {
      key: 'history',
      label: 'Histórico de alterações',
      value: historyCount === null ? 'Ver a seção de histórico' : `${historyCount} registro(s)`,
    },
    { key: 'verified_at', label: 'Data de verificação', value: rule.verified_at ? formatDate(rule.verified_at) : 'Ainda não verificada' },
    { key: 'verification_status', label: 'Status de validação', value: labelOf(VERIFICATION_LABELS, rule.verification_status) },
  ];
}

export interface RuleDiffRow {
  readonly field: string;
  readonly label: string;
  readonly before: string;
  readonly after: string;
}

const DIFF_FIELDS: readonly { field: keyof TaxRule; label: string; show: (rule: TaxRule) => string }[] = [
  { field: 'title', label: 'Título', show: (r) => r.title },
  { field: 'legal_citation', label: 'Dispositivo legal', show: (r) => r.legal_citation },
  { field: 'summary', label: 'Resumo', show: (r) => r.summary },
  { field: 'scope', label: 'Abrangência', show: (r) => scopeLabel(r) },
  { field: 'tax_type', label: 'Tributo', show: (r) => labelOf(TAX_TYPE_LABELS, r.tax_type) },
  { field: 'source', label: 'Fonte', show: (r) => labelOf(SOURCE_LABELS, r.source) },
  { field: 'official_url', label: 'Link oficial', show: (r) => r.official_url },
  { field: 'published_at', label: 'Publicação', show: (r) => formatDate(r.published_at) },
  { field: 'valid_from', label: 'Vigência inicial', show: (r) => formatDate(r.valid_from) },
  { field: 'valid_to', label: 'Vigência final', show: (r) => (r.valid_to ? formatDate(r.valid_to) : 'Sem data final') },
  { field: 'rate', label: 'Alíquota', show: (r) => formatRate(r.rate) ?? 'Sem alíquota' },
  { field: 'calculation_base', label: 'Base de cálculo', show: (r) => labelOf(BASE_LABELS, r.calculation_base) },
  {
    field: 'applies_to_regimes',
    label: 'Regimes alcançados',
    show: (r) => (r.applies_to_regimes.length ? [...r.applies_to_regimes].sort().map((x) => labelOf(REGIME_LABELS, x)).join(', ') : 'Todos'),
  },
  { field: 'retroactive', label: 'Retroatividade', show: (r) => (r.retroactive ? `Sim: ${r.retroactive_basis ?? ''}` : 'Não') },
  { field: 'verification_status', label: 'Status de validação', show: (r) => labelOf(VERIFICATION_LABELS, r.verification_status) },
];

/** Diferenças de conteúdo entre duas versões da mesma regra; lista vazia = conteúdo idêntico. */
export function diffRules(before: TaxRule, after: TaxRule): readonly RuleDiffRow[] {
  return DIFF_FIELDS.map(({ field, label, show }) => ({ field: String(field), label, before: show(before), after: show(after) })).filter(
    (row) => row.before !== row.after,
  );
}

// ---------------------------------------------------------------- análise

export interface LineView {
  readonly statusLabel: string;
  readonly state: AccentState;
  /** Valor indicativo exato já formatado; `null` em toda linha sem conclusão ou informativa. */
  readonly amount: string | null;
  readonly base: string | null;
  readonly rate: string | null;
  readonly period: string;
  readonly reasonLabel: string | null;
}

/**
 * Apresentação de uma linha. Linha sem conclusão nunca exibe número, mesmo que a resposta trouxesse
 * um: o motivo ocupa o lugar do valor.
 */
export function lineView(line: AnalysisLine): LineView {
  const period =
    line.segment_start === line.segment_end ? formatDate(line.segment_start) : `${formatDate(line.segment_start)} a ${formatDate(line.segment_end)}`;
  if (line.status === 'no_conclusion') {
    return {
      statusLabel: 'Sem conclusão',
      state: 'warn',
      amount: null,
      base: null,
      rate: null,
      period,
      reasonLabel: labelOf(REASON_LABELS, line.reason),
    };
  }
  if (line.status === 'informational') {
    return { statusLabel: 'Regra citada, sem cálculo', state: 'neutral', amount: null, base: null, rate: null, period, reasonLabel: null };
  }
  const amount = formatExactDecimal(line.indicative_amount);
  const base = formatExactDecimal(line.base?.amount);
  return {
    statusLabel: 'Valor indicativo',
    state: 'cold',
    amount: amount === null ? null : `${line.currency ?? ''} ${amount}`.trim(),
    base: base === null ? null : `${line.base?.currency ?? ''} ${base}`.trim(),
    rate: formatRate(line.rate),
    period,
    reasonLabel: null,
  };
}

export function outcomeState(outcome: string): AccentState {
  return outcome === 'concluded' ? 'ok' : outcome === 'partial' ? 'cold' : 'warn';
}

export function analysisErrors(companyId: string, from: string, to: string): Record<string, string> {
  const errors: Record<string, string> = {};
  if (companyId === '') {
    errors['company_id'] = 'Escolha a empresa.';
  }
  if (!isCivilDate(from)) {
    errors['period_start'] = 'Informe o início do período.';
  }
  if (!isCivilDate(to)) {
    errors['period_end'] = 'Informe o fim do período.';
  } else if (isCivilDate(from) && to < from) {
    errors['period_end'] = 'O fim do período não pode ser anterior ao início.';
  }
  return errors;
}

// ---------------------------------------------------------------- filtros da lista de regras

export const RULE_FILTER_DEFAULTS = {
  q: '',
  tax_type: '',
  scope: '',
  scope_code: '',
  status: '',
  valid_on: '',
  include_replaced: '',
};

export type RuleFilters = typeof RULE_FILTER_DEFAULTS;

/** Parâmetros de `GET /tax/rules` a partir dos filtros da URL; vazio não vai, e `valid_on` inválido é descartado. */
export function ruleQuery(filters: RuleFilters): Record<string, string> {
  const query: Record<string, string> = {};
  for (const key of ['q', 'tax_type', 'scope', 'status'] as const) {
    if (filters[key].trim() !== '') {
      query[key] = filters[key].trim();
    }
  }
  if (filters.scope_code.trim() !== '') {
    query['scope_code'] = filters.scope_code.trim().toUpperCase();
  }
  if (isCivilDate(filters.valid_on)) {
    query['valid_on'] = filters.valid_on;
  }
  if (filters.include_replaced === 'true') {
    query['include_replaced'] = 'true';
  }
  return query;
}

export const TAX_TABS = ['perfil', 'regras', 'alteracoes', 'analise'] as const;
export type TaxTab = (typeof TAX_TABS)[number];

export function tabOf(raw: string | null | undefined): TaxTab {
  return (TAX_TABS as readonly string[]).includes(raw ?? '') ? (raw as TaxTab) : 'perfil';
}
