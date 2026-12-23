/**
 * Contrato das rotas `/ai` (pacote `internal/ai` do backend). Os nomes de campo são os das tags JSON
 * do Go. Tokens são inteiros; custo é string decimal em dólares; `null` é desconhecido, nunca zero.
 */

export interface PurposeInfo {
  key: string;
  label: string;
  description: string;
  entity_type: EntityType;
  entity_label: string;
  prompt_version: string;
  data_sent: string[];
  data_masked: string[];
  destination: string;
  forward: string | null;
  forward_permission: string | null;
  needs_period: boolean;
  accepts_pages: boolean;
  consent_term: string;
}

export type EntityType = 'document' | 'transaction' | 'company' | 'audit' | 'dispute';

export interface AiStatus {
  available: boolean;
  reason: string | null;
  provider: string | null;
  model: string | null;
  consent_term_version: string;
  purposes: PurposeInfo[];
}

export interface UserRef {
  id: string;
  full_name: string;
}

export interface Consent {
  id: string;
  client_id: string;
  client_name: string;
  purpose: string;
  purpose_label: string;
  term_version: string;
  term_text: string;
  evidence_note: string;
  active: boolean;
  granted_by: UserRef | null;
  granted_at: string;
  revoked_by: UserRef | null;
  revoked_at: string | null;
  revoke_reason: string | null;
}

export type RunStatus = 'queued' | 'running' | 'succeeded' | 'rejected' | 'blocked' | 'failed';

export interface Run {
  id: string;
  client_id: string;
  client_name: string;
  purpose: string;
  purpose_label: string;
  entity_type: EntityType;
  entity_id: string;
  params: Record<string, unknown> | null;
  status: RunStatus;
  provider: string;
  model: string;
  prompt_version: string;
  provider_calls: number;
  input_tokens: number | null;
  output_tokens: number | null;
  estimated_cost_usd: string | null;
  failure_code: string | null;
  failure_reason: string | null;
  requested_by: UserRef | null;
  requested_at: string;
  started_at: string | null;
  finished_at: string | null;
  proposal_id: string | null;
}

export interface RunDetail extends Run {
  /** Corpo efetivamente enviado ao provedor, sem credencial. `null` enquanto nada foi enviado. */
  sent_payload: unknown;
}

export type ProposalStatus = 'proposed' | 'accepted' | 'rejected';

export interface Forwarded {
  type: string;
  id: string;
}

export interface Proposal {
  id: string;
  client_id: string;
  client_name: string;
  run_id: string;
  purpose: string;
  purpose_label: string;
  entity_type: EntityType;
  entity_id: string;
  status: ProposalStatus;
  /** Saída validada pelo backend. A tela confere de novo os cinco blocos antes de exibir. */
  output: unknown;
  model: string;
  prompt_version: string;
  input_tokens: number;
  output_tokens: number;
  estimated_cost_usd: string | null;
  requested_by: UserRef | null;
  decided_by: UserRef | null;
  decided_at: string | null;
  decision_justification: string | null;
  forwarded: Forwarded[] | null;
  destination: string;
  forward: string | null;
  forward_permission: string | null;
  created_at: string;
}

export interface UsageRow {
  client_id: string;
  client_name: string;
  purpose: string;
  purpose_label: string;
  analyses: number;
  succeeded: number;
  provider_calls: number;
  input_tokens: number;
  output_tokens: number;
  estimated_cost_usd: string;
}

export interface ClientBudget {
  client_id: string;
  client_name: string;
  tokens_used: number;
}

export interface Usage {
  month: string;
  monthly_token_budget: number;
  rows: UsageRow[];
  clients: ClientBudget[];
}

export interface AnalysisRequest {
  purpose: string;
  entity_id: string;
  period_start?: string;
  period_end?: string;
  page_start?: number;
  page_end?: number;
}

export interface GrantConsentRequest {
  client_id: string;
  purpose: string;
  term_version: string;
  evidence_note: string;
}

export interface ClientRef {
  id: string;
  legal_name: string;
  trade_name: string | null;
}

export interface CompanyRef {
  id: string;
  legal_name: string;
  trade_name: string | null;
}
