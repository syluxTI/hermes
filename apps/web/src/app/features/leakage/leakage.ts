import { ChangeDetectionStrategy, Component, computed, effect, inject, signal } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { interval } from 'rxjs';

import { ApiProblem, ApiService, Collection, apiResource, cursorList, problemOf } from '../../core/api';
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
  formatDate,
  formatDateTime,
  routeFilters,
} from '../../ui';
import { clientOptions, companyOptions, currencyOptions, filterOptionsResource } from '../ledger/filter-options';
import { LeakageFindingPanel } from './finding-panel';
import { LeakageStages } from './leakage-stages';
import { LeakageApi } from './leakage.api';
import {
  DETECTOR_OPTIONS,
  ESTIMATE_OPTIONS,
  FILTER_DEFAULTS,
  FINDING_FILTER_KEYS,
  LIST_ONLY_FILTER_KEYS,
  NOT_QUANTIFIED,
  POLL_INTERVAL_MS,
  RECURRING_OPTIONS,
  STAGE_OPTIONS,
  SUMMARY_FILTER_KEYS,
  availabilityView,
  buildRunBody,
  correlatedLabels,
  detectorLabel,
  detectorRunViews,
  findingAmount,
  formatConfidence,
  hasAnyFinding,
  isRunPending,
  queryOf,
  requiresLabel,
  runCount,
  runFieldErrors,
  runPeriod,
  runScope,
  runStatusLabel,
  runStatusState,
  stageCards,
  stageLabel,
  stageState,
  validateRunForm,
} from './leakage.logic';
import { DetectorSummary, DetectorsMeta, Finding, Run, Summary } from './leakage.model';

const RECENT_RUNS = 10;

/**
 * Vazamento de receita: indicadores por estágio, detectores, achados e execuções de detecção.
 *
 * Não existe total geral nesta tela e ela não calcula nenhum: cada estágio mostra seus próprios
 * valores, por moeda e por natureza (apurado × estimado), como a API devolveu (BR-062).
 */
@Component({
  selector: 'app-leakage',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    HxPageHeader, HxSection, HxCard, HxFilterBar, HxSelect, HxDateRange, HxDataTable, HxCell, HxBadge, HxMoney, HxLoadMore,
    HxSkeleton, HxError, HxEmpty, HxModal, LeakageStages, LeakageFindingPanel,
  ],
  template: `
    <hx-page-header eyebrow="Auditoria" title="Vazamento de receita"
                    lead="Treze detectores apontam perdas possíveis. Cada achado ocupa um único estágio; os valores são mostrados por estágio, por moeda e por natureza — apurado ou estimado.">
      @if (canRun) {
        <button type="button" class="primary compact" (click)="openRunForm()">Executar detecção</button>
      }
    </hx-page-header>

    @if (!canRead) {
      <hx-empty label="Sem permissão" message="Seu papel não tem a permissão de ver o vazamento de receita (leakage.read). Peça o acesso a quem administra os usuários." />
    } @else {
      <hx-card>
        <hx-filter-bar [activeCount]="sharedFilterCount()" [busy]="summary.loading() || findings.loading()" (cleared)="clearShared()">
          <hx-select label="Cliente" placeholder="Todos" [options]="clients()" [loading]="options.loading()"
                     [value]="filters.value().client_id" (valueChange)="filters.set({ client_id: $event, company_id: '' })" />
          <hx-select label="Empresa" placeholder="Todas" [options]="companies()" [loading]="options.loading()"
                     [value]="filters.value().company_id" (valueChange)="filters.set({ company_id: $event })" />
          <hx-select label="Detector" placeholder="Todos" [options]="detectorOptions"
                     [value]="filters.value().detector_key" (valueChange)="filters.set({ detector_key: $event })" />
          <hx-select label="Moeda" placeholder="Todas" [options]="currencies()" [loading]="options.loading()"
                     [value]="filters.value().currency" (valueChange)="filters.set({ currency: $event })" />
          <hx-date-range label="Período (data do fato)" [from]="filters.value().date_from" [to]="filters.value().date_to"
                         (fromChange)="filters.set({ date_from: $event })" (toChange)="filters.set({ date_to: $event })" />
        </hx-filter-bar>
        <p class="micro">Estes filtros recortam os indicadores, os detectores e a lista de achados.</p>
      </hx-card>

      <hx-section label="Indicadores por estágio">
        <hx-card>
          @if (summary.loading() && !summary.value()) {
            <hx-skeleton [count]="5" />
          } @else if (summary.error(); as problem) {
            <hx-error [title]="problem.title" [detail]="problem.detail">
              <button type="button" class="ghost compact" (click)="summary.reload()">Tentar de novo</button>
            </hx-error>
          } @else if (summary.value(); as s) {
            <div data-test="stages">
              @if (s.meta.notice) {
                <p class="alert" role="note" data-test="notice">{{ s.meta.notice }}</p>
              }
              <app-leakage-stages class="block next" [cards]="stages()" />
              @if (!anyFinding()) {
                <p class="micro next" data-test="stages-empty">
                  Nenhum achado no recorte. Os sete estágios aparecem vazios: nada foi detectado ainda ou os filtros não alcançam nenhum achado.
                </p>
              }
              <p class="micro next">
                Última execução de detecção: {{ s.meta.last_run_at ? dateTime(s.meta.last_run_at) : 'nenhuma execução concluída neste recorte' }}
                · indicadores gerados em {{ dateTime(s.meta.generated_at) }}
              </p>
            </div>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Perdas recorrentes">
        <hx-card>
          @if (summary.loading() && !summary.value()) {
            <hx-skeleton [count]="3" />
          } @else if (summary.error()) {
            <hx-error title="Perdas recorrentes indisponíveis" detail="Os indicadores não puderam ser carregados; veja o erro acima." />
          } @else if (!anyRecurring()) {
            <hx-empty label="Nenhuma perda recorrente" message="Nenhum achado recorrente no recorte escolhido." />
          } @else {
            <div data-test="recurring">
              <p class="micro">Subconjunto dos achados marcados como recorrentes — já contados nos indicadores acima, não se somam a eles.</p>
              <app-leakage-stages class="block next" [cards]="recurring()" />
            </div>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Detectores">
        <hx-card>
          @if (detectors.loading() && !detectors.value()) {
            <hx-skeleton [count]="6" />
          } @else if (detectors.error(); as problem) {
            <hx-error [title]="problem.title" [detail]="problem.detail">
              <button type="button" class="ghost compact" (click)="detectors.reload()">Tentar de novo</button>
            </hx-error>
          } @else if (detectorViews().length === 0) {
            <hx-empty label="Nenhum detector" message="O servidor não devolveu a lista de detectores." />
          } @else {
            <div data-test="detectors">
              @for (d of detectorViews(); track d.item.key) {
                <article class="entry" [attr.data-detector]="d.item.key" [attr.data-availability]="d.availability.status">
                  <div class="cluster">
                    <strong>{{ d.item.label }}</strong>
                    <span class="mono micro">v{{ d.item.version }}</span>
                    <hx-badge [label]="d.availability.label" [state]="d.availability.state" />
                  </div>
                  @if (d.availability.text; as text) {
                    <p class="micro" data-cell="availability">{{ text }}</p>
                  }
                  <p class="text">{{ d.item.description }}</p>
                  <p class="micro wrap"><strong>Método:</strong> {{ d.item.method }}</p>
                  <p class="micro wrap"><strong>Limitações:</strong> {{ d.item.limitations }}</p>
                  <p class="micro">Depende de: {{ requiresLabel(d.item.requires) }}</p>
                  @for (card of d.stages; track card.stage) {
                    <p class="micro" data-cell="stage">
                      {{ card.label }}: {{ count(card.count) }} achado(s)
                      @for (value of card.values; track value.key) {
                        · {{ value.natureLabel }}
                        @if (value.amount === null) {
                          {{ value.currency }} {{ notQuantified }}
                        } @else {
                          <hx-money [value]="value.amount" [currency]="value.currency" />
                        }
                      }
                    </p>
                  }
                  @if (d.stages.length === 0 && d.availability.status === 'available') {
                    <p class="micro" data-cell="stage">Nenhum achado deste detector no recorte.</p>
                  }
                </article>
              }
            </div>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Achados">
        <hx-card>
          <hx-filter-bar [activeCount]="listFilterCount()" [busy]="findings.loading()" (cleared)="filters.set({ stage: '', is_recurring: '', amount_is_estimate: '' })">
            <hx-select label="Estágio" placeholder="Todos" [options]="stageOptions"
                       [value]="filters.value().stage" (valueChange)="filters.set({ stage: $event })" />
            <hx-select label="Recorrência" placeholder="Todos" [options]="recurringOptions"
                       [value]="filters.value().is_recurring" (valueChange)="filters.set({ is_recurring: $event })" />
            <hx-select label="Natureza do valor" placeholder="Todas" [options]="estimateOptions"
                       [value]="filters.value().amount_is_estimate" (valueChange)="filters.set({ amount_is_estimate: $event })" />
          </hx-filter-bar>

          <hx-data-table [columns]="findingColumns" [rows]="findings.items()" [rowKey]="findingKey" [serverSide]="true"
                         [loading]="findings.loading()" [error]="findings.error()?.detail ?? null"
                         [clickable]="true" (rowClick)="openFinding($event)"
                         emptyLabel="Nenhum achado" [emptyMessage]="findingsEmpty()">
            <ng-template hxCell="stage" [hxCellOf]="findings.items()" let-row>
              <hx-badge [label]="stageLabel(row.stage)" [state]="stageState(row.stage)" />
              @if (row.condition_cleared) {
                <span class="micro block">condição desfeita nos dados</span>
              }
            </ng-template>
            <ng-template hxCell="amount" [hxCellOf]="findings.items()" let-row>
              @let a = amountOf(row);
              @if (a.value === null) {
                <span class="absent" title="Sem valor: não é zero">{{ a.nature === 'recovered' ? 'valor recuperado não informado' : notQuantified }}</span>
              } @else {
                <hx-money [value]="a.value" [currency]="row.currency" />
                <span class="micro block">{{ a.natureLabel }}</span>
              }
              @if (a.method) {
                <span class="micro block wrap">Método: {{ a.method }}</span>
              }
            </ng-template>
          </hx-data-table>
          <hx-load-more [count]="findings.items().length" [hasMore]="findings.hasMore()" [loading]="findings.loadingMore()"
                        [error]="findings.moreError()?.detail ?? null" noun="achado(s)" (more)="findings.loadMore()" />
        </hx-card>
      </hx-section>

      <hx-section label="Execuções de detecção">
        <hx-card>
          @if (runs.loading() && runs.items().length === 0) {
            <hx-skeleton [count]="3" />
          } @else if (runs.error(); as problem) {
            <hx-error [title]="problem.title" [detail]="problem.detail">
              <button type="button" class="ghost compact" (click)="runs.reload()">Tentar de novo</button>
            </hx-error>
          } @else if (runs.items().length === 0) {
            <hx-empty label="Nenhuma execução" [message]="runsEmpty()" />
          } @else {
            <div data-test="runs">
              @for (view of runViews(); track view.run.id) {
                <article class="entry" [attr.data-run]="view.run.id">
                  <div class="cluster">
                    <hx-badge [label]="runStatusLabel(view.run.status)" [state]="runStatusState(view.run.status)" />
                    <strong>{{ runScope(view.run) }}</strong>
                    <span class="mono micro">{{ runPeriod(view.run) }}</span>
                  </div>
                  <p class="micro">
                    Solicitada por {{ view.run.requested_by?.full_name || 'pessoa não registrada' }} em {{ dateTime(view.run.requested_at) }}
                    · motor v{{ view.run.engine_version }}
                  </p>
                  @if (view.run.status === 'failed') {
                    <p class="alert" role="alert">{{ view.run.failure_reason || 'A execução falhou e o servidor não informou o motivo.' }}</p>
                  } @else if (view.pending) {
                    <p class="micro" role="status">Na fila ou em andamento: o resultado por detector só existe quando a execução termina.</p>
                  } @else {
                    <p class="micro" data-cell="counts">
                      Criados {{ runCount(view.run.created_count) }} · Atualizados {{ runCount(view.run.updated_count) }} · Agrupados
                      {{ runCount(view.run.merged_count) }} · Inalterados {{ runCount(view.run.unchanged_count) }} · Condição desfeita
                      {{ runCount(view.run.cleared_count) }}
                    </p>
                  }
                  @if (view.detectors.length > 0) {
                    <details>
                      <summary>Resultado por detector ({{ view.detectors.length }})</summary>
                      <div class="scroll">
                        <table>
                          <caption class="sr-only">Resultado por detector desta execução</caption>
                          <thead>
                            <tr>
                              <th scope="col">Detector</th><th scope="col">Disponibilidade</th>
                              <th scope="col" class="num">Candidatos</th><th scope="col" class="num">Criados</th>
                              <th scope="col" class="num">Atualizados</th><th scope="col" class="num">Agrupados</th>
                              <th scope="col" class="num">Inalterados</th><th scope="col" class="num">Condição desfeita</th>
                            </tr>
                          </thead>
                          <tbody>
                            @for (d of view.detectors; track d.key) {
                              <tr [attr.data-run-detector]="d.key">
                                <td>{{ d.label }} <span class="mono micro">v{{ d.version }}</span></td>
                                <td class="wrap" data-cell="availability">{{ d.availability }}</td>
                                <td class="num mono">{{ d.candidates }}</td>
                                <td class="num mono">{{ d.created }}</td>
                                <td class="num mono">{{ d.updated }}</td>
                                <td class="num mono">{{ d.merged }}</td>
                                <td class="num mono">{{ d.unchanged }}</td>
                                <td class="num mono">{{ d.cleared }}</td>
                              </tr>
                            }
                          </tbody>
                        </table>
                      </div>
                    </details>
                  }
                </article>
              }
            </div>
            <hx-load-more [count]="runs.items().length" [hasMore]="runs.hasMore()" [loading]="runs.loadingMore()"
                          [error]="runs.moreError()?.detail ?? null" noun="execução(ões)" (more)="runs.loadMore()" />
            @if (hasPendingRun()) {
              <p class="micro next" role="status">Há execução na fila ou em andamento: a lista é atualizada sozinha.</p>
            }
          }
        </hx-card>
      </hx-section>

      @if (filters.value().achado; as findingId) {
        <app-leakage-finding-panel [id]="findingId" (closed)="filters.set({ achado: '' })" (changed)="onFindingChanged()" />
      }
    }

    @if (creating()) {
      <hx-modal title="Executar detecção de vazamento" (closed)="creating.set(false)">
        <form class="stack" (submit)="submitRun($event)" novalidate>
          <p class="micro">
            A execução entra na fila e roda os treze detectores sobre o período. Detector sem os dados de que depende fica indisponível, com o
            motivo. Achados já decididos por uma pessoa são preservados.
          </p>
          <hx-select label="Cliente" [required]="true" [options]="formClients()" [loading]="options.loading()"
                     [value]="runClient()" (valueChange)="pickRunClient($event)" [error]="runError('client_id')" />
          <hx-select label="Empresa (opcional)" placeholder="Todas as empresas do cliente" [options]="formCompanies()"
                     [value]="runCompany()" (valueChange)="runCompany.set($event)" [error]="runError('company_id')" />
          <hx-date-range label="Período" [(from)]="runStart" [(to)]="runEnd"
                         [error]="runError('period_start') ?? runError('period_end')" />
          @if (runProblem(); as p) {
            @if (!runHasFieldErrors()) {
              <p class="alert" role="alert">{{ p.detail }}</p>
            }
          }
          <div class="cluster">
            <button type="button" class="ghost" (click)="creating.set(false)">Cancelar</button>
            <button type="submit" class="primary" [disabled]="submitting()">{{ submitting() ? 'Enviando…' : 'Executar detecção' }}</button>
          </div>
        </form>
      </hx-modal>
    }
  `,
  styleUrl: './leakage.css',
})
export class Leakage {
  private readonly api = inject(LeakageApi);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  protected readonly canRead = this.auth.can('leakage.read');
  protected readonly canRun = this.canRead && this.auth.can('audits.run');

  protected readonly detectorOptions = DETECTOR_OPTIONS;
  protected readonly stageOptions = STAGE_OPTIONS;
  protected readonly recurringOptions = RECURRING_OPTIONS;
  protected readonly estimateOptions = ESTIMATE_OPTIONS;
  protected readonly notQuantified = NOT_QUANTIFIED;
  protected readonly stageLabel = stageLabel;
  protected readonly stageState = stageState;
  protected readonly requiresLabel = requiresLabel;
  protected readonly runStatusLabel = runStatusLabel;
  protected readonly runStatusState = runStatusState;
  protected readonly runScope = runScope;
  protected readonly runPeriod = runPeriod;
  protected readonly runCount = runCount;
  protected readonly amountOf = findingAmount;
  protected readonly count = formatCount;
  protected readonly dateTime = formatDateTime;

  protected readonly filters = routeFilters(FILTER_DEFAULTS, { ignoreInCount: ['achado'] });
  protected readonly options = filterOptionsResource(inject(ApiService), () => this.canRead);

  protected readonly clients = computed(() => clientOptions(this.options.value(), this.filters.value().client_id));
  protected readonly companies = computed(() =>
    companyOptions(this.options.value(), this.filters.value().client_id, this.filters.value().company_id),
  );
  protected readonly currencies = computed(() => currencyOptions(this.options.value(), this.filters.value().currency));

  // Cada bloco recarrega só quando os filtros que o afetam mudam.
  private readonly summaryQuery = computed(() => JSON.stringify(queryOf(this.filters.value(), SUMMARY_FILTER_KEYS)));
  private readonly findingsQuery = computed(() => JSON.stringify(queryOf(this.filters.value(), FINDING_FILTER_KEYS)));
  private readonly runsQuery = computed(() => this.filters.value().client_id);

  protected readonly sharedFilterCount = computed(() => Object.keys(queryOf(this.filters.value(), SUMMARY_FILTER_KEYS)).length);
  protected readonly listFilterCount = computed(() => Object.keys(queryOf(this.filters.value(), LIST_ONLY_FILTER_KEYS)).length);

  protected readonly summary = apiResource<Summary, string>({
    params: () => (this.canRead ? this.summaryQuery() : undefined),
    load: (query) => this.api.summary(JSON.parse(query) as Record<string, string>),
  });
  /** Sempre sete cartões; nenhum valor é somado na tela. */
  protected readonly stages = computed(() => stageCards(this.summary.value()?.stages));
  protected readonly recurring = computed(() => stageCards(this.summary.value()?.recurring));
  protected readonly anyFinding = computed(() => hasAnyFinding(this.summary.value()?.stages));
  protected readonly anyRecurring = computed(() => hasAnyFinding(this.summary.value()?.recurring));

  protected readonly detectors = apiResource<Collection<DetectorSummary, DetectorsMeta>, string>({
    params: () => (this.canRead ? this.summaryQuery() : undefined),
    load: (query) => this.api.detectors(JSON.parse(query) as Record<string, string>),
  });
  protected readonly detectorViews = computed(() =>
    (this.detectors.value()?.data ?? []).map((item) => ({
      item,
      availability: availabilityView(item.availability),
      // Só os estágios em que o detector tem achado; os valores vêm prontos, por moeda e natureza.
      stages: stageCards(item.stages).filter((card) => card.count > 0),
    })),
  );

  protected readonly findings = cursorList<Finding, Record<string, string>>((params, cursor) => this.api.findings(params, cursor));
  protected readonly runs = cursorList<Run, Record<string, string>>((params, cursor) => this.api.runs(params, cursor, RECENT_RUNS));

  protected readonly runViews = computed(() =>
    this.runs.items().map((run) => ({ run, pending: isRunPending(run.status), detectors: detectorRunViews(run.detectors) })),
  );
  protected readonly hasPendingRun = computed(() => this.runs.items().some((run) => isRunPending(run.status)));

  protected readonly findingsEmpty = computed(() =>
    this.sharedFilterCount() + this.listFilterCount() > 0
      ? 'Nenhum achado corresponde aos filtros aplicados.'
      : this.canRun
        ? 'Nenhum achado de vazamento foi detectado ainda. Use "Executar detecção" para rodar os detectores sobre um período.'
        : 'Nenhum achado de vazamento foi detectado ainda.',
  );
  protected readonly runsEmpty = computed(() =>
    this.filters.value().client_id !== ''
      ? 'Nenhuma execução de detecção foi pedida para este cliente.'
      : this.canRun
        ? 'Nenhuma execução de detecção foi pedida ainda. Use "Executar detecção".'
        : 'Nenhuma execução de detecção foi pedida ainda.',
  );

  protected readonly findingColumns: readonly HxColumn<Finding>[] = [
    {
      key: 'detector',
      label: 'Detector',
      value: (f) => {
        const others = correlatedLabels(f);
        return others.length > 0 ? `${detectorLabel(f.detector_key)} (+${others.length} correlato(s))` : detectorLabel(f.detector_key);
      },
    },
    { key: 'occurred_on', label: 'Data do fato', mono: true, value: (f) => formatDate(f.occurred_on) },
    { key: 'stage', label: 'Estágio', value: (f) => stageLabel(f.stage) },
    { key: 'amount', label: 'Valor', align: 'right', value: (f) => findingAmount(f).text },
    { key: 'confidence', label: 'Confiança', align: 'right', mono: true, value: (f) => formatConfidence(f.confidence) },
    { key: 'recurring', label: 'Recorrente', value: (f) => (f.is_recurring ? 'Sim' : 'Não') },
    { key: 'company', label: 'Empresa', value: (f) => f.company_name },
    { key: 'client', label: 'Cliente', value: (f) => f.client_name },
  ];

  protected readonly findingKey = (finding: Finding): string => finding.id;

  // Formulário "Executar detecção".
  protected readonly creating = signal(false);
  protected readonly submitting = signal(false);
  protected readonly submitted = signal(false);
  protected readonly runClient = signal('');
  protected readonly runCompany = signal('');
  protected readonly runStart = signal('');
  protected readonly runEnd = signal('');
  protected readonly runProblem = signal<ApiProblem | null>(null);
  private readonly runApiErrors = signal<Record<string, string>>({});

  private readonly runForm = computed(() => ({
    client_id: this.runClient(),
    company_id: this.runCompany(),
    period_start: this.runStart(),
    period_end: this.runEnd(),
  }));
  private readonly runLocalErrors = computed(() => validateRunForm(this.runForm()));
  protected readonly runHasFieldErrors = computed(() => Object.keys(this.runApiErrors()).length > 0);

  protected readonly formClients = computed(() => clientOptions(this.options.value()));
  protected readonly formCompanies = computed(() => (this.runClient() === '' ? [] : companyOptions(this.options.value(), this.runClient())));

  constructor() {
    if (!this.canRead) {
      return;
    }
    effect(() => this.findings.reload(JSON.parse(this.findingsQuery()) as Record<string, string>));
    effect(() => this.runs.reload(queryOf({ client_id: this.runsQuery() }, ['client_id'])));
    // Sondagem leve: só enquanto houver execução na fila ou em andamento; para ao destruir a tela.
    interval(POLL_INTERVAL_MS)
      .pipe(takeUntilDestroyed())
      .subscribe(() => {
        for (const run of this.runs.items().filter((r) => isRunPending(r.status))) {
          this.refreshRun(run.id);
        }
      });
  }

  protected clearShared(): void {
    this.filters.set({ client_id: '', company_id: '', detector_key: '', currency: '', date_from: '', date_to: '' });
  }

  protected openFinding(finding: Finding): void {
    this.filters.set({ achado: finding.id });
  }

  /** O estágio de um achado mudou no painel: indicadores, detectores e lista ficaram velhos. */
  protected onFindingChanged(): void {
    this.summary.reload();
    this.detectors.reload();
    this.findings.reload();
  }

  /** Erro de API do campo; erro de tela só depois da primeira tentativa de envio. */
  protected runError(field: string): string | null {
    return this.runApiErrors()[field] ?? (this.submitted() ? (this.runLocalErrors()[field] ?? null) : null);
  }

  protected openRunForm(): void {
    this.runClient.set(this.filters.value().client_id);
    this.runCompany.set(this.filters.value().company_id);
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
        this.toast.push('Detecção de vazamento colocada na fila.', 'ok');
        // A lista pode estar recortada por outro cliente: recarrega em vez de inserir.
        this.runs.reload();
      },
      error: (error: unknown) => {
        this.submitting.set(false);
        this.runProblem.set(problemOf(error));
        this.runApiErrors.set(runFieldErrors(error));
      },
    });
  }

  private refreshRun(id: string): void {
    this.api.run(id, true).subscribe({
      next: (fresh) => {
        this.runs.replace(fresh);
        if (!isRunPending(fresh.status)) {
          // A execução terminou: indicadores, detectores e achados mudaram.
          this.summary.reload();
          this.detectors.reload();
          this.findings.reload();
        }
      },
      error: () => undefined,
    });
  }
}
