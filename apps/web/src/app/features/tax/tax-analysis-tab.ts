import { Component, computed, effect, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiProblem, ApiService, Collection, cursorList, problemOf } from '../../core/api';
import {
  HxBadge, HxCard, HxEmpty, HxError, HxField, HxLoadMore, HxSelect, HxSkeleton,
  formatDate, formatDateTime, routeFilters,
} from '../../ui';
import { companyLookup } from '../companies/company-lookup';
import {
  AnalysisLine, LineView, OUTCOME_LABELS, REGIME_LABELS, SOURCE_LABELS, TAX_DISCLAIMER, TAX_TYPE_LABELS, TaxAnalysis,
  VERIFICATION_LABELS, analysisErrors, labelOf, lineView, outcomeState, scopeLabel, validityLabel, verificationState,
} from './tax.models';

interface LineRow {
  readonly line: AnalysisLine;
  readonly view: LineView;
}

@Component({
  selector: 'app-tax-analysis-tab',
  imports: [RouterLink, HxCard, HxSelect, HxField, HxBadge, HxEmpty, HxError, HxSkeleton, HxLoadMore],
  template: `
    <!-- BR-085: a ressalva fica fora de qualquer condição; aparece carregando, vazio, com erro e com resultado. -->
    <p class="alert warn disclaimer" role="note"><strong>Ressalva.</strong> {{ disclaimer }}</p>

    <hx-card>
      <form class="stack" (submit)="run($event)" novalidate>
        <div class="form-grid">
          <hx-select label="Empresa" [options]="companies.options()" [loading]="companies.loading()" [value]="companyId()"
                     (valueChange)="pickCompany($event)" [required]="true" placeholder="Escolha a empresa"
                     [error]="err('company_id')" [hint]="companies.hint()" emptyHint="Nenhuma empresa visível no seu escopo." />
          <hx-field label="Início do período" type="date" [(value)]="from" [required]="true" [error]="err('period_start')" />
          <hx-field label="Fim do período" type="date" [(value)]="to" [required]="true" [error]="err('period_end')" />
        </div>
        <p class="micro">
          O período é avaliado pela data de competência (fato gerador) de cada transação, contra o perfil e as regras vigentes
          em cada trecho. Cada execução fica registrada com as regras e versões usadas.
        </p>
        @if (runProblem(); as problem) {
          <p class="alert" role="alert">{{ problem.detail }}</p>
        }
        <div><button type="submit" class="primary" [disabled]="running()">{{ running() ? 'Analisando…' : 'Analisar período' }}</button></div>
      </form>
    </hx-card>

    @if (running() || opening()) {
      <hx-card><hx-skeleton [count]="5" /></hx-card>
    } @else if (openProblem(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail" />
    } @else if (result(); as a) {
      <hx-card>
        <div class="stack">
          <div class="head">
            <h2 class="eyebrow">{{ a.company_name }} · {{ date(a.period_start) }} a {{ date(a.period_end) }}</h2>
            <span class="cluster">
              <hx-badge [label]="outcomeLabel(a.outcome)" [state]="outcomeState(a.outcome)" />
              @if (a.stale) {
                <hx-badge label="Desatualizada" state="hot" />
              }
            </span>
          </div>
          @if (a.stale) {
            <p class="alert" role="alert">
              Esta análise ficou desatualizada em {{ dateTime(a.stale_at) }}: {{ a.stale_reason ?? 'uma regra usada foi alterada' }}.
              Ela é mantida como registro do que foi apresentado; rode uma nova análise para o mesmo período.
            </p>
          }
          <p class="alert warn" role="note">{{ a.disclaimer }}</p>
          <p class="micro">{{ a.methodology }}</p>
          <p class="micro">
            Gerada em {{ dateTime(a.created_at) }} por {{ a.requested_by_name ?? 'ator não registrado' }}
            · motor <span class="mono">{{ a.engine_version }}</span>
            · impressão dos dados de entrada <span class="mono">{{ a.input_hash.slice(0, 16) }}…</span>
          </p>

          <ul class="lines">
            @for (row of rows(); track $index) {
              <li class="stack">
                <div class="head">
                  <span><strong>{{ row.view.period }}</strong> · {{ regimeLabel(row.line.regime) }}</span>
                  <hx-badge [label]="row.view.statusLabel" [state]="row.view.state" />
                </div>

                @if (row.line.status === 'no_conclusion') {
                  <p class="alert warn" role="note">
                    <strong>Sem conclusão: {{ row.view.reasonLabel }}.</strong> {{ row.line.message }}
                  </p>
                } @else {
                  <p>{{ row.line.message }}</p>
                }

                @if (row.view.amount) {
                  <p class="figure">
                    <span class="mono amount">{{ row.view.amount }}</span>
                    <span class="micro">= base {{ row.view.base }} × alíquota {{ row.view.rate }}</span>
                  </p>
                  @if (row.line.base; as base) {
                    <p class="micro">{{ base.label }}: {{ base.criteria }} {{ base.transaction_count }} transação(ões) na base.</p>
                  }
                }

                @if (row.line.rule; as rule) {
                  <p class="micro">
                    Regra:
                    <a [routerLink]="['/tributacao/regras', rule.rule_id]">{{ rule.title }}</a>
                    · versão {{ rule.version }} · {{ taxLabel(rule.tax_type) }} · {{ scopeOf(rule) }}
                    · {{ rule.legal_citation }}
                    · vigência {{ validity(rule.valid_from, rule.valid_to) }}
                    · publicada em {{ date(rule.published_at) }}
                    · fonte: <a [href]="rule.official_url" target="_blank" rel="noopener noreferrer">{{ sourceLabel(rule.source) }} ↗</a>
                    · <hx-badge [label]="verificationLabel(rule.verification_status)" [state]="verificationState(rule.verification_status)" />
                    {{ rule.verified_at ? 'em ' + date(rule.verified_at) : '' }}
                  </p>
                }
                @for (alert of row.line.alerts; track alert) {
                  <p class="alert warn" role="note">{{ alert }}</p>
                }
              </li>
            }
          </ul>
        </div>
      </hx-card>
    } @else {
      <hx-empty label="Nenhuma análise aberta"
                message="Escolha a empresa e o período e rode a análise, ou abra uma análise anterior. Nenhum valor é exibido antes de existir resultado." />
    }

    <hx-card>
      <h2 class="eyebrow">Análises anteriores</h2>
      @if (!companyId()) {
        <p class="micro">Escolha uma empresa para ver as análises já registradas.</p>
      } @else if (previous.loading()) {
        <hx-skeleton [count]="3" />
      } @else if (previous.error(); as problem) {
        <hx-error [title]="problem.title" [detail]="problem.detail" />
      } @else if (previous.isEmpty()) {
        <p class="micro">Nenhuma análise registrada para esta empresa.</p>
      } @else {
        <ul class="lines">
          @for (a of previous.items(); track a.id) {
            <li class="head">
              <span>
                {{ date(a.period_start) }} a {{ date(a.period_end) }}
                <span class="micro"> · gerada em {{ dateTime(a.created_at) }} por {{ a.requested_by_name ?? 'ator não registrado' }}</span>
              </span>
              <span class="cluster">
                <hx-badge [label]="outcomeLabel(a.outcome)" [state]="outcomeState(a.outcome)" />
                @if (a.stale) {
                  <hx-badge label="Desatualizada" state="hot" />
                }
                <button type="button" class="ghost compact" (click)="openAnalysis(a.id)">Abrir</button>
              </span>
            </li>
          }
        </ul>
        <hx-load-more [count]="previous.items().length" [hasMore]="previous.hasMore()" [loading]="previous.loadingMore()"
                      [error]="previous.moreError()?.detail ?? null" noun="análise(s)" (more)="previous.loadMore()" />
      }
    </hx-card>
  `,
  styles: `
    :host {
      display: grid;
      gap: var(--s-4);
    }
    p {
      margin: 0;
    }
    .head {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      justify-content: space-between;
      gap: var(--s-2);
    }
    .lines {
      list-style: none;
      margin: 0;
      padding: 0;
      display: grid;
      gap: var(--s-3);
    }
    .lines li + li {
      border-top: 1px solid var(--line);
      padding-top: var(--s-3);
    }
    .figure {
      display: flex;
      flex-wrap: wrap;
      align-items: baseline;
      gap: var(--s-2);
    }
    .amount {
      font-size: 1.25rem;
    }
  `,
})
export class TaxAnalysisTab {
  private readonly api = inject(ApiService);

  protected readonly disclaimer = TAX_DISCLAIMER;
  protected readonly filters = routeFilters({ company_id: '' });
  protected readonly companies = companyLookup();
  protected readonly companyId = computed(() => this.filters.value().company_id);

  protected readonly from = signal('');
  protected readonly to = signal('');
  protected readonly submitted = signal(false);
  protected readonly running = signal(false);
  protected readonly opening = signal(false);
  protected readonly runProblem = signal<ApiProblem | null>(null);
  protected readonly openProblem = signal<ApiProblem | null>(null);
  protected readonly result = signal<TaxAnalysis | null>(null);

  protected readonly rows = computed<readonly LineRow[]>(() => (this.result()?.lines ?? []).map((line) => ({ line, view: lineView(line) })));

  private readonly errors = computed(() => analysisErrors(this.companyId(), this.from(), this.to()));

  protected readonly previous = cursorList<TaxAnalysis, Record<string, string>>((params, cursor) =>
    this.api.get<Collection<TaxAnalysis>>('/tax/analysis', { ...params, cursor, limit: 20 }),
  );

  protected readonly outcomeState = outcomeState;
  protected readonly verificationState = verificationState;
  protected readonly validity = validityLabel;

  constructor() {
    effect(() => {
      const id = this.companyId();
      if (id) {
        this.previous.reload({ company_id: id });
      } else {
        this.previous.cancel();
      }
    });
  }

  protected err(field: string): string | null {
    return this.runProblem()?.fields[field] ?? (this.submitted() ? (this.errors()[field] ?? null) : null);
  }

  protected pickCompany(id: string): void {
    this.filters.set({ company_id: id });
    this.result.set(null);
    this.openProblem.set(null);
  }

  protected run(event: Event): void {
    event.preventDefault();
    this.submitted.set(true);
    if (Object.keys(this.errors()).length > 0 || this.running()) {
      return;
    }
    this.running.set(true);
    this.runProblem.set(null);
    this.openProblem.set(null);
    this.api
      .post<TaxAnalysis>('/tax/analysis', { company_id: this.companyId(), period_start: this.from(), period_end: this.to() })
      .subscribe({
        next: (analysis) => {
          this.running.set(false);
          this.result.set(analysis);
          this.previous.reload();
        },
        error: (failure: unknown) => {
          this.running.set(false);
          this.runProblem.set(problemOf(failure));
        },
      });
  }

  protected openAnalysis(id: string): void {
    this.opening.set(true);
    this.openProblem.set(null);
    this.api.get<TaxAnalysis>(`/tax/analysis/${id}`).subscribe({
      next: (analysis) => {
        this.opening.set(false);
        this.result.set(analysis);
      },
      error: (failure: unknown) => {
        this.opening.set(false);
        this.result.set(null);
        this.openProblem.set(problemOf(failure));
      },
    });
  }

  protected date(value: string | null): string {
    return formatDate(value);
  }

  protected dateTime(value: string | null): string {
    return formatDateTime(value);
  }

  protected outcomeLabel(outcome: string): string {
    return labelOf(OUTCOME_LABELS, outcome);
  }

  protected regimeLabel(regime: string): string {
    return labelOf(REGIME_LABELS, regime);
  }

  protected taxLabel(type: string): string {
    return labelOf(TAX_TYPE_LABELS, type);
  }

  protected sourceLabel(source: string): string {
    return labelOf(SOURCE_LABELS, source);
  }

  protected verificationLabel(status: string): string {
    return labelOf(VERIFICATION_LABELS, status);
  }

  protected scopeOf(rule: { scope: string; scope_code: string | null }): string {
    return scopeLabel(rule);
  }
}
