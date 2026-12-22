import { ChangeDetectionStrategy, Component, computed, effect, inject } from '@angular/core';
import { Router, RouterLink } from '@angular/router';

import { ApiService, Collection, cursorList } from '../../core/api';
import { LEDGER_TABS } from '../../core/modules/modules.registry';
import {
  HxBadge,
  HxCard,
  HxCell,
  HxColumn,
  HxDataTable,
  HxFilterBar,
  HxLoadMore,
  HxMoney,
  HxPageHeader,
  HxPermission,
  HxTabs,
  formatCount,
  formatDate,
  formatMoney,
  routeFilters,
} from '../../ui';
import { FilterFields } from './filter-fields';
import { filterOptionsResource } from './filter-options';
import { STATEMENT_FILTER_DEFAULTS, StatementFilterState, statementFilterParams } from './ledger.filters';
import { BankStatement, FiltersMeta, SOURCE_KIND_LABELS, STATEMENT_STATUS_LABELS, labelOf } from './ledger.models';

const FILTER_KEYS: readonly string[] = ['client_id', 'company_id', 'financial_account_id', 'date_from'];

export function statementPeriod(statement: Pick<BankStatement, 'period_start' | 'period_end'>): string {
  if (!statement.period_start && !statement.period_end) {
    return 'Período não informado';
  }
  return `${formatDate(statement.period_start)} a ${formatDate(statement.period_end)}`;
}

@Component({
  selector: 'app-statements',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    RouterLink, HxPageHeader, HxTabs, HxCard, HxFilterBar, HxDataTable, HxCell, HxMoney, HxBadge, HxLoadMore,
    HxPermission, FilterFields,
  ],
  template: `
    <hx-page-header eyebrow="Dados" title="Extratos"
                    lead="Extratos bancários importados, por conta e período. O detalhe confere o saldo final contra as movimentações." />
    <hx-tabs [tabs]="tabs" aria-label="Dados financeiros" />

    <hx-card>
      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <app-filter-fields [keys]="filterKeys" [value]="filters.value()" [options]="options.value()" [loading]="options.loading()"
                           [errors]="list.error()?.fields ?? {}" (patch)="filters.set($event)" />
      </hx-filter-bar>
      <p class="micro next">O período filtra os extratos cujo intervalo cruza as datas escolhidas.</p>

      <hx-data-table
        [columns]="columns" [rows]="list.items()" [rowKey]="rowKey" [serverSide]="true"
        [loading]="list.loading()" [error]="list.error()?.detail ?? null"
        [clickable]="true" (rowClick)="open($event)"
        emptyLabel="Nenhum extrato" [emptyMessage]="emptyMessage()"
      >
        <ng-template hxCell="opening_balance" [hxCellOf]="list.items()" let-row>
          <hx-money [value]="row.opening_balance" [currency]="row.currency" sign="always" absentReason="O extrato não informa saldo inicial" />
        </ng-template>
        <ng-template hxCell="closing_balance" [hxCellOf]="list.items()" let-row>
          <hx-money [value]="row.closing_balance" [currency]="row.currency" sign="always" absentReason="O extrato não informa saldo final" />
        </ng-template>
        <ng-template hxCell="status" [hxCellOf]="list.items()" let-row>
          <hx-badge [label]="statusLabel(row.status)" [state]="row.status === 'imported' ? 'ok' : 'neutral'" />
        </ng-template>
      </hx-data-table>

      @if (list.isEmpty() && filters.activeCount() === 0) {
        <p class="cluster next">
          <span class="micro">Extratos entram pela importação de arquivo com destino "extrato bancário".</span>
          <a *hxPermission="'ingestion.read'" class="btn ghost compact" routerLink="/importacao">Ir para a importação</a>
        </p>
      }

      <hx-load-more [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
                    [error]="list.moreError()?.detail ?? null" noun="extrato(s)" (more)="list.loadMore()" />
    </hx-card>
  `,
  styleUrl: './ledger.css',
})
export class Statements {
  private readonly api = inject(ApiService);
  private readonly router = inject(Router);

  protected readonly tabs = LEDGER_TABS;
  protected readonly filterKeys = FILTER_KEYS;

  protected readonly filters = routeFilters<StatementFilterState>(STATEMENT_FILTER_DEFAULTS);
  protected readonly options = filterOptionsResource(this.api);

  protected readonly list = cursorList<BankStatement, Record<string, string>, FiltersMeta>((params, cursor) =>
    this.api.get<Collection<BankStatement, FiltersMeta>>('/bank-statements', { ...params, cursor, limit: 50 }),
  );

  protected readonly emptyMessage = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhum extrato corresponde aos filtros aplicados.'
      : 'Nenhum extrato foi importado ainda. Nada é exibido antes de existir registro real.',
  );

  protected readonly columns: readonly HxColumn<BankStatement>[] = [
    { key: 'period', label: 'Período', mono: true, value: (s) => statementPeriod(s) },
    { key: 'account', label: 'Conta', value: (s) => s.financial_account?.display_name ?? '—' },
    { key: 'company', label: 'Empresa', value: (s) => s.company?.legal_name ?? '—' },
    { key: 'currency', label: 'Moeda', mono: true, value: (s) => s.currency },
    { key: 'opening_balance', label: 'Saldo inicial', align: 'right', value: (s) => formatMoney(s.opening_balance, { sign: 'always' }) },
    { key: 'closing_balance', label: 'Saldo final', align: 'right', value: (s) => formatMoney(s.closing_balance, { sign: 'always' }) },
    { key: 'movement_count', label: 'Movimentações', align: 'right', value: (s) => formatCount(s.movement_count) },
    { key: 'source_kind', label: 'Origem', value: (s) => labelOf(SOURCE_KIND_LABELS, s.source_kind) },
    { key: 'status', label: 'Situação', value: (s) => labelOf(STATEMENT_STATUS_LABELS, s.status) },
  ];

  protected readonly rowKey = (s: BankStatement): string => s.id;

  constructor() {
    effect(() => this.list.reload(statementFilterParams(this.filters.value())));
  }

  protected statusLabel(status: string): string {
    return labelOf(STATEMENT_STATUS_LABELS, status);
  }

  protected open(row: BankStatement): void {
    void this.router.navigate(['/extratos', row.id]);
  }
}
