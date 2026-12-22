import { Component, computed, effect, inject, signal, untracked } from '@angular/core';

import { ApiService, Collection, apiResource, cursorList } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxCard,
  HxCell,
  HxCheckbox,
  HxColumn,
  HxCopy,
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
  HxSearch,
  HxSegmented,
  HxSelect,
  HxSkeleton,
  formatDateTime,
  formatTime,
  routeFilters,
} from '../../ui';
import { clientOptions } from '../tasks/client-options';
import { DiffRow, changedOnly, diffKindLabel, diffValues, summarizeDiff } from './log-diff';
import {
  ActivityLog,
  ActivityLogDetail,
  KNOWN_ENTITY_TYPES,
  LOG_FILTER_DEFAULTS,
  actionLabel,
  actionOptions,
  actorLabel,
  actorTypeLabel,
  entityLabel,
  isKnownAction,
  isUuid,
  logQuery,
  sameQuery,
} from './logs.model';

interface UserRef {
  id: string;
  full_name: string;
  email: string;
}

@Component({
  selector: 'app-logs',
  imports: [
    HxPageHeader, HxCard, HxFilterBar, HxSelect, HxSearch, HxDateRange, HxDataTable, HxCell, HxCopy, HxLoadMore,
    HxDrawer, HxKeyValue, HxJsonView, HxSegmented, HxCheckbox, HxEmpty, HxError, HxSkeleton,
  ],
  template: `
    <hx-page-header
      eyebrow="Operação"
      title="Logs"
      lead="Trilha de auditoria: quem fez o quê, em qual registro e quando. Somente leitura — os registros são imutáveis e não podem ser editados nem apagados por esta tela nem pela API."
    >
      <button type="button" class="ghost compact" [disabled]="list.loading()" (click)="list.reload()">Atualizar</button>
    </hx-page-header>

    <hx-card>
      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <hx-select label="Entidade" [options]="entityOptions()" placeholder="Todas"
                   [value]="filters.value().entity_type" (valueChange)="filters.set({ entity_type: $event })" />
        <hx-search label="Id da entidade" placeholder="Id da entidade"
                   [value]="filters.value().entity_id" (valueChange)="filters.set({ entity_id: $event })" />
        <hx-select label="Ação" [options]="actionChoices()" placeholder="Todas"
                   [value]="filters.value().action" (valueChange)="filters.set({ action: $event })" />
        @if (actors().length > 0) {
          <hx-select label="Ator" [options]="actorChoices()" placeholder="Todos"
                     [value]="filters.value().actor_user_id" (valueChange)="filters.set({ actor_user_id: $event })" />
        } @else {
          <hx-search label="Id do ator" placeholder="Id do usuário ator"
                     [value]="filters.value().actor_user_id" (valueChange)="filters.set({ actor_user_id: $event })" />
        }
        @if (clients.available()) {
          <hx-select label="Cliente" [options]="clientChoices()" placeholder="Todos" [loading]="clients.loading()"
                     [hint]="clients.partial() ? 'Lista limitada aos 200 primeiros clientes.' : null"
                     [value]="filters.value().client_id" (valueChange)="filters.set({ client_id: $event })" />
        }
        <hx-date-range [from]="filters.value().date_from" [to]="filters.value().date_to"
                       (fromChange)="filters.set({ date_from: $event })" (toChange)="filters.set({ date_to: $event })" />
      </hx-filter-bar>

      @if (ignoredActor()) {
        <p class="alert warn" role="status">O id de ator informado não é um UUID válido e foi ignorado na consulta.</p>
      }
      @if (trailOf(); as trail) {
        <p class="micro trail">Trilha do registro: {{ trail }}</p>
      }

      <hx-data-table
        [columns]="columns" [rows]="list.items()" [rowKey]="rowKey" [serverSide]="true"
        [loading]="list.loading()" [error]="list.error()?.detail ?? null"
        [clickable]="true" (rowClick)="open($event)"
        emptyLabel="Nenhum registro"
        [emptyMessage]="emptyMessage()"
      >
        <ng-template hxCell="action" [hxCellOf]="list.items()" let-row>
          <span class="block">{{ action(row.action) }}</span>
          @if (known(row.action)) {
            <span class="mono micro">{{ row.action }}</span>
          }
        </ng-template>
        <ng-template hxCell="entity" [hxCellOf]="list.items()" let-row>
          <span class="block">{{ entity(row.entity_type) }}</span>
          @if (row.entity_id) {
            <span (click)="$event.stopPropagation()" (keydown)="$event.stopPropagation()">
              <hx-copy [value]="row.entity_id" [truncate]="17" label="Copiar id da entidade" />
            </span>
          }
        </ng-template>
        <ng-template hxCell="request_id" [hxCellOf]="list.items()" let-row>
          @if (row.request_id) {
            <span (click)="$event.stopPropagation()" (keydown)="$event.stopPropagation()">
              <hx-copy [value]="row.request_id" [truncate]="13" label="Copiar request_id" />
            </span>
          } @else {
            <span class="micro" title="Não informado">—</span>
          }
        </ng-template>
      </hx-data-table>

      <hx-load-more
        [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
        [error]="list.moreError()?.detail ?? null" noun="registro(s)" (more)="list.loadMore()"
      />
    </hx-card>

    @if (filters.value().open) {
      <hx-drawer title="Registro de auditoria" (closed)="close()">
        @if (detail.loading() && !detail.value()) {
          <hx-skeleton [count]="6" />
        } @else if (detail.error(); as problem) {
          <hx-error [title]="problem.title" [detail]="problem.detail">
            <button type="button" class="ghost compact" (click)="detail.reload()">Tentar de novo</button>
          </hx-error>
        } @else if (detail.value(); as log) {
          <div class="stack">
            <header>
              <h2>{{ action(log.action) }}</h2>
              <p class="micro">Registro imutável da trilha de auditoria · somente leitura</p>
            </header>

            <hx-key-value [items]="facts(log)" [columns]="2" />

            <section class="stack">
              <div class="cluster between">
                <p class="eyebrow">Antes × depois</p>
                <hx-segmented label="Modo de exibição" [options]="modes" [(value)]="mode" />
              </div>

              @if (!log.has_details) {
                <p class="micro">Este registro não guarda estado anterior nem posterior: a ação não alterou um documento (por exemplo, login ou download).</p>
              } @else if (mode() === 'json') {
                <hx-json-view [value]="log.before" label="before · estado anterior" [expandDepth]="2" />
                <hx-json-view [value]="log.after" label="after · estado posterior" [expandDepth]="2" />
              } @else {
                <div class="cluster between">
                  <p class="micro" aria-live="polite">{{ diffSummary() }}</p>
                  <hx-checkbox label="Só o que mudou" [(checked)]="onlyChanges" />
                </div>
                @if (log.before === null) {
                  <p class="micro">Sem estado anterior: o registro foi criado nesta ação.</p>
                } @else if (log.after === null) {
                  <p class="micro">Sem estado posterior: o registro foi removido nesta ação.</p>
                }
                @if (rows().length === 0) {
                  <p class="micro">{{ onlyChanges() ? 'Nenhum campo mudou entre o antes e o depois.' : 'Nenhum campo registrado.' }}</p>
                } @else {
                  <div class="diff-wrap" tabindex="0" role="region" aria-label="Comparação campo a campo">
                    <table class="diff">
                      <thead>
                        <tr>
                          <th scope="col">Campo</th>
                          <th scope="col">Antes</th>
                          <th scope="col">Depois</th>
                        </tr>
                      </thead>
                      <tbody>
                        @for (row of rows(); track row.path) {
                          <tr [attr.data-kind]="row.kind">
                            <th scope="row">
                              <span class="mono path">{{ row.path || '(valor)' }}</span>
                              <span class="kind micro"><i class="dot" [class]="dotClass(row)" aria-hidden="true"></i>{{ kindLabel(row) }}</span>
                            </th>
                            <td class="mono" [class.gone]="row.kind === 'removed' || row.kind === 'changed'">
                              @if (row.before === null) {
                                <span class="absent" title="O campo não existia">—</span>
                              } @else {
                                {{ row.before }}
                              }
                            </td>
                            <td class="mono">
                              @if (row.after === null) {
                                <span class="absent" title="O campo deixou de existir">—</span>
                              } @else {
                                {{ row.after }}
                              }
                            </td>
                          </tr>
                        }
                      </tbody>
                    </table>
                  </div>
                }
                <p class="micro">Campos sensíveis (senhas, segredos, tokens, número de conta) nunca são gravados na trilha.</p>
              }
            </section>
          </div>
        } @else {
          <hx-empty label="Registro não encontrado" message="O registro não existe ou está fora do seu escopo." />
        }
      </hx-drawer>
    }
  `,
  styles: `
    .block {
      display: block;
    }

    .trail {
      margin-bottom: var(--s-3);
    }

    h2 {
      margin: 0 0 4px;
      font-size: 18px;
      font-weight: 500;
      color: var(--fg);
    }

    p {
      margin: 0;
    }

    .between {
      justify-content: space-between;
    }

    .diff-wrap {
      overflow: auto;
      max-height: 460px;
      border: 1px solid var(--line);
      border-radius: var(--r-grid);
    }

    .diff {
      width: 100%;
      border-collapse: collapse;
      font-size: 12px;
    }

    .diff th,
    .diff td {
      padding: 8px 10px;
      text-align: left;
      vertical-align: top;
      border-bottom: 1px solid var(--line);
      overflow-wrap: anywhere;
      color: var(--fg-body);
    }

    .diff thead th {
      font-size: 9.5px;
      letter-spacing: 0.2em;
      text-transform: uppercase;
      color: var(--fg-label);
      font-weight: 500;
    }

    .diff tbody th {
      font-weight: 400;
      color: var(--fg);
    }

    tr[data-kind='changed'] td,
    tr[data-kind='added'] td,
    tr[data-kind='removed'] td {
      color: var(--fg);
      background: color-mix(in srgb, var(--fg) 4%, transparent);
    }

    td.gone {
      text-decoration: line-through;
      text-decoration-color: var(--fg-label);
    }

    .absent {
      color: var(--fg-label);
    }

    .path {
      display: block;
    }

    .kind {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      margin-top: 4px;
      white-space: nowrap;
    }

    .diff thead th {
      white-space: nowrap;
    }

    .diff th:first-child {
      width: 38%;
    }
  `,
})
export class Logs {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);

  protected readonly clients = clientOptions();
  protected readonly filters = routeFilters(LOG_FILTER_DEFAULTS, { ignoreInCount: ['open'] });
  private readonly query = computed(() => logQuery(this.filters.value()), { equal: sameQuery });

  protected readonly list = cursorList<ActivityLog, Record<string, string>>((params, cursor) =>
    this.api.get<Collection<ActivityLog>>('/activity-logs', { ...params, cursor, limit: 50 }),
  );

  protected readonly detail = apiResource({
    params: () => {
      const id = this.filters.value().open;
      return isUuid(id) ? id : undefined;
    },
    load: (id) => this.api.get<ActivityLogDetail>(`/activity-logs/${id}`),
  });

  protected readonly actors = signal<readonly HxOption[]>([]);
  protected readonly mode = signal('diff');
  protected readonly onlyChanges = signal(true);

  protected readonly modes: readonly HxOption[] = [
    { value: 'diff', label: 'Comparação' },
    { value: 'json', label: 'JSON bruto' },
  ];

  private readonly allActions = actionOptions();

  protected readonly entityOptions = computed<readonly HxOption[]>(() =>
    this.withCurrent(
      KNOWN_ENTITY_TYPES.map((type) => ({ value: type, label: entityLabel(type) })),
      this.filters.value().entity_type,
    ),
  );
  protected readonly actionChoices = computed<readonly HxOption[]>(() =>
    this.withCurrent(this.allActions, this.filters.value().action, (value) => `Prefixo "${value}"`),
  );
  protected readonly actorChoices = computed<readonly HxOption[]>(() =>
    this.withCurrent(this.actors(), this.filters.value().actor_user_id),
  );
  protected readonly clientChoices = computed<readonly HxOption[]>(() =>
    this.withCurrent(this.clients.options(), this.filters.value().client_id),
  );

  protected readonly ignoredActor = computed(() => {
    const value = this.filters.value().actor_user_id.trim();
    return value !== '' && !isUuid(value);
  });

  protected readonly trailOf = computed(() => {
    const { entity_type: type, entity_id: id } = this.filters.value();
    return type !== '' && id !== '' ? `${entityLabel(type)} ${id}` : null;
  });

  protected readonly emptyMessage = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhum registro da trilha corresponde aos filtros aplicados.'
      : 'Nenhuma ação foi registrada na trilha de auditoria dentro do seu escopo.',
  );

  private readonly allRows = computed<DiffRow[]>(() => {
    const log = this.detail.value();
    return log ? diffValues(log.before, log.after) : [];
  });
  protected readonly rows = computed(() => (this.onlyChanges() ? changedOnly(this.allRows()) : this.allRows()));
  protected readonly diffSummary = computed(() => {
    const summary = summarizeDiff(this.allRows());
    return `${summary.changed} alterado(s) · ${summary.added} adicionado(s) · ${summary.removed} removido(s) · ${summary.unchanged} igual(is)`;
  });

  protected readonly columns: readonly HxColumn<ActivityLog>[] = [
    { key: 'occurred_at', label: 'Quando', mono: true, value: (log) => `${formatDateTime(log.occurred_at)}:${formatTime(log.occurred_at).slice(6)}` },
    { key: 'actor', label: 'Ator', value: (log) => actorLabel(log) },
    { key: 'action', label: 'Ação', value: (log) => actionLabel(log.action) },
    { key: 'entity', label: 'Entidade', value: (log) => `${entityLabel(log.entity_type)} ${log.entity_id ?? ''}`.trim() },
    { key: 'client', label: 'Cliente', value: (log) => log.client_name ?? '—' },
    { key: 'ip', label: 'IP', mono: true, value: (log) => log.ip ?? '—' },
    { key: 'request_id', label: 'Request ID', value: (log) => log.request_id ?? '—' },
  ];

  protected readonly rowKey = (log: ActivityLog): string => log.id;

  constructor() {
    effect(() => {
      const params = this.query();
      untracked(() => this.list.reload(params));
    });
    if (this.auth.can('users.read')) {
      this.api.get<{ data: UserRef[] | null }>('/users', undefined, { silent: true }).subscribe({
        next: (response) =>
          this.actors.set((response.data ?? []).map((user) => ({ value: user.id, label: user.full_name || user.email }))),
        error: () => this.actors.set([]),
      });
    }
  }

  protected action = actionLabel;
  protected known = isKnownAction;
  protected entity = entityLabel;
  protected kindLabel = (row: DiffRow): string => diffKindLabel(row.kind);

  protected dotClass(row: DiffRow): string {
    return row.kind === 'added' ? 'dot ok' : row.kind === 'removed' ? 'dot hot' : row.kind === 'changed' ? 'dot warn' : 'dot';
  }

  protected facts(log: ActivityLogDetail): readonly HxKeyValueItem[] {
    return [
      { label: 'Identificador', value: log.id, mono: true, copy: true },
      { label: 'Quando', value: `${formatDateTime(log.occurred_at)}:${formatTime(log.occurred_at).slice(6)}` },
      { label: 'Ator', value: actorLabel(log), hint: `Tipo do ator: ${actorTypeLabel(log.actor_type).toLowerCase()}` },
      { label: 'Id do ator', value: log.actor_user_id, mono: true, copy: true },
      { label: 'Ação', value: log.action, mono: true },
      { label: 'Entidade', value: entityLabel(log.entity_type), hint: log.entity_type },
      { label: 'Id da entidade', value: log.entity_id, mono: true, copy: true },
      { label: 'Cliente', value: log.client_name, hint: log.client_id ? log.client_id : 'Ação sem cliente associado' },
      { label: 'IP', value: log.ip, mono: true },
      { label: 'Request ID', value: log.request_id, mono: true, copy: true },
      { label: 'Agente', value: log.user_agent },
    ];
  }

  protected open(log: ActivityLog): void {
    this.filters.set({ open: log.id });
  }

  protected close(): void {
    this.filters.set({ open: '' });
  }

  private withCurrent(
    options: readonly HxOption[],
    current: string,
    label: (value: string) => string = (value) => value,
  ): readonly HxOption[] {
    return current === '' || options.some((option) => option.value === current)
      ? options
      : [...options, { value: current, label: label(current) }];
  }
}
