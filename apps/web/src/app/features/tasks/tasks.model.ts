import { AccentState, formatDateTime, isCivilDate } from '../../ui';

export const TASK_STATUSES = ['queued', 'running', 'succeeded', 'failed', 'dead_letter'] as const;
export type TaskStatus = (typeof TASK_STATUSES)[number];

/** Tarefa como `GET /tasks` devolve. `payload` só vem na resposta para quem tem `tasks.manage`. */
export interface Task {
  id: string;
  client_id: string | null;
  client_name: string | null;
  queue: string;
  task_type: string;
  status: string;
  attempts: number;
  max_attempts: number;
  last_error: string | null;
  scheduled_for: string;
  started_at: string | null;
  finished_at: string | null;
  assigned_to: { id: string; full_name: string } | null;
  due_date: string | null;
  priority: number;
  created_at: string;
  updated_at: string;
  payload?: unknown;
}

export interface QueueStatus {
  queue: string;
  counts: Record<string, number>;
  total: number;
  dead_letter: number;
  oldest_queued_at: string | null;
  oldest_queued_age_seconds: number | null;
}

const STATUS_LABELS: Readonly<Record<string, string>> = {
  queued: 'Na fila',
  running: 'Em execução',
  succeeded: 'Concluída',
  failed: 'Falhou',
  dead_letter: 'Fila morta',
};

const STATUS_STATES: Readonly<Record<string, AccentState>> = {
  queued: 'neutral',
  running: 'cold',
  succeeded: 'ok',
  failed: 'warn',
  dead_letter: 'hot',
};

const TYPE_LABELS: Readonly<Record<string, string>> = {
  'ingestion.parse': 'Leitura de arquivo importado',
  'ingestion.validate': 'Validação de importação',
  'reports.generate': 'Geração de relatório',
  'integrations.sync': 'Sincronização de integração',
  'integrations.webhook': 'Processamento de webhook',
  'reconciliation.run': 'Execução de conciliação',
  'audits.run': 'Execução de auditoria',
  'leakage.detect': 'Detecção de vazamento',
  'ai.analyze': 'Análise de IA',
};

const QUEUE_LABELS: Readonly<Record<string, string>> = {
  ingestion: 'Importação',
  reports: 'Relatórios',
  integrations: 'Integrações',
  reconciliation: 'Conciliação',
  audits: 'Auditoria',
  leakage: 'Vazamento',
  ai: 'Assistente (IA)',
};

export const KNOWN_TASK_TYPES: readonly string[] = Object.keys(TYPE_LABELS);
export const KNOWN_QUEUES: readonly string[] = Object.keys(QUEUE_LABELS);

/** Situação legível; código desconhecido aparece como veio. */
export function statusLabel(status: string): string {
  return STATUS_LABELS[status] ?? status;
}

export function statusState(status: string): AccentState {
  return STATUS_STATES[status] ?? 'neutral';
}

/** Rótulo do tipo de tarefa; tipo que a tela não conhece aparece pelo próprio código. */
export function taskTypeLabel(type: string): string {
  return TYPE_LABELS[type] ?? type;
}

export function queueLabel(queue: string): string {
  return QUEUE_LABELS[queue] ?? queue;
}

export type ScheduleKind = 'running' | 'retry' | 'scheduled' | 'waiting' | 'none';

export interface ScheduleInfo {
  readonly kind: ScheduleKind;
  /** Texto pronto, ou `null` quando `scheduled_for` não diz nada sobre o estado (tarefa encerrada). */
  readonly text: string | null;
}

/**
 * O que `scheduled_for` significa em cada estado.
 *
 * Em `running` a coluna guarda o vencimento da trava do worker (`jobs/queue.go`), não um
 * agendamento: nesse estado a tela informa desde quando a tarefa executa e nunca mostra a data.
 * Em `queued` com data futura é de fato a próxima tentativa (recuo após falha) ou o agendamento.
 */
export function scheduleInfo(
  task: Pick<Task, 'status' | 'scheduled_for' | 'started_at' | 'attempts'>,
  now: number = Date.now(),
): ScheduleInfo {
  if (task.status === 'running') {
    return {
      kind: 'running',
      text: task.started_at ? `Em execução desde ${formatDateTime(task.started_at)}` : 'Em execução',
    };
  }
  if (task.status === 'queued') {
    const at = Date.parse(task.scheduled_for);
    if (Number.isFinite(at) && at > now) {
      return task.attempts > 0
        ? { kind: 'retry', text: `Nova tentativa em ${formatDateTime(task.scheduled_for)}` }
        : { kind: 'scheduled', text: `Agendada para ${formatDateTime(task.scheduled_for)}` };
    }
    return { kind: 'waiting', text: 'Aguardando um worker livre' };
  }
  return { kind: 'none', text: null };
}

export function attemptsLabel(task: Pick<Task, 'attempts' | 'max_attempts'>): string {
  return `${task.attempts}/${task.max_attempts}`;
}

export function attemptsLeft(task: Pick<Task, 'attempts' | 'max_attempts'>): number {
  return Math.max(0, task.max_attempts - task.attempts);
}

function plural(count: number, one: string, many: string): string {
  return count === 1 ? `1 ${one}` : `${count} ${many}`;
}

/** Explicação do estado para o painel de detalhe. */
export function stateExplanation(task: Pick<Task, 'status' | 'attempts' | 'max_attempts'>): string {
  const left = attemptsLeft(task);
  const remaining =
    left === 0 ? 'Não restam tentativas automáticas.' : `${plural(left, 'tentativa restante', 'tentativas restantes')} de ${task.max_attempts}.`;
  switch (task.status) {
    case 'queued':
      return task.attempts > 0
        ? `Na fila depois de falhar ${plural(task.attempts, 'vez', 'vezes')}: o worker tenta de novo com espera crescente. ${remaining}`
        : `Na fila, aguardando um worker. ${remaining}`;
    case 'running':
      return `Um worker está executando a tentativa ${task.attempts} de ${task.max_attempts}. Tarefa em execução não pode ser cancelada: interromper no meio deixaria o efeito pela metade. Se o worker cair, a trava vence e a tarefa é retomada.`;
    case 'succeeded':
      return 'Concluída com sucesso. Nenhuma ação é necessária.';
    case 'failed':
      return 'Encerrada sem concluir (por exemplo, cancelada manualmente antes de começar). Não volta à fila sozinha; reprocessar a devolve à fila com as tentativas zeradas.';
    case 'dead_letter':
      return `Fila morta: a tarefa esgotou as tentativas (${task.attempts} de ${task.max_attempts}) ou falhou com um erro que não adianta repetir. Fica parada até alguém com permissão reprocessar, o que a devolve à fila com as tentativas zeradas.`;
    default:
      return `Situação "${task.status}" não reconhecida por esta tela.`;
  }
}

export interface TaskActions {
  readonly retry: boolean;
  readonly cancel: boolean;
}

/** Ações que a API aceita no estado atual (`tasks.go`: retry de failed/dead_letter, cancel de queued). */
export function allowedActions(task: Pick<Task, 'status'>, canManage: boolean): TaskActions {
  return {
    retry: canManage && (task.status === 'failed' || task.status === 'dead_letter'),
    cancel: canManage && task.status === 'queued',
  };
}

/** Duração legível a partir de segundos: `< 1 s`, `42 s`, `3 min 05 s`, `2 h 10 min`, `3 d 4 h`. */
export function formatDuration(seconds: number | null | undefined, unknown = '—'): string {
  if (typeof seconds !== 'number' || !Number.isFinite(seconds) || seconds < 0) {
    return unknown;
  }
  const total = Math.floor(seconds);
  if (total < 1) {
    return '< 1 s';
  }
  if (total < 60) {
    return `${total} s`;
  }
  const minutes = Math.floor(total / 60);
  if (minutes < 60) {
    return `${minutes} min ${String(total % 60).padStart(2, '0')} s`;
  }
  const hours = Math.floor(minutes / 60);
  if (hours < 24) {
    return `${hours} h ${String(minutes % 60).padStart(2, '0')} min`;
  }
  return `${Math.floor(hours / 24)} d ${hours % 24} h`;
}

/**
 * Duração da execução: de `started_at` a `finished_at`; em `running`, o tempo decorrido até agora
 * (marcado com reticências). Tarefa que nunca começou não tem duração.
 */
export function taskDuration(task: Pick<Task, 'status' | 'started_at' | 'finished_at'>, now: number = Date.now()): string {
  const start = task.started_at ? Date.parse(task.started_at) : NaN;
  if (!Number.isFinite(start)) {
    return '—';
  }
  if (task.status === 'running') {
    return `${formatDuration(Math.max(0, now - start) / 1000)}…`;
  }
  const end = task.finished_at ? Date.parse(task.finished_at) : NaN;
  return Number.isFinite(end) && end >= start ? formatDuration((end - start) / 1000) : '—';
}

/** Resumo de uma linha do último erro para a tabela. */
export function summarizeError(error: string | null | undefined, max = 80): string {
  const text = (error ?? '').replace(/\s+/g, ' ').trim();
  if (text === '') {
    return '';
  }
  return text.length > max ? `${text.slice(0, max - 1)}…` : text;
}

/** Filtros da tela, como ficam na query string. `open` é a tarefa aberta no painel, não um filtro. */
export interface TaskFilters extends Record<string, string> {
  queue: string;
  status: string;
  task_type: string;
  client_id: string;
  assigned_to_me: string;
  date_from: string;
  date_to: string;
  open: string;
}

export const TASK_FILTER_DEFAULTS: TaskFilters = {
  queue: '',
  status: '',
  task_type: '',
  client_id: '',
  assigned_to_me: '',
  date_from: '',
  date_to: '',
  open: '',
};

/** Lista de situações da query string, sem repetição e só com valores que a API aceita. */
export function parseStatuses(csv: string): TaskStatus[] {
  const wanted = new Set(csv.split(',').map((part) => part.trim()));
  return TASK_STATUSES.filter((status) => wanted.has(status));
}

/** Liga ou desliga uma situação no filtro múltiplo; a ordem segue sempre a do ciclo de vida. */
export function toggleStatus(csv: string, status: TaskStatus): string {
  const current = new Set<string>(parseStatuses(csv));
  if (current.has(status)) {
    current.delete(status);
  } else {
    current.add(status);
  }
  return TASK_STATUSES.filter((item) => current.has(item)).join(',');
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export function isUuid(value: string): boolean {
  return UUID.test(value.trim());
}

/**
 * Parâmetros de `GET /tasks` a partir dos filtros da URL. Valor que a API recusaria com 422
 * (situação desconhecida, data malformada, UUID inválido em link antigo) é descartado em vez de
 * derrubar a listagem.
 */
export function taskQuery(filters: TaskFilters): Record<string, string> {
  const out: Record<string, string> = {};
  const text = (value: string): string => value.trim();
  if (text(filters.queue) !== '') {
    out['queue'] = text(filters.queue);
  }
  const statuses = parseStatuses(filters.status);
  if (statuses.length > 0) {
    out['status'] = statuses.join(',');
  }
  if (text(filters.task_type) !== '') {
    out['task_type'] = text(filters.task_type);
  }
  if (isUuid(filters.client_id)) {
    out['client_id'] = text(filters.client_id);
  }
  if (text(filters.assigned_to_me) === 'true') {
    out['assigned_to_me'] = 'true';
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

/** Há tarefa visível que ainda pode mudar sozinha? É o que mantém a atualização automática ligada. */
export function hasActiveTasks(tasks: readonly Pick<Task, 'status'>[]): boolean {
  return tasks.some((task) => task.status === 'queued' || task.status === 'running');
}

export interface RefreshPlan {
  /** Tarefas já exibidas, com o estado novo. */
  readonly replace: Task[];
  /** Ids exibidos que deixaram de corresponder aos filtros (ex.: saiu de `queued` com filtro por situação). */
  readonly remove: string[];
  /** Tarefas novas, mais recentes que as exibidas, na ordem da API. */
  readonly prepend: Task[];
}

/**
 * Concilia a lista exibida com uma releitura da primeira página (mesmos filtros), sem recarregar
 * a tela nem perder as páginas já abertas. A API ordena por criação decrescente; uma resposta com
 * menos itens que o limite é o conjunto inteiro, e uma resposta cheia cobre só até o seu último item.
 */
export function planRefresh(shown: readonly Task[], fresh: readonly Task[], limit: number): RefreshPlan {
  const shownIds = new Set(shown.map((task) => task.id));
  const freshIds = new Set(fresh.map((task) => task.id));
  const complete = fresh.length < limit;
  const floor = fresh.length > 0 ? Date.parse(fresh[fresh.length - 1].created_at) : NaN;

  const remove = shown
    .filter((task) => {
      if (freshIds.has(task.id)) {
        return false;
      }
      if (complete) {
        return true;
      }
      const at = Date.parse(task.created_at);
      return Number.isFinite(at) && Number.isFinite(floor) && at > floor;
    })
    .map((task) => task.id);

  return {
    replace: fresh.filter((task) => shownIds.has(task.id)),
    remove,
    prepend: fresh.filter((task) => !shownIds.has(task.id)),
  };
}

export interface PollerOptions {
  readonly intervalMs: number;
  readonly isVisible: () => boolean;
  readonly tick: () => void;
}

/**
 * Sondagem que só existe enquanto é necessária: `sync(true)` liga o temporizador, `sync(false)`
 * o remove. Com a aba oculta o temporizador segue armado, mas nenhuma requisição sai.
 */
export class Poller {
  private timer: ReturnType<typeof setInterval> | null = null;

  constructor(private readonly options: PollerOptions) {}

  get running(): boolean {
    return this.timer !== null;
  }

  sync(active: boolean): void {
    if (active && this.timer === null) {
      this.timer = setInterval(() => {
        if (this.options.isVisible()) {
          this.options.tick();
        }
      }, this.options.intervalMs);
    } else if (!active) {
      this.stop();
    }
  }

  stop(): void {
    if (this.timer !== null) {
      clearInterval(this.timer);
      this.timer = null;
    }
  }
}

/** Mensagem de uma ação recusada por transição (409): o worker ou outra pessoa agiu antes. */
export function conflictMessage(action: 'retry' | 'cancel', currentStatus: string | null): string {
  const now = currentStatus ? ` Situação atual: ${statusLabel(currentStatus).toLowerCase()}.` : '';
  return action === 'cancel'
    ? `Não foi possível cancelar: a tarefa saiu da fila antes (um worker a pegou ou ela já foi encerrada).${now} Os dados foram recarregados.`
    : `Não foi possível reprocessar: a tarefa já não está em falha nem na fila morta (alguém a reprocessou antes).${now} Os dados foram recarregados.`;
}
