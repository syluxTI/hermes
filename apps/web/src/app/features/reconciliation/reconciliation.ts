import { ChangeDetectionStrategy, Component, computed, effect, inject, signal } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { Router } from '@angular/router';
import { interval } from 'rxjs';

import { ApiProblem, ApiService, apiResource, cursorList, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxCard,
  HxCell,
  HxColumn,
  HxDataTable,
  HxDateRange,
  HxEmpty,
  HxError,
  HxFilterBar,
  HxLoadMore,
  HxModal,
  HxMoney,
  HxPageHeader,
  HxSection,
  HxSelect,
  HxSkeleton,
  ToastService,
  formatCount,
  formatDateTime,
  formatMoney,
  routeFilters,
} from '../../ui';
import { accountOptions, clientOptions, companyOptions, currencyOptions, filterOptionsResource } from '../ledger/filter-options';
import { ReconciliationApi } from './reconciliation.api';
import {
  MATCH_TYPE_OPTIONS,
  POLL_INTERVAL_MS,
  QUEUE_FILTER_KEYS,
  STATUS_OPTIONS,
  SUMMARY_FILTER_KEYS,
  accountRows,
  buildRunBody,
  countText,
  formatConfidence,
  formatDuration,
  isRunPending,
  matchTypeLabel,
  queryOf,
  reasonLabel,
  runFieldErrors,
  runPeriod,
  runScope,
  runStatusLabel,
  runStatusState,
  sideText,
  statusLabel,
  statusState,
  summaryGroups,
  validateRunForm,
} from './reconciliation.logic';
import { Item, Run, Summary } from './reconciliation.model';

const DEFAULTS = {
  client_id: '',
  company_id: '',
  financial_account_id: '',
  date_from: '',
  date_to: '',
  status: '',
  match_type: '',
  currency: '',
};

const RECENT_RUNS = 10;

/** Painel da conciliação: resumo por estado e por conta, execuções recentes e fila de revisão. */
@Component({
  selector: 'app-reconciliation',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    HxPageHeader, HxSection, HxCard, HxFilterBar, HxSelect, HxDateRange, HxDataTable, HxCell, HxBadge, HxMoney,
    HxLoadMore, HxSkeleton, HxError, HxEmpty, HxModal,
  ],
  template: `
    <hx-page-header eyebrow="Conferência" title="Conciliação"
                    lead="Transações (o que deveria acontecer) contra movimentações (o que aconteceu no banco). Cada resultado guarda a regra, a pontuação e a justificativa.">
      @if (canRun) {
        <button type="button" class="primary compact" (click)="openRunForm()">Iniciar execução</button>
      }
    </hx-page-header>

    @if (!canRead) {
      <hx-empty label="Sem permissão" message="Seu papel não tem a permissão de ver a conciliação (reconciliation.read). Peça o acesso a quem administra os usuários." />
    } @else {
      <hx-card>
        <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="summary.loading() || queue.loading()" (cleared)="filters.reset()">
          <hx-select label="Cliente" placeholder="Todos" [options]="clients()" [loading]="options.loading()"
                     [value]="filters.value().client_id" (valueChange)="filters.set({ client_id: $event, company_id: '', financial_account_id: '' })" />
          <hx-select label="Empresa" placeholder="Todas" [options]="companies()" [loading]="options.loading()"
                     [value]="filters.value().company_id" (valueChange)="filters.set({ company_id: $event, financial_account_id: '' })" />
          <hx-select label="Conta" placeholder="Todas" [options]="accounts()" [loading]="options.loading()"
                     [value]="filters.value().financial_account_id" (valueChange)="filters.set({ financial_account_id: $event })" />
          <hx-date-range label="Período do resumo" [from]="filters.value().date_from" [to]="filters.value().date_to"
                         (fromChange)="filters.set({ date_from: $event })" (toChange)="filters.set({ date_to: $event })" />
        </hx-filter-bar>
        <p class="micro">Cliente, empresa e conta recortam o resumo e a fila de revisão; o período recorta só o resumo.</p>
      </hx-card>

      <hx-section label="Resumo por estado">
        <hx-card>
          @if (summary.loading() && !summary.value()) {
            <hx-skeleton [count]="5" />
          } @else if (summary.error(); as problem) {
            <hx-error [title]="problem.title" [detail]="problem.detail">
              <button type="button" class="ghost compact" (click)="summary.reload()">Tentar de novo</button>
            </hx-error>
          } @else if (summary.value(); as s) {
            <p class="head">
              <span><span class="big" data-test="review-pending">{{ count(s.review_pending) }}</span>
                <span class="micro">resultado(s) vigente(s) aguardando decisão humana</span></span>
            </p>
            @for (group of groups(); track group.currency) {
              <div class="scroll next" [attr.data-currency]="group.currency">
                <table>
                  <caption class="eyebrow">Moeda {{ group.currency }}</caption>
                  <thead>
                    <tr>
                      <th scope="col">Estado</th>
                      <th scope="col" class="num">Transações</th><th scope="col" class="num">Valor das transações</th>
                      <th scope="col" class="num">Movimentações</th><th scope="col" class="num">Valor das movimentações</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (row of group.rows; track row.status) {
                      <tr>
                        <td><hx-badge [label]="row.label" [state]="row.state" /></td>
                        <td class="num mono">{{ row.transactions ? count(row.transactions.count) : '—' }}</td>
                        <td class="num"><hx-money [value]="row.transactions?.amount" [currency]="group.currency" absentReason="Nenhuma transação neste estado nesta moeda" /></td>
                        <td class="num mono">{{ row.movements ? count(row.movements.count) : '—' }}</td>
                        <td class="num"><hx-money [value]="row.movements?.amount" [currency]="group.currency" absentReason="Nenhuma movimentação neste estado nesta moeda" /></td>
                      </tr>
                    }
                  </tbody>
                </table>
              </div>
            } @empty {
              <hx-empty label="Nada a resumir" message="Nenhuma transação ou movimentação no recorte escolhido. Importe dados ou ajuste os filtros." />
            }
            @if (groups().length > 1) {
              <p class="micro next">Há mais de uma moeda no recorte: cada moeda tem a sua tabela e os valores nunca são somados entre moedas.</p>
            }
            <p class="micro next">“Ainda não conciliada” é o registro que nenhuma execução alcançou. Travessão é ausência de registros, não zero apurado.</p>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Movimentações por conta">
        <hx-card>
          @if (summary.loading() && !summary.value()) {
            <hx-skeleton [count]="3" />
          } @else if (summary.error()) {
            <hx-error title="Resumo por conta indisponível" detail="O resumo não pôde ser carregado; veja o erro acima." />
          } @else if (accountTotals().length === 0) {
            <hx-empty label="Nenhuma movimentação por conta" message="Não há movimentações em contas no recorte escolhido." />
          } @else {
            <div class="scroll">
              <table>
                <caption class="sr-only">Movimentações por conta, estado e moeda</caption>
                <thead>
                  <tr>
                    <th scope="col">Conta</th><th scope="col">Instituição</th><th scope="col">Estado</th>
                    <th scope="col">Moeda</th><th scope="col" class="num">Movimentações</th><th scope="col" class="num">Valor</th>
                  </tr>
                </thead>
                <tbody>
                  @for (row of accountTotals(); track row.key) {
                    <tr>
                      <td>{{ row.account_name }}</td>
                      <td>{{ row.institution_name ?? '—' }}</td>
                      <td><hx-badge [label]="row.label" [state]="row.state" /></td>
                      <td class="mono">{{ row.currency }}</td>
                      <td class="num mono">{{ count(row.count) }}</td>
                      <td class="num"><hx-money [value]="row.amount" [currency]="row.currency" /></td>
                    </tr>
                  }
                </tbody>
              </table>
            </div>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Execuções recentes">
        <hx-card>
          <hx-data-table [columns]="runColumns" [rows]="runs.items()" [rowKey]="runKey" [serverSide]="true"
                         [loading]="runs.loading()" [error]="runs.error()?.detail ?? null"
                         [clickable]="true" (rowClick)="openRun($event)"
                         emptyLabel="Nenhuma execução" [emptyMessage]="runsEmpty()">
            <ng-template hxCell="status" [hxCellOf]="runs.items()" let-row>
              <hx-badge [label]="runStatusLabel(row.status)" [state]="runStatusState(row.status)" />
              @if (row.status === 'failed' && row.failure_reason) {
                <span class="micro block wrap">{{ row.failure_reason }}</span>
              }
            </ng-template>
          </hx-data-table>
          <hx-load-more [count]="runs.items().length" [hasMore]="runs.hasMore()" [loading]="runs.loadingMore()"
                        [error]="runs.moreError()?.detail ?? null" noun="execução(ões)" (more)="runs.loadMore()" />
          @if (hasPendingRun()) {
            <p class="micro next" role="status">Há execução na fila ou em andamento: a lista é atualizada sozinha. Contagens só existem depois que a execução termina.</p>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Fila de revisão">
        <hx-card>
          <hx-filter-bar [activeCount]="queueFilterCount()" [busy]="queue.loading()" (cleared)="filters.set({ status: '', match_type: '', currency: '' })">
            <hx-select label="Estado" placeholder="Todos" [options]="statusOptions"
                       [value]="filters.value().status" (valueChange)="filters.set({ status: $event })" />
            <hx-select label="Tipo de correspondência" placeholder="Todos" [options]="matchTypeOptions"
                       [value]="filters.value().match_type" (valueChange)="filters.set({ match_type: $event })" />
            <hx-select label="Moeda" placeholder="Todas" [options]="currencies()" [loading]="options.loading()"
                       [value]="filters.value().currency" (valueChange)="filters.set({ currency: $event })" />
          </hx-filter-bar>

          <hx-data-table [columns]="queueColumns" [rows]="queue.items()" [rowKey]="itemKey" [serverSide]="true"
                         [loading]="queue.loading()" [error]="queue.error()?.detail ?? null"
                         [clickable]="true" (rowClick)="openItem($event)"
                         emptyLabel="Fila de revisão vazia" [emptyMessage]="queueEmpty()">
            <ng-template hxCell="status" [hxCellOf]="queue.items()" let-row>
              <hx-badge [label]="statusLabel(row.status)" [state]="statusState(row.status)" />
            </ng-template>
            <ng-template hxCell="amount_difference" [hxCellOf]="queue.items()" let-row>
              <hx-money [value]="row.amount_difference" [currency]="row.currency" sign="always" absentReason="Sem diferença apurada: o resultado não associa os dois lados" />
            </ng-template>
          </hx-data-table>
          <hx-load-more [count]="queue.items().length" [hasMore]="queue.hasMore()" [loading]="queue.loadingMore()"
                        [error]="queue.moreError()?.detail ?? null" noun="resultado(s)" (more)="queue.loadMore()" />
        </hx-card>
      </hx-section>
    }

    @if (creating()) {
      <hx-modal title="Iniciar execução de conciliação" (closed)="creating.set(false)">
        <form class="stack" (submit)="submitRun($event)" novalidate>
          <p class="micro">
            A execução entra na fila e congela as regras vigentes agora (pesos, tolerâncias e janelas). Resultados já
            decididos por uma pessoa são preservados.
          </p>
          <hx-select label="Cliente" [required]="true" [options]="formClients()" [loading]="options.loading()"
                     [value]="runClient()" (valueChange)="pickRunClient($event)" [error]="runError('client_id')" />
          <hx-select label="Empresa (opcional)" placeholder="Todas as empresas do cliente" [options]="formCompanies()"
                     [value]="runCompany()" (valueChange)="pickRunCompany($event)" [error]="runError('company_id')" />
          <hx-select label="Conta (opcional)" placeholder="Todas as contas" [options]="formAccounts()"
                     [value]="runAccount()" (valueChange)="runAccount.set($event)" [error]="runError('financial_account_id')" />
          <hx-date-range label="Período" [(from)]="runStart" [(to)]="runEnd"
                         [error]="runError('period_start') ?? runError('period_end')" />
          @if (runProblem(); as p) {
            @if (!runHasFieldErrors()) {
              <p class="alert" role="alert">{{ p.detail }}</p>
            }
          }
          <div class="cluster">
            <button type="button" class="ghost" (click)="creating.set(false)">Cancelar</button>
            <button type="submit" class="primary" [disabled]="submitting()">{{ submitting() ? 'Enviando…' : 'Iniciar execução' }}</button>
          </div>
        </form>
      </hx-modal>
    }
  `,
  styleUrl: './reconciliation.css',
})
export class Reconciliation {
  private readonly api = inject(ReconciliationApi);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly toast = inject(ToastService);

  protected readonly canRead = this.auth.can('reconciliation.read');
  protected readonly canRun = this.canRead && this.auth.can('reconciliation.run');

  protected readonly statusOptions = STATUS_OPTIONS;
  protected readonly matchTypeOptions = MATCH_TYPE_OPTIONS;
  protected readonly statusLabel = statusLabel;
  protected readonly statusState = statusState;
  protected readonly runStatusLabel = runStatusLabel;
  protected readonly runStatusState = runStatusState;
  protected readonly count = formatCount;

  protected readonly filters = routeFilters(DEFAULTS);
  protected readonly options = filterOptionsResource(inject(ApiService), () => this.canRead);

  protected readonly clients = computed(() => clientOptions(this.options.value(), this.filters.value().client_id));
  protected readonly companies = computed(() =>
    companyOptions(this.options.value(), this.filters.value().client_id, this.filters.value().company_id),
  );
  protected readonly accounts = computed(() =>
    accountOptions(this.options.value(), this.filters.value().client_id, this.filters.value().company_id, this.filters.value().financial_account_id),
  );
  protected readonly currencies = computed(() => currencyOptions(this.options.value(), this.filters.value().currency));

  // Cada bloco recarrega só quando os filtros que o afetam mudam.
  private readonly summaryQuery = computed(() => JSON.stringify(queryOf(this.filters.value(), SUMMARY_FILTER_KEYS)));
  private readonly queueQuery = computed(() => JSON.stringify(queryOf(this.filters.value(), QUEUE_FILTER_KEYS)));
  private readonly runsQuery = computed(() => this.filters.value().client_id);

  protected readonly summary = apiResource<Summary, string>({
    params: () => (this.canRead ? this.summaryQuery() : undefined),
    load: (query) => this.api.summary(JSON.parse(query) as Record<string, string>),
  });
  protected readonly groups = computed(() => summaryGroups(this.summary.value()?.transactions, this.summary.value()?.movements));
  protected readonly accountTotals = computed(() => accountRows(this.summary.value()?.accounts));

  protected readonly runs = cursorList<Run, Record<string, string>>((params, cursor) => this.api.runs(params, cursor, RECENT_RUNS));
  protected readonly queue = cursorList<Item, Record<string, string>>((params, cursor) => this.api.reviewQueue(params, cursor));

  protected readonly hasPendingRun = computed(() => this.runs.items().some((run) => isRunPending(run.status)));
  protected readonly queueFilterCount = computed(() => {
    const value = this.filters.value();
    return [value.status, value.match_type, value.currency].filter((text) => text !== '').length;
  });
  protected readonly runsEmpty = computed(() =>
    this.filters.value().client_id !== ''
      ? 'Nenhuma execução de conciliação foi pedida para este cliente.'
      : this.canRun
        ? 'Nenhuma execução de conciliação foi pedida ainda. Use "Iniciar execução".'
        : 'Nenhuma execução de conciliação foi pedida ainda.',
  );
  protected readonly queueEmpty = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhum resultado pendente de revisão corresponde aos filtros aplicados.'
      : 'Nenhum resultado vigente aguarda decisão humana.',
  );

  protected readonly runColumns: readonly HxColumn<Run>[] = [
    { key: 'status', label: 'Situação', value: (r) => runStatusLabel(r.status) },
    { key: 'scope', label: 'Escopo', value: (r) => runScope(r) },
    { key: 'period', label: 'Período', mono: true, value: (r) => runPeriod(r) },
    { key: 'versions', label: 'Motor · regras', mono: true, value: (r) => `${r.engine_version} · ${r.ruleset_version}` },
    { key: 'items', label: 'Resultados', align: 'right', mono: true, value: (r) => countText(r.counts, 'items') },
    { key: 'requires_review', label: 'Para revisão', align: 'right', mono: true, value: (r) => countText(r.counts, 'requires_review') },
    { key: 'critical', label: 'Críticos', align: 'right', mono: true, value: (r) => countText(r.counts, 'critical_inconsistency') },
    { key: 'requested_by', label: 'Solicitante', value: (r) => r.requested_by?.full_name || '—' },
    { key: 'requested_at', label: 'Solicitada em', mono: true, value: (r) => formatDateTime(r.requested_at) },
    { key: 'duration', label: 'Duração', align: 'right', mono: true, value: (r) => formatDuration(r.duration_ms) },
  ];

  protected readonly queueColumns: readonly HxColumn<Item>[] = [
    { key: 'status', label: 'Estado', value: (i) => statusLabel(i.status) },
    { key: 'reason_code', label: 'Motivo', value: (i) => reasonLabel(i.reason_code) },
    { key: 'match_type', label: 'Tipo', value: (i) => matchTypeLabel(i.match_type) },
    { key: 'confidence', label: 'Confiança', align: 'right', mono: true, value: (i) => formatConfidence(i.confidence) },
    { key: 'transaction', label: 'Transação', value: (i) => sideText(i.transactions, 'Sem transação') },
    { key: 'transaction_amount', label: 'Valor da transação', align: 'right', mono: true, value: (i) => formatMoney(i.transaction_amount, { currency: i.currency }) },
    { key: 'movement', label: 'Movimentação', value: (i) => sideText(i.movements, 'Sem movimentação') },
    { key: 'movement_amount', label: 'Valor da movimentação', align: 'right', mono: true, value: (i) => formatMoney(i.movement_amount, { currency: i.currency }) },
    { key: 'amount_difference', label: 'Diferença', align: 'right', value: (i) => formatMoney(i.amount_difference, { currency: i.currency, sign: 'always' }) },
    { key: 'candidates', label: 'Candidatos', align: 'right', mono: true, value: (i) => formatCount(i.candidate_count) },
    { key: 'client', label: 'Cliente', value: (i) => i.client_name },
  ];

  protected readonly runKey = (run: Run): string => run.id;
  protected readonly itemKey = (item: Item): string => item.id;

  // Formulário "Iniciar execução".
  protected readonly creating = signal(false);
  protected readonly submitting = signal(false);
  protected readonly submitted = signal(false);
  protected readonly runClient = signal('');
  protected readonly runCompany = signal('');
  protected readonly runAccount = signal('');
  protected readonly runStart = signal('');
  protected readonly runEnd = signal('');
  protected readonly runProblem = signal<ApiProblem | null>(null);
  private readonly runApiErrors = signal<Record<string, string>>({});

  private readonly runForm = computed(() => ({
    client_id: this.runClient(),
    company_id: this.runCompany(),
    financial_account_id: this.runAccount(),
    period_start: this.runStart(),
    period_end: this.runEnd(),
  }));
  private readonly runLocalErrors = computed(() => validateRunForm(this.runForm()));
  protected readonly runHasFieldErrors = computed(() => Object.keys(this.runApiErrors()).length > 0);

  protected readonly formClients = computed(() => clientOptions(this.options.value()));
  protected readonly formCompanies = computed(() => (this.runClient() === '' ? [] : companyOptions(this.options.value(), this.runClient())));
  protected readonly formAccounts = computed(() =>
    this.runClient() === '' ? [] : accountOptions(this.options.value(), this.runClient(), this.runCompany()),
  );

  constructor() {
    if (!this.canRead) {
      return;
    }
    effect(() => this.runs.reload(queryOf({ client_id: this.runsQuery() })));
    effect(() => this.queue.reload(JSON.parse(this.queueQuery()) as Record<string, string>));
    // Enquanto houver execução na fila ou em andamento, a linha é relida até mudar de situação.
    interval(POLL_INTERVAL_MS)
      .pipe(takeUntilDestroyed())
      .subscribe(() => {
        for (const run of this.runs.items().filter((r) => isRunPending(r.status))) {
          this.refreshRun(run.id);
        }
      });
  }

  /** Erro de API do campo; erro de tela só depois da primeira tentativa de envio. */
  protected runError(field: string): string | null {
    return this.runApiErrors()[field] ?? (this.submitted() ? (this.runLocalErrors()[field] ?? null) : null);
  }

  protected openRunForm(): void {
    this.runClient.set(this.filters.value().client_id);
    this.runCompany.set(this.filters.value().company_id);
    this.runAccount.set(this.filters.value().financial_account_id);
    this.runStart.set(this.filters.value().date_from);
    this.runEnd.set(this.filters.value().date_to);
    this.submitted.set(false);
    this.runProblem.set(null);
    this.runApiErrors.set({});
    this.creating.set(true);
  }

  protected pickRunClient(id: string): void {
    this.runClient.set(id);
    this.runCompany.set('');
    this.runAccount.set('');
  }

  protected pickRunCompany(id: string): void {
    this.runCompany.set(id);
    this.runAccount.set('');
  }

  protected submitRun(event: Event): void {
    event.preventDefault();
    this.submitted.set(true);
    this.runApiErrors.set({});
    if (Object.keys(this.runLocalErrors()).length > 0 || this.submitting()) {
      return;
    }
    this.submitting.set(true);
    this.runProblem.set(null);
    this.api.createRun(buildRunBody(this.runForm())).subscribe({
      next: () => {
        this.submitting.set(false);
        this.creating.set(false);
        this.toast.push('Execução de conciliação colocada na fila.', 'ok');
        // A lista de execuções pode estar recortada por outro cliente: recarrega em vez de inserir.
        this.runs.reload();
      },
      error: (error: unknown) => {
        this.submitting.set(false);
        this.runProblem.set(problemOf(error));
        this.runApiErrors.set(runFieldErrors(error));
      },
    });
  }

  protected openRun(run: Run): void {
    void this.router.navigate(['/conciliacao/execucoes', run.id]);
  }

  protected openItem(item: Item): void {
    void this.router.navigate(['/conciliacao/itens', item.id]);
  }

  private refreshRun(id: string): void {
    this.api.run(id, true).subscribe({
      next: (fresh) => {
        this.runs.replace(fresh);
        if (!isRunPending(fresh.status)) {
          // A execução terminou: o resumo e a fila de revisão mudaram.
          this.summary.reload();
          this.queue.reload();
        }
      },
      error: () => undefined,
    });
  }
}
