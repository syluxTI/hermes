/**
 * Tipos da API de conciliação (`/api/v1/reconciliation`), espelhando
 * `services/api/internal/reconciliation/model.go` e `engine/model.go`.
 *
 * Dinheiro, peso, contribuição e confiança são sempre `string` decimal: nunca converta para
 * `number` para fazer conta. `null` é "desconhecido", nunca zero.
 */

export const RUN_STATUSES = ['queued', 'running', 'completed', 'failed'] as const;
export type RunStatus = (typeof RUN_STATUSES)[number];

/** Os sete estados de um resultado (BUSINESS_RULES §3.2). */
export const ITEM_STATUSES = [
  'auto_reconciled',
  'reconciled_with_remarks',
  'awaiting_review',
  'divergent',
  'duplicate',
  'unmatched',
  'critical_inconsistency',
] as const;
export type ItemStatus = (typeof ITEM_STATUSES)[number];

/** `unreconciled` só aparece no resumo: registro que nenhuma execução alcançou ainda. */
export const SUMMARY_STATUSES = [...ITEM_STATUSES, 'unreconciled'] as const;

export const REVIEW_STATES = ['none', 'pending', 'approved', 'rejected'] as const;
export const MATCH_TYPES = ['exact', 'approximate', 'manual', 'none'] as const;
export const ORIGINS = ['engine', 'manual'] as const;

/** Os treze critérios, na ordem da tabela de pesos de BUSINESS_RULES §3.1. */
export const CRITERION_KEYS = [
  'transaction_id',
  'charge_id',
  'external_reference',
  'gross_amount',
  'net_amount',
  'occurred_date',
  'settlement_date',
  'counterparty_tax_id',
  'counterparty_name',
  'installment',
  'fee',
  'institution',
  'description',
] as const;

export type CriterionOutcome = 'met' | 'partial' | 'not_met' | 'not_applicable';

export interface UserRef {
  id: string;
  full_name: string;
}

export interface RunCounts {
  transactions: number;
  movements: number;
  items: number;
  auto_reconciled: number;
  reconciled_with_remarks: number;
  divergent: number;
  duplicate: number;
  unmatched: number;
  awaiting_review: number;
  critical_inconsistency: number;
  requires_review: number;
  /** Resultados vigentes que a execução não refez (decisão humana ou fora do alcance). */
  preserved: number;
  /** Resultados de execuções anteriores substituídos por esta. */
  superseded: number;
}

export interface RulesetWeight {
  key: string;
  weight: string;
}

/** Parâmetros congelados no pedido da execução. Lido defensivamente: é JSON gravado. */
export interface Ruleset {
  version?: string;
  weights?: RulesetWeight[];
  amount_tolerance_absolute?: string;
  amount_tolerance_relative?: string;
  date_window_days?: number;
  settlement_window_days?: number;
  auto_match_confidence?: string;
  review_confidence_floor?: string;
  candidate_floor?: string;
  material_difference?: string;
  max_candidates?: number;
  timezone?: string;
}

export interface Run {
  id: string;
  client_id: string;
  client_name: string;
  company_id: string | null;
  company_name: string | null;
  financial_account_id: string | null;
  account_name: string | null;
  period_start: string;
  period_end: string;
  engine_version: string;
  ruleset_version: string;
  ruleset: Ruleset | null;
  input_hash: string | null;
  result_hash: string | null;
  status: string;
  /** `null` enquanto a execução não termina: contagem desconhecida não é zero. */
  counts: RunCounts | null;
  failure_reason: string | null;
  requested_by: UserRef;
  requested_at: string;
  started_at: string | null;
  finished_at: string | null;
  duration_ms: number | null;
}

export type RecordKind = 'transaction' | 'movement';

/** Transação ou movimentação como aparece ao lado de um resultado. */
export interface RecordRef {
  kind: RecordKind;
  id: string;
  company_id: string;
  company_name: string;
  financial_account_id: string | null;
  account_name: string | null;
  institution_name: string | null;
  direction: string;
  currency: string;
  amount: string;
  net_amount: string | null;
  fee_amount: string | null;
  occurred_at: string;
  settled_at: string | null;
  description: string;
  counterparty_name: string | null;
  counterparty_tax_id: string | null;
  source_system: string;
  source_record_id: string;
  external_reference: string | null;
  document_number: string | null;
  installment_number: number | null;
  installment_total: number | null;
  transaction_kind: string | null;
  status: string | null;
  reconciliation_status: string | null;
  raw_record_id: string;
  ingestion_id: string | null;
  /** Valor do registro considerado no resultado (bruto ou líquido, conforme a base). */
  member_amount?: string | null;
}

export interface Criterion {
  key: string;
  weight: string;
  outcome: string;
  contribution: string;
  transaction_value: string | null;
  movement_value: string | null;
  note: string;
}

export interface Item {
  id: string;
  client_id: string;
  client_name: string;
  run_id: string | null;
  seq: number;
  origin: string;
  status: string;
  match_type: string;
  cardinality: string;
  reason_code: string;
  confidence: string | null;
  criteria: Criterion[] | null;
  matched_criteria: string[] | null;
  currency: string;
  transaction_amount: string | null;
  movement_amount: string | null;
  amount_basis: string | null;
  amount_difference: string | null;
  date_difference_days: number | null;
  justification: string;
  remarks: string | null;
  duplicate_of_transaction_id: string | null;
  duplicate_of_movement_id: string | null;
  review_state: string;
  reviewed_by: UserRef | null;
  reviewed_at: string | null;
  review_notes: string | null;
  active: boolean;
  ended_at: string | null;
  ended_by: UserRef | null;
  end_kind: string | null;
  end_reason: string | null;
  superseded_by_run_id: string | null;
  replaced_by_item_id: string | null;
  previous_item_id: string | null;
  created_by: UserRef | null;
  created_at: string;
  transactions: RecordRef[] | null;
  movements: RecordRef[] | null;
  candidate_count: number;
}

export interface ActiveItemRef {
  id: string;
  status: string;
  origin: string;
  review_state: string;
  two_sided: boolean;
}

export interface Candidate {
  /** `null` na pontuação ao vivo (`/records/.../candidates`): o candidato não está gravado. */
  id: string | null;
  rank: number;
  record: RecordRef;
  match_type: string;
  confidence: string;
  criteria: Criterion[] | null;
  matched_criteria: string[] | null;
  value_agrees: boolean;
  amount_basis: string | null;
  amount_difference: string | null;
  date_difference_days: number | null;
  /** `pending`, `accepted` ou `rejected`. */
  decision: string;
  decided_by: UserRef | null;
  decided_at: string | null;
  decision_notes: string | null;
  /** Resultado vigente da contraparte agora; `null` se ela está livre. */
  active_item: ActiveItemRef | null;
  /** A contraparte pode ser associada sem antes desfazer outra associação. */
  available: boolean;
  /** Uma pessoa já declarou que este par não se corresponde. */
  rejected: boolean;
}

export interface ReconciliationEvent {
  id: string;
  item_id: string;
  event_type: string;
  actor: UserRef;
  justification: string;
  details: unknown;
  created_at: string;
}

export interface ItemDetail extends Item {
  candidates: Candidate[] | null;
  events: ReconciliationEvent[] | null;
}

export interface RecordCandidates {
  record: RecordRef;
  active_item: ActiveItemRef | null;
  engine_version: string;
  ruleset_version: string;
  ruleset: Ruleset | null;
  /** A janela tinha mais contrapartes do que o limite avaliado. */
  truncated: boolean;
  candidates: Candidate[] | null;
}

export interface RecordHistory {
  record: RecordRef;
  items: ItemDetail[] | null;
}

/** Contagem por estado e moeda. Moedas nunca são somadas entre si. */
export interface StatusTotal {
  status: string;
  currency: string;
  count: number;
  amount: string;
}

export interface AccountTotal {
  financial_account_id: string;
  account_name: string;
  institution_name: string | null;
  status: string;
  currency: string;
  count: number;
  amount: string;
}

export interface Summary {
  transactions: StatusTotal[] | null;
  movements: StatusTotal[] | null;
  accounts: AccountTotal[] | null;
  review_pending: number;
}

export interface CreateRunBody {
  client_id: string;
  company_id?: string;
  financial_account_id?: string;
  period_start: string;
  period_end: string;
}

export interface DecisionBody {
  justification: string;
  candidate_id?: string;
}

export interface ManualMatchBody {
  transaction_ids: string[];
  movement_ids: string[];
  justification: string;
}
