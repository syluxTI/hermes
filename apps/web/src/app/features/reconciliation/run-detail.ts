import { ChangeDetectionStrategy, Component, computed, effect, inject, input } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { Router, RouterLink } from '@angular/router';
import { interval } from 'rxjs';

import { apiResource, cursorList } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxBreadcrumb,
  HxCard,
  HxCell,
  HxColumn,
  HxCopy,
  HxCrumb,
  HxDataTable,
  HxEmpty,
  HxError,
  HxFilterBar,
  HxKeyValue,
  HxKeyValueItem,
  HxKeyValueRow,
  HxLoadMore,
  HxPageHeader,
  HxSection,
  HxSelect,
  HxSkeleton,
  formatDateTime,
  formatMoney,
  routeFilters,
} from '../../ui';
import { ReconciliationApi } from './reconciliation.api';
import {
  MATCH_TYPE_OPTIONS,
  POLL_INTERVAL_MS,
  REVIEW_OPTIONS,
  RUN_ITEM_FILTER_KEYS,
  STATUS_OPTIONS,
  countRows,
  formatConfidence,
  formatDuration,
  isRunPending,
  matchTypeLabel,
  queryOf,
  reasonLabel,
  reviewLabel,
  rulesetOf,
  rulesetParameters,
  runPeriod,
  runStatusLabel,
  runStatusState,
  sideText,
  statusLabel,
  statusState,
  validityText,
  weightRows,
} from './reconciliation.logic';
import { Item, Run } from './reconciliation.model';

const DEFAULTS = { status: '', match_type: '', review_state: '' };

/** Detalhe de uma execução: versões, parâmetros congelados, hashes, contagens e resultados. */
@Component({
  selector: 'app-run-detail',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    RouterLink, HxBreadcrumb, HxPageHeader, HxSection, HxCard, HxKeyValue, HxKeyValueRow, HxBadge, HxCopy, HxFilterBar,
    HxSelect, HxDataTable, HxCell, HxLoadMore, HxSkeleton, HxError, HxEmpty,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (!canRead) {
      <hx-empty label="Sem permissão" message="Seu papel não tem a permissão de ver a conciliação (reconciliation.read)." />
    } @else if (run.loading() && !run.value()) {
      <hx-skeleton [count]="6" />
    } @else if (run.error(); as problem) {
      @if (problem.status === 404) {
        <hx-empty label="Execução não encontrada" message="A execução não existe ou está fora do seu escopo.">
          <a class="btn ghost compact" routerLink="/conciliacao">Voltar à conciliação</a>
        </hx-empty>
      } @else {
        <hx-error [title]="problem.title" [detail]="problem.detail">
          <button type="button" class="ghost compact" (click)="run.reload()">Tentar de novo</button>
          <a class="btn ghost compact" routerLink="/conciliacao">Voltar à conciliação</a>
        </hx-error>
      }
    } @else if (run.value(); as r) {
      <hx-page-header eyebrow="Execução de conciliação" [title]="title()" [lead]="r.client_name" />

      @if (r.status === 'failed') {
        <div class="alert critical" role="alert">
          <p><strong>A execução falhou.</strong> {{ r.failure_reason ?? 'A API não informou o motivo da falha.' }}</p>
        </div>
      } @else if (pending()) {
        <p class="alert cold" role="status">
          A execução está {{ r.status === 'queued' ? 'na fila' : 'em andamento' }}. Esta página é atualizada sozinha;
          contagens e hashes só existem depois que ela termina.
        </p>
      }

      <hx-section label="Dados da execução">
        <hx-card>
          <hx-key-value [items]="facts()" [columns]="3">
            <hx-kv label="Situação"><hx-badge [label]="runStatusLabel(r.status)" [state]="runStatusState(r.status)" /></hx-kv>
            <hx-kv label="Hash da entrada (SHA-256)">
              @if (r.input_hash) {
                <hx-copy [value]="r.input_hash" [truncate]="24" label="Copiar hash da entrada" />
              } @else {
                <span title="Calculado quando a execução carrega a entrada">—</span>
              }
            </hx-kv>
            <hx-kv label="Hash do resultado (SHA-256)">
              @if (r.result_hash) {
                <hx-copy [value]="r.result_hash" [truncate]="24" label="Copiar hash do resultado" />
              } @else {
                <span title="Calculado quando a execução termina">—</span>
              }
            </hx-kv>
          </hx-key-value>
          <p class="micro next">A mesma entrada com as mesmas regras produz sempre o mesmo resultado: os hashes permitem conferir.</p>
        </hx-card>
      </hx-section>

      <hx-section label="Contagens">
        <hx-card>
          <div class="grid">
            @for (row of counts(); track row.key) {
              <div [attr.data-count]="row.key">
                <span class="big">{{ row.value }}</span>
                <span class="micro">{{ row.label }}</span>
              </div>
            }
          </div>
          @if (!r.counts) {
            <p class="micro next">Contagem desconhecida não é zero: os números aparecem quando a execução terminar com sucesso.</p>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Parâmetros congelados">
        <hx-card>
          @if (ruleset()) {
            <p class="micro">Gravados no pedido da execução e nunca relidos das configurações depois. Regras versão <span class="mono">{{ ruleset()?.version ?? r.ruleset_version }}</span>.</p>
            <div class="scroll next">
              <table>
                <caption class="sr-only">Tolerâncias, janelas e limiares da execução</caption>
                <thead><tr><th scope="col">Parâmetro</th><th scope="col" class="num">Valor</th><th scope="col">O que controla</th></tr></thead>
                <tbody>
                  @for (p of parameters(); track p.label) {
                    <tr><td>{{ p.label }}</td><td class="num mono">{{ p.value }}</td><td class="wrap micro">{{ p.hint }}</td></tr>
                  }
                </tbody>
              </table>
            </div>
            <div class="scroll next">
              <table>
                <caption class="eyebrow">Pesos dos critérios</caption>
                <thead><tr><th scope="col">Critério</th><th scope="col" class="num">Peso</th></tr></thead>
                <tbody>
                  @for (w of weights(); track w.key) {
                    <tr [attr.data-weight]="w.key"><td>{{ w.label }}</td><td class="num mono">{{ w.weight }}</td></tr>
                  }
                </tbody>
              </table>
            </div>
          } @else {
            <hx-empty label="Parâmetros não registrados" message="A API não devolveu o conjunto de regras desta execução." />
          }
        </hx-card>
      </hx-section>

      <hx-section label="Resultados da execução">
        <hx-card>
          <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="items.loading()" (cleared)="filters.reset()">
            <hx-select label="Estado" placeholder="Todos" [options]="statusOptions"
                       [value]="filters.value().status" (valueChange)="filters.set({ status: $event })" />
            <hx-select label="Tipo de correspondência" placeholder="Todos" [options]="matchTypeOptions"
                       [value]="filters.value().match_type" (valueChange)="filters.set({ match_type: $event })" />
            <hx-select label="Revisão" placeholder="Todas" [options]="reviewOptions"
                       [value]="filters.value().review_state" (valueChange)="filters.set({ review_state: $event })" />
          </hx-filter-bar>

          <hx-data-table [columns]="columns" [rows]="items.items()" [rowKey]="itemKey" [serverSide]="true"
                         [loading]="items.loading()" [error]="items.error()?.detail ?? null"
                         [clickable]="true" (rowClick)="openItem($event)"
                         emptyLabel="Nenhum resultado" [emptyMessage]="emptyMessage()">
            <ng-template hxCell="status" [hxCellOf]="items.items()" let-row>
              <hx-badge [label]="statusLabel(row.status)" [state]="statusState(row.status)" />
            </ng-template>
            <ng-template hxCell="validity" [hxCellOf]="items.items()" let-row>
              @if (row.active) {
                <span>Vigente</span>
              } @else {
                <span class="tag">{{ validity(row) }}</span>
              }
            </ng-template>
          </hx-data-table>
          <hx-load-more [count]="items.items().length" [hasMore]="items.hasMore()" [loading]="items.loadingMore()"
                        [error]="items.moreError()?.detail ?? null" noun="resultado(s)" (more)="items.loadMore()" />
          <p class="micro next">A lista traz tudo o que esta execução produziu, inclusive o que uma execução posterior ou uma decisão humana já substituiu.</p>
        </hx-card>
      </hx-section>
    } @else {
      <hx-empty label="Execução não encontrada" message="A execução não existe ou está fora do seu escopo.">
        <a class="btn ghost compact" routerLink="/conciliacao">Voltar à conciliação</a>
      </hx-empty>
    }
  `,
  styleUrl: './reconciliation.css',
})
export class RunDetail {
  private readonly api = inject(ReconciliationApi);
  private readonly router = inject(Router);

  /** Parâmetro de rota `:id`. */
  readonly id = input.required<string>();

  protected readonly canRead = inject(AuthService).can('reconciliation.read');

  protected readonly statusOptions = STATUS_OPTIONS;
  protected readonly matchTypeOptions = MATCH_TYPE_OPTIONS;
  protected readonly reviewOptions = REVIEW_OPTIONS;
  protected readonly statusLabel = statusLabel;
  protected readonly statusState = statusState;
  protected readonly runStatusLabel = runStatusLabel;
  protected readonly runStatusState = runStatusState;
  protected readonly validity = validityText;

  protected readonly run = apiResource<Run, string>({
    params: () => (this.canRead ? this.id() : undefined),
    load: (id) => this.api.run(id),
  });

  protected readonly filters = routeFilters(DEFAULTS);
  protected readonly items = cursorList<Item, { runId: string; query: Record<string, string> }>((params, cursor) =>
    this.api.runItems(params.runId, params.query, cursor),
  );

  protected readonly pending = computed(() => isRunPending(this.run.value()?.status ?? ''));
  protected readonly title = computed(() => {
    const r = this.run.value();
    return r ? `Período ${runPeriod(r)}` : 'Execução';
  });
  protected readonly crumbs = computed<readonly HxCrumb[]>(() => [
    { label: 'Conciliação', route: '/conciliacao' },
    { label: this.run.value() ? `Execução · ${runPeriod(this.run.value() as Run)}` : 'Execução' },
  ]);

  protected readonly counts = computed(() => countRows(this.run.value()?.counts));
  protected readonly ruleset = computed(() => rulesetOf(this.run.value()?.ruleset));
  protected readonly parameters = computed(() => rulesetParameters(this.ruleset()));
  protected readonly weights = computed(() => weightRows(this.ruleset()));

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const r = this.run.value();
    if (!r) {
      return [];
    }
    return [
      { label: 'Identificador', value: r.id, mono: true, copy: true },
      { label: 'Cliente', value: r.client_name },
      { label: 'Empresa', value: r.company_id ? (r.company_name ?? r.company_id) : null, hint: r.company_id ? undefined : 'Todas as empresas do cliente' },
      { label: 'Conta', value: r.financial_account_id ? (r.account_name ?? r.financial_account_id) : null, hint: r.financial_account_id ? undefined : 'Todas as contas' },
      { label: 'Período', value: runPeriod(r), mono: true },
      { label: 'Versão do motor', value: r.engine_version, mono: true },
      { label: 'Versão das regras', value: r.ruleset_version, mono: true },
      { label: 'Solicitante', value: r.requested_by?.full_name },
      { label: 'Solicitada em', value: formatDateTime(r.requested_at) },
      { label: 'Iniciada em', value: r.started_at ? formatDateTime(r.started_at) : null },
      { label: 'Terminada em', value: r.finished_at ? formatDateTime(r.finished_at) : null },
      { label: 'Duração', value: r.duration_ms === null ? null : formatDuration(r.duration_ms), mono: true },
    ];
  });

  protected readonly emptyMessage = computed(() => {
    if (this.filters.activeCount() > 0) {
      return 'Nenhum resultado desta execução corresponde aos filtros aplicados.';
    }
    return this.pending() ? 'A execução ainda não terminou: os resultados aparecem quando ela for concluída.' : 'Esta execução não produziu resultados.';
  });

  protected readonly columns: readonly HxColumn<Item>[] = [
    { key: 'seq', label: 'Nº', mono: true, align: 'right', value: (i) => String(i.seq) },
    { key: 'status', label: 'Estado', value: (i) => statusLabel(i.status) },
    { key: 'reason_code', label: 'Motivo', value: (i) => reasonLabel(i.reason_code) },
    { key: 'match_type', label: 'Tipo', value: (i) => matchTypeLabel(i.match_type) },
    { key: 'confidence', label: 'Confiança', align: 'right', mono: true, value: (i) => formatConfidence(i.confidence) },
    { key: 'transaction', label: 'Transação', value: (i) => sideText(i.transactions, 'Sem transação') },
    { key: 'movement', label: 'Movimentação', value: (i) => sideText(i.movements, 'Sem movimentação') },
    { key: 'amount_difference', label: 'Diferença', align: 'right', mono: true, value: (i) => formatMoney(i.amount_difference, { currency: i.currency, sign: 'always' }) },
    { key: 'review_state', label: 'Revisão', value: (i) => reviewLabel(i.review_state) },
    { key: 'validity', label: 'Vigência', value: (i) => validityText(i) },
  ];

  protected readonly itemKey = (item: Item): string => item.id;

  constructor() {
    if (!this.canRead) {
      return;
    }
    effect(() => this.items.reload({ runId: this.id(), query: queryOf(this.filters.value(), RUN_ITEM_FILTER_KEYS) }));
    // Execução na fila ou em andamento: relê até terminar e então carrega os resultados.
    interval(POLL_INTERVAL_MS)
      .pipe(takeUntilDestroyed())
      .subscribe(() => {
        if (this.pending()) {
          this.refresh();
        }
      });
  }

  protected openItem(item: Item): void {
    void this.router.navigate(['/conciliacao/itens', item.id]);
  }

  private refresh(): void {
    const id = this.id();
    this.api.run(id, true).subscribe({
      next: (fresh) => {
        if (id !== this.id()) {
          return;
        }
        this.run.set(fresh);
        if (!isRunPending(fresh.status)) {
          this.items.reload();
        }
      },
      error: () => undefined,
    });
  }
}
