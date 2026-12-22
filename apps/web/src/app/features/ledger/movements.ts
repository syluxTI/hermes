import { ChangeDetectionStrategy, Component, computed, effect, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { map } from 'rxjs';

import { ApiService, Collection, apiResource, cursorList } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { LEDGER_TABS } from '../../core/modules/modules.registry';
import {
  HxCard,
  HxCell,
  HxColumn,
  HxDataTable,
  HxDrawer,
  HxError,
  HxFilterBar,
  HxKeyValue,
  HxKeyValueItem,
  HxKeyValueRow,
  HxLoadMore,
  HxMoney,
  HxOption,
  HxPageHeader,
  HxPermission,
  HxSkeleton,
  HxTabs,
  formatCount,
  formatDateTime,
  formatMoney,
  formatTaxId,
  routeFilters,
} from '../../ui';
import { ExportPreset, ExportWizard } from '../reports/export-wizard';
import { FilterFields } from './filter-fields';
import { filterOptionsResource, ingestionOptionsResource, statementLabel } from './filter-options';
import {
  FILTER_LABELS,
  MOVEMENT_FILTER_DEFAULTS,
  MovementFilterState,
  movementFilterParams,
  movementTotals,
  unappliedFilters,
} from './ledger.filters';
import {
  BankStatement,
  DIRECTION_LABELS,
  FiltersMeta,
  Movement,
  MovementSummary,
  SOURCE_KIND_LABELS,
  Source,
  labelOf,
} from './ledger.models';
import { SourceProof } from './source-proof';

const FILTER_KEYS: readonly string[] = [
  'q',
  'client_id',
  'company_id',
  'financial_account_id',
  'bank_statement_id',
  'ingestion_id',
  'direction',
  'date_from',
  'min_amount',
  'max_amount',
  'linked',
];

/** Filtros que só chegam por link (drilldown do dashboard) e não têm controle nesta tela. */
const LINK_ONLY_KEYS: readonly string[] = ['currency', 'source_kind'];

function sameParams(a: Record<string, string>, b: Record<string, string>): boolean {
  const keys = Object.keys(a);
  return keys.length === Object.keys(b).length && keys.every((key) => a[key] === b[key]);
}

@Component({
  selector: 'app-movements',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    RouterLink, HxPageHeader, HxTabs, HxCard, HxFilterBar, HxDataTable, HxCell, HxMoney, HxLoadMore, HxPermission,
    HxSkeleton, HxError, HxDrawer, HxKeyValue, HxKeyValueRow, FilterFields, ExportWizard, SourceProof,
  ],
  template: `
    <hx-page-header eyebrow="Dados" title="Movimentações"
                    lead="Linhas dos extratos das contas financeiras, como importadas. O valor é magnitude; o saldo após tem sinal.">
      <button *hxPermission="'reports.export'" type="button" class="ghost compact" (click)="exporting.set(true)">Exportar</button>
    </hx-page-header>
    <hx-tabs [tabs]="tabs" aria-label="Dados financeiros" />

    @if (linkOnly().length > 0) {
      <div class="alert warn" role="alert">
        <p>
          Este link traz {{ linkOnly().length === 1 ? 'o filtro' : 'os filtros' }} <strong>{{ labels(linkOnly()) }}</strong>
          @if (ignored().length > 0) {
            , que a listagem de movimentações <strong>não aplica</strong> ({{ labels(ignored()) }}): a lista e os totais abaixo
            podem ser mais amplos do que o número de onde você veio.
          } @else {
            , sem controle próprio nesta tela.
          }
        </p>
        <p><button type="button" class="ghost compact" (click)="dropKeys(linkOnly())">Remover do link</button></p>
      </div>
    }

    <hx-card>
      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <app-filter-fields [keys]="filterKeys" [value]="filters.value()" [options]="options.value()" [loading]="options.loading()"
                           [ingestions]="ingestions.value() ?? []" [statements]="statements.value() ?? []"
                           [errors]="list.error()?.fields ?? {}"
                           searchPlaceholder="Buscar descrição, documento ou contraparte" (patch)="filters.set($event)" />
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
          <p class="micro">Nenhuma movimentação no filtro: não há total a exibir.</p>
        } @else {
          <div class="scroll">
            <table>
              <caption class="sr-only">Totais por moeda e sentido, calculados pelo servidor sobre todo o filtro</caption>
              <thead>
                <tr><th scope="col">Moeda</th><th scope="col">Sentido</th><th scope="col" class="num">Movimentações</th><th scope="col" class="num">Soma</th></tr>
              </thead>
              <tbody>
                @for (row of totals(); track row.currency + row.direction) {
                  <tr>
                    <td class="mono">{{ row.currency }}</td>
                    <td>{{ row.label }}</td>
                    <td class="num mono">{{ count(row.count) }}</td>
                    <td class="num"><hx-money [value]="row.amount" [showCurrency]="false" /></td>
                  </tr>
                }
              </tbody>
            </table>
          </div>
          <p class="micro">
            {{ count(summary.value()?.count) }} movimentação(ões) no filtro. Entradas e saídas não são compensadas entre si
            e moedas diferentes não são somadas.
          </p>
        }
      </section>

      <hx-data-table
        [columns]="columns" [rows]="list.items()" [rowKey]="rowKey" [serverSide]="true"
        [loading]="list.loading()" [error]="list.error()?.detail ?? null"
        [clickable]="true" (rowClick)="selected.set($event)"
        emptyLabel="Nenhuma movimentação" [emptyMessage]="emptyMessage()"
      >
        <ng-template hxCell="amount" [hxCellOf]="list.items()" let-row>
          <hx-money [value]="row.amount" [currency]="row.currency" />
        </ng-template>
        <ng-template hxCell="balance_after" [hxCellOf]="list.items()" let-row>
          <hx-money [value]="row.balance_after" [currency]="row.currency" sign="always"
                    absentReason="O extrato não informou saldo nesta linha: não é saldo zero" />
        </ng-template>
        <ng-template hxCell="linked" [hxCellOf]="list.items()" let-row>
          @if (row.transaction_id) {
            <a [routerLink]="['/transacoes', row.transaction_id]" (click)="$event.stopPropagation()">ver transação</a>
          } @else {
            <span class="micro">sem vínculo</span>
          }
        </ng-template>
      </hx-data-table>

      @if (list.isEmpty() && filters.activeCount() === 0) {
        <p class="cluster next">
          <span class="micro">As movimentações entram pela importação de extratos bancários.</span>
          <a *hxPermission="'ingestion.read'" class="btn ghost compact" routerLink="/importacao">Ir para a importação</a>
        </p>
      }

      <hx-load-more [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
                    [error]="list.moreError()?.detail ?? null" noun="movimentação(ões)" (more)="list.loadMore()" />
    </hx-card>

    @if (selected(); as m) {
      <hx-drawer title="Movimentação" (closed)="selected.set(null)">
        <div class="stack">
          <hx-key-value [items]="facts()" [columns]="2">
            <hx-kv label="Valor"><hx-money [value]="m.amount" [currency]="m.currency" [scale]="6" /></hx-kv>
            <hx-kv label="Saldo após">
              <hx-money [value]="m.balance_after" [currency]="m.currency" [scale]="6" sign="always"
                        absentReason="O extrato não informou saldo nesta linha: não é saldo zero" />
            </hx-kv>
            <hx-kv label="Extrato">
              @if (m.bank_statement_id) {
                <a [routerLink]="['/extratos', m.bank_statement_id]">abrir extrato</a>
              } @else {
                <span class="micro">sem extrato vinculado</span>
              }
            </hx-kv>
            <hx-kv label="Transação vinculada">
              @if (m.transaction_id) {
                <a [routerLink]="['/transacoes', m.transaction_id]">abrir transação</a>
              } @else {
                <span class="micro">sem vínculo (a conciliação é da Fase 6)</span>
              }
            </hx-kv>
          </hx-key-value>

          <p class="eyebrow">Prova de origem</p>
          <app-source-proof [source]="source.value()" [loading]="source.loading()" [error]="source.error()?.detail ?? null">
            <button type="button" class="ghost compact" (click)="source.reload()">Tentar de novo</button>
          </app-source-proof>
        </div>
      </hx-drawer>
    }

    @if (exporting()) {
      <app-export-wizard [preset]="exportPreset()" [names]="names()" (closed)="exporting.set(false)" (dropUnsupported)="dropKeys($event)" />
    }
  `,
  styleUrl: './ledger.css',
})
export class Movements {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);

  protected readonly tabs = LEDGER_TABS;
  protected readonly filterKeys = FILTER_KEYS;

  protected readonly filters = routeFilters<MovementFilterState>(MOVEMENT_FILTER_DEFAULTS);
  protected readonly options = filterOptionsResource(this.api);
  protected readonly ingestions = ingestionOptionsResource(this.api, () => this.auth.can('ingestion.read'));
  protected readonly statements = apiResource({
    params: () => true,
    load: () =>
      this.api
        .get<Collection<BankStatement>>('/bank-statements', { limit: 100 }, { silent: true })
        .pipe(map((page): readonly HxOption[] => page.data.map((s) => ({ value: s.id, label: statementLabel(s) })))),
  });

  /** O mesmo mapa vai para a listagem, para o resumo e para a exportação. */
  protected readonly params = computed(() => movementFilterParams(this.filters.value()), { equal: sameParams });

  protected readonly list = cursorList<Movement, Record<string, string>, FiltersMeta>((params, cursor) =>
    this.api.get<Collection<Movement, FiltersMeta>>('/financial-movements', { ...params, cursor, limit: 50 }),
  );
  protected readonly summary = apiResource({
    params: () => this.params(),
    load: (params) => this.api.get<MovementSummary>('/financial-movements/summary', params),
  });
  protected readonly totals = computed(() => movementTotals(this.summary.value()));

  protected readonly selected = signal<Movement | null>(null);
  protected readonly source = apiResource({
    params: () => this.selected()?.id,
    load: (id) => this.api.get<Source>(`/financial-movements/${id}/source`),
  });

  protected readonly exporting = signal(false);
  protected readonly exportPreset = computed<ExportPreset>(() => ({ type: 'financial_movements', params: this.params() }));
  protected readonly names = computed(() => ({
    ingestion_id: this.ingestions.value() ?? [],
    bank_statement_id: this.statements.value() ?? [],
  }));

  protected readonly linkOnly = computed(() => LINK_ONLY_KEYS.filter((key) => key in this.params()));
  /** Filtros enviados que a API não devolveu em `meta.filters`: não foram aplicados. */
  protected readonly ignored = computed(() => unappliedFilters(this.params(), this.list.meta()?.filters));

  protected readonly emptyMessage = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhuma movimentação corresponde aos filtros aplicados.'
      : 'Nenhum extrato foi importado ainda. Nada é exibido antes de existir registro real.',
  );

  protected readonly columns: readonly HxColumn<Movement>[] = [
    { key: 'occurred_at', label: 'Data', mono: true, value: (m) => formatDateTime(m.occurred_at) },
    { key: 'description', label: 'Descrição', value: (m) => m.description || '—' },
    { key: 'account', label: 'Conta', value: (m) => m.financial_account?.display_name ?? '—' },
    { key: 'movement_type', label: 'Tipo', value: (m) => m.movement_type ?? '—' },
    { key: 'document_number', label: 'Documento', mono: true, value: (m) => m.document_number ?? '—' },
    { key: 'direction', label: 'Sentido', value: (m) => labelOf(DIRECTION_LABELS, m.direction) },
    { key: 'amount', label: 'Valor', align: 'right', value: (m) => formatMoney(m.amount) },
    { key: 'balance_after', label: 'Saldo após', align: 'right', value: (m) => formatMoney(m.balance_after, { sign: 'always' }) },
    { key: 'linked', label: 'Transação', value: (m) => (m.transaction_id ? 'vinculada' : 'sem vínculo') },
  ];

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const m = this.selected();
    return m
      ? [
          { label: 'Identificador', value: m.id, mono: true, copy: true },
          { label: 'Data', value: formatDateTime(m.occurred_at) },
          { label: 'Descrição', value: m.description },
          { label: 'Sentido', value: labelOf(DIRECTION_LABELS, m.direction) },
          { label: 'Tipo', value: m.movement_type, mono: true },
          { label: 'Documento', value: m.document_number, mono: true },
          { label: 'Empresa', value: m.company?.legal_name },
          { label: 'Conta', value: m.financial_account?.display_name },
          { label: 'Contraparte', value: m.counterparty_name },
          { label: 'CNPJ/CPF da contraparte', value: m.counterparty_tax_id ? formatTaxId(m.counterparty_tax_id) : null, mono: true },
          { label: 'Origem', value: labelOf(SOURCE_KIND_LABELS, m.source_kind) },
          { label: 'Identificador na origem', value: m.source_record_id, mono: true },
        ]
      : [];
  });

  protected readonly rowKey = (m: Movement): string => m.id;
  protected readonly count = formatCount;

  constructor() {
    effect(() => this.list.reload(this.params()));
  }

  protected labels(keys: readonly string[]): string {
    return keys.map((key) => FILTER_LABELS[key] ?? key).join(', ');
  }

  /** Retira filtros da tela a pedido explícito da pessoa (a lista e os totais recarregam). */
  protected dropKeys(keys: readonly string[]): void {
    this.filters.set(Object.fromEntries(keys.map((key) => [key, ''])) as Partial<MovementFilterState>);
  }
}
