import { Component, computed, effect, inject, signal, untracked } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiService, Collection, cursorList, problemOf } from '../../core/api';
import { NotificationsService } from '../../core/notifications/notifications.service';
import {
  HxCard,
  HxCheckbox,
  HxConfirm,
  HxEmpty,
  HxError,
  HxFilterBar,
  HxLoadMore,
  HxOption,
  HxPageHeader,
  HxSelect,
  HxSkeleton,
  HxStatus,
  ToastService,
  formatDateTime,
  formatTime,
  routeFilters,
} from '../../ui';
import {
  LinkTarget,
  NOTIFICATION_FILTER_DEFAULTS,
  NotificationItem,
  NotificationsMeta,
  SEVERITIES,
  groupByDay,
  linkTarget,
  notificationQuery,
  severityLabel,
  severityState,
  unreadAfterMark,
  unreadSummary,
} from './notifications.model';

@Component({
  selector: 'app-notifications',
  imports: [
    RouterLink, HxPageHeader, HxCard, HxFilterBar, HxSelect, HxCheckbox, HxStatus, HxLoadMore, HxConfirm,
    HxEmpty, HxError, HxSkeleton,
  ],
  template: `
    <hx-page-header
      eyebrow="Operação"
      title="Notificações"
      lead="Avisos endereçados a você e avisos coletivos dos clientes do seu escopo."
    >
      <span class="micro" aria-live="polite">{{ summary() }}</span>
      <button type="button" class="ghost compact" [disabled]="marking() || unread() === 0 || list.loading()" (click)="confirmAll.set(true)">
        Marcar todas como lidas
      </button>
    </hx-page-header>

    <p class="alert cold note">
      Notificações coletivas não têm destinatário individual: quando alguém marca uma delas como lida, ela passa a
      constar como lida para todas as pessoas que a enxergam. Notificações pessoais só mudam para você.
    </p>

    <hx-card>
      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <hx-select label="Severidade" [options]="severityOptions" placeholder="Todas"
                   [value]="filters.value().severity" (valueChange)="filters.set({ severity: $event })" />
        <hx-checkbox label="Somente não lidas" [checked]="filters.value().unread === 'true'"
                     (checkedChange)="filters.set({ unread: $event ? 'true' : '' })" />
      </hx-filter-bar>

      @if (list.loading()) {
        <hx-skeleton [count]="5" />
      } @else if (list.error(); as problem) {
        <hx-error [title]="problem.title" [detail]="problem.detail">
          <button type="button" class="ghost compact" (click)="list.reload()">Tentar de novo</button>
        </hx-error>
      } @else if (list.isEmpty()) {
        <hx-empty [label]="emptyLabel()" [message]="emptyMessage()" />
      } @else {
        @for (group of groups(); track group.day) {
          <section class="day" [attr.aria-label]="'Notificações de ' + group.label">
            <h2 class="eyebrow">{{ group.label }}</h2>
            <ul>
              @for (item of group.items; track item.id) {
                <li [class.unread]="!item.read_at">
                  <div class="main">
                    <div class="cluster">
                      <hx-status [label]="severity(item.severity)" [state]="state(item.severity)" />
                      @if (!item.user_id) {
                        <span class="tag grid" title="Sem destinatário individual: lida por uma pessoa, lida para todas">coletiva</span>
                      }
                      @if (item.client_name) {
                        <span class="micro">{{ item.client_name }}</span>
                      }
                      <span class="mono micro" [title]="dateTime(item.created_at)">{{ time(item.created_at) }}</span>
                    </div>
                    <p class="title">{{ item.title }}</p>
                    @if (item.body) {
                      <p class="body">{{ item.body }}</p>
                    }
                    <p class="mono micro">{{ item.kind }}</p>
                  </div>
                  <div class="cluster actions">
                    @if (target(item); as to) {
                      @if (to.kind === 'internal') {
                        <a class="btn ghost compact" [routerLink]="to.path" [queryParams]="to.queryParams"
                           [fragment]="to.fragment ?? undefined" (click)="markOnOpen(item)">Abrir</a>
                      } @else {
                        <a class="btn ghost compact" [href]="to.href" target="_blank" rel="noopener noreferrer"
                           (click)="markOnOpen(item)">Abrir link externo</a>
                      }
                    }
                    @if (item.read_at) {
                      <span class="micro">lida em {{ dateTime(item.read_at) }}</span>
                    } @else {
                      <button type="button" class="ghost compact" [disabled]="busyId() === item.id" (click)="mark(item)">
                        Marcar como lida
                      </button>
                    }
                  </div>
                </li>
              }
            </ul>
          </section>
        }
        <hx-load-more
          [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
          [error]="list.moreError()?.detail ?? null" noun="notificação(ões)" (more)="list.loadMore()"
        />
      }
    </hx-card>

    @if (confirmAll()) {
      <hx-confirm
        title="Marcar todas como lidas"
        [message]="confirmAllMessage()"
        confirmLabel="Marcar todas"
        (confirmed)="markAll()"
        (cancelled)="confirmAll.set(false)"
      />
    }
  `,
  styles: `
    .note {
      margin-bottom: var(--s-5);
    }

    .day + .day {
      margin-top: var(--s-6);
    }

    ul {
      list-style: none;
      margin: var(--s-3) 0 0;
      padding: 0;
    }

    li {
      display: flex;
      align-items: flex-start;
      justify-content: space-between;
      gap: var(--s-4);
      flex-wrap: wrap;
      padding: var(--s-4) var(--s-3);
      border-bottom: 1px solid var(--line);
      border-left: 2px solid transparent;
    }

    li.unread {
      border-left-color: var(--fg);
    }

    .main {
      display: flex;
      flex-direction: column;
      gap: 6px;
      flex: 1;
      min-width: min(100%, 280px);
    }

    p {
      margin: 0;
    }

    .title {
      font-size: 14.5px;
      color: var(--fg-body);
    }

    .unread .title {
      color: var(--fg);
      font-weight: 500;
    }

    .body {
      font-size: 13px;
      color: var(--fg-body);
      white-space: pre-line;
      overflow-wrap: anywhere;
    }

    .actions {
      flex: none;
    }
  `,
})
export class Notifications {
  private readonly api = inject(ApiService);
  private readonly toast = inject(ToastService);
  private readonly bell = inject(NotificationsService);

  protected readonly filters = routeFilters(NOTIFICATION_FILTER_DEFAULTS);

  protected readonly list = cursorList<NotificationItem, Record<string, string>, NotificationsMeta>((params, cursor) =>
    this.api.get<Collection<NotificationItem, NotificationsMeta>>('/notifications', { ...params, cursor, limit: 50 }),
  );

  /** Não lidas do usuário (ignora filtros); `null` enquanto a API não informou. */
  protected readonly unread = signal<number | null>(null);
  protected readonly busyId = signal<string | null>(null);
  protected readonly marking = signal(false);
  protected readonly confirmAll = signal(false);

  protected readonly groups = computed(() => groupByDay(this.list.items()));
  protected readonly summary = computed(() => unreadSummary(this.unread()));

  protected readonly severityOptions: readonly HxOption[] = SEVERITIES.map((value) => ({ value, label: severityLabel(value) }));

  protected readonly emptyLabel = computed(() => (this.filters.activeCount() > 0 ? 'Nada com estes filtros' : 'Nenhuma notificação'));
  protected readonly emptyMessage = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhuma notificação corresponde aos filtros aplicados.'
      : 'Você não recebeu nenhuma notificação até agora. Elas são emitidas pelo sistema quando há algo a avisar; nada é exibido antes de existir.',
  );

  protected readonly confirmAllMessage = computed(() => {
    const count = this.unread();
    const many = count === null ? 'todas as notificações não lidas' : count === 1 ? '1 notificação não lida' : `${count} notificações não lidas`;
    return `Marcar ${many} como lidas? Isso vale para todas as suas não lidas, não só para as exibidas com os filtros atuais; as coletivas passam a constar como lidas para todas as pessoas.`;
  });

  constructor() {
    effect(() => {
      const params = notificationQuery(this.filters.value());
      untracked(() => this.list.reload(params));
    });
    effect(() => {
      const count = this.list.meta()?.unread_count;
      if (typeof count === 'number') {
        untracked(() => this.unread.set(count));
      }
    });
  }

  protected severity = severityLabel;
  protected state = severityState;
  protected time = (value: string): string => formatTime(value).slice(0, 5);
  protected dateTime = (value: string): string => formatDateTime(value);
  protected target = (item: NotificationItem): LinkTarget | null => linkTarget(item.link);

  /** Abrir o destino conta como leitura; a navegação não espera a resposta. */
  protected markOnOpen(item: NotificationItem): void {
    if (!item.read_at) {
      this.mark(item, true);
    }
  }

  protected mark(item: NotificationItem, quiet = false): void {
    if (this.busyId() === item.id) {
      return;
    }
    const wasUnread = !item.read_at;
    this.busyId.set(item.id);
    this.api.post<NotificationItem>(`/notifications/${item.id}/read`, {}, { silent: quiet }).subscribe({
      next: (updated) => {
        this.busyId.set(null);
        this.list.replace(updated);
        this.unread.update((count) => unreadAfterMark(count, wasUnread));
        this.bell.refresh(true);
      },
      error: (error: unknown) => {
        this.busyId.set(null);
        if (!quiet) {
          this.toast.push(problemOf(error).detail, 'hot');
        }
      },
    });
  }

  protected markAll(): void {
    this.confirmAll.set(false);
    if (this.marking()) {
      return;
    }
    this.marking.set(true);
    this.api.post<{ updated: number }>('/notifications/read-all').subscribe({
      next: (result) => {
        this.marking.set(false);
        const updated = typeof result?.updated === 'number' ? result.updated : null;
        this.toast.push(
          updated === null
            ? 'Notificações marcadas como lidas.'
            : updated === 0
              ? 'Não havia notificação não lida.'
              : updated === 1
                ? '1 notificação marcada como lida.'
                : `${updated} notificações marcadas como lidas.`,
          'ok',
        );
        this.list.reload();
        this.bell.refresh(true);
      },
      error: (error: unknown) => {
        this.marking.set(false);
        this.toast.push(problemOf(error).detail, 'hot');
      },
    });
  }
}
