import { isCivilDate } from '../../ui';

/** Registro da trilha como `GET /activity-logs` devolve; `before`/`after` só vêm no detalhe. */
export interface ActivityLog {
  id: string;
  client_id: string | null;
  client_name: string | null;
  actor_user_id: string | null;
  actor_name: string | null;
  actor_type: string;
  action: string;
  entity_type: string;
  entity_id: string | null;
  ip: string | null;
  user_agent: string | null;
  request_id: string | null;
  occurred_at: string;
  has_details: boolean;
}

export interface ActivityLogDetail extends ActivityLog {
  before: unknown;
  after: unknown;
}

/** Ações gravadas hoje pelos pacotes de `services/api/internal` (busca por `action` no backend). */
const ACTION_LABELS: Readonly<Record<string, string>> = {
  'auth.login': 'Entrou no sistema',
  'auth.login_failed': 'Tentativa de login recusada',
  'auth.logout': 'Saiu do sistema',
  'auth.mfa_enabled': 'Segundo fator ativado',
  'auth.mfa_disabled': 'Segundo fator desativado',
  'auth.mfa_failed': 'Código de segundo fator recusado',
  'auth.mfa_setup_required': 'Matrícula de segundo fator exigida',
  'auth.recovery_codes_issued': 'Códigos de recuperação emitidos',
  'auth.refresh_reuse_detected': 'Reuso de token de sessão detectado',
  'users.created': 'Usuário criado',
  'users.role_granted': 'Papel concedido a usuário',
  'users.role_revoked': 'Papel revogado de usuário',
  'users.status_changed': 'Situação de usuário alterada',
  'clients.created': 'Cliente criado',
  'clients.updated': 'Cliente alterado',
  'clients.deleted': 'Cliente excluído',
  'companies.created': 'Empresa criada',
  'companies.updated': 'Empresa alterada',
  'companies.tax_regime_changed': 'Regime tributário alterado',
  'companies.deleted': 'Empresa excluída',
  'financial_accounts.created': 'Conta financeira criada',
  'financial_accounts.updated': 'Conta financeira alterada',
  'financial_accounts.deleted': 'Conta financeira excluída',
  'transactions.created': 'Transação criada',
  'transactions.updated': 'Transação alterada',
  'transactions.deleted': 'Transação excluída',
  'reports.requested': 'Relatório solicitado',
  'reports.generated': 'Relatório gerado',
  'reports.downloaded': 'Relatório baixado',
  'reports.deleted': 'Relatório excluído',
  'reports.expired': 'Relatório expirado',
  'tasks.retried': 'Tarefa reprocessada',
  'tasks.cancelled': 'Tarefa cancelada',
  'settings.updated': 'Configuração alterada',
};

const AREA_LABELS: Readonly<Record<string, string>> = {
  auth: 'Autenticação',
  users: 'Usuários',
  clients: 'Clientes',
  companies: 'Empresas',
  financial_accounts: 'Contas financeiras',
  transactions: 'Transações',
  reports: 'Relatórios',
  tasks: 'Tarefas',
  settings: 'Configurações',
};

const ENTITY_LABELS: Readonly<Record<string, string>> = {
  user: 'Usuário',
  session: 'Sessão',
  client: 'Cliente',
  company: 'Empresa',
  financial_account: 'Conta financeira',
  transaction: 'Transação',
  report: 'Relatório',
  task: 'Tarefa',
  instance_setting: 'Configuração',
};

const ACTOR_TYPE_LABELS: Readonly<Record<string, string>> = {
  user: 'Usuário',
  system: 'Sistema',
  worker: 'Worker',
  integration: 'Integração',
  ai: 'IA',
};

export const KNOWN_ENTITY_TYPES: readonly string[] = Object.keys(ENTITY_LABELS);

/** Rótulo legível da ação; ação que a tela não conhece aparece pelo código. */
export function actionLabel(action: string): string {
  return ACTION_LABELS[action] ?? action;
}

export function isKnownAction(action: string): boolean {
  return action in ACTION_LABELS;
}

export function entityLabel(entityType: string): string {
  return ENTITY_LABELS[entityType] ?? entityType;
}

export function actorTypeLabel(actorType: string): string {
  return ACTOR_TYPE_LABELS[actorType] ?? actorType;
}

/**
 * Quem agiu: o nome do usuário quando há; senão o tipo do ator (sistema, worker, integração, IA).
 * Usuário sem nome resolvido (conta removida) aparece como "Usuário" — nunca com nome inventado.
 */
export function actorLabel(log: Pick<ActivityLog, 'actor_name' | 'actor_type'>): string {
  const name = (log.actor_name ?? '').trim();
  if (name !== '' && log.actor_type === 'user') {
    return name;
  }
  const type = actorTypeLabel(log.actor_type);
  return name !== '' ? `${type} (${name})` : type;
}

export interface ActionOption {
  readonly value: string;
  readonly label: string;
}

/**
 * Opções do filtro de ação. O backend filtra por prefixo: `auth.` traz toda a área, e o código
 * completo traz uma ação só.
 */
export function actionOptions(): ActionOption[] {
  const out: ActionOption[] = [];
  for (const area of Object.keys(AREA_LABELS)) {
    out.push({ value: `${area}.`, label: `${AREA_LABELS[area]} · todas` });
    for (const action of Object.keys(ACTION_LABELS)) {
      if (action.startsWith(`${area}.`)) {
        out.push({ value: action, label: `${AREA_LABELS[area]} · ${ACTION_LABELS[action]}` });
      }
    }
  }
  return out;
}

/** Filtros da tela, como ficam na query string. `open` é o registro aberto no painel, não um filtro. */
export interface LogFilters extends Record<string, string> {
  entity_type: string;
  entity_id: string;
  actor_user_id: string;
  action: string;
  client_id: string;
  date_from: string;
  date_to: string;
  open: string;
}

export const LOG_FILTER_DEFAULTS: LogFilters = {
  entity_type: '',
  entity_id: '',
  actor_user_id: '',
  action: '',
  client_id: '',
  date_from: '',
  date_to: '',
  open: '',
};

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export function isUuid(value: string): boolean {
  return UUID.test(value.trim());
}

/**
 * Parâmetros de `GET /activity-logs`. `entity_id` e `action` são texto livre (a chave de uma
 * configuração é um `entity_id` válido); UUID malformado e data inválida são descartados para um
 * link antigo não virar erro 422.
 */
export function logQuery(filters: LogFilters): Record<string, string> {
  const out: Record<string, string> = {};
  for (const key of ['entity_type', 'entity_id', 'action'] as const) {
    const text = filters[key].trim();
    if (text !== '') {
      out[key] = text;
    }
  }
  for (const key of ['actor_user_id', 'client_id'] as const) {
    if (isUuid(filters[key])) {
      out[key] = filters[key].trim();
    }
  }
  const from = isCivilDate(filters.date_from) ? filters.date_from : '';
  const to = isCivilDate(filters.date_to) ? filters.date_to : '';
  if (from !== '' && to !== '' && from > to) {
    return out;
  }
  if (from !== '') {
    out['date_from'] = from;
  }
  if (to !== '') {
    out['date_to'] = to;
  }
  return out;
}

export function sameQuery(a: Record<string, string>, b: Record<string, string>): boolean {
  const keys = Object.keys(a);
  return keys.length === Object.keys(b).length && keys.every((key) => a[key] === b[key]);
}

/** Query params do link "ver trilha deste registro" que outras telas apontam para `/logs`. */
export function trailLink(entityType: string, entityId: string): Record<string, string> {
  return { entity_type: entityType, entity_id: entityId };
}
