// Formatos da central de integrações, espelhando as tags JSON de `services/api/internal/integrations`
// (`model.go`, `service.go`, `provider/provider.go`). Listas vindas de slice Go podem chegar como `null`.

export const CONNECTION_STATUSES = [
  'available',
  'not_configured',
  'awaiting_auth',
  'connecting',
  'connected',
  'syncing',
  'connection_error',
  'auth_expired',
  'disconnected',
  'suspended',
] as const;
export type ConnectionStatus = (typeof CONNECTION_STATUSES)[number];

export type ConnectionAction =
  | 'set_credentials'
  | 'authorize'
  | 'test'
  | 'sync'
  | 'disconnect'
  | 'suspend'
  | 'resume'
  | 'delete';

export type Implementation = 'implemented_unvalidated' | 'investigated_no_adapter' | 'not_investigated';

export interface FieldOption {
  value: string;
  label: string;
}

/** Campo que o operador preenche (opção da conexão ou parte de uma credencial). */
export interface ProviderField {
  key: string;
  label: string;
  help?: string;
  secret: boolean;
  required: boolean;
  min_length?: number;
  options?: FieldOption[] | null;
  default?: string;
}

export interface CredentialSpec {
  kind: string;
  label: string;
  help?: string;
  required: boolean;
  fields: ProviderField[] | null;
}

export interface Capability {
  key: string;
  label: string;
  supported: boolean;
  /** Presente sempre que `supported` é falso. */
  reason?: string;
}

export interface ResourceSpec {
  resource: string;
  label: string;
  record_type: string;
  needs_account: boolean;
}

export interface WebhookSpec {
  supported: boolean;
  scheme?: string;
  help?: string;
}

export interface CatalogItem {
  key: string;
  name: string;
  category: string;
  description: string;
  auth_type: string;
  implementation: Implementation | string;
  implementation_note: string;
  docs_url?: string;
  investigated_at?: string;
  credentials: CredentialSpec[] | null;
  settings: ProviderField[] | null;
  capabilities: Capability[] | null;
  resources: ResourceSpec[] | null;
  webhook: WebhookSpec;
  /** 0 = o provedor não informa o histórico máximo. */
  max_history_days: number;
  connectable: boolean;
  status?: string;
}

/** Metadados de uma credencial. A API não tem campo para o segredo. */
export interface CredentialInfo {
  kind: string;
  label: string;
  required: boolean;
  configured: boolean;
  fingerprint: string | null;
  rotated_at: string | null;
  expires_at: string | null;
  /** Obtida pelo Hermes (token OAuth), não digitada. */
  managed: boolean;
}

export interface FinancialAccountRef {
  id: string;
  display_name: string;
}

export interface WebhookInfo {
  supported: boolean;
  configured: boolean;
  path?: string;
  scheme?: string;
  help?: string;
}

export interface ResourceState {
  resource: string;
  label: string;
  available: boolean;
  reason?: string;
  synced_until: string | null;
}

export interface Connection {
  id: string;
  client_id: string;
  company_id: string;
  company_name: string;
  provider_key: string;
  provider_name: string;
  display_name: string;
  status: ConnectionStatus | string;
  status_reason: string | null;
  auth_type: string;
  implementation: Implementation | string;
  implementation_note: string;
  settings: Record<string, string> | null;
  external_account: string | null;
  sync_interval_seconds: number | null;
  last_sync_at: string | null;
  next_sync_at: string | null;
  last_test_at: string | null;
  last_verified_at: string | null;
  last_error: string | null;
  last_error_at: string | null;
  record_count: number;
  error_count: number;
  financial_account: FinancialAccountRef | null;
  credentials: CredentialInfo[] | null;
  capabilities: Capability[] | null;
  resources: ResourceState[] | null;
  webhook: WebhookInfo;
  allowed_actions: (ConnectionAction | string)[] | null;
  connected_at: string | null;
  disconnected_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface ConnectionReport {
  account_label?: string;
  account_id?: string;
  detail: string;
}

/** Teste real de conexão. Falha também chega com HTTP 200: o resultado está em `ok` e `message`. */
export interface TestResult {
  ok: boolean;
  status: string;
  message: string;
  report: ConnectionReport | null;
  tested_at: string;
  connection: Connection | null;
}

export interface AuthorizeResult {
  authorization_url: string;
  expires_at: string;
}

export type SyncMode = 'incremental' | 'full';

export interface SyncRun {
  id: string;
  integration_id: string;
  sync_type: string;
  trigger: string;
  status: string;
  window_from: string | null;
  window_to: string | null;
  attempt: number;
  pages_fetched: number;
  records_fetched: number;
  records_promoted: number;
  records_duplicate: number;
  records_updated: number;
  records_conflict: number;
  records_rejected: number;
  error_code: string | null;
  error_message: string | null;
  /** Recursos não sincronizados nesta execução, com o motivo. */
  skipped: Record<string, string> | null;
  requested_by: string | null;
  started_at: string | null;
  finished_at: string | null;
  created_at: string;
}

export interface IntegrationRecord {
  id: string;
  integration_sync_id: string | null;
  webhook_event_id: string | null;
  resource: string;
  record_type: string;
  external_id: string;
  status: string;
  reason: string | null;
  payload: unknown;
  payload_hash: string;
  raw_record_id: string | null;
  transaction_id: string | null;
  movement_id: string | null;
  fetched_at: string;
}

export interface WebhookEvent {
  id: string;
  integration_id: string;
  provider_event_id: string | null;
  event_type: string | null;
  signature_valid: boolean;
  status: string;
  reason: string | null;
  payload_hash: string;
  payload_size: number;
  received_at: string;
  processed_at: string | null;
}

export interface WebhookEventDetail extends WebhookEvent {
  /** Ausente (`null`) em evento rejeitado: o corpo não é guardado. */
  payload: unknown;
}

export interface CreateConnectionBody {
  company_id: string;
  provider_key: string;
  display_name?: string;
  settings?: Record<string, string>;
  sync_interval_seconds?: number;
}

export interface UpdateConnectionBody {
  display_name?: string;
  settings?: Record<string, string>;
  sync_interval_seconds?: number;
  clear_sync_interval?: boolean;
}

export interface ConnectionListParams {
  client_id?: string;
  company_id?: string;
  provider_key?: string;
  status?: string;
}

export interface CompanyRef {
  id: string;
  client_id: string;
  legal_name: string;
  trade_name: string | null;
  status: string;
}

export interface AccountOption {
  id: string;
  company_id: string;
  display_name: string;
  institution_name: string;
  status: string;
  /** Conexão à qual a conta já está vinculada, se houver. */
  integration_id: string | null;
}
