import { Component, computed, inject, input, signal } from '@angular/core';
import { Router, RouterLink } from '@angular/router';

import { ApiService, apiResource, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxBreadcrumb,
  HxCard,
  HxCell,
  HxColumn,
  HxConfirm,
  HxCrumb,
  HxDataTable,
  HxDateRange,
  HxEmpty,
  HxError,
  HxKeyValue,
  HxKeyValueItem,
  HxKeyValueRow,
  HxLineChart,
  HxModal,
  HxMoney,
  HxPageHeader,
  HxPermission,
  HxSection,
  HxSegmented,
  HxSkeleton,
  ToastService,
  formatCount,
  formatDate,
  formatDateTime,
  formatMoney,
  routeFilters,
} from '../../ui';
import { explainBlocked } from '../clients/shared';
import { AccountForm } from './account-form';
import {
  Account,
  BALANCE_FILTER_DEFAULTS,
  BalanceHistory,
  BalancePoint,
  GRANULARITY_OPTIONS,
  MovementSummary,
  OPENING_BALANCE_NOTE,
  SummaryRow,
  TransactionSummary,
  accountKindLabel,
  accountStatusLabel,
  accountStatusState,
  balanceChart,
  balanceSourceLabel,
  balanceView,
  movementSummaryRows,
  transactionSummaryRows,
} from './account.models';

/** Parâmetros da série de saldo: período vazio não é enviado; período invertido não consulta. */
export function balanceQuery(filters: typeof BALANCE_FILTER_DEFAULTS): Record<string, string> | null {
  if (filters.date_from !== '' && filters.date_to !== '' && filters.date_from > filters.date_to) {
    return null;
  }
  const query: Record<string, string> = { granularity: filters.granularity === 'month' ? 'month' : 'day' };
  if (filters.date_from !== '') {
    query['date_from'] = filters.date_from;
  }
  if (filters.date_to !== '') {
    query['date_to'] = filters.date_to;
  }
  return query;
}

@Component({
  selector: 'app-account-detail',
  imports: [
    RouterLink, HxBreadcrumb, HxPageHeader, HxCard, HxSection, HxKeyValue, HxKeyValueRow, HxBadge, HxMoney,
    HxDateRange, HxSegmented, HxLineChart, HxDataTable, HxCell, HxEmpty, HxError, HxSkeleton, HxConfirm, HxModal,
    HxPermission, AccountForm,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (account.value(); as a) {
      <hx-page-header eyebrow="Conta financeira" [title]="a.display_name" [lead]="a.institution_name + ' · ' + kindLabel(a.kind)">
        <hx-badge [label]="statusLabel(a.status)" [state]="statusState(a.status)" />
        <ng-container *hxPermission="'accounts.write'">
          <button type="button" class="ghost compact" (click)="editing.set(true)">Editar</button>
          <button type="button" class="ghost compact" [disabled]="busy()" (click)="deleting.set(true)">Excluir</button>
        </ng-container>
      </hx-page-header>

      <nav class="cluster shortcuts" aria-label="Atalhos da conta">
        <ng-container *hxPermission="'transactions.read'">
          <a class="btn ghost compact" routerLink="/movimentacoes" [queryParams]="{ financial_account_id: a.id }">Movimentações</a>
          <a class="btn ghost compact" routerLink="/extratos" [queryParams]="{ financial_account_id: a.id }">Extratos</a>
          <a class="btn ghost compact" routerLink="/transacoes" [queryParams]="{ financial_account_id: a.id }">Transações</a>
        </ng-container>
        <a *hxPermission="'ingestion.import'" class="btn primary compact" routerLink="/importacao"
           [queryParams]="{ financial_account_id: a.id, company_id: a.company_id }">Importar extrato</a>
      </nav>

      <hx-section label="Dados da conta">
        <hx-card>
          <hx-key-value [items]="facts()" [columns]="3">
            <hx-kv label="Saldo inicial">
              <hx-money [value]="a.opening_balance" [currency]="a.currency"
                        absentReason="Saldo inicial não cadastrado: nenhum saldo é presumido" />
              @if (a.opening_balance !== null) {
                <span class="micro"> em {{ date(a.opening_balance_date) }}</span>
              }
            </hx-kv>
          </hx-key-value>
          @if (a.opening_balance === null) {
            <p class="note micro">{{ balanceNote }}</p>
          }
          <p class="link">
            <a class="btn ghost compact" [routerLink]="['/empresas', a.company_id]">Abrir empresa</a>
          </p>
        </hx-card>
      </hx-section>

      <hx-section label="Histórico de saldo">
        <hx-card>
          <div class="cluster controls">
            <hx-date-range #range [from]="period.value().date_from" [to]="period.value().date_to"
                           (fromChange)="period.set({ date_from: $event })" (toChange)="period.set({ date_to: $event })" />
            <hx-segmented label="Granularidade" [options]="granularities" [value]="period.value().granularity"
                          (valueChange)="period.set({ granularity: $event })" />
            @if (period.activeCount() > 0) {
              <button type="button" class="ghost compact" (click)="period.reset()">Limpar período</button>
            }
          </div>

          @if (history.value(); as h) {
            @switch (view()) {
              @case ('unavailable') {
                <hx-empty label="Saldo indisponível" [message]="h.meta.data_completeness.reason ?? 'Não há saldo informado para esta conta.'">
                  <a *hxPermission="'ingestion.import'" class="btn ghost compact" routerLink="/importacao"
                     [queryParams]="{ financial_account_id: a.id, company_id: a.company_id }">Importar extrato</a>
                </hx-empty>
              }
              @default {
                @if (view() === 'computed') {
                  <p class="alert warn" role="note">
                    <strong>Série calculada, não informada.</strong>
                    {{ h.meta.data_completeness.reason }}
                  </p>
                } @else if (h.meta.data_completeness.reason) {
                  <p class="alert cold" role="note">{{ h.meta.data_completeness.reason }}</p>
                }
                <hx-line-chart
                  [title]="'Saldo ao fim do dia · ' + h.meta.currency"
                  [series]="chart().series" [categories]="chart().categories" [currency]="h.meta.currency"
                  [fromZero]="false" categoryLabel="Data" [loading]="history.loading()"
                />
                <hx-data-table [columns]="pointColumns" [rows]="h.data" [rowKey]="pointKey" [pageSize]="10">
                  <ng-template hxCell="balance" [hxCellOf]="h.data" let-row>
                    <hx-money [value]="row.balance" [currency]="row.currency" />
                  </ng-template>
                </hx-data-table>
                @if (h.meta.unreliable_dates?.length) {
                  <p class="alert cold" role="note">
                    {{ h.meta.unreliable_dates!.length }} dia(s) sem saldo confiável ficaram de fora
                    ({{ unreliableDates(h.meta.unreliable_dates!) }}): há lançamentos no mesmo instante com saldos
                    diferentes e a ordem não pôde ser comprovada. O saldo não é presumido.
                  </p>
                }
                <p class="micro">Datas no fuso {{ h.meta.timezone }}. Cada ponto traz a origem do saldo.</p>
              }
            }
          } @else if (!balanceParams()) {
            <hx-empty label="Período inválido" message="A data final não pode ser anterior à inicial. Ajuste o período para consultar." />
          } @else if (history.loading()) {
            <hx-skeleton [count]="5" />
          } @else if (history.error(); as problem) {
            <hx-error [title]="problem.title" [detail]="problem.detail">
              <button type="button" class="ghost compact" (click)="history.reload()">Tentar de novo</button>
            </hx-error>
          }
        </hx-card>
      </hx-section>

      @if (canReadLedger) {
        <hx-section label="Movimentações da conta">
          <hx-card>
            @if (movements.value(); as m) {
              @if (m.count === 0) {
                <hx-empty label="Nenhuma movimentação" message="Nenhuma movimentação de extrato foi importada para esta conta." />
              } @else {
                <p class="micro">{{ count(m.count) }} movimentação(ões). Entradas e saídas não são compensadas; moedas não são somadas.</p>
                <hx-data-table [columns]="summaryColumns" [rows]="movementRows()" [rowKey]="summaryKey" [serverSide]="true">
                  <ng-template hxCell="amount" [hxCellOf]="movementRows()" let-row>
                    <hx-money [value]="row.amount" [currency]="row.currency" />
                  </ng-template>
                </hx-data-table>
              }
            } @else if (movements.loading()) {
              <hx-skeleton [count]="3" />
            } @else if (movements.error(); as problem) {
              <hx-error [title]="problem.title" [detail]="problem.detail">
                <button type="button" class="ghost compact" (click)="movements.reload()">Tentar de novo</button>
              </hx-error>
            }
          </hx-card>
        </hx-section>

        <hx-section label="Transações vinculadas à conta">
          <hx-card>
            @if (transactions.value(); as t) {
              @if (t.count === 0) {
                <hx-empty label="Nenhuma transação" message="Nenhuma transação está vinculada a esta conta." />
              } @else {
                <p class="micro">{{ count(t.count) }} transação(ões). Valor bruto por moeda e sentido, sem soma entre linhas.</p>
                <hx-data-table [columns]="grossColumns" [rows]="transactionRows()" [rowKey]="summaryKey" [serverSide]="true">
                  <ng-template hxCell="amount" [hxCellOf]="transactionRows()" let-row>
                    <hx-money [value]="row.amount" [currency]="row.currency" />
                  </ng-template>
                </hx-data-table>
              }
            } @else if (transactions.loading()) {
              <hx-skeleton [count]="3" />
            } @else if (transactions.error(); as problem) {
              <hx-error [title]="problem.title" [detail]="problem.detail">
                <button type="button" class="ghost compact" (click)="transactions.reload()">Tentar de novo</button>
              </hx-error>
            }
          </hx-card>
        </hx-section>
      }

      @if (editing()) {
        <app-account-form [account]="a" (closed)="editing.set(false)" (saved)="onSaved($event)" />
      }
      @if (deleting()) {
        <hx-confirm
          title="Excluir conta"
          [message]="'Excluir ' + a.display_name + '? A exclusão só é aceita para conta sem movimentação, transação, extrato ou importação; havendo histórico, o servidor recusa e o caminho é encerrar a conta.'"
          confirmLabel="Excluir" [irreversible]="true" (confirmed)="remove(a)" (cancelled)="deleting.set(false)"
        />
      }
      @if (blocked(); as reason) {
        <hx-modal title="Exclusão recusada" (closed)="blocked.set(null)">
          <div class="stack">
            <p class="alert warn" role="alert">{{ reason }}</p>
            <p>Conta com histórico não é excluída. Para tirá-la de uso preservando os lançamentos, mude a situação para "Encerrada".</p>
            <div class="cluster">
              <button type="button" class="ghost" (click)="blocked.set(null)">Fechar</button>
              @if (a.status !== 'closed') {
                <button *hxPermission="'accounts.write'" type="button" class="primary" [disabled]="busy()" (click)="close(a)">
                  Encerrar conta
                </button>
              }
            </div>
          </div>
        </hx-modal>
      }
    } @else if (account.loading()) {
      <hx-skeleton [count]="8" />
    } @else if (notFound()) {
      <hx-empty label="Conta não encontrada" message="A conta não existe ou pertence a um cliente fora da sua carteira.">
        <a class="btn ghost compact" routerLink="/contas">Voltar às contas</a>
      </hx-empty>
    } @else if (account.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail">
        <button type="button" class="ghost compact" (click)="account.reload()">Tentar de novo</button>
      </hx-error>
    }
  `,
  styles: `
    .shortcuts {
      margin-bottom: var(--s-6);
    }

    .controls {
      align-items: flex-end;
      margin-bottom: var(--s-4);
    }

    .alert {
      margin: 0 0 var(--s-4);
    }

    .note,
    p.micro {
      margin: var(--s-3) 0;
      max-width: 80ch;
    }

    .link {
      margin: var(--s-4) 0 0;
    }

    hx-line-chart {
      display: block;
      margin-bottom: var(--s-4);
    }
  `,
})
export class AccountDetail {
  protected unreliableDates(dates: readonly string[]): string {
    const shown = dates.slice(0, 5).map((d) => formatDate(d)).join(', ');
    return dates.length > 5 ? `${shown} e outros` : shown;
  }

  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly toast = inject(ToastService);

  /** Parâmetro de rota `:id`. */
  readonly id = input.required<string>();

  protected readonly canReadLedger = this.auth.can('transactions.read');
  protected readonly granularities = GRANULARITY_OPTIONS;
  protected readonly balanceNote = OPENING_BALANCE_NOTE;

  protected readonly account = apiResource({
    params: () => this.id(),
    load: (id) => this.api.get<Account>(`/financial-accounts/${id}`),
  });

  /** Período e granularidade da série ficam na URL, como os filtros de lista. */
  protected readonly period = routeFilters({ ...BALANCE_FILTER_DEFAULTS }, { ignoreInCount: ['granularity'] });
  protected readonly balanceParams = computed(() => balanceQuery(this.period.value()));

  protected readonly history = apiResource({
    params: () => {
      const query = this.balanceParams();
      return query ? { id: this.id(), query } : undefined;
    },
    load: ({ id, query }) => this.api.get<BalanceHistory>(`/financial-accounts/${id}/balance-history`, query),
  });

  protected readonly movements = apiResource({
    params: () => (this.canReadLedger ? this.id() : undefined),
    load: (id) => this.api.get<MovementSummary>('/financial-movements/summary', { financial_account_id: id }),
  });

  protected readonly transactions = apiResource({
    params: () => (this.canReadLedger ? this.id() : undefined),
    load: (id) => this.api.get<TransactionSummary>('/transactions/summary', { financial_account_id: id }),
  });

  protected readonly editing = signal(false);
  protected readonly deleting = signal(false);
  protected readonly blocked = signal<string | null>(null);
  protected readonly busy = signal(false);

  protected readonly notFound = computed(() => this.account.error()?.status === 404);

  protected readonly crumbs = computed<readonly HxCrumb[]>(() => [
    { label: 'Contas', route: '/contas' },
    { label: this.account.value()?.display_name ?? 'Conta' },
  ]);

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const a = this.account.value();
    if (!a) {
      return [];
    }
    return [
      { label: 'Empresa', value: a.company_name },
      { label: 'Tipo', value: accountKindLabel(a.kind) },
      { label: 'Instituição', value: a.institution_name },
      { label: 'Código da instituição', value: a.institution_code, mono: true },
      { label: 'Agência', value: a.branch, mono: true },
      {
        label: 'Número da conta',
        value: a.account_number_masked,
        mono: true,
        hint: a.account_number_masked ? 'Mascarado: o número completo nunca é exibido.' : undefined,
      },
      { label: 'Moeda', value: a.currency, mono: true },
      { label: 'Situação', value: accountStatusLabel(a.status) },
      { label: 'Cadastrada em', value: formatDateTime(a.created_at) },
      { label: 'Atualizada em', value: formatDateTime(a.updated_at) },
    ];
  });

  protected readonly view = computed(() => {
    const history = this.history.value();
    return history ? balanceView(history) : 'unavailable';
  });
  protected readonly chart = computed(() => balanceChart(this.history.value()));
  protected readonly movementRows = computed(() => movementSummaryRows(this.movements.value()));
  protected readonly transactionRows = computed(() => transactionSummaryRows(this.transactions.value()));

  protected readonly pointColumns: readonly HxColumn<BalancePoint>[] = [
    { key: 'date', label: 'Data', mono: true, sortable: true, value: (p) => formatDate(p.date) },
    { key: 'balance', label: 'Saldo', align: 'right', value: (p) => formatMoney(p.balance, { currency: p.currency }) },
    { key: 'source', label: 'Origem', value: (p) => balanceSourceLabel(p.source) },
  ];

  protected readonly summaryColumns: readonly HxColumn<SummaryRow>[] = [
    { key: 'currency', label: 'Moeda', mono: true, value: (r) => r.currency },
    { key: 'direction', label: 'Sentido', value: (r) => r.directionLabel },
    { key: 'count', label: 'Quantidade', align: 'right', value: (r) => formatCount(r.count) },
    { key: 'amount', label: 'Valor', align: 'right', value: (r) => formatMoney(r.amount, { currency: r.currency }) },
  ];

  protected readonly grossColumns: readonly HxColumn<SummaryRow>[] = this.summaryColumns.map((column) =>
    column.key === 'amount' ? { ...column, label: 'Valor bruto' } : column,
  );

  protected readonly pointKey = (point: BalancePoint): string => point.date;
  protected readonly summaryKey = (row: SummaryRow): string => row.key;
  protected readonly kindLabel = accountKindLabel;
  protected readonly statusLabel = accountStatusLabel;
  protected readonly statusState = accountStatusState;
  protected readonly count = (value: number): string => formatCount(value);
  protected readonly date = (value: string | null): string => formatDate(value);

  protected onSaved(account: Account): void {
    this.editing.set(false);
    this.account.set(account);
    // Saldo inicial e moeda mudam a série calculada.
    this.history.reload();
  }

  protected remove(account: Account): void {
    this.deleting.set(false);
    if (this.busy()) {
      return;
    }
    this.busy.set(true);
    this.api.delete<void>(`/financial-accounts/${account.id}`).subscribe({
      next: () => {
        this.busy.set(false);
        this.toast.push('Conta excluída.', 'ok');
        void this.router.navigate(['/contas']);
      },
      error: (error: unknown) => {
        this.busy.set(false);
        const problem = problemOf(error);
        if (problem.status === 409) {
          this.blocked.set(explainBlocked(problem.detail));
        } else if (problem.status !== 403) {
          this.toast.push(problem.detail, 'hot');
        }
      },
    });
  }

  protected close(account: Account): void {
    if (this.busy()) {
      return;
    }
    this.busy.set(true);
    this.api.patch<Account>(`/financial-accounts/${account.id}`, { status: 'closed' }).subscribe({
      next: (updated) => {
        this.busy.set(false);
        this.blocked.set(null);
        this.account.set(updated);
        this.toast.push('Conta encerrada. O histórico foi preservado.', 'ok');
      },
      error: (error: unknown) => {
        this.busy.set(false);
        const problem = problemOf(error);
        if (problem.status !== 403) {
          this.toast.push(problem.detail, 'hot');
        }
      },
    });
  }
}
