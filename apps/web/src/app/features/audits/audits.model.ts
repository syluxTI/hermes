/**
 * Formas JSON da Fase 7 (auditoria por evidências e contestações). A fonte de verdade são os structs
 * Go de `services/api/internal/audits` e `services/api/internal/disputes`.
 *
 * Dinheiro, taxas e confiança são `string` decimal. `null` é "desconhecido" e nunca vira zero.
 */

export interface UserRef {
  id: string;
  full_name: string;
}

/** Trava de estado: a ação cabe agora? Se não, por quê. Permissão é conferida à parte. */
export interface Lock {
  allowed: boolean;
  reasons: string[] | null;
}

/* ---------------------------------------------------------------- auditoria */

export const AUDIT_STATUSES = ['draft', 'queued', 'running', 'in_review', 'validated', 'approved', 'rejected', 'closed', 'failed'] as const;
export const AUDIT_CATEGORIES = ['all', 'acquiring_fees', 'anticipation', 'bank_tariffs', 'interest_penalties', 'other_charges'] as const;
export const FINDING_STATUSES = ['pending_review', 'no_review_needed', 'reviewed', 'approved', 'rejected'] as const;

/** As nove classificações, na ordem de exibição do motor (`engine.Classifications`). */
export const CLASSIFICATIONS = [
  'regular',
  'divergence_identified',
  'possibly_undue',
  'duplicated',
  'above_contracted_rate',
  'no_documentary_basis_found',
  'possible_tax_inconsistency',
  'requires_specialist_review',
  'irregular_confirmed',
] as const;

export const FEE_TYPES = ['mdr', 'anticipation', 'installment', 'bank_tariff', 'gateway', 'processing', 'interest', 'penalty', 'other'] as const;
export const EXPECTED_SOURCES = ['contract_clause', 'contract_amendment', 'fee_table', 'provider_doc', 'legal_rule', 'none'] as const;
export const EVIDENCE_TYPES = [
  'contract_clause',
  'fee_table',
  'statement_line',
  'invoice',
  'receipt',
  'provider_doc',
  'legal_rule',
  'calculation',
  'external_file',
  'raw_record',
  'reconciliation_result',
  'market_reference',
] as const;
export const CLASSIFICATION_BASES = ['contract_clause', 'fee_table', 'provider_doc', 'legal_rule', 'document', 'market_comparison'] as const;

/** Valores de uma auditoria em UMA moeda. Moedas nunca são somadas. */
export interface CurrencyTotals {
  currency: string;
  finding_count: number;
  analyzed_amount: string;
  compared_count: number;
  compared_charged_amount: string | null;
  expected_amount: string | null;
  difference_amount: string | null;
  financial_impact: string | null;
}

export interface Count {
  key: string;
  count: number;
}

export interface Audit {
  id: string;
  client_id: string;
  client_name: string;
  company_id: string | null;
  company_name: string | null;
  code: string;
  title: string;
  category: string;
  period_start: string;
  period_end: string;
  status: string;
  priority: string;
  owner: UserRef | null;
  due_date: string | null;
  engine_version: string;
  ruleset_version: string;
  ruleset: unknown;
  input_hash: string | null;
  result_hash: string | null;
  run_count: number;
  last_run: unknown;
  failure_reason: string | null;
  queued_at: string | null;
  started_at: string | null;
  finished_at: string | null;
  approved_by: UserRef | null;
  approved_at: string | null;
  approval_note: string | null;
  rejected_by: UserRef | null;
  rejected_at: string | null;
  rejection_reason: string | null;
  closed_at: string | null;
  created_by: UserRef;
  created_at: string;
  updated_at: string;
  totals: CurrencyTotals[] | null;
  by_classification: Count[] | null;
  by_status: Count[] | null;
  pending_review_count: number;
}

export interface CreateAuditBody {
  client_id: string;
  company_id?: string;
  title?: string;
  category?: string;
  period_start: string;
  period_end: string;
  run?: boolean;
}

/* ------------------------------------------------------------------- achado */

export interface DocumentRef {
  id: string;
  title: string;
  doc_type: string;
  current_version: number;
}

export interface Finding {
  id: string;
  client_id: string;
  client_name: string;
  audit_id: string;
  audit_code: string;
  audit_status: string;
  company_id: string;
  company_name: string;

  fact_kind: string;
  transaction_id: string;
  payment_fee_id: string | null;
  raw_record_id: string;
  financial_account_id: string | null;
  financial_account_name: string | null;
  fee_type: string;
  provider_key: string | null;
  occurred_on: string;
  base_amount: string | null;
  charged_rate: string | null;
  expected_rate: string | null;

  // Os doze campos da Seção 10 (BR-045).
  expected_value: string | null;
  charged_value: string;
  difference_value: string | null;
  currency: string;
  origin: string;
  rule_key: string;
  rule_version: string;
  reference_document: DocumentRef | null;
  data_source: string;
  confidence: string;
  financial_impact: string | null;
  rationale: string;
  limitations: string;
  requires_validation: boolean;

  expected_source: string;
  expected_source_validated: boolean;
  source_conflict: boolean;
  contract_id: string | null;
  contract_clause_id: string | null;
  charged_after_contract_end: boolean;

  engine_classification: string;
  classification: string;
  classification_origin: string;
  status: string;
  reviewed_by: UserRef | null;
  reviewed_at: string | null;
  review_rationale: string | null;
  approved_by: UserRef | null;
  approved_at: string | null;
  approval_note: string | null;
  recovered_amount: string;
  needs_reevaluation: boolean;
  reevaluation_reason: string | null;
  active: boolean;
  ended_at: string | null;
  end_kind: string | null;
  end_reason: string | null;
  evidence_count: number;
  documentary_evidence_count: number;
  dispute_id: string | null;
  dispute_code: string | null;
  created_at: string;
  updated_at: string;
}

export interface Locks {
  classify: Lock;
  confirm_irregular: Lock;
  approve: Lock;
  reject: Lock;
  reopen: Lock;
  add_evidence: Lock;
}

export interface Evidence {
  id: string;
  audit_finding_id: string;
  evidence_type: string;
  origin: string;
  documentary: boolean;
  document: DocumentRef | null;
  document_version: number | null;
  page_number: number | null;
  excerpt: string | null;
  location: unknown;
  contract_clause_id: string | null;
  contract_id: string | null;
  clause_label: string | null;
  clause_version: number | null;
  tax_rule_id: string | null;
  tax_rule_title: string | null;
  transaction_id: string | null;
  movement_id: string | null;
  raw_record_id: string | null;
  reconciliation_item_id: string | null;
  note: string | null;
  hash: string;
  added_by: UserRef | null;
  added_at: string;
  revoked_at: string | null;
  revoked_by: UserRef | null;
  revoke_reason: string | null;
}

export interface HistoryEvent {
  id: string;
  event_type: string;
  from_classification: string | null;
  to_classification: string | null;
  from_status: string | null;
  to_status: string | null;
  rationale: string | null;
  details: unknown;
  actor: UserRef | null;
  actor_type: string;
  created_at: string;
}

/** Uso de cláusula que ficou desatualizado (`contracts.ClauseUsage`). */
export interface ClauseUsage {
  id: string;
  clause_id: string;
  contract_id: string;
  clause_label: string;
  clause_type: string;
  clause_version: number;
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

export interface CalculationStep {
  key: string;
  label: string;
  formula?: string;
  value: string | null;
  unit?: string;
  note?: string;
}

export interface CalculationClause {
  id: string;
  contract_id: string;
  contract_title: string;
  clause_type: string;
  label: string;
  version: number;
  unit: string;
  rate: string | null;
  amount: string | null;
  currency: string;
  valid_from: string;
  valid_to: string | null;
  validated: boolean;
  source: string;
  amendment_number: number | null;
  document_id: string | null;
  document_title: string | null;
  page_number: number | null;
  text_excerpt: string | null;
  extraction_method: string;
  confidence: string | null;
}

export interface CalculationConflict {
  prevailing_source: string;
  overridden_source: string;
  prevailing_value: string | null;
  overridden_value: string | null;
  description: string;
}

/** O cálculo explicado do achado (`calculationJSON` em `audits/execute.go`). */
export interface Calculation {
  engine_version?: string;
  ruleset_version?: string;
  rule_key?: string;
  fact_date?: string;
  tolerance?: string;
  steps?: CalculationStep[] | null;
  clauses?: CalculationClause[] | null;
  conflicts?: CalculationConflict[] | null;
  clause_outcome?: string;
}

export interface FindingDetailData extends Finding {
  calculation: Calculation | null;
  evidences: Evidence[] | null;
  history: HistoryEvent[] | null;
  stale_clause_uses: ClauseUsage[] | null;
  locks: Locks;
}

export interface ClassifyBody {
  classification: string;
  rationale: string;
  basis?: string;
}

export interface EvidenceBody {
  evidence_type: string;
  document_id?: string;
  document_version?: number;
  page_number?: number;
  excerpt?: string;
  contract_clause_id?: string;
  tax_rule_id?: string;
  transaction_id?: string;
  movement_id?: string;
  raw_record_id?: string;
  reconciliation_item_id?: string;
  note?: string;
}

/* -------------------------------------------------------------- contestação */

export const DISPUTE_STATUSES = [
  'draft',
  'internal_review',
  'awaiting_authorization',
  'authorized',
  'submitted',
  'in_progress',
  'partially_recovered',
  'recovered',
  'rejected',
  'closed',
] as const;

/** Classificações de achado que sustentam uma contestação (`DisputableClassifications`). */
export const DISPUTABLE_CLASSIFICATIONS: readonly string[] = ['possibly_undue', 'above_contracted_rate', 'duplicated', 'irregular_confirmed'];

export interface Dispute {
  id: string;
  client_id: string;
  client_name: string;
  audit_id: string;
  audit_code: string;
  company_id: string | null;
  company_name: string | null;
  code: string;
  counterparty: string;
  grounds: string;
  claimed_amount: string;
  currency: string;
  status: string;
  deadline: string | null;
  owner: UserRef | null;
  created_by: UserRef;
  prepared_by: UserRef | null;
  prepared_at: string | null;
  authorized_by: UserRef | null;
  authorized_at: string | null;
  authorization_note: string | null;
  dossier_hash: string | null;
  submitted_at: string | null;
  submitted_by: UserRef | null;
  sent_on: string | null;
  channel: string | null;
  channel_detail: string | null;
  protocol: string | null;
  recovered_amount: string;
  recovered_at: string | null;
  closed_at: string | null;
  closed_by: UserRef | null;
  close_outcome: string | null;
  close_reason: string | null;
  finding_count: number;
  created_at: string;
  updated_at: string;
}

export interface DisputeFinding {
  id: string;
  audit_finding_id: string;
  claimed_amount: string;
  recovered_amount: string;
  active: boolean;
  classification: string;
  finding_status: string;
  fee_type: string;
  occurred_on: string;
  charged_value: string;
  expected_value: string | null;
  currency: string;
  rationale: string;
  evidence_count: number;
  added_at: string;
}

export interface DisputeEvent {
  id: string;
  event_type: string;
  payload: unknown;
  actor: UserRef | null;
  occurred_at: string;
}

export interface Allocation {
  audit_finding_id: string;
  amount: string;
}

export interface Recovery {
  id: string;
  amount: string;
  currency: string;
  received_on: string;
  credit_transaction_id: string | null;
  credit_movement_id: string | null;
  evidence_document_id: string | null;
  allocations: Allocation[] | null;
  note: string | null;
  recorded_by: UserRef;
  recorded_at: string;
  reversed_at: string | null;
  reversed_by: UserRef | null;
  reversal_reason: string | null;
}

export interface DisputeActions {
  edit: Lock;
  send_to_review: Lock;
  request_authorization: Lock;
  authorize: Lock;
  refuse_authorization: Lock;
  submit: Lock;
  record_response: Lock;
  record_recovery: Lock;
  close: Lock;
}

export interface DisputeDetailData extends Dispute {
  findings: DisputeFinding[] | null;
  events: DisputeEvent[] | null;
  recoveries: Recovery[] | null;
  dossier: unknown;
  dossier_intact: boolean | null;
  actions: DisputeActions;
  /** Aviso do servidor de que nada é enviado pelo sistema. */
  automation: string;
}

export interface CreateDisputeBody {
  audit_id: string;
  finding_ids: string[];
  counterparty: string;
  grounds?: string;
  deadline?: string;
}

export interface UpdateDisputeBody {
  counterparty?: string;
  grounds?: string;
  deadline?: string;
  clear_deadline?: boolean;
}

/** Registro de um envio feito por uma pessoa, fora do sistema. Não existe campo que dispare envio. */
export interface SubmitBody {
  channel_detail: string;
  sent_on: string;
  protocol?: string;
  note?: string;
}

export interface DisputeEventBody {
  event_type: 'response_recorded' | 'note';
  description: string;
  outcome?: string;
  document_id?: string;
  occurred_on?: string;
}

export interface RecoveryBody {
  amount: string;
  received_on: string;
  credit_transaction_id?: string;
  credit_movement_id?: string;
  evidence_document_id?: string;
  allocations?: Allocation[];
  note?: string;
}

export interface CloseDisputeBody {
  outcome?: string;
  reason: string;
}
