import { ChangeDetectionStrategy, Component, computed, effect, inject, signal } from '@angular/core';
import { Router, RouterLink } from '@angular/router';

import { ApiService, Collection, apiResource, cursorList } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { LEDGER_TABS } from '../../core/modules/modules.registry';
import {
  HxBadge,
  HxCard,
  HxCell,
  HxColumn,
  HxDataTable,
  HxError,
  HxFilterBar,
  HxLoadMore,
  HxMoney,
  HxOption,
  HxPageHeader,
  HxPermission,
  HxSelect,
  HxSkeleton,
  HxSort,
  HxTabs,
  formatCount,
  formatDateTime,
  formatMoney,
  routeFilters,
} from '../../ui';
import { ExportPreset, ExportWizard } from '../reports/export-wizard';
import { FilterFields } from './filter-fields';
import { filterOptionsResource, ingestionOptionsResource } from './filter-options';
import {
  TX_FILTER_DEFAULTS,
  TxFilterState,
  formatSort,
  parseSort,
  transactionTotals,
  txFilterParams,
  txListParams,
} from './ledger.filters';
import {
  DIRECTION_LABELS,
  FiltersMeta,
  KIND_LABELS,
  RECONCILIATION_LABELS,
  SOURCE_KIND_LABELS,
  STATUS_LABELS,
  Transaction,
  TransactionSummary,
  labelOf,
  reconciliationState,
  statusState,
} from './ledger.models';
import { TransactionForm } from './transaction-form';

const FILTER_KEYS: readonly string[] = [
  'q',
  'client_id',
  'company_id',
  'financial_account_id',
  'ingestion_id',
  'date_field',
  'date_from',
  'direction',
  'kind',
  'status',
  'reconciliation_status',
  'source_kind',
  'currency',
  'min_amount',
  'max_amount',
  'has_fee',
];

const SORT_OPTIONS: readonly HxOption[] = [
  { value: '-occurred_at', label: 'Ocorrência, mais recente' },
  { value: 'occurred_at', label: 'Ocorrência, mais antiga' },
  { value: '-gross_amount', label: 'Bruto, maior' },
  { value: 'gross_amount', label: 'Bruto, menor' },
  { value: '-competence_date', label: 'Competência, mais recente' },
  { value: 'competence_date', label: 'Competência, mais antiga' },
];

function sameParams(a: Record<string, string>, b: Record<string, string>): boolean {
  const keys = Object.keys(a);
  return keys.length === Object.keys(b).length && keys.every((key) => a[key] === b[key]);
}

@Component({
  selector: 'app-transactions',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    RouterLink, HxPageHeader, HxTabs, HxCard, HxFilterBar, HxSelect, HxDataTable, HxCell, HxMoney, HxBadge,
    HxLoadMore, HxPermission, HxSkeleton, HxError, FilterFields, ExportWizard, TransactionForm,
  ],
  template: `
    <hx-page-header eyebrow="Dados" title="Transações"
                    lead="Registros canônicos do núcleo financeiro. Cada transação aponta para o registro bruto que a originou.">
      <button *hxPermission="'reports.export'" type="button" class="ghost compact" (click)="exporting.set(true)">Exportar</button>
      <button *hxPermission="'transactions.write'" type="button" class="primary compact" (click)="launching.set(true)">
        Lançamento manual
      </button>
    </hx-page-header>
    <hx-tabs [tabs]="tabs" aria-label="Dados financeiros" />

    <hx-card>
      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <app-filter-fields [keys]="filterKeys" [value]="filters.value()" [options]="options.value()" [loading]="options.loading()"
                           [ingestions]="ingestions.value() ?? []" [errors]="list.error()?.fields ?? {}"
                           searchPlaceholder="Buscar descrição, contraparte ou referência" (patch)="filters.set($event)" />
        <hx-select label="Ordenar por" [options]="sortOptions" [allowEmpty]="false"
                   [value]="filters.value().sort" (valueChange)="filters.set({ sort: $event })" />
      </hx-filter-bar>

      <section class="totals" aria-label="Totais do filtro">
        <p class="eyebrow">Totais exatos do filtro</p>
        @if (summary.loading()) {
          <hx-skeleton [count]="2" />
        } @else if (summary.error(); as problem) {
          <hx-error title="Totais indisponíveis" [detail]="problem.detail">
            <button type="button" class="ghost compact" (click)="summary.reload()">Tentar de novo</button>
          </hx-error>
        } @else if (totals().length === 0) {
          <p class="micro">Nenhuma transação no filtro: não há total a exibir.</p>
        } @else {
          <div class="scroll">
            <table>
              <caption class="sr-only">Totais por moeda e sentido, calculados pelo servidor sobre todo o filtro</caption>
              <thead>
                <tr>
                  <th scope="col">Moeda</th><th scope="col">Sentido</th><th scope="col" class="num">Registros</th>
                  <th scope="col" class="num">Bruto</th><th scope="col" class="num">Líquido</th><th scope="col" class="num">Taxas</th>
                  <th scope="col" class="num">Impostos</th><th scope="col" class="num">Descontos</th>
                </tr>
              </thead>
              <tbody>
                @for (row of totals(); track row.currency + row.direction) {
                  <tr>
                    <td class="mono">{{ row.currency }}</td>
                    <td>{{ row.label }}</td>
                    <td class="num mono">{{ count(row.count) }}</td>
                    <td class="num"><hx-money [value]="row.gross" [showCurrency]="false" /></td>
                    @for (part of row.components; track part.key) {
                      <td class="num">
                        <hx-money [value]="part.amount" [showCurrency]="false"
                                  [absentReason]="part.label + ' desconhecido em todos os registros: não é zero'" />
                        @if (part.state !== 'known') {
                          <span class="micro note">{{ part.note }}</span>
                        }
                      </td>
                    }
                  </tr>
                }
              </tbody>
            </table>
          </div>
          <p class="micro">
            {{ count(summary.value()?.count) }} transação(ões) no filtro. Moedas e sentidos nunca são somados entre si;
            valor ausente é desconhecido, não zero.
          </p>
        }
      </section>

      <hx-data-table
        [columns]="columns" [rows]="list.items()" [rowKey]="rowKey" [serverSide]="true"
        [sort]="sort()" (sortChange)="onSort($event)"
        [loading]="list.loading()" [error]="list.error()?.detail ?? null"
        [clickable]="true" (rowClick)="open($event)"
        emptyLabel="Nenhuma transação" [emptyMessage]="emptyMessage()"
      >
        <ng-template hxCell="description" [hxCellOf]="list.items()" let-row>
          <span class="desc">{{ row.description || '—' }}</span>
          @if (row.counterparty_name) {
            <span class="micro sub">{{ row.counterparty_name }}</span>
          }
        </ng-template>
        <ng-template hxCell="gross_amount" [hxCellOf]="list.items()" let-row>
          <hx-money [value]="row.gross_amount" [currency]="row.currency" />
        </ng-template>
        <ng-template hxCell="net_amount" [hxCellOf]="list.items()" let-row>
          <hx-money [value]="row.net_amount" [currency]="row.currency" absentReason="Líquido não informado pela origem: desconhecido, não zero" />
        </ng-template>
        <ng-template hxCell="fee_amount" [hxCellOf]="list.items()" let-row>
          <hx-money [value]="row.fee_amount" [currency]="row.currency" absentReason="Taxa não informada pela origem: desconhecida, não zero" />
        </ng-template>
        <ng-template hxCell="status" [hxCellOf]="list.items()" let-row>
          <hx-badge [label]="statusLabel(row.status)" [state]="statusState(row.status)" />
        </ng-template>
        <ng-template hxCell="reconciliation_status" [hxCellOf]="list.items()" let-row>
          <hx-badge [label]="reconciliationLabel(row.reconciliation_status)" [state]="reconciliationState(row.reconciliation_status)" />
        </ng-template>
      </hx-data-table>

      @if (list.isEmpty() && filters.activeCount() === 0) {
        <p class="cluster next">
          <span class="micro">As transações entram por importação de arquivo ou por lançamento manual.</span>
          <a *hxPermission="'ingestion.read'" class="btn ghost compact" routerLink="/importacao">Ir para a importação</a>
        </p>
      }

      <hx-load-more [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
                    [error]="list.moreError()?.detail ?? null" noun="transação(ões)" (more)="list.loadMore()" />
    </hx-card>

    @if (exporting()) {
      <app-export-wizard [preset]="exportPreset()" [names]="{ ingestion_id: ingestions.value() ?? [] }" (closed)="exporting.set(false)" />
    }
    @if (launching()) {
      <app-transaction-form (closed)="launching.set(false)" (saved)="onLaunched($event)" />
    }
  `,
  styleUrl: './ledger.css',
})
export class Transactions {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);

  protected readonly tabs = LEDGER_TABS;
  protected readonly filterKeys = FILTER_KEYS;
  protected readonly sortOptions = SORT_OPTIONS;

  protected readonly filters = routeFilters<TxFilterState>(TX_FILTER_DEFAULTS, { ignoreInCount: ['sort'] });
  protected readonly options = filterOptionsResource(this.api);
  protected readonly ingestions = ingestionOptionsResource(this.api, () => this.auth.can('ingestion.read'));

  protected readonly list = cursorList<Transaction, Record<string, string>, FiltersMeta>((params, cursor) =>
    this.api.get<Collection<Transaction, FiltersMeta>>('/transactions', { ...params, cursor, limit: 50 }),
  );

  /** Filtros efetivos sem a ordenação: o resumo e a exportação usam exatamente este mapa. */
  protected readonly filterParams = computed(() => txFilterParams(this.filters.value()), { equal: sameParams });

  protected readonly summary = apiResource({
    params: () => this.filterParams(),
    load: (params) => this.api.get<TransactionSummary>('/transactions/summary', params),
  });
  protected readonly totals = computed(() => transactionTotals(this.summary.value()));

  protected readonly sort = computed<HxSort | null>(() => parseSort(this.filters.value().sort));
  protected readonly exportPreset = computed<ExportPreset>(() => ({ type: 'transactions', params: this.filterParams() }));
  protected readonly emptyMessage = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhuma transação corresponde aos filtros aplicados.'
      : 'Nenhuma transação foi importada ou lançada ainda. Nada é exibido antes de existir registro real.',
  );

  protected readonly exporting = signal(false);
  protected readonly launching = signal(false);

  protected readonly columns: readonly HxColumn<Transaction>[] = [
    { key: 'occurred_at', label: 'Data', sortable: true, mono: true, value: (t) => formatDateTime(t.occurred_at) },
    { key: 'description', label: 'Descrição / contraparte', value: (t) => [t.description, t.counterparty_name].filter(Boolean).join(' · ') || '—' },
    { key: 'company', label: 'Empresa', value: (t) => t.company?.legal_name ?? '—' },
    { key: 'account', label: 'Conta', value: (t) => t.financial_account?.display_name ?? '—' },
    { key: 'kind', label: 'Tipo', value: (t) => labelOf(KIND_LABELS, t.kind) },
    { key: 'direction', label: 'Sentido', value: (t) => labelOf(DIRECTION_LABELS, t.direction) },
    { key: 'gross_amount', label: 'Bruto', align: 'right', sortable: true, value: (t) => formatMoney(t.gross_amount) },
    { key: 'net_amount', label: 'Líquido', align: 'right', value: (t) => formatMoney(t.net_amount) },
    { key: 'fee_amount', label: 'Taxa', align: 'right', value: (t) => formatMoney(t.fee_amount) },
    { key: 'status', label: 'Situação', value: (t) => labelOf(STATUS_LABELS, t.status) },
    { key: 'reconciliation_status', label: 'Conciliação', value: (t) => labelOf(RECONCILIATION_LABELS, t.reconciliation_status) },
    { key: 'source_kind', label: 'Origem', value: (t) => labelOf(SOURCE_KIND_LABELS, t.source_kind) },
  ];

  protected readonly rowKey = (t: Transaction): string => t.id;
  protected readonly count = formatCount;
  protected readonly statusState = statusState;
  protected readonly reconciliationState = reconciliationState;

  constructor() {
    effect(() => this.list.reload(txListParams(this.filters.value())));
  }

  protected statusLabel(status: string): string {
    return labelOf(STATUS_LABELS, status);
  }

  protected reconciliationLabel(status: string): string {
    return labelOf(RECONCILIATION_LABELS, status);
  }

  protected onSort(sort: HxSort | null): void {
    this.filters.set({ sort: formatSort(sort, TX_FILTER_DEFAULTS.sort) });
  }

  protected open(row: Transaction): void {
    void this.router.navigate(['/transacoes', row.id]);
  }

  protected onLaunched(transaction: Transaction): void {
    this.launching.set(false);
    void this.router.navigate(['/transacoes', transaction.id]);
  }
}
