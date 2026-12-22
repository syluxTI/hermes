import { AccentState, HxOption, formatCount, formatDateTime } from '../../ui';
import {
  CONNECTION_STATUSES,
  Capability,
  CatalogItem,
  CompanyRef,
  Connection,
  ConnectionAction,
  CredentialInfo,
  CredentialSpec,
  ProviderField,
  SyncMode,
  SyncRun,
} from './integrations.models';

const STATUS_LABELS: Readonly<Record<string, string>> = {
  available: 'Disponível',
  not_configured: 'Não configurada',
  awaiting_auth: 'Aguardando autenticação',
  connecting: 'Conectando',
  connected: 'Conectada',
  syncing: 'Sincronizando',
  connection_error: 'Erro de conexão',
  auth_expired: 'Autorização expirada',
  disconnected: 'Desconectada',
  suspended: 'Suspensa',
};

const STATUS_STATES: Readonly<Record<string, AccentState>> = {
  available: 'neutral',
  not_configured: 'neutral',
  awaiting_auth: 'warn',
  connecting: 'cold',
  connected: 'ok',
  syncing: 'cold',
  connection_error: 'hot',
  auth_expired: 'hot',
  disconnected: 'neutral',
  suspended: 'warn',
};

/** Estado desconhecido é exibido como veio: nunca vira "conectada" por omissão. */
export function statusLabel(status: string): string {
  return STATUS_LABELS[status] ?? status;
}

export function statusState(status: string): AccentState {
  return STATUS_STATES[status] ?? 'neutral';
}

/** Estados passageiros: a tela recarrega sozinha enquanto durarem. */
export function isTransient(status: string): boolean {
  return status === 'syncing' || status === 'connecting';
}

/** `available` é estado de catálogo; uma conexão criada nunca o tem. */
export const CONNECTION_STATUS_OPTIONS: readonly HxOption[] = CONNECTION_STATUSES.filter(
  (status) => status !== 'available',
).map((status) => ({ value: status, label: statusLabel(status) }));

/** Texto do estado real da implementação de um provedor no catálogo. */
export function implementationLabel(item: Pick<CatalogItem, 'implementation' | 'implementation_note'>): string {
  switch (item.implementation) {
    case 'implemented_unvalidated':
      return 'Implementado, não validado com credencial real';
    case 'investigated_no_adapter':
      return 'Em investigação — sem adaptador';
    case 'not_investigated':
      return `Indisponível: ${item.implementation_note}`;
    default:
      return `Estado de implementação não reconhecido (${item.implementation})`;
  }
}

export function implementationState(implementation: string): AccentState {
  return implementation === 'implemented_unvalidated' ? 'warn' : 'neutral';
}

const AUTH_LABELS: Readonly<Record<string, string>> = {
  api_key: 'Chave de API',
  oauth2: 'OAuth 2.0 (consentimento no provedor)',
};

export function authTypeLabel(authType: string): string {
  return authType === '' ? 'Não definido' : (AUTH_LABELS[authType] ?? authType);
}

export function can(connection: Pick<Connection, 'allowed_actions'> | null | undefined, action: ConnectionAction): boolean {
  return (connection?.allowed_actions ?? []).includes(action);
}

export interface SplitCapabilities {
  readonly supported: readonly Capability[];
  readonly unavailable: readonly Capability[];
}

export function splitCapabilities(capabilities: readonly Capability[] | null | undefined): SplitCapabilities {
  const all = capabilities ?? [];
  return { supported: all.filter((c) => c.supported), unavailable: all.filter((c) => !c.supported) };
}

/** A razão de o provedor não oferecer webhooks está na capacidade `webhooks`. */
export function webhookUnavailableReason(capabilities: readonly Capability[] | null | undefined): string | null {
  const capability = (capabilities ?? []).find((c) => c.key === 'webhooks');
  return capability && !capability.supported && capability.reason ? capability.reason : null;
}

/** URL em que o provedor entrega eventos: a origem por onde a API é servida mais o caminho informado. */
export function webhookUrl(origin: string, path: string | null | undefined): string | null {
  if (!path) {
    return null;
  }
  return `${origin.replace(/\/+$/, '')}${path.startsWith('/') ? path : `/${path}`}`;
}

/** Endereço de retorno do OAuth: a própria página da central. */
export function oauthRedirectUri(origin: string): string {
  return `${origin.replace(/\/+$/, '')}/integracoes`;
}

export interface OAuthReturn {
  readonly code: string | null;
  readonly state: string | null;
  /** Código de erro devolvido pelo provedor (ex.: consentimento negado). */
  readonly error: string | null;
}

/** Lê o retorno do provedor na query da página. `null` quando a URL não é um retorno de OAuth. */
export function oauthReturn(get: (key: string) => string | null): OAuthReturn | null {
  const code = get('code')?.trim() || null;
  const state = get('state')?.trim() || null;
  const error = get('error')?.trim() || null;
  if (code && state) {
    return { code, state, error: null };
  }
  if (error && state) {
    return { code: null, state, error };
  }
  return null;
}

/** Metadados de uma credencial. Não há segredo aqui: a API só devolve a impressão digital. */
export function credentialSummary(info: CredentialInfo | null | undefined): string {
  if (!info || !info.configured) {
    return info?.managed ? 'não obtida — conclua a autorização no provedor' : 'não configurada';
  }
  const parts = ['configurada'];
  if (info.fingerprint) {
    parts.push(`impressão digital ${info.fingerprint}…`);
  }
  if (info.rotated_at) {
    parts.push(`rotacionada em ${formatDateTime(info.rotated_at)}`);
  }
  if (info.expires_at) {
    parts.push(`expira em ${formatDateTime(info.expires_at)}`);
  }
  return parts.join(' · ');
}

/** Erros locais de um formulário de campos do provedor, por chave. */
export function fieldErrors(
  fields: readonly ProviderField[] | null | undefined,
  values: Readonly<Record<string, string>>,
): Record<string, string> {
  const errors: Record<string, string> = {};
  for (const field of fields ?? []) {
    const value = (values[field.key] ?? '').trim();
    if (value === '') {
      if (field.required) {
        errors[field.key] = `Informe ${field.label}.`;
      }
      continue;
    }
    if (field.min_length && value.length < field.min_length) {
      errors[field.key] = `${field.label} deve ter ao menos ${field.min_length} caracteres.`;
    }
  }
  return errors;
}

/** Só os campos preenchidos, sem espaços nas pontas: campo opcional vazio não é enviado. */
export function filledValues(
  fields: readonly ProviderField[] | null | undefined,
  values: Readonly<Record<string, string>>,
): Record<string, string> {
  const out: Record<string, string> = {};
  for (const field of fields ?? []) {
    const value = (values[field.key] ?? '').trim();
    if (value !== '') {
      out[field.key] = value;
    }
  }
  return out;
}

export function defaultSettings(fields: readonly ProviderField[] | null | undefined): Record<string, string> {
  const out: Record<string, string> = {};
  for (const field of fields ?? []) {
    if (field.default) {
      out[field.key] = field.default;
    }
  }
  return out;
}

/** Rótulo e valor legíveis das opções gravadas na conexão, na ordem do catálogo. */
export function settingsSummary(
  fields: readonly ProviderField[] | null | undefined,
  settings: Readonly<Record<string, string>> | null | undefined,
): { label: string; value: string }[] {
  const known = fields ?? [];
  return Object.entries(settings ?? {}).map(([key, value]) => {
    const field = known.find((f) => f.key === key);
    const option = field?.options?.find((o) => o.value === value);
    return { label: field?.label ?? key, value: option?.label ?? value };
  });
}

/** Credenciais que o operador digita, com os metadados atuais da conexão (se já houver). */
export function credentialEntries(
  specs: readonly CredentialSpec[] | null | undefined,
  infos: readonly CredentialInfo[] | null | undefined,
): { spec: CredentialSpec; info: CredentialInfo | null }[] {
  return (specs ?? []).map((spec) => ({ spec, info: (infos ?? []).find((i) => i.kind === spec.kind) ?? null }));
}

/** Credencial obrigatória digitada pelo operador que ainda falta. */
export function missingCredentials(connection: Pick<Connection, 'credentials'>): CredentialInfo[] {
  return (connection.credentials ?? []).filter((c) => c.required && !c.managed && !c.configured);
}

export function companyLabel(company: Pick<CompanyRef, 'legal_name' | 'trade_name'>): string {
  return company.trade_name?.trim() || company.legal_name;
}

export function lastSyncLabel(value: string | null | undefined): string {
  return value ? formatDateTime(value) : 'nunca';
}

const RUN_LABELS: Readonly<Record<string, string>> = {
  queued: 'Na fila',
  running: 'Em execução',
  partial: 'Interrompida — será retomada',
  succeeded: 'Concluída',
  failed: 'Falhou',
};

const RUN_STATES: Readonly<Record<string, AccentState>> = {
  queued: 'neutral',
  running: 'cold',
  partial: 'warn',
  succeeded: 'ok',
  failed: 'hot',
};

export function runStatusLabel(status: string): string {
  return RUN_LABELS[status] ?? status;
}

export function runStatusState(status: string): AccentState {
  return RUN_STATES[status] ?? 'neutral';
}

const SYNC_TYPE_LABELS: Readonly<Record<string, string>> = {
  incremental: 'Incremental',
  full: 'Completa',
  webhook: 'Webhook',
};

export function syncTypeLabel(type: string): string {
  return SYNC_TYPE_LABELS[type] ?? type;
}

const TRIGGER_LABELS: Readonly<Record<string, string>> = {
  manual: 'Manual',
  scheduled: 'Agendada',
  webhook: 'Webhook',
};

export function triggerLabel(trigger: string): string {
  return TRIGGER_LABELS[trigger] ?? trigger;
}

export function syncWindow(run: Pick<SyncRun, 'window_from' | 'window_to'>): string {
  if (!run.window_from && !run.window_to) {
    return '—';
  }
  return `${formatDateTime(run.window_from, 'início não informado')} → ${formatDateTime(run.window_to, 'em aberto')}`;
}

export interface CountEntry {
  readonly label: string;
  readonly value: number;
}

export function syncCounts(run: SyncRun): CountEntry[] {
  return [
    { label: 'coletados', value: run.records_fetched },
    { label: 'promovidos', value: run.records_promoted },
    { label: 'duplicados', value: run.records_duplicate },
    { label: 'atualizados', value: run.records_updated },
    { label: 'em conflito', value: run.records_conflict },
    { label: 'rejeitados', value: run.records_rejected },
  ];
}

export function syncCountsText(run: SyncRun): string {
  return syncCounts(run)
    .map((entry) => `${formatCount(entry.value)} ${entry.label}`)
    .join(' · ');
}

/** Recursos pulados na execução, com o motivo, usando o rótulo do recurso quando conhecido. */
export function skippedEntries(
  run: Pick<SyncRun, 'skipped'>,
  labels: Readonly<Record<string, string>> = {},
): { resource: string; reason: string }[] {
  return Object.entries(run.skipped ?? {}).map(([resource, reason]) => ({
    resource: labels[resource] ?? resource,
    reason,
  }));
}

export function syncError(run: Pick<SyncRun, 'error_code' | 'error_message'>): string | null {
  if (run.error_message) {
    return run.error_message;
  }
  return run.error_code ? `Falha sem mensagem do provedor (código ${run.error_code}).` : null;
}

const RECORD_LABELS: Readonly<Record<string, string>> = {
  fetched: 'Coletado',
  promoted: 'Promovido',
  duplicate: 'Duplicado',
  updated: 'Atualizado',
  conflict: 'Em conflito',
  rejected: 'Rejeitado',
};

const RECORD_STATES: Readonly<Record<string, AccentState>> = {
  fetched: 'neutral',
  promoted: 'ok',
  duplicate: 'neutral',
  updated: 'cold',
  conflict: 'warn',
  rejected: 'hot',
};

export const RECORD_STATUS_OPTIONS: readonly HxOption[] = Object.entries(RECORD_LABELS).map(([value, label]) => ({
  value,
  label,
}));

export function recordStatusLabel(status: string): string {
  return RECORD_LABELS[status] ?? status;
}

export function recordStatusState(status: string): AccentState {
  return RECORD_STATES[status] ?? 'neutral';
}

const EVENT_LABELS: Readonly<Record<string, string>> = {
  received: 'Recebido',
  processed: 'Processado',
  ignored: 'Ignorado',
  failed: 'Falhou',
  rejected: 'Rejeitado',
};

const EVENT_STATES: Readonly<Record<string, AccentState>> = {
  received: 'cold',
  processed: 'ok',
  ignored: 'neutral',
  failed: 'hot',
  rejected: 'hot',
};

export const EVENT_STATUS_OPTIONS: readonly HxOption[] = Object.entries(EVENT_LABELS).map(([value, label]) => ({
  value,
  label,
}));

export function eventStatusLabel(status: string): string {
  return EVENT_LABELS[status] ?? status;
}

export function eventStatusState(status: string): AccentState {
  return EVENT_STATES[status] ?? 'neutral';
}

export function intervalLabel(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined) {
    return 'padrão da instância';
  }
  if (seconds % 86400 === 0) {
    return `a cada ${seconds / 86400} dia(s)`;
  }
  if (seconds % 3600 === 0) {
    return `a cada ${seconds / 3600} hora(s)`;
  }
  if (seconds % 60 === 0) {
    return `a cada ${seconds / 60} min`;
  }
  return `a cada ${seconds} s`;
}

export type ConfirmableAction =
  | 'sync'
  | 'authorize'
  | 'disconnect'
  | 'suspend'
  | 'resume'
  | 'delete'
  | 'revoke_webhook'
  | 'unlink_account';

export interface ConfirmContext {
  readonly mode?: SyncMode;
  readonly from?: string;
  readonly reason?: string;
}

export interface ConfirmText {
  readonly title: string;
  readonly message: string;
  readonly confirmLabel: string;
  readonly irreversible: boolean;
}

export function confirmText(
  action: ConfirmableAction,
  connection: Pick<Connection, 'display_name' | 'provider_name' | 'financial_account'>,
  context: ConfirmContext = {},
): ConfirmText {
  const name = connection.display_name;
  const reason = context.reason?.trim() ? ` Motivo: ${context.reason.trim()}.` : '';
  switch (action) {
    case 'sync':
      return {
        title: 'Sincronizar agora',
        message:
          context.mode === 'full'
            ? `Iniciar uma sincronização completa de ${name}${context.from ? ` a partir de ${context.from.split('-').reverse().join('/')}` : ''}? O histórico disponível no provedor é relido; registros já importados não são duplicados.`
            : `Iniciar uma sincronização incremental de ${name}? Só o que mudou desde a última execução concluída é buscado.`,
        confirmLabel: 'Sincronizar',
        irreversible: false,
      };
    case 'authorize':
      return {
        title: 'Autorizar no provedor',
        message: `Você será levado ao site de ${connection.provider_name} para dar o consentimento e voltará a esta central em seguida. Uma autorização anterior desta conexão deixa de valer quando a nova for concluída.`,
        confirmLabel: 'Ir para o provedor',
        irreversible: false,
      };
    case 'disconnect':
      return {
        title: 'Desconectar integração',
        message: `Desconectar ${name}? As credenciais guardadas são apagadas e as sincronizações param. Os dados já importados permanecem. Para voltar a usar, será preciso registrar as credenciais de novo.${reason}`,
        confirmLabel: 'Desconectar',
        irreversible: true,
      };
    case 'suspend':
      return {
        title: 'Suspender integração',
        message: `Suspender ${name}? Nenhuma sincronização roda enquanto a conexão estiver suspensa. As credenciais são mantidas.${reason}`,
        confirmLabel: 'Suspender',
        irreversible: false,
      };
    case 'resume':
      return {
        title: 'Reativar integração',
        message: `Reativar ${name}? A conexão volta a aguardar um teste real antes de sincronizar.`,
        confirmLabel: 'Reativar',
        irreversible: false,
      };
    case 'delete':
      return {
        title: 'Excluir integração',
        message: `Excluir a conexão ${name}? Os dados já importados e a trilha de auditoria permanecem.`,
        confirmLabel: 'Excluir',
        irreversible: true,
      };
    case 'revoke_webhook':
      return {
        title: 'Revogar segredo do webhook',
        message: `Revogar o segredo do webhook de ${name}? Os eventos enviados pelo provedor passam a ser rejeitados até um novo segredo ser registrado.`,
        confirmLabel: 'Revogar',
        irreversible: true,
      };
    case 'unlink_account':
      return {
        title: 'Desvincular conta',
        message: `Desvincular ${connection.financial_account?.display_name ?? 'a conta'} de ${name}? Os recursos que dependem de conta deixam de ser sincronizados; os lançamentos já importados permanecem.`,
        confirmLabel: 'Desvincular',
        irreversible: false,
      };
  }
}
