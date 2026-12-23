import { AccentState, formatDate, toCivilDate } from '../../ui';

/** Notificação como `GET /notifications` devolve. `user_id` nulo = coletiva (sem destinatário). */
export interface NotificationItem {
  id: string;
  client_id: string | null;
  client_name: string | null;
  user_id: string | null;
  kind: string;
  severity: string;
  title: string;
  body: string;
  link: string | null;
  entity_type: string | null;
  entity_id: string | null;
  read_at: string | null;
  created_at: string;
}

export interface NotificationsMeta {
  unread_count?: number;
}

export const SEVERITIES = ['info', 'warning', 'critical'] as const;

const SEVERITY_LABELS: Readonly<Record<string, string>> = {
  info: 'Informativa',
  warning: 'Atenção',
  critical: 'Crítica',
};

const SEVERITY_STATES: Readonly<Record<string, AccentState>> = {
  info: 'cold',
  warning: 'warn',
  critical: 'hot',
};

export function severityLabel(severity: string): string {
  return SEVERITY_LABELS[severity] ?? severity;
}

export function severityState(severity: string): AccentState {
  return SEVERITY_STATES[severity] ?? 'neutral';
}

export interface NotificationFilters extends Record<string, string> {
  unread: string;
  severity: string;
}

export const NOTIFICATION_FILTER_DEFAULTS: NotificationFilters = { unread: '', severity: '' };

/** Parâmetros de `GET /notifications`; valor que a API recusaria (link antigo) é descartado. */
export function notificationQuery(filters: NotificationFilters): Record<string, string> {
  const out: Record<string, string> = {};
  if (filters.unread.trim() === 'true') {
    out['unread'] = 'true';
  }
  const severity = filters.severity.trim();
  if ((SEVERITIES as readonly string[]).includes(severity)) {
    out['severity'] = severity;
  }
  return out;
}

export interface DayGroup<T> {
  /** Data civil `AAAA-MM-DD` no fuso de São Paulo. */
  readonly day: string;
  readonly label: string;
  readonly items: T[];
}

function previousDay(civil: string): string {
  const [year, month, day] = civil.split('-').map(Number);
  return new Date(Date.UTC(year, month - 1, day - 1)).toISOString().slice(0, 10);
}

/** Rótulo do dia: Hoje, Ontem ou a data. `today` é a data civil de hoje em São Paulo. */
export function dayLabel(day: string, today: string): string {
  if (day === today) {
    return 'Hoje';
  }
  return day === previousDay(today) ? 'Ontem' : formatDate(day);
}

/**
 * Agrupa por dia civil de São Paulo, preservando a ordem recebida (a API já entrega da mais
 * recente para a mais antiga). Uma notificação das 01:30 UTC pertence ao dia anterior no Brasil.
 */
export function groupByDay<T extends { created_at: string }>(items: readonly T[], now: Date = new Date()): DayGroup<T>[] {
  const today = toCivilDate(now);
  const groups: DayGroup<T>[] = [];
  const index = new Map<string, DayGroup<T>>();
  for (const item of items) {
    const at = new Date(item.created_at);
    const day = Number.isNaN(at.getTime()) ? '' : toCivilDate(at);
    let group = index.get(day);
    if (!group) {
      group = { day, label: day === '' ? 'Data desconhecida' : dayLabel(day, today), items: [] };
      index.set(day, group);
      groups.push(group);
    }
    group.items.push(item);
  }
  return groups;
}

export type LinkTarget =
  | { readonly kind: 'internal'; readonly path: string; readonly queryParams: Record<string, string>; readonly fragment: string | null }
  | { readonly kind: 'external'; readonly href: string };

/**
 * Destino do `link` de uma notificação. Caminho começando em `/` navega dentro do sistema;
 * `http(s)://` abre fora. Qualquer outro esquema (`javascript:`, `data:`) não vira link.
 */
export function linkTarget(link: string | null | undefined): LinkTarget | null {
  const raw = (link ?? '').trim();
  if (raw === '') {
    return null;
  }
  if (raw.startsWith('/') && !raw.startsWith('//')) {
    const hashAt = raw.indexOf('#');
    const fragment = hashAt >= 0 ? raw.slice(hashAt + 1) : null;
    const withoutHash = hashAt >= 0 ? raw.slice(0, hashAt) : raw;
    const queryAt = withoutHash.indexOf('?');
    const path = queryAt >= 0 ? withoutHash.slice(0, queryAt) : withoutHash;
    const queryParams: Record<string, string> = {};
    if (queryAt >= 0) {
      new URLSearchParams(withoutHash.slice(queryAt + 1)).forEach((value, key) => {
        queryParams[key] = value;
      });
    }
    return { kind: 'internal', path, queryParams, fragment: fragment === '' ? null : fragment };
  }
  if (/^https?:\/\//i.test(raw)) {
    return { kind: 'external', href: raw };
  }
  return null;
}

/** Contador de não lidas depois de marcar uma: só diminui se ela ainda estava não lida. */
export function unreadAfterMark(current: number | null, wasUnread: boolean): number | null {
  if (current === null || !wasUnread) {
    return current;
  }
  return Math.max(0, current - 1);
}

export function unreadSummary(count: number | null): string {
  if (count === null) {
    return 'Contagem de não lidas indisponível';
  }
  if (count === 0) {
    return 'Nenhuma não lida';
  }
  return count === 1 ? '1 não lida' : `${count} não lidas`;
}
