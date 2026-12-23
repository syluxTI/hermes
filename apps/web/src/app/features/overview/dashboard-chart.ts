import { ChangeDetectionStrategy, Component, computed, inject, input } from '@angular/core';

import { ApiService, apiResource } from '../../core/api';
import { HxBarChart, HxBreakdown, HxEmpty, HxError, HxLineChart, HxSkeleton } from '../../ui';
import { Chart, ChartPanel, GRANULARITY_LABELS, categoryPanels, timePanels } from './dashboard.logic';

/**
 * Um gráfico do dashboard (`GET /dashboard/charts/{key}`), com carregamento, erro e vazio próprios:
 * a falha de um não derruba os outros. Havendo mais de uma moeda, cada uma ganha o seu gráfico.
 */
@Component({
  selector: 'app-dashboard-chart',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxBarChart, HxLineChart, HxBreakdown, HxSkeleton, HxError, HxEmpty],
  template: `
    @if (chart.loading() && !chart.value()) {
      <hx-skeleton [count]="5" />
    } @else if (chart.error(); as problem) {
      <hx-error title="Gráfico indisponível" [detail]="problem.detail">
        <button type="button" class="ghost compact" (click)="chart.reload()">Tentar de novo</button>
      </hx-error>
    } @else if (chart.value(); as c) {
      <header>
        <h3>{{ c.label }}</h3>
        @if (!c.available) {
          <span class="tag">indisponível</span>
        } @else if (c.granularity) {
          <span class="tag">{{ granularityLabel() }}</span>
        }
      </header>

      @if (!c.available) {
        <p class="reason">{{ c.reason ?? 'A API não informou o motivo da indisponibilidade.' }}</p>
      } @else if (panels().length === 0) {
        <hx-empty label="Sem dados no recorte" message="Nenhum registro real compõe este gráfico com os filtros aplicados. Nada é desenhado antes de existir dado." />
      } @else {
        @for (panel of panels(); track panel.currency) {
          <div class="panel" [attr.aria-busy]="chart.loading()">
            @if (panel.breakdown.length > 0) {
              <hx-breakdown [title]="panelTitle(panel)" [items]="panel.breakdown" [currency]="panel.currency" sort="desc" />
            } @else if (draw() === 'line') {
              <hx-line-chart [title]="panelTitle(panel)" [series]="panel.series" [categories]="panel.categories" [currency]="panel.currency" />
            } @else {
              <hx-bar-chart [title]="panelTitle(panel)" [series]="panel.series" [categories]="panel.categories" [currency]="panel.currency"
                            mode="grouped" [categoryLabel]="time() ? 'Período' : 'Categoria'" />
            }
            @for (note of panel.notes; track note) {
              <p class="micro">{{ note }}</p>
            }
          </div>
        }
        @if (c.truncated) {
          <p class="micro">Há mais categorias do que o gráfico comporta: só as com mais registros são exibidas.</p>
        }
      }

      <details>
        <summary class="micro">Como é calculado</summary>
        <p class="micro">{{ c.definition }}</p>
      </details>
    }
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      gap: var(--s-3);
      padding: var(--s-5);
      border: 1px solid var(--line);
      border-radius: var(--r-card);
      min-width: 0;
    }

    header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: var(--s-3);
    }

    h3 {
      font-size: 16px;
    }

    .reason {
      font-size: 13px;
      color: var(--fg-body);
    }

    .panel {
      display: flex;
      flex-direction: column;
      gap: var(--s-2);
      min-width: 0;
    }

    summary {
      cursor: pointer;
    }

    details p {
      margin-top: var(--s-2);
      max-width: 70ch;
    }
  `,
})
export class DashboardChart {
  private readonly api = inject(ApiService);

  readonly chartKey = input.required<string>();
  readonly draw = input<'bar' | 'line' | 'category'>('bar');
  /** Série temporal: aceita granularidade. */
  readonly time = input(false);
  /** Filtros do dashboard, os mesmos do resumo. */
  readonly params = input<Readonly<Record<string, string>>>({});
  readonly granularity = input('');
  /** Muda quando a tela pede atualização. */
  readonly refresh = input(0);

  protected readonly chart = apiResource({
    params: () => ({
      key: this.chartKey(),
      query: this.time() && this.granularity() !== '' ? { ...this.params(), granularity: this.granularity() } : this.params(),
      refresh: this.refresh(),
    }),
    load: ({ key, query }) => this.api.get<Chart>(`/dashboard/charts/${key}`, query, { silent: true }),
  });

  protected readonly panels = computed<readonly ChartPanel[]>(() => {
    const chart = this.chart.value();
    if (!chart || !chart.available) {
      return [];
    }
    return chart.kind === 'time_series' ? timePanels(chart) : categoryPanels(chart);
  });

  protected readonly granularityLabel = computed(() => {
    const granularity = this.chart.value()?.granularity ?? '';
    return GRANULARITY_LABELS[granularity] ?? granularity;
  });

  /** Com mais de uma moeda, cada gráfico diz de qual é. */
  protected panelTitle(panel: ChartPanel): string | null {
    return this.panels().length > 1 ? `Em ${panel.currency}` : null;
  }
}
