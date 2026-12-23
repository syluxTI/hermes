import { AccentState, HxOption, formatDate, formatMoney, isCivilDate } from '../../ui';

/** Tipos e lógica pura das telas de contratos. O contrato das rotas é `services/api/internal/contracts`. */

export interface UserRef {
  id: string;
  full_name: string;
}

export interface DocumentRef {
  id: string;
  title: string;
  doc_type: string;
  current_version: number;
  purged_at: string | null;
}

export interface Amendment {
  id: string;
  contract_id: string;
  number: number;
  title: string;
  summary: string | null;
  document_id: string | null;
  document: DocumentRef | null;
  signed_at: string | null;
  effective_from: string;
  created_by: UserRef | null;
  created_at: string;
}

export interface Contract {
  id: string;
  client_id: string;
  client_name: string | null;
  company_id: string;
  company_name: string | null;
  title: string;
  counterparty_name: string;
  counterparty_tax_id: string | null;
  counterparty_kind: string;
  contract_type: string | null;
  financial_account_id: string | null;
  financial_account: { id: string; display_name: string } | null;
  document_id: string | null;
  document: DocumentRef | null;
  signed_at: string | null;
  effective_from: string;
  effective_to: string | null;
  renewal_rule: string | null;
  termination_rule: string | null;
  status: string;
  terminated_at: string | null;
  termination_reason: string | null;
  termination_document_id: string | null;
  termination_document: DocumentRef | null;
  notes: string | null;
  clause_count: number;
  pending_clause_count: number;
  stale_dependent_count: number;
  created_by: UserRef | null;
  created_at: string;
  updated_at: string;
  amendments?: Amendment[];
}

/** Uma versão de cláusula. Percentual em pontos percentuais ("2.49000000" = 2,49%); dinheiro com 6 casas. */
export interface Clause {
  id: string;
  contract_id: string;
  lineage_id: string;
  version: number;
  previous_version_id: string | null;
  change_kind: string;
  change_reason: string | null;
  amendment_id: string | null;
  amendment_number: number | null;
  clause_type: string;
  label: string;
  modality: string;
  brand: string;
  installments_min: number | null;
  installments_max: number | null;
  value_amount: string | null;
  value_currency: string | null;
  value_rate: string | null;
  value_quantity: number | null;
  unit: string;
  terms: string | null;
  valid_from: string;
  valid_to: string | null;
  extraction_id: string | null;
  document_id: string | null;
  document_title: string | null;
  page_number: number | null;
  text_excerpt: string | null;
  extraction_method: string;
  confidence: string | null;
  validation_status: string;
  validated: boolean;
  validated_by: UserRef | null;
  validated_at: string | null;
  validation_note: string | null;
  replaced_at: string | null;
  replaced_by_id: string | null;
  state: string;
  stale_dependent_count: number;
  created_by: UserRef | null;
  created_at: string;
}

export interface ClauseUsage {
  id: string;
  clause_id: string;
  contract_id: string;
  clause_label: string;
  clause_type: string;
  clause_version: number;
  entity_type: string;
  entity_id: string;
  used_for_date: string | null;
  note: string | null;
  registered_at: string;
  stale: boolean;
  stale_at: string | null;
  stale_reason: string | null;
  stale_cause_clause_id: string | null;
  resolved_at: string | null;
  resolution_note: string | null;
}

export interface Resolution {
  outcome: string;
  clause: Clause | null;
  contract: { id: string; title: string; effective_from: string; effective_to: string | null; terminated_at: string | null } | null;
  candidates: Clause[];
  reason: string;
  date: string;
}

/** Documento da biblioteca, como `GET /documents` devolve (só o que estas telas usam). */
export interface LibraryDocument {
  id: string;
  client_id: string;
  company_id: string | null;
  doc_type: string;
  title: string;
  current_version: number;
  purged_at: string | null;
}

/** Extração de documento, como `GET /documents/{id}/extractions` devolve. */
export interface Extraction {
  id: string;
  document_id: string;
  version: number;
  page_number: number | null;
  excerpt: string;
  matched_text: string;
  kind: string;
  value_amount: string | null;
  value_currency: string | null;
  value_rate: string | null;
  value_quantity: number | null;
  value_date: string | null;
  unit: string;
  extraction_method: string;
  confidence: string;
  from_ocr: boolean;
  status: string;
}

function options(labels: Readonly<Record<string, string>>): readonly HxOption[] {
  return Object.entries(labels).map(([value, label]) => ({ value, label }));
}

const COUNTERPARTY_KINDS: Readonly<Record<string, string>> = {
  bank: 'Banco',
  acquirer: 'Adquirente',
  gateway: 'Gateway de pagamento',
  supplier: 'Fornecedor',
  other: 'Outra',
};

const CONTRACT_STATUSES: Readonly<Record<string, string>> = {
  active: 'Vigente',
  suspended: 'Suspenso',
  terminated: 'Encerrado',
  expired: 'Expirado',
};

const CLAUSE_TYPES: Readonly<Record<string, string>> = {
  fee_rate: 'Taxa percentual',
  fixed_fee: 'Tarifa fixa',
  anticipation_rate: 'Taxa de antecipação',
  minimum_charge: 'Cobrança mínima',
  penalty: 'Multa',
  interest: 'Juros',
  settlement_deadline: 'Prazo de repasse',
  adjustment: 'Reajuste',
  cancellation: 'Cancelamento',
  termination: 'Encerramento',
  obligation: 'Obrigação',
  other: 'Outra',
};

const UNITS: Readonly<Record<string, string>> = {
  percent: 'Percentual (%)',
  percent_per_day: 'Percentual ao dia',
  percent_per_month: 'Percentual ao mês',
  percent_per_year: 'Percentual ao ano',
  currency: 'Valor em moeda',
  currency_per_month: 'Valor em moeda por mês',
  days: 'Dias corridos',
  business_days: 'Dias úteis',
  months: 'Meses',
  text: 'Condição em texto',
};

const VALIDATION: Readonly<Record<string, string>> = {
  pending: 'Aguardando validação',
  validated: 'Validada',
  rejected: 'Rejeitada',
};

const CLAUSE_STATES: Readonly<Record<string, string>> = {
  current: 'Em vigor',
  future: 'Vigência futura',
  ended: 'Vigência encerrada',
  replaced: 'Substituída por correção',
  rejected: 'Rejeitada',
};

const METHODS: Readonly<Record<string, string>> = {
  manual: 'Registro manual',
  parser: 'Extração por regra',
  ai_assisted: 'Extração assistida por IA',
};

const CHANGE_KINDS: Readonly<Record<string, string>> = {
  created: 'Criação',
  superseded: 'Sucessão no tempo',
  corrected: 'Correção',
};

export const COUNTERPARTY_KIND_OPTIONS = options(COUNTERPARTY_KINDS);
export const CONTRACT_STATUS_OPTIONS = options(CONTRACT_STATUSES);
/** O encerramento tem ação própria, com data e motivo. */
export const EDITABLE_STATUS_OPTIONS = CONTRACT_STATUS_OPTIONS.filter((o) => o.value !== 'terminated');
export const CLAUSE_TYPE_OPTIONS = options(CLAUSE_TYPES);
export const UNIT_OPTIONS = options(UNITS);

const label = (labels: Readonly<Record<string, string>>) => (key: string): string => labels[key] ?? key;

export const counterpartyKindLabel = label(COUNTERPARTY_KINDS);
export const contractStatusLabel = label(CONTRACT_STATUSES);
export const clauseTypeLabel = label(CLAUSE_TYPES);
export const unitLabel = label(UNITS);
export const validationLabel = label(VALIDATION);
export const clauseStateLabel = label(CLAUSE_STATES);
export const methodLabel = label(METHODS);
export const changeKindLabel = label(CHANGE_KINDS);

export function contractStatusState(status: string): AccentState {
  return status === 'active' ? 'ok' : status === 'suspended' ? 'warn' : 'neutral';
}

export function validationState(status: string): AccentState {
  return status === 'validated' ? 'ok' : status === 'rejected' ? 'hot' : 'warn';
}

export function clauseStateAccent(state: string): AccentState {
  return state === 'current' ? 'ok' : state === 'future' ? 'cold' : state === 'rejected' ? 'hot' : 'neutral';
}

export const CONTRACT_FILTER_DEFAULTS = { q: '', client_id: '', company_id: '', status: '', counterparty_kind: '' };

/** Trocar o cliente invalida a empresa escolhida. */
export function clientFilterPatch(clientId: string): { client_id: string; company_id: string } {
  return { client_id: clientId, company_id: '' };
}

/** Vigência legível: "01/01/2025 a 31/12/2025" ou "desde 01/01/2025" (sem fim definido). */
export function periodLabel(from: string, to: string | null): string {
  return to ? `${formatDate(from)} a ${formatDate(to)}` : `desde ${formatDate(from)}`;
}

export type UnitFamily = 'percent' | 'currency' | 'quantity' | 'text';

export function unitFamily(unit: string): UnitFamily | null {
  if (unit.startsWith('percent')) {
    return 'percent';
  }
  if (unit.startsWith('currency')) {
    return 'currency';
  }
  if (unit === 'days' || unit === 'business_days' || unit === 'months') {
    return 'quantity';
  }
  return unit === 'text' ? 'text' : null;
}

/**
 * Formata um percentual em pontos percentuais só com operações de texto: "2.49000000" → "2,49%".
 * Zeros à direita somem, os dígitos significativos ficam todos (nada é arredondado). `null` → travessão.
 */
export function formatRate(rate: string | null | undefined): string {
  if (rate === null || rate === undefined || !/^\d+(\.\d+)?$/.test(rate)) {
    return '—';
  }
  const [whole, fraction = ''] = rate.split('.');
  const trimmed = fraction.replace(/0+$/, '');
  return `${whole.replace(/^0+(?=\d)/, '')}${trimmed ? ',' + trimmed : ''}%`;
}

/**
 * Lê um percentual digitado ("2,49", "2.49", "2,49%") e devolve o decimal com ponto, sem passar por
 * número: vazio → `null`; inválido (mais de 4 dígitos inteiros, mais de 8 casas, sinal) → `undefined`.
 */
export function parseRateInput(text: string): string | null | undefined {
  const raw = text.trim().replace(/\s*%$/, '');
  if (raw === '') {
    return null;
  }
  const match = /^(\d{1,4})(?:[.,](\d{1,8}))?$/.exec(raw);
  if (!match) {
    return undefined;
  }
  return match[2] ? `${match[1]}.${match[2]}` : match[1];
}

/** Percentual armazenado → texto editável ("2.49000000" → "2,49"). */
export function toRateInput(rate: string | null): string {
  const text = formatRate(rate);
  return text === '—' ? '' : text.slice(0, -1);
}

function quantityLabel(quantity: number, unit: string): string {
  const one = quantity === 1;
  if (unit === 'business_days') {
    return `${quantity} ${one ? 'dia útil' : 'dias úteis'}`;
  }
  if (unit === 'months') {
    return `${quantity} ${one ? 'mês' : 'meses'}`;
  }
  return `${quantity} ${one ? 'dia' : 'dias'}`;
}

const PERIOD_SUFFIX: Readonly<Record<string, string>> = {
  percent_per_day: ' ao dia',
  percent_per_month: ' ao mês',
  percent_per_year: ' ao ano',
  currency_per_month: ' por mês',
};

type Valued = Pick<Clause, 'unit' | 'value_amount' | 'value_currency' | 'value_rate' | 'value_quantity' | 'terms'>;

/** Valor da cláusula por extenso, com unidade explícita. Valor ausente é travessão, nunca zero. */
export function clauseValueLabel(clause: Valued): string {
  const suffix = PERIOD_SUFFIX[clause.unit] ?? '';
  switch (unitFamily(clause.unit)) {
    case 'percent':
      return clause.value_rate === null ? '—' : formatRate(clause.value_rate) + suffix;
    case 'currency':
      return clause.value_amount === null
        ? '—'
        : formatMoney(clause.value_amount, { currency: clause.value_currency ?? undefined }) + suffix;
    case 'quantity':
      return clause.value_quantity === null ? '—' : quantityLabel(clause.value_quantity, clause.unit);
    case 'text':
      return clause.terms ?? '—';
    default:
      return '—';
  }
}

/** Critérios de aplicação por extenso; sem critério, a cláusula vale para qualquer operação. */
export function criteriaLabel(clause: Pick<Clause, 'modality' | 'brand' | 'installments_min' | 'installments_max'>): string {
  const parts: string[] = [];
  if (clause.modality) {
    parts.push(`modalidade ${clause.modality}`);
  }
  if (clause.brand) {
    parts.push(`bandeira ${clause.brand}`);
  }
  const { installments_min: min, installments_max: max } = clause;
  if (min !== null && max !== null) {
    parts.push(min === max ? `${min}x` : `${min}x a ${max}x`);
  } else if (min !== null) {
    parts.push(`a partir de ${min}x`);
  } else if (max !== null) {
    parts.push(`até ${max}x`);
  }
  return parts.length > 0 ? parts.join(' · ') : 'Qualquer operação';
}

export interface ClauseLineage {
  readonly lineageId: string;
  /** Versão que representa a cláusula: a em vigor hoje; senão a futura; senão a mais recente. */
  readonly head: Clause;
  /** Todas as versões recebidas, da mais nova para a mais antiga. */
  readonly versions: readonly Clause[];
  readonly staleDependents: number;
}

const HEAD_RANK: Readonly<Record<string, number>> = { current: 0, future: 1, ended: 2, rejected: 3, replaced: 4 };

/**
 * Agrupa as versões por linhagem para a linha do tempo. A ordem dos grupos segue tipo e critério
 * (a ordem em que o servidor entrega); dentro do grupo, a versão mais nova vem primeiro.
 */
export function groupTimeline(clauses: readonly Clause[]): ClauseLineage[] {
  const groups = new Map<string, Clause[]>();
  for (const clause of clauses) {
    const list = groups.get(clause.lineage_id);
    if (list) {
      list.push(clause);
    } else {
      groups.set(clause.lineage_id, [clause]);
    }
  }
  return Array.from(groups, ([lineageId, list]) => {
    const versions = [...list].sort((a, b) => b.version - a.version);
    const head = [...versions].sort(
      (a, b) => (HEAD_RANK[a.state] ?? 9) - (HEAD_RANK[b.state] ?? 9) || b.version - a.version,
    )[0];
    return {
      lineageId,
      head,
      versions,
      staleDependents: versions.reduce((total, v) => total + v.stale_dependent_count, 0),
    };
  });
}

export interface DiffRow {
  readonly field: string;
  readonly before: string;
  readonly after: string;
  readonly changed: boolean;
}

function sourceLabel(clause: Clause): string {
  if (!clause.document_id) {
    return '—';
  }
  const page = clause.page_number !== null ? `, página ${clause.page_number}` : '';
  return `${clause.document_title ?? 'Documento'}${page}`;
}

/** Comparação campo a campo entre duas versões da mesma cláusula (`before` é a mais antiga). */
export function diffVersions(before: Clause, after: Clause): DiffRow[] {
  const row = (field: string, read: (c: Clause) => string): DiffRow => {
    const a = read(before);
    const b = read(after);
    return { field, before: a, after: b, changed: a !== b };
  };
  return [
    row('Rótulo', (c) => c.label),
    row('Valor', clauseValueLabel),
    row('Unidade', (c) => unitLabel(c.unit)),
    row('Aplica-se a', criteriaLabel),
    row('Vigência', (c) => periodLabel(c.valid_from, c.valid_to)),
    row('Aditivo', (c) => (c.amendment_number !== null ? `Aditivo nº ${c.amendment_number}` : '—')),
    row('Fonte', sourceLabel),
    row('Trecho', (c) => c.text_excerpt ?? '—'),
    row('Método', (c) => methodLabel(c.extraction_method)),
    row('Validação', (c) => validationLabel(c.validation_status)),
  ];
}

export interface ContractDraft {
  companyId: string;
  title: string;
  counterpartyName: string;
  counterpartyTaxId: string;
  counterpartyKind: string;
  contractType: string;
  financialAccountId: string;
  documentId: string;
  signedAt: string;
  effectiveFrom: string;
  effectiveTo: string;
  renewalRule: string;
  terminationRule: string;
  notes: string;
  status: string;
}

export const EMPTY_CONTRACT_DRAFT: ContractDraft = {
  companyId: '',
  title: '',
  counterpartyName: '',
  counterpartyTaxId: '',
  counterpartyKind: '',
  contractType: '',
  financialAccountId: '',
  documentId: '',
  signedAt: '',
  effectiveFrom: '',
  effectiveTo: '',
  renewalRule: '',
  terminationRule: '',
  notes: '',
  status: 'active',
};

export function contractDraftOf(contract: Contract): ContractDraft {
  return {
    companyId: contract.company_id,
    title: contract.title,
    counterpartyName: contract.counterparty_name,
    counterpartyTaxId: contract.counterparty_tax_id ?? '',
    counterpartyKind: contract.counterparty_kind,
    contractType: contract.contract_type ?? '',
    financialAccountId: contract.financial_account_id ?? '',
    documentId: contract.document_id ?? '',
    signedAt: contract.signed_at ?? '',
    effectiveFrom: contract.effective_from,
    effectiveTo: contract.effective_to ?? '',
    renewalRule: contract.renewal_rule ?? '',
    terminationRule: contract.termination_rule ?? '',
    notes: contract.notes ?? '',
    status: contract.status,
  };
}

function badDate(value: string): boolean {
  return value !== '' && !isCivilDate(value);
}

export function contractDraftErrors(draft: ContractDraft, creating: boolean): Record<string, string> {
  const errors: Record<string, string> = {};
  if (creating && draft.companyId === '') {
    errors['company_id'] = 'Escolha a empresa.';
  }
  if (draft.title.trim() === '') {
    errors['title'] = 'Informe o título do contrato.';
  }
  if (draft.counterpartyName.trim() === '') {
    errors['counterparty_name'] = 'Informe a contraparte.';
  }
  if (draft.counterpartyKind === '') {
    errors['counterparty_kind'] = 'Escolha o tipo de contraparte.';
  }
  if (draft.effectiveFrom === '') {
    errors['effective_from'] = 'Informe o início da vigência.';
  } else if (badDate(draft.effectiveFrom)) {
    errors['effective_from'] = 'Data inválida.';
  }
  if (badDate(draft.effectiveTo)) {
    errors['effective_to'] = 'Data inválida.';
  } else if (draft.effectiveTo !== '' && draft.effectiveFrom !== '' && draft.effectiveTo < draft.effectiveFrom) {
    errors['effective_to'] = 'O fim da vigência não pode ser anterior ao início.';
  }
  if (badDate(draft.signedAt)) {
    errors['signed_at'] = 'Data inválida.';
  }
  return errors;
}

const orNull = (value: string): string | null => (value.trim() === '' ? null : value.trim());

function contractFields(draft: ContractDraft): Record<string, unknown> {
  return {
    title: draft.title.trim(),
    counterparty_name: draft.counterpartyName.trim(),
    counterparty_tax_id: orNull(draft.counterpartyTaxId),
    counterparty_kind: draft.counterpartyKind,
    contract_type: orNull(draft.contractType),
    financial_account_id: orNull(draft.financialAccountId),
    document_id: orNull(draft.documentId),
    signed_at: orNull(draft.signedAt),
    effective_from: draft.effectiveFrom,
    effective_to: orNull(draft.effectiveTo),
    renewal_rule: orNull(draft.renewalRule),
    termination_rule: orNull(draft.terminationRule),
    notes: orNull(draft.notes),
  };
}

export function contractCreateBody(draft: ContractDraft): Record<string, unknown> {
  return { company_id: draft.companyId, ...contractFields(draft) };
}

/** PATCH só com o que mudou; contrato encerrado não reenvia vigência nem situação. */
export function contractPatchBody(original: Contract, draft: ContractDraft): Record<string, unknown> {
  const before: Record<string, unknown> = { ...contractFields(contractDraftOf(original)), status: original.status };
  const after: Record<string, unknown> = { ...contractFields(draft), status: draft.status };
  const body: Record<string, unknown> = {};
  for (const key of Object.keys(after)) {
    if (after[key] !== before[key]) {
      body[key] = after[key];
    }
  }
  return body;
}

export type ClauseFormMode = 'create' | 'supersede' | 'correct';

export interface ClauseDraft {
  clauseType: string;
  label: string;
  modality: string;
  brand: string;
  installmentsMin: string;
  installmentsMax: string;
  unit: string;
  /** Texto digitado do percentual ("2,49"). */
  rate: string;
  /** Valor monetário já normalizado pelo `HxMoneyInput` ("12.500000") ou `null`. */
  amount: string | null;
  currency: string;
  quantity: string;
  terms: string;
  validFrom: string;
  validTo: string;
  amendmentId: string;
  extractionId: string;
  documentId: string;
  pageNumber: string;
  textExcerpt: string;
  changeReason: string;
}

export const EMPTY_CLAUSE_DRAFT: ClauseDraft = {
  clauseType: '',
  label: '',
  modality: '',
  brand: '',
  installmentsMin: '',
  installmentsMax: '',
  unit: '',
  rate: '',
  amount: null,
  currency: 'BRL',
  quantity: '',
  terms: '',
  validFrom: '',
  validTo: '',
  amendmentId: '',
  extractionId: '',
  documentId: '',
  pageNumber: '',
  textExcerpt: '',
  changeReason: '',
};

/** Rascunho de nova versão: parte do conteúdo da versão atual; motivo e aditivo começam vazios. */
export function clauseDraftOf(clause: Clause, mode: ClauseFormMode): ClauseDraft {
  return {
    ...EMPTY_CLAUSE_DRAFT,
    clauseType: clause.clause_type,
    label: clause.label,
    modality: clause.modality,
    brand: clause.brand,
    installmentsMin: clause.installments_min?.toString() ?? '',
    installmentsMax: clause.installments_max?.toString() ?? '',
    unit: clause.unit,
    rate: toRateInput(clause.value_rate),
    amount: clause.value_amount,
    currency: clause.value_currency ?? 'BRL',
    quantity: clause.value_quantity?.toString() ?? '',
    terms: clause.terms ?? '',
    // Na sucessão a data é a decisão principal: não é herdada.
    validFrom: mode === 'supersede' ? '' : clause.valid_from,
    validTo: mode === 'supersede' ? '' : (clause.valid_to ?? ''),
    extractionId: clause.extraction_id ?? '',
    documentId: clause.document_id ?? '',
    pageNumber: clause.page_number?.toString() ?? '',
    textExcerpt: clause.text_excerpt ?? '',
  };
}

const EXTRACTION_TYPE: Readonly<Record<string, string>> = {
  percentage: 'fee_rate',
  monetary_value: 'fixed_fee',
  penalty: 'penalty',
  interest: 'interest',
  deadline: 'settlement_deadline',
  adjustment: 'adjustment',
  cancellation: 'cancellation',
  termination: 'termination',
  obligation: 'obligation',
};

const CLAUSE_UNITS = new Set(Object.keys(UNITS));

/**
 * Pré-preenche a cláusula a partir de uma extração confirmada. Tipo e unidade são sugestões que a
 * pessoa confere; unidade que a cláusula não comporta (anos, data) fica em branco, para decisão humana.
 * Página e trecho não são copiados para o rascunho: o servidor os lê da própria extração.
 */
export function draftFromExtraction(extraction: Extraction, base: ClauseDraft = EMPTY_CLAUSE_DRAFT): ClauseDraft {
  const unit = CLAUSE_UNITS.has(extraction.unit) ? extraction.unit : '';
  return {
    ...base,
    clauseType: base.clauseType || (EXTRACTION_TYPE[extraction.kind] ?? ''),
    unit,
    rate: unitFamily(unit) === 'percent' ? toRateInput(extraction.value_rate) : '',
    amount: unitFamily(unit) === 'currency' ? extraction.value_amount : null,
    currency: extraction.value_currency ?? base.currency,
    quantity: unitFamily(unit) === 'quantity' && extraction.value_quantity !== null ? String(extraction.value_quantity) : '',
    terms: unit === 'text' ? extraction.excerpt : '',
    extractionId: extraction.id,
    documentId: extraction.document_id,
    pageNumber: '',
    textExcerpt: '',
  };
}

function wholeNumber(text: string, min: number): number | null | undefined {
  const raw = text.trim();
  if (raw === '') {
    return null;
  }
  if (!/^\d{1,6}$/.test(raw)) {
    return undefined;
  }
  const n = Number.parseInt(raw, 10);
  return n >= min ? n : undefined;
}

/** Validação de tela da cláusula: a unidade determina qual valor é exigido. */
export function clauseDraftErrors(draft: ClauseDraft, mode: ClauseFormMode, current?: Clause | null): Record<string, string> {
  const errors: Record<string, string> = {};
  if (mode === 'create' && draft.clauseType === '') {
    errors['clause_type'] = 'Escolha o tipo de cláusula.';
  }
  if (draft.label.trim() === '') {
    errors['label'] = 'Informe o rótulo da cláusula.';
  }
  const min = wholeNumber(draft.installmentsMin, 1);
  const max = wholeNumber(draft.installmentsMax, 1);
  if (min === undefined) {
    errors['installments_min'] = 'Informe um número inteiro a partir de 1.';
  }
  if (max === undefined) {
    errors['installments_max'] = 'Informe um número inteiro a partir de 1.';
  } else if (typeof min === 'number' && typeof max === 'number' && max < min) {
    errors['installments_max'] = 'O máximo de parcelas não pode ser menor que o mínimo.';
  }

  switch (unitFamily(draft.unit)) {
    case 'percent': {
      const rate = parseRateInput(draft.rate);
      if (rate === null) {
        errors['value_rate'] = 'Informe o percentual.';
      } else if (rate === undefined) {
        errors['value_rate'] = 'Percentual inválido: use até 4 dígitos inteiros e 8 casas, sem sinal.';
      }
      break;
    }
    case 'currency':
      if (draft.amount === null) {
        errors['value_amount'] = 'Informe o valor.';
      }
      if (!/^[A-Za-z]{3}$/.test(draft.currency.trim())) {
        errors['value_currency'] = 'Informe a moeda (código ISO de três letras).';
      }
      break;
    case 'quantity': {
      const quantity = wholeNumber(draft.quantity, 0);
      if (quantity === null) {
        errors['value_quantity'] = 'Informe a quantidade.';
      } else if (quantity === undefined) {
        errors['value_quantity'] = 'Informe um número inteiro.';
      }
      break;
    }
    case 'text':
      if (draft.terms.trim() === '') {
        errors['terms'] = 'Descreva a condição.';
      }
      break;
    default:
      errors['unit'] = 'Escolha a unidade.';
  }

  if (draft.validFrom === '') {
    errors['valid_from'] =
      mode === 'supersede' ? 'Informe a data em que a nova versão passa a valer.' : 'Informe o início da vigência.';
  } else if (badDate(draft.validFrom)) {
    errors['valid_from'] = 'Data inválida.';
  } else if (mode === 'supersede' && current && draft.validFrom <= current.valid_from) {
    errors['valid_from'] = `A nova versão deve começar depois de ${formatDate(current.valid_from)}, início da versão atual.`;
  }
  if (badDate(draft.validTo)) {
    errors['valid_to'] = 'Data inválida.';
  } else if (draft.validTo !== '' && draft.validFrom !== '' && draft.validTo < draft.validFrom) {
    errors['valid_to'] = 'O fim da vigência não pode ser anterior ao início.';
  }
  const page = wholeNumber(draft.pageNumber, 1);
  if (page === undefined) {
    errors['page_number'] = 'Informe o número da página.';
  }
  if (mode !== 'create' && draft.changeReason.trim() === '') {
    errors['change_reason'] = 'Registre o motivo da nova versão.';
  }
  return errors;
}

/**
 * Corpo de `POST /contracts/{id}/clauses` e de `POST /clauses/{id}/versions`. Envia só os valores que
 * a unidade comporta (os demais vão `null`), sempre como string decimal. Com extração, a fonte é a
 * extração; sem ela, documento, página e trecho informados à mão.
 */
export function clauseBody(draft: ClauseDraft, mode: ClauseFormMode): Record<string, unknown> {
  const family = unitFamily(draft.unit);
  const body: Record<string, unknown> = {
    label: draft.label.trim(),
    modality: draft.modality.trim(),
    brand: draft.brand.trim(),
    installments_min: wholeNumber(draft.installmentsMin, 1) ?? null,
    installments_max: wholeNumber(draft.installmentsMax, 1) ?? null,
    unit: draft.unit,
    value_rate: family === 'percent' ? (parseRateInput(draft.rate) ?? null) : null,
    value_amount: family === 'currency' ? draft.amount : null,
    value_currency: family === 'currency' ? draft.currency.trim().toUpperCase() : null,
    value_quantity: family === 'quantity' ? (wholeNumber(draft.quantity, 0) ?? null) : null,
    terms: orNull(draft.terms),
    valid_from: draft.validFrom,
    valid_to: orNull(draft.validTo),
    amendment_id: orNull(draft.amendmentId),
  };
  if (draft.extractionId !== '') {
    body['extraction_id'] = draft.extractionId;
  } else {
    body['extraction_id'] = null;
    body['document_id'] = orNull(draft.documentId);
    body['page_number'] = wholeNumber(draft.pageNumber, 1) ?? null;
    body['text_excerpt'] = orNull(draft.textExcerpt);
  }
  if (mode === 'create') {
    body['clause_type'] = draft.clauseType;
  } else {
    body['mode'] = mode;
    body['change_reason'] = draft.changeReason.trim();
  }
  return body;
}

/** Resumo de uma extração para o seletor: valor lido, página e início do trecho. */
export function extractionLabel(extraction: Extraction): string {
  const value = clauseValueLabel({
    unit: CLAUSE_UNITS.has(extraction.unit) ? extraction.unit : 'text',
    value_amount: extraction.value_amount,
    value_currency: extraction.value_currency,
    value_rate: extraction.value_rate,
    value_quantity: extraction.value_quantity,
    terms: extraction.matched_text,
  });
  const page = extraction.page_number !== null ? `p. ${extraction.page_number}` : 'sem página';
  const excerpt = Array.from(extraction.excerpt);
  return `${value} · ${page} · ${excerpt.length > 70 ? excerpt.slice(0, 70).join('') + '…' : extraction.excerpt}`;
}

export interface ClauseAtQuery {
  type: string;
  date: string;
  modality: string;
  brand: string;
  installments: string;
  onlyValidated: boolean;
}

export function clauseAtErrors(query: ClauseAtQuery): Record<string, string> {
  const errors: Record<string, string> = {};
  if (query.type === '') {
    errors['type'] = 'Escolha o tipo de cláusula.';
  }
  if (query.date === '') {
    errors['date'] = 'Informe a data do fato.';
  } else if (!isCivilDate(query.date)) {
    errors['date'] = 'Data inválida.';
  }
  if (wholeNumber(query.installments, 1) === undefined) {
    errors['installments'] = 'Informe um número inteiro a partir de 1.';
  }
  return errors;
}

export function clauseAtParams(query: ClauseAtQuery): Record<string, string> {
  const params: Record<string, string> = { type: query.type, date: query.date };
  if (query.modality.trim() !== '') {
    params['modality'] = query.modality.trim();
  }
  if (query.brand.trim() !== '') {
    params['brand'] = query.brand.trim();
  }
  if (query.installments.trim() !== '') {
    params['installments'] = query.installments.trim();
  }
  if (query.onlyValidated) {
    params['only_validated'] = 'true';
  }
  return params;
}

const OUTCOME_TITLES: Readonly<Record<string, string>> = {
  found: 'Cláusula vigente na data',
  no_contract: 'Sem contrato',
  contract_not_in_force: 'Contrato fora de vigência na data',
  no_clause: 'Nenhuma cláusula vigente na data',
  ambiguous: 'Mais de uma cláusula aplicável',
  clause_not_validated: 'Cláusula vigente sem validação humana',
};

export function outcomeTitle(outcome: string): string {
  return OUTCOME_TITLES[outcome] ?? outcome;
}

export function outcomeState(outcome: string): AccentState {
  return outcome === 'found' ? 'ok' : outcome === 'ambiguous' || outcome === 'clause_not_validated' ? 'warn' : 'neutral';
}

const ENTITY_TYPES: Readonly<Record<string, string>> = {
  audit_finding: 'Achado de auditoria',
  payment_fee: 'Taxa cobrada',
  leakage_finding: 'Achado de vazamento',
};

/** Tipo de entidade dependente; tipo que a tela não conhece é exibido como veio. */
export function entityTypeLabel(entityType: string): string {
  return ENTITY_TYPES[entityType] ?? entityType;
}
