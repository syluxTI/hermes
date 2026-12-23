/**
 * Tipos da ingestão, espelhando o contrato HTTP (`/ingestions…`) e os tipos Go de
 * `services/api/internal/ingestion/model`. Dinheiro é sempre `string` decimal; desconhecido é `null`.
 */
import { Collection } from '../../core/api';

export type IngestionTarget =
  | 'bank_statement'
  | 'transactions'
  | 'clients'
  | 'companies'
  | 'financial_accounts';

export type IngestionStatus =
  | 'uploaded'
  | 'parsing'
  | 'awaiting_mapping'
  | 'validating'
  | 'staged'
  | 'imported'
  | 'rejected'
  | 'failed'
  | 'discarded';

export type DetectedFormat = 'ofx' | 'csv' | 'xlsx' | 'xls' | 'pdf' | 'unknown';

export interface UserRef {
  id: string;
  full_name: string;
}

export interface Ingestion {
  id: string;
  client_id: string;
  company_id: string;
  financial_account_id: string | null;
  target: IngestionTarget;
  file_name: string;
  file_size: number;
  mime_type: string;
  checksum_sha256: string;
  detected_format: DetectedFormat;
  status: IngestionStatus;
  row_count: number;
  valid_count: number;
  warning_count: number;
  error_count: number;
  duplicate_count: number;
  promoted_count: number;
  ocr_applied: boolean;
  /** Razão 0..1 em string (`"0.9312"`); `null` quando não houve OCR. */
  ocr_confidence: string | null;
  ocr_confirmed_at: string | null;
  failure_reason: string | null;
  attempt: number;
  reprocessed_from_id: string | null;
  uploaded_by: UserRef | null;
  imported_at: string | null;
  created_at: string;
  updated_at: string;
  warnings: string[] | null;
  /** O que o leitor decidiu (encoding, delimitador…). */
  meta?: Record<string, string> | null;
}

export type UploadOutcome = 'accepted' | 'duplicate_file' | 'rejected';

/** Resultado de um arquivo em `POST /ingestions`. */
export interface IngestionResult {
  file_name: string;
  outcome: UploadOutcome;
  ingestion: Ingestion | null;
  duplicate_of: Ingestion | null;
  reason: string | null;
  /** Classe da recusa: `empty`, `too_large`, `unsupported_format`, `invalid_target` ou `storage_error`. */
  code?: string;
}

export interface IngestionListParams {
  client_id?: string;
  company_id?: string;
  status?: string;
  target?: string;
  q?: string;
}

export type AmountMode = 'signed' | 'debit_credit' | 'direction_column' | 'all_inflow' | 'all_outflow';
export type DateFormat = '' | 'dmy' | 'mdy' | 'ymd';
export type DecimalStyle = '' | 'br' | 'us';

/** `model.Mapping`: corpo de `PUT /ingestions/{id}/mapping`. */
export interface Mapping {
  table: number;
  /** Índice da linha de cabeçalho dentro das linhas da tabela; `-1` quando não há cabeçalho. */
  header_row: number;
  /** Campo canônico → índice da coluna (base 0). */
  columns: Record<string, number>;
  amount_mode: AmountMode;
  date_format?: string;
  decimal_style?: string;
  default_currency?: string;
  default_kind?: string;
  timezone?: string;
  /** Índices de linhas da tabela a ignorar (totais, rodapés). */
  skip_rows?: number[];
}

/** `model.Suggestion`. */
export interface Suggestion {
  mapping: Mapping;
  /** 0..1 — medida estatística, não é dinheiro. */
  confidence: number;
  complete: boolean;
  missing?: string[];
  /** Justificativa por campo; a chave `skip_rows` explica as linhas propostas para ignorar. */
  reasons?: Record<string, string>;
}

export interface PreviewRow {
  /** Posição da linha na tabela: a mesma que `header_row` e `skip_rows` referenciam. */
  index?: number;
  /** Número da linha no arquivo de origem (começa em 1). */
  row_number: number;
  cells: string[];
}

export interface PreviewTable {
  index: number;
  name: string;
  /** Página de origem (PDF); zero quando não se aplica. */
  page: number;
  /** Cabeçalho detectado pelo leitor (índice nas linhas da tabela); `-1` quando não há. */
  header_row: number;
  column_count: number;
  total_rows: number;
  headers: string[];
  rows: PreviewRow[];
}

/** Resumo de um extrato OFX lido. */
export interface PreviewStatement {
  bank_id: string | null;
  branch_id: string | null;
  account_id: string | null;
  account_type: string | null;
  currency: string | null;
  period_start: string | null;
  period_end: string | null;
  ledger_balance: string | null;
  balance_at?: string | null;
  entry_count: number;
}

export interface FieldInfo {
  key: string;
  label: string;
  required: boolean;
  description?: string;
}

export interface AmountModeInfo {
  key: AmountMode;
  label: string;
}

export interface Preview {
  ingestion: Ingestion;
  tables: PreviewTable[] | null;
  statements: PreviewStatement[] | null;
  suggestion: Suggestion | null;
  mapping: Mapping | null;
  fields: FieldInfo[] | null;
  amount_modes: AmountModeInfo[] | null;
}

export type ValidationStatus = 'pending' | 'valid' | 'warning' | 'invalid' | 'duplicate';
export type IssueSeverity = 'error' | 'warning';

/** `model.Issue`. */
export interface Issue {
  field?: string;
  code: string;
  message: string;
  severity: IssueSeverity;
}

/** `model.Normalized`: magnitudes não negativas; o sentido fica em `direction`. */
export interface Normalized {
  target: IngestionTarget;
  occurred_at: string;
  settled_at?: string | null;
  competence_date: string;
  direction: string;
  kind?: string;
  status?: string;
  movement_type?: string;
  amount: string;
  net_amount?: string | null;
  fee_amount?: string | null;
  tax_amount?: string | null;
  discount_amount?: string | null;
  /** Saldo após o lançamento, com sinal. */
  balance_after?: string | null;
  currency: string;
  description: string;
  counterparty_name?: string | null;
  counterparty_tax_id?: string | null;
  external_id?: string | null;
  external_reference?: string | null;
  document_number?: string | null;
  installment_number?: number | null;
  installment_total?: number | null;
}

export type EntityKind = 'client' | 'company' | 'financial_account' | 'entity';

export interface EntityRecord {
  target: IngestionTarget;
  values: Record<string, string>;
  sealed?: Record<string, string> | null;
}

export interface DuplicateOf {
  kind: 'transaction' | 'movement' | 'row' | EntityKind;
  id: string | null;
  row_number?: number | null;
}

export interface PromotedRef {
  kind: 'transaction' | 'movement' | EntityKind;
  id: string;
}

export interface StagingRecord {
  id: string;
  row_number: number;
  table_index: number;
  raw: unknown;
  normalized: Normalized | EntityRecord | null;
  validation_status: ValidationStatus;
  issues: Issue[] | null;
  duplicate_of: DuplicateOf | null;
  promoted: PromotedRef | null;
}

export interface StagingSummary {
  valid: number;
  warning: number;
  invalid: number;
  duplicate: number;
  pending: number;
  total: number;
}

/** `GET /ingestions/{id}/staging`: coleção com `summary` como chave irmã de `data`. */
export interface StagingPage extends Collection<StagingRecord> {
  summary?: StagingSummary;
}

export interface CommitBody {
  confirm_ocr: boolean;
  include_warnings: boolean;
}

export interface CommitResult {
  ingestion: Ingestion;
  promoted: number;
  skipped_duplicates: number;
  skipped_invalid: number;
  skipped_warnings: number;
  bank_statement_id: string | null;
  entity_ids?: string[] | null;
}

export type ExportFormat = 'csv' | 'xlsx';

/** Relatório de exportação (`services/api/internal/reports`), só os campos que a tela usa. */
export interface ExportReport {
  id: string;
  report_type: string;
  format: string;
  status: 'queued' | 'running' | 'ready' | 'failed' | 'expired';
  row_count: number | null;
  file_name: string | null;
  failure_reason: string | null;
  download_available: boolean;
}

/** Cadastros usados no envio e nos filtros (só os campos lidos pela tela). */
export interface ClientRef {
  id: string;
  legal_name: string;
  trade_name: string | null;
}

export interface CompanyRef {
  id: string;
  client_id: string;
  legal_name: string;
  trade_name: string | null;
  status: string;
}

export interface AccountRef {
  id: string;
  client_id: string;
  company_id: string;
  company_name: string;
  kind: string;
  display_name: string;
  institution_name: string;
  account_number_masked: string | null;
  currency: string;
  status: string;
}
