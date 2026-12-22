import { Component, DestroyRef, computed, effect, inject, signal, untracked } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiService, Collection, apiResource, cursorList, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxCard,
  HxCell,
  HxCheckbox,
  HxColumn,
  HxConfirm,
  HxDataTable,
  HxDateRange,
  HxDrawer,
  HxEmpty,
  HxError,
  HxFilterBar,
  HxJsonView,
  HxKeyValue,
  HxKeyValueItem,
  HxLoadMore,
  HxOption,
  HxPageHeader,
  HxSelect,
  HxSkeleton,
  HxStatus,
  ToastService,
  formatCount,
  formatDateTime,
  routeFilters,
} from '../../ui';
import { clientOptions } from './client-options';
import {
  KNOWN_QUEUES,
  KNOWN_TASK_TYPES,
  Poller,
  QueueStatus,
  TASK_FILTER_DEFAULTS,
  TASK_STATUSES,
  Task,
  TaskStatus,
  allowedActions,
  attemptsLabel,
  conflictMessage,
  formatDuration,
  hasActiveTasks,
  isUuid,
  parseStatuses,
  planRefresh,
  queueLabel,
  sameQuery,
  scheduleInfo,
  stateExplanation,
  statusLabel,
  statusState,
  summarizeError,
  taskDuration,
  taskQuery,
  taskTypeLabel,
  toggleStatus,
} from './tasks.model';

interface QueuesResponse {
  data: QueueStatus[];
  meta?: { generated_at?: string };
}

const PAGE_SIZE = 50;
const MAX_LIMIT = 200;
const POLL_MS = 10_000;

@Component({
  selector: 'app-tasks',
  imports: [
    RouterLink, HxPageHeader, HxCard, HxFilterBar, HxSelect, HxCheckbox, HxDateRange, HxDataTable, HxCell,
    HxBadge, HxStatus, HxLoadMore, HxDrawer, HxKeyValue, HxJsonView, HxConfirm, HxEmpty, HxError, HxSkeleton,
  ],
  template: `
    <hx-page-header
      eyebrow="Operação"
      title="Tarefas"
      lead="Fila de processamento em segundo plano: leitura e validação de importações, geração de relatórios."
    >
      <span class="micro" aria-live="polite">{{ pollingNote() }}</span>
      <button type="button" class="ghost compact" [disabled]="list.loading()" (click)="reloadAll()">Atualizar</button>
    </hx-page-header>

    <section class="queues" aria-label="Situação das filas">
      @if (queues.loading() && !lastQueues()) {
        <hx-skeleton [count]="3" />
      } @else if (queues.error(); as problem) {
        <hx-error title="Não foi possível ler a situação das filas" [detail]="problem.detail">
          <button type="button" class="ghost compact" (click)="queues.reload()">Tentar de novo</button>
        </hx-error>
      } @else if (queueRows().length === 0) {
        <hx-empty
          label="Nenhuma fila com tarefas"
          message="As tarefas aparecem aqui quando houver importações de arquivos ou exportações de relatórios. Nada foi enfileirado até agora no seu escopo."
        />
      } @else {
        <div class="queue-grid">
          @for (queue of queueRows(); track queue.queue) {
            <hx-card>
              <article class="queue" [class.dead]="queue.dead_letter > 0">
                <header class="cluster">
                  <h2>{{ queueName(queue.queue) }}</h2>
                  <span class="mono micro">{{ queue.queue }}</span>
                </header>
                <ul>
                  @for (status of statuses; track status) {
                    <li>
                      <button
                        type="button"
                        class="count"
                        [class.hot]="status === 'dead_letter' && queue.dead_letter > 0"
                        [attr.aria-label]="'Filtrar ' + queueName(queue.queue) + ' por ' + label(status)"
                        data-cursor-label="filtrar"
                        (click)="drill(queue.queue, status)"
                      >
                        <span class="mono">{{ count(queue.counts[status]) }}</span>
                        <span class="micro">{{ label(status) }}</span>
                      </button>
                    </li>
                  }
                </ul>
                <p class="micro">
                  @if (queue.oldest_queued_age_seconds !== null) {
                    Enfileirada mais antiga aguarda há {{ duration(queue.oldest_queued_age_seconds) }}
                  } @else {
                    Nenhuma tarefa aguardando na fila
                  }
                  · {{ count(queue.total) }} no total
                </p>
                @if (queue.dead_letter > 0) {
                  <p class="alert" role="status">
                    {{ count(queue.dead_letter) }} na fila morta: esgotaram as tentativas e aguardam reprocessamento manual.
                  </p>
                }
              </article>
            </hx-card>
          }
        </div>
        @if (generatedAt(); as at) {
          <p class="micro read-at">Filas lidas em {{ at }}</p>
        }
      }
    </section>

    <hx-card>
      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <hx-select label="Fila" [options]="queueOptions()" placeholder="Todas"
                   [value]="filters.value().queue" (valueChange)="filters.set({ queue: $event })" />
        <hx-select label="Tipo" [options]="typeOptions()" placeholder="Todos"
                   [value]="filters.value().task_type" (valueChange)="filters.set({ task_type: $event })" />
        @if (clients.available()) {
          <hx-select label="Cliente" [options]="clientChoices()" placeholder="Todos" [loading]="clients.loading()"
                     [hint]="clients.partial() ? 'Lista limitada aos 200 primeiros clientes.' : null"
                     [value]="filters.value().client_id" (valueChange)="filters.set({ client_id: $event })" />
        }
        <hx-date-range label="Criada em" [from]="filters.value().date_from" [to]="filters.value().date_to"
                       (fromChange)="filters.set({ date_from: $event })" (toChange)="filters.set({ date_to: $event })" />
        <fieldset class="statuses">
          <legend class="micro">Situação</legend>
          @for (status of statuses; track status) {
            <hx-checkbox [label]="label(status)" [checked]="selectedStatuses().includes(status)"
                         (checkedChange)="onStatus(status)" />
          }
        </fieldset>
        <hx-checkbox label="Atribuídas a mim" [checked]="filters.value().assigned_to_me === 'true'"
                     (checkedChange)="filters.set({ assigned_to_me: $event ? 'true' : '' })" />
      </hx-filter-bar>

      <hx-data-table
        [columns]="columns" [rows]="list.items()" [rowKey]="rowKey" [serverSide]="true"
        [loading]="list.loading()" [error]="list.error()?.detail ?? null"
        [clickable]="true" (rowClick)="open($event)"
        emptyLabel="Nenhuma tarefa"
        [emptyMessage]="emptyMessage()"
      >
        <ng-template hxCell="task_type" [hxCellOf]="list.items()" let-row>
          <span class="type">{{ typeName(row.task_type) }}</span>
          @if (typeName(row.task_type) !== row.task_type) {
            <span class="mono micro">{{ row.task_type }}</span>
          }
        </ng-template>
        <ng-template hxCell="status" [hxCellOf]="list.items()" let-row>
          <hx-badge [label]="label(row.status)" [state]="state(row.status)" />
          @if (schedule(row); as note) {
            <span class="micro note">{{ note }}</span>
          }
        </ng-template>
        <ng-template hxCell="last_error" [hxCellOf]="list.items()" let-row>
          @if (row.last_error) {
            <span class="err" [title]="row.last_error">{{ errorSummary(row.last_error) }}</span>
          } @else {
            <span class="micro" title="Nenhum erro registrado">—</span>
          }
        </ng-template>
      </hx-data-table>

      <hx-load-more
        [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
        [error]="list.moreError()?.detail ?? null" noun="tarefa(s)" (more)="list.loadMore()"
      />
    </hx-card>

    @if (filters.value().open; as openId) {
      <hx-drawer title="Tarefa" (closed)="close()">
        @if (detail.loading() && !detail.value()) {
          <hx-skeleton [count]="6" />
        } @else if (detail.error(); as problem) {
          <hx-error [title]="problem.title" [detail]="problem.detail">
            <button type="button" class="ghost compact" (click)="detail.reload()">Tentar de novo</button>
          </hx-error>
        } @else if (detail.value(); as task) {
          <div class="stack">
            <header class="stack head">
              <h2>{{ typeName(task.task_type) }}</h2>
              <div class="cluster">
                <hx-status [label]="label(task.status)" [state]="state(task.status)" [pulse]="task.status === 'running'" />
                <span class="mono micro">tentativas {{ attempts(task) }}</span>
              </div>
            </header>

            <p class="alert" [class.cold]="task.status !== 'dead_letter' && task.status !== 'failed'"
               [class.warn]="task.status === 'failed'">{{ explain(task) }}</p>
            @if (schedule(task); as note) {
              <p class="micro">{{ note }}</p>
            }

            @if (actions(task); as allowed) {
              @if (allowed.retry || allowed.cancel) {
                <div class="cluster">
                  @if (allowed.retry) {
                    <button type="button" class="primary compact" [disabled]="acting()" (click)="ask('retry', task)">Reprocessar</button>
                  }
                  @if (allowed.cancel) {
                    <button type="button" class="ghost compact" [disabled]="acting()" (click)="ask('cancel', task)">Cancelar tarefa</button>
                  }
                </div>
              } @else if (!canManage && (task.status === 'failed' || task.status === 'dead_letter' || task.status === 'queued')) {
                <p class="micro">Reprocessar e cancelar exigem a permissão tasks.manage, que o seu papel não tem.</p>
              }
            }

            <hx-key-value [items]="facts(task)" [columns]="2" />

            <section class="stack">
              <p class="eyebrow">Último erro</p>
              @if (task.last_error) {
                <pre class="mono error-text" tabindex="0">{{ task.last_error }}</pre>
              } @else {
                <p class="micro">Nenhum erro registrado nesta tarefa.</p>
              }
            </section>

            <section class="stack">
              <p class="eyebrow">Payload</p>
              @if (hasPayload(task)) {
                <hx-json-view [value]="task.payload" label="payload da tarefa" [expandDepth]="2" />
              } @else {
                <p class="micro">O payload só é enviado pela API a quem tem a permissão tasks.manage, porque pode conter referências internas.</p>
              }
            </section>

            <a class="btn ghost compact" routerLink="/logs" [queryParams]="{ entity_type: 'task', entity_id: task.id }">
              Ver trilha desta tarefa
            </a>
          </div>
        } @else {
          <hx-empty label="Tarefa não encontrada" message="A tarefa não existe ou está fora do seu escopo." />
        }
      </hx-drawer>
    }

    @if (pending(); as request) {
      <hx-confirm
        [title]="request.action === 'retry' ? 'Reprocessar tarefa' : 'Cancelar tarefa'"
        [message]="confirmMessage(request.action, request.task)"
        [confirmLabel]="request.action === 'retry' ? 'Reprocessar' : 'Cancelar tarefa'"
        [irreversible]="false"
        (confirmed)="run()"
        (cancelled)="pending.set(null)"
      />
    }
  `,
  styles: `
    .queues {
      margin-bottom: var(--s-5);
    }

    .queue-grid {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(300px, 1fr));
      gap: var(--s-4);
    }

    .queue,
    .queue ul {
      display: flex;
      flex-direction: column;
      gap: var(--s-3);
    }

    .queue ul {
      flex-direction: row;
      flex-wrap: wrap;
      list-style: none;
      margin: 0;
      padding: 0;
    }

    h2 {
      margin: 0;
      font-size: 17px;
      font-weight: 500;
      color: var(--fg);
    }

    .count {
      display: flex;
      flex-direction: column;
      align-items: flex-start;
      gap: 2px;
      padding: 8px 12px;
      border: 1px solid var(--line);
      border-radius: var(--r-grid);
      color: var(--fg);
    }

    .count .mono {
      font-size: 18px;
    }

    .count.hot {
      border-color: var(--hot);
    }

    .read-at {
      margin-top: var(--s-2);
    }

    .statuses {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      gap: var(--s-3);
      margin: 0;
      padding: 0;
      border: 0;
    }

    .type,
    .note,
    .err {
      display: block;
    }

    .note {
      margin-top: 4px;
    }

    .err {
      max-width: 260px;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }

    .error-text {
      margin: 0;
      padding: var(--s-3);
      border: 1px solid var(--line);
      border-radius: var(--r-grid);
      max-height: 240px;
      overflow: auto;
      white-space: pre-wrap;
      overflow-wrap: anywhere;
      font-size: 12px;
      color: var(--fg-body);
    }

    .head {
      gap: var(--s-2);
    }
  `,
})
export class Tasks {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  protected readonly statuses = TASK_STATUSES;
  protected readonly canManage = this.auth.can('tasks.manage');
  protected readonly clients = clientOptions();

  protected readonly filters = routeFilters(TASK_FILTER_DEFAULTS, { ignoreInCount: ['open'] });
  /** Parâmetros da API; abrir ou fechar o painel de detalhe não muda a consulta. */
  private readonly query = computed(() => taskQuery(this.filters.value()), { equal: sameQuery });

  protected readonly list = cursorList<Task, Record<string, string>>((params, cursor) =>
    this.api.get<Collection<Task>>('/tasks', { ...params, cursor, limit: PAGE_SIZE }),
  );

  private readonly queuesTick = signal(0);
  protected readonly queues = apiResource({
    params: () => this.queuesTick(),
    load: () => this.api.get<QueuesResponse>('/tasks/queues/status'),
  });
  /** Última leitura boa das filas: a atualização automática não troca o painel por esqueleto. */
  protected readonly lastQueues = signal<QueuesResponse | null>(null);

  protected readonly detail = apiResource({
    params: () => {
      const id = this.filters.value().open;
      return isUuid(id) ? id : undefined;
    },
    load: (id) => this.api.get<Task>(`/tasks/${id}`),
  });

  protected readonly now = signal(Date.now());
  protected readonly acting = signal(false);
  protected readonly pending = signal<{ action: 'retry' | 'cancel'; task: Task } | null>(null);
  private readonly visible = signal(typeof document === 'undefined' || document.visibilityState === 'visible');

  protected readonly queueRows = computed(() => (this.queues.value() ?? this.lastQueues())?.data ?? []);
  protected readonly generatedAt = computed(() => {
    const at = (this.queues.value() ?? this.lastQueues())?.meta?.generated_at;
    return at ? formatDateTime(at) : null;
  });

  protected readonly selectedStatuses = computed(() => parseStatuses(this.filters.value().status));
  private readonly active = computed(() => hasActiveTasks(this.list.items()));
  protected readonly pollingNote = computed(() =>
    this.active() ? 'Atualização automática a cada 10 s enquanto houver tarefa na fila ou em execução' : '',
  );

  protected readonly queueOptions = computed<readonly HxOption[]>(() =>
    this.withCurrent(
      [...new Set([...KNOWN_QUEUES, ...this.queueRows().map((queue) => queue.queue)])].map((queue) => ({
        value: queue,
        label: queueLabel(queue),
      })),
      this.filters.value().queue,
    ),
  );

  protected readonly typeOptions = computed<readonly HxOption[]>(() =>
    this.withCurrent(
      KNOWN_TASK_TYPES.map((type) => ({ value: type, label: taskTypeLabel(type) })),
      this.filters.value().task_type,
    ),
  );

  protected readonly clientChoices = computed<readonly HxOption[]>(() =>
    this.withCurrent(this.clients.options(), this.filters.value().client_id),
  );

  protected readonly emptyMessage = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhuma tarefa corresponde aos filtros aplicados.'
      : 'Nenhuma tarefa foi enfileirada ainda. Elas aparecem quando houver importações ou exportações.',
  );

  protected readonly columns: readonly HxColumn<Task>[] = [
    { key: 'task_type', label: 'Tipo', value: (task) => taskTypeLabel(task.task_type) },
    { key: 'queue', label: 'Fila', value: (task) => queueLabel(task.queue) },
    { key: 'client', label: 'Cliente', width: '170px', value: (task) => task.client_name ?? '—' },
    { key: 'status', label: 'Situação', value: (task) => statusLabel(task.status) },
    { key: 'attempts', label: 'Tentativas', mono: true, value: (task) => attemptsLabel(task) },
    { key: 'last_error', label: 'Último erro', value: (task) => summarizeError(task.last_error) || '—' },
    { key: 'created_at', label: 'Criada', mono: true, value: (task) => formatDateTime(task.created_at) },
    { key: 'started_at', label: 'Iniciada', mono: true, value: (task) => formatDateTime(task.started_at) },
    { key: 'finished_at', label: 'Concluída', mono: true, value: (task) => formatDateTime(task.finished_at) },
    { key: 'duration', label: 'Duração', align: 'right', value: (task) => taskDuration(task, this.now()) },
  ];

  protected readonly rowKey = (task: Task): string => task.id;

  private readonly poller = new Poller({
    intervalMs: POLL_MS,
    isVisible: () => this.visible(),
    tick: () => this.refresh(),
  });

  constructor() {
    effect(() => {
      const params = this.query();
      untracked(() => this.list.reload(params));
    });
    effect(() => {
      const value = this.queues.value();
      if (value) {
        untracked(() => this.lastQueues.set(value));
      }
    });
    // A sondagem só existe enquanto há tarefa visível que ainda pode mudar sozinha.
    effect(() => this.poller.sync(this.active()));

    const onVisibility = (): void => {
      const visible = document.visibilityState === 'visible';
      this.visible.set(visible);
      if (visible && this.active()) {
        this.refresh();
      }
    };
    document.addEventListener('visibilitychange', onVisibility);
    inject(DestroyRef).onDestroy(() => {
      this.poller.stop();
      document.removeEventListener('visibilitychange', onVisibility);
    });
  }

  protected label = statusLabel;
  protected state = statusState;
  protected typeName = taskTypeLabel;
  protected queueName = queueLabel;
  protected attempts = attemptsLabel;
  protected explain = stateExplanation;
  protected duration = (seconds: number | null): string => formatDuration(seconds);
  protected count = (value: number | undefined): string => formatCount(value ?? 0);
  protected errorSummary = (error: string): string => summarizeError(error);

  protected schedule(task: Task): string | null {
    const info = scheduleInfo(task, this.now());
    // Na tabela, "aguardando worker" é o próprio estado; só vale a nota quando há data a informar.
    return info.kind === 'waiting' ? null : info.text;
  }

  protected actions(task: Task): { retry: boolean; cancel: boolean } {
    return allowedActions(task, this.canManage);
  }

  protected hasPayload(task: Task): boolean {
    return 'payload' in task && task.payload !== undefined;
  }

  protected facts(task: Task): readonly HxKeyValueItem[] {
    return [
      { label: 'Identificador', value: task.id, mono: true, copy: true },
      { label: 'Tipo', value: task.task_type, mono: true },
      { label: 'Fila', value: `${queueLabel(task.queue)} (${task.queue})` },
      { label: 'Cliente', value: task.client_name, hint: task.client_id ? undefined : 'Tarefa sem cliente associado' },
      { label: 'Tentativas', value: attemptsLabel(task), mono: true },
      { label: 'Prioridade', value: String(task.priority), mono: true },
      { label: 'Criada em', value: formatDateTime(task.created_at, '') },
      { label: 'Iniciada em', value: formatDateTime(task.started_at, ''), hint: task.started_at ? undefined : 'Ainda não iniciada' },
      { label: 'Concluída em', value: formatDateTime(task.finished_at, '') },
      { label: 'Duração', value: taskDuration(task, this.now()) },
      { label: 'Atribuída a', value: task.assigned_to?.full_name ?? null },
      { label: 'Prazo', value: formatDateTime(task.due_date, '') },
      { label: 'Atualizada em', value: formatDateTime(task.updated_at, '') },
    ];
  }

  protected onStatus(status: TaskStatus): void {
    this.filters.set({ status: toggleStatus(this.filters.value().status, status) });
  }

  protected drill(queue: string, status: TaskStatus): void {
    this.filters.set({ queue, status });
  }

  protected open(task: Task): void {
    this.filters.set({ open: task.id });
  }

  protected close(): void {
    this.filters.set({ open: '' });
  }

  protected reloadAll(): void {
    this.now.set(Date.now());
    this.list.reload();
    this.queuesTick.update((tick) => tick + 1);
    if (this.filters.value().open !== '') {
      this.detail.reload();
    }
  }

  protected ask(action: 'retry' | 'cancel', task: Task): void {
    this.pending.set({ action, task });
  }

  protected confirmMessage(action: 'retry' | 'cancel', task: Task): string {
    const name = taskTypeLabel(task.task_type);
    return action === 'retry'
      ? `Devolver "${name}" à fila? As tentativas são zeradas e o erro atual sai da tarefa (fica preservado na trilha de auditoria).`
      : `Cancelar "${name}" antes que um worker a execute? A tarefa passa a "falhou" com o seu nome como motivo; depois pode ser reprocessada.`;
  }

  protected run(): void {
    const ask = this.pending();
    if (!ask || this.acting()) {
      return;
    }
    this.pending.set(null);
    this.acting.set(true);
    this.api.post<Task>(`/tasks/${ask.task.id}/${ask.action}`, {}, { silent: true }).subscribe({
      next: (task) => {
        this.acting.set(false);
        this.toast.push(ask.action === 'retry' ? 'Tarefa devolvida à fila.' : 'Tarefa cancelada.', 'ok');
        this.apply(task);
      },
      error: (error: unknown) => {
        this.acting.set(false);
        const problem = problemOf(error);
        if (problem.status === 409) {
          // O worker agiu antes: relê a tarefa para mostrar a situação real e explicar a recusa.
          this.api.get<Task>(`/tasks/${ask.task.id}`, undefined, { silent: true }).subscribe({
            next: (task) => {
              this.toast.push(conflictMessage(ask.action, task.status), 'warn', 9000);
              this.apply(task);
            },
            error: () => {
              this.toast.push(conflictMessage(ask.action, null), 'warn', 9000);
              this.reloadAll();
            },
          });
          return;
        }
        this.toast.push(problem.detail, 'hot');
      },
    });
  }

  /** Aplica o estado novo de uma tarefa à lista, ao painel e às contagens das filas. */
  private apply(task: Task): void {
    this.now.set(Date.now());
    this.list.replace(task);
    if (this.filters.value().open === task.id) {
      this.detail.set(task);
    }
    this.queuesTick.update((tick) => tick + 1);
  }

  /** Atualização automática: relê a primeira página sem trocar a tabela por esqueleto. */
  private refresh(): void {
    if (this.list.loading() || this.list.loadingMore()) {
      return;
    }
    const params = this.query();
    const limit = Math.min(MAX_LIMIT, Math.max(PAGE_SIZE, this.list.items().length));
    this.api.get<Collection<Task>>('/tasks', { ...params, limit }, { silent: true }).subscribe({
      next: (response) => {
        if (!sameQuery(params, this.query()) || this.list.loading()) {
          return;
        }
        const plan = planRefresh(this.list.items(), response.data ?? [], limit);
        if (plan.prepend.length > 0) {
          // Tarefa nova entra no topo: recarregar é o único jeito de manter a ordem e o cursor coerentes.
          this.list.reload();
        } else {
          plan.replace.forEach((task) => this.list.replace(task));
          plan.remove.forEach((id) => this.list.remove(id));
        }
        this.now.set(Date.now());
        const open = this.filters.value().open;
        const shown = plan.replace.find((task) => task.id === open);
        if (shown && this.detail.value() && this.detail.value()?.status !== shown.status) {
          this.detail.reload();
        }
      },
      error: () => {
        // Falha da sondagem não interrompe a tela; a próxima rodada tenta de novo.
      },
    });
    this.queuesTick.update((tick) => tick + 1);
  }

  private withCurrent(options: readonly HxOption[], current: string): readonly HxOption[] {
    return current === '' || options.some((option) => option.value === current)
      ? options
      : [...options, { value: current, label: current }];
  }
}
