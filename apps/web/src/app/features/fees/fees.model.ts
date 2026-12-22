/**
 * Formas JSON da análise de taxas (`GET /fees/analysis`), espelhando
 * `services/api/internal/audits/fees.go`. Dinheiro e percentuais são `string` decimal; todo campo
 * `null` significa "desconhecido" — nunca zero.
 */

/** Agrupamentos aceitos (`audits.FeeGroupings`). */
export const FEE_GROUPINGS = ['account', 'provider', 'fee_type', 'modality', 'month'] as const;
export type FeeGrouping = (typeof FEE_GROUPINGS)[number];

/** Tipos de taxa aceitos no filtro (`categoryFeeTypes["all"]`). */
export const FEE_TYPES = ['mdr', 'anticipation', 'installment', 'bank_tariff', 'gateway', 'processing', 'interest', 'penalty', 'other'] as const;

export const CONTRACTED_STATUSES = ['complete', 'partial', 'not_audited', 'no_documentary_basis', 'unavailable'] as const;

/** Uma linha por grupo **e moeda**. Linhas de moedas diferentes nunca são somadas. */
export interface FeeAnalysisRow {
  group_key: string | null;
  group_label: string | null;
  currency: string;

  fee_count: number;
  charged_amount: string;
  base_count: number;
  base_amount: string | null;
  /** Pontos percentuais, 8 casas. */
  effective_rate: string | null;

  contracted_count: number;
  contracted_base_amount: string | null;
  contracted_charged_amount: string | null;
  contracted_expected_amount: string | null;
  contracted_difference_amount: string | null;
  /** Taxa efetiva do mesmo subconjunto usado na taxa contratada: é esta que se compara. */
  contracted_effective_rate: string | null;
  contracted_rate: string | null;

  other_source_count: number;
  no_basis_count: number;
  no_basis_charged_amount: string | null;
  under_review_count: number;
  not_audited_count: number;
  not_audited_charged_amount: string | null;
  divergence_count: number;
  financial_impact: string | null;
  contracted_status: string;
  contracted_status_reason: string;
}

export interface FeeAnalysisMeta {
  group_by: string;
  date_from: string | null;
  date_to: string | null;
  timezone: string;
  generated_at: string;
  truncated: boolean;
  definitions: Record<string, string> | null;
}

export interface FeeAnalysis {
  data: FeeAnalysisRow[];
  meta: FeeAnalysisMeta;
}
