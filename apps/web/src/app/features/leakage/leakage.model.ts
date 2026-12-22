/**
 * Formas JSON do vazamento de receita (`/leakage/*`), espelhando
 * `services/api/internal/leakage/model.go`. Dinheiro é `string` decimal; `null` é desconhecido
 * ("não quantificado"), nunca zero.
 */

/** Os sete estágios (BR-061), na ordem de apresentação. Cada achado ocupa exatamente um. */
export const STAGES = ['identified', 'estimated', 'under_analysis', 'validated', 'disputed', 'recovered', 'dismissed'] as const;
export type Stage = (typeof STAGES)[number];

/** As treze chaves de detector, na ordem de prioridade do backend (`leakage.Detectors`). */
export const DETECTOR_KEYS = [
  'charge_after_termination',
  'excess_fee',
  'duplicate_charge',
  'partial_receipt',
  'settlement_divergence',
  'sale_without_receipt',
  'missing_refund',
  'withheld_amount',
  'inconsistent_advance',
  'recurring_tariff',
  'unidentified_payment',
  'unregistered_revenue',
  'unclassified_expense',
] as const;

/** Tipos de descarte aceitos por decisão humana (`condition_cleared` é só do motor). */
export const HUMAN_DISMISS_KINDS = ['false_positive', 'unrecoverable', 'not_a_loss'] as const;

export interface UserRef {
  id: string;
  full_name: string;
}

/** O que um detector fez em uma execução. Indisponível vem com o motivo — nunca com zero. */
export interface DetectorRun {
  key: string;
  version: string;
  available: boolean;
  reason?: string;
  candidates: number;
  created: number;
  updated: number;
  unchanged: number;
  merged: number;
  cleared: number;
}

export interface Run {
  id: string;
  client_id: string;
  client_name: string;
  company_id: string | null;
  company_name: string | null;
  period_start: string;
  period_end: string;
  engine_version: string;
  ruleset: unknown;
  status: string;
  /** `null` enquanto a execução não terminou. */
  detectors: DetectorRun[] | null;
  created_count: number | null;
  updated_count: number | null;
  unchanged_count: number | null;
  merged_count: number | null;
  cleared_count: number | null;
  result_hash: string | null;
  failure_reason: string | null;
  requested_by: UserRef;
  requested_at: string;
  started_at: string | null;
  finished_at: string | null;
}

export interface Finding {
  id: string;
  client_id: string;
  client_name: string;
  company_id: string;
  company_name: string;
  detector_key: string;
  detector_version: string;
  transaction_ids: string[] | null;
  movement_ids: string[] | null;
  occurred_on: string;
  stage: string;
  /** `null`: perda não quantificável com os dados disponíveis. Nunca zero. */
  amount: string | null;
  currency: string;
  amount_is_estimate: boolean;
  estimation_method: string | null;
  confidence: string;
  rationale: string;
  is_recurring: boolean;
  audit_finding_id: string | null;
  audit_id: string | null;
  /** A condição deixou de existir nos dados, mas o achado já tinha decisão humana. */
  condition_cleared: boolean;
  dismiss_kind: string | null;
  recovered_amount: string | null;
  recovery_transaction_id: string | null;
  recovery_movement_id: string | null;
  recovery_document_id: string | null;
  recovery_dispute_id: string | null;
  correlated_detectors: string[] | null;
  stage_changed_at: string;
  stage_changed_by: UserRef | null;
  detected_at: string;
  updated_at: string;
}

export interface Signal {
  id: string;
  detector_key: string;
  detector_version: string;
  is_primary: boolean;
  amount: string | null;
  currency: string;
  rationale: string;
  details: unknown;
  active: boolean;
  detected_at: string;
}

export interface LeakageEvent {
  id: string;
  event_type: string;
  from_stage: string | null;
  to_stage: string | null;
  justification: string | null;
  details: unknown;
  actor: UserRef | null;
  actor_type: string;
  created_at: string;
}

/** Estágio de destino permitido a partir do atual e o que ele exige. */
export interface Transition {
  target_stage: string;
  label: string;
  requires: string[] | null;
}

export interface FindingDetail extends Finding {
  signals: Signal[] | null;
  events: LeakageEvent[] | null;
  transitions: Transition[] | null;
}

/** Total de um estágio em uma moeda e uma natureza. É a menor unidade somável: nada acima disso se soma. */
export interface StageValue {
  currency: string;
  estimated: boolean;
  /** `null`: nenhum achado do grupo tem valor quantificado. */
  amount: string | null;
  count: number;
  unknown_amount_count: number;
  /** O que foi somado: `amount` ou `recovered_amount` (só no estágio recuperado). */
  amount_basis: string;
}

export interface StageSummary {
  stage: string;
  label: string;
  count: number;
  values: StageValue[] | null;
}

export interface Availability {
  status: string;
  reason: string | null;
}

export interface DetectorSummary {
  key: string;
  label: string;
  description: string;
  method: string;
  limitations: string;
  version: string;
  requires: string;
  availability: Availability;
  stages: StageSummary[] | null;
}

export interface SummaryMeta {
  filters: Record<string, unknown> | null;
  generated_at: string;
  last_run_at: string | null;
  notice: string;
}

export interface Summary {
  stages: StageSummary[];
  recurring: StageSummary[];
  meta: SummaryMeta;
}

export interface DetectorsMeta {
  notice?: string;
}

export interface CreateRunBody {
  client_id: string;
  company_id?: string;
  period_start: string;
  period_end: string;
}

export interface PromoteBody {
  target_stage: string;
  justification: string;
  amount?: string;
  estimation_method?: string;
  dismiss_kind?: string;
  recovered_amount?: string;
  proof_transaction_id?: string;
  proof_movement_id?: string;
  proof_document_id?: string;
}
