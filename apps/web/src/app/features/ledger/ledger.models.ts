/**
 * Formatos devolvidos por `services/api/internal/ledger`. Dinheiro é sempre string decimal;
 * `null` em valor monetário significa desconhecido, nunca zero.
 */
import { AccentState, HxOption } from '../../ui';

export type Direction = 'inflow' | 'outflow';

export interface CompanyRef {
  id: string;
  legal_name: string;
}

export interface AccountRef {
  id: string;
  display_name: string;
}

export interface IngestionDigest {
  id: string;
  file_name: string;
  detected_format: string;
  imported_at: string | null;
}

export interface Transaction {
  id: string;
  client_id: string;
  company_id: string;
  financial_account_id: string | null;
  source_kind: string;
  source_system: string;
  source_record_id: string;
  raw_record_id: string;
  ingestion_id: string | null;
  integration_sync_id: string | null;
  direction: Direction;
  kind: string;
  gross_amount: string;
  net_amount: string | null;
  fee_amount: string | null;
  tax_amount: string | null;
  discount_amount: string | null;
  currency: string;
  occurred_at: string;
  settled_at: string | null;
  competence_date: string;
  counterparty_name: string | null;
  counterparty_tax_id: string | null;
  description: string;
  installment_number: number | null;
  installment_total: number | null;
  external_reference: string | null;
  status: string;
  reconciliation_status: string;
  metadata: unknown;
  justification: string | null;
  created_by: string | null;
  created_at: string;
  updated_at: string;
  deleted_at: string | null;
  company: CompanyRef;
  financial_account: AccountRef | null;
  ingestion?: IngestionDigest | null;
}

export interface DirectionTotals {
  count: number;
  gross_amount: string;
  net_amount: string | null;
  net_amount_known_count: number;
  fee_amount: string | null;
  fee_amount_known_count: number;
  tax_amount: string | null;
  tax_amount_known_count: number;
  discount_amount: string | null;
  discount_amount_known_count: number;
}

export interface CurrencyTotals {
  currency: string;
  count: number;
  inflow: DirectionTotals | null;
  outflow: DirectionTotals | null;
}

export interface TransactionSummary {
  count: number;
  totals: CurrencyTotals[];
  meta?: FiltersMeta;
}

export interface FiltersMeta {
  filters: Record<string, unknown>;
  sort?: string;
}

export interface RawRecord {
  id: string;
  source_kind: string;
  provider_key: string;
  record_type: string;
  external_id: string | null;
  payload: unknown;
  payload_hash: string;
  fetched_at: string;
}

export interface SourceIngestion {
  id: string;
  file_name: string;
  checksum_sha256: string;
  detected_format: string;
  imported_at: string | null;
  row_number: number | null;
  table_index: number | null;
}

export interface Source {
  raw_record: RawRecord;
  ingestion: SourceIngestion | null;
  integrity: string;
  integrity_method: string | null;
  computed_hash: string;
}

export interface PaymentFee {
  id: string;
  client_id: string;
  transaction_id: string;
  fee_type: string;
  charged_amount: string;
  charged_rate: string | null;
  expected_amount: string | null;
  expected_rate: string | null;
  expected_source: string;
  difference_amount: string | null;
  currency: string;
  provider_key: string;
  raw_record_id: string;
  created_at: string;
  updated_at: string;
}

export interface TimelineEvent {
  id: string | null;
  source: string;
  action: string;
  actor_type: string;
  actor: { id: string; full_name: string } | null;
  occurred_at: string;
  before: unknown;
  after: unknown;
  request_id: string | null;
}

export interface Movement {
  id: string;
  client_id: string;
  company_id: string;
  bank_statement_id: string | null;
  financial_account_id: string;
  transaction_id: string | null;
  source_kind: string;
  source_system: string;
  source_record_id: string;
  ingestion_id: string | null;
  integration_sync_id: string | null;
  direction: Direction;
  movement_type: string | null;
  amount: string;
  currency: string;
  /** Com sinal; `null` quando o extrato não informa saldo. */
  balance_after: string | null;
  occurred_at: string;
  description: string;
  document_number: string | null;
  counterparty_name: string | null;
  counterparty_tax_id: string | null;
  metadata: unknown;
  raw_record_id: string;
  created_at: string;
  updated_at: string;
  company: CompanyRef;
  financial_account: AccountRef | null;
}

export interface MovementDirectionTotals {
  count: number;
  amount: string;
}

export interface MovementCurrencyTotals {
  currency: string;
  count: number;
  inflow: MovementDirectionTotals | null;
  outflow: MovementDirectionTotals | null;
}

export interface MovementSummary {
  count: number;
  totals: MovementCurrencyTotals[];
  meta?: FiltersMeta;
}

export interface BankStatement {
  id: string;
  client_id: string;
  company_id: string;
  financial_account_id: string;
  period_start: string | null;
  period_end: string | null;
  opening_balance: string | null;
  closing_balance: string | null;
  currency: string;
  source_kind: string;
  ingestion_id: string | null;
  integration_sync_id: string | null;
  checksum: string;
  movement_count: number;
  status: string;
  created_by: string | null;
  created_at: string;
  updated_at: string;
  company: CompanyRef;
  financial_account: AccountRef | null;
}

export interface StatementMovements {
  count: number;
  inflow_count: number;
  inflow_amount: string | null;
  outflow_count: number;
  outflow_amount: string | null;
  other_currency_count: number;
  matches_declared_count: boolean;
}

export interface BalanceCheck {
  status: string;
  expected_closing: string | null;
  informed_closing: string | null;
  difference: string | null;
  reason: string | null;
}

export interface BankStatementDetail extends BankStatement {
  movements: StatementMovements;
  balance_check: BalanceCheck;
}

/** Valores aceitos, na ordem do `txfilter` do backend. */
export const KIND_LABELS: Readonly<Record<string, string>> = {
  sale: 'Venda',
  charge: 'Cobrança',
  payment: 'Pagamento',
  refund: 'Estorno',
  chargeback: 'Chargeback',
  transfer: 'Transferência',
  fee: 'Taxa',
  tax: 'Imposto',
  advance: 'Antecipação',
  settlement: 'Liquidação',
  adjustment: 'Ajuste',
  other: 'Outro',
};

export const STATUS_LABELS: Readonly<Record<string, string>> = {
  pending: 'Pendente',
  settled: 'Liquidada',
  canceled: 'Cancelada',
  refunded: 'Estornada',
  disputed: 'Contestada',
};

export const RECONCILIATION_LABELS: Readonly<Record<string, string>> = {
  unreconciled: 'Não conciliada',
  auto_reconciled: 'Conciliada automaticamente',
  reconciled_with_remarks: 'Conciliada com ressalvas',
  divergent: 'Divergente',
  duplicate: 'Duplicada',
  unmatched: 'Sem correspondência',
  awaiting_review: 'Aguardando revisão',
  critical_inconsistency: 'Inconsistência crítica',
};

export const SOURCE_KIND_LABELS: Readonly<Record<string, string>> = {
  integration: 'Integração',
  file: 'Arquivo',
  manual: 'Manual',
};

export const DIRECTION_LABELS: Readonly<Record<string, string>> = {
  inflow: 'Entrada',
  outflow: 'Saída',
};

export const DATE_FIELD_LABELS: Readonly<Record<string, string>> = {
  occurred_at: 'Data da ocorrência',
  settled_at: 'Data da liquidação',
  competence_date: 'Data de competência',
};

export const FEE_TYPE_LABELS: Readonly<Record<string, string>> = {
  mdr: 'MDR',
  anticipation: 'Antecipação',
  installment: 'Parcelamento',
  bank_tariff: 'Tarifa bancária',
  gateway: 'Gateway',
  processing: 'Processamento',
  interest: 'Juros',
  penalty: 'Multa',
  other: 'Outra',
};

export const EXPECTED_SOURCE_LABELS: Readonly<Record<string, string>> = {
  none: 'Sem base documental localizada',
  contract: 'Contrato',
  fee_table: 'Tabela de taxas',
  provider_doc: 'Documentação do provedor',
};

export const STATEMENT_STATUS_LABELS: Readonly<Record<string, string>> = {
  imported: 'Importado',
  void: 'Anulado',
  superseded: 'Substituído',
};

/** Rótulo de um código; código desconhecido aparece como veio, sem tradução inventada. */
export function labelOf(labels: Readonly<Record<string, string>>, code: string | null | undefined): string {
  if (code === null || code === undefined || code === '') {
    return '—';
  }
  return labels[code] ?? code;
}

export function optionsOf(labels: Readonly<Record<string, string>>): readonly HxOption[] {
  return Object.entries(labels).map(([value, label]) => ({ value, label }));
}

export function statusState(status: string): AccentState {
  switch (status) {
    case 'settled':
      return 'ok';
    case 'pending':
      return 'warn';
    case 'disputed':
    case 'canceled':
      return 'hot';
    default:
      return 'neutral';
  }
}

export function reconciliationState(status: string): AccentState {
  switch (status) {
    case 'auto_reconciled':
      return 'ok';
    case 'reconciled_with_remarks':
    case 'awaiting_review':
      return 'warn';
    case 'divergent':
    case 'critical_inconsistency':
    case 'duplicate':
      return 'hot';
    default:
      return 'neutral';
  }
}
