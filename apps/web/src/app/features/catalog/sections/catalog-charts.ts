import { ChangeDetectionStrategy, Component, signal } from '@angular/core';

import { BreakdownItem, ChartSeries, HxBarChart, HxBreakdown, HxLineChart } from '../../../ui/charts';
import { HxCard, HxSection } from '../../../ui/structure';

/** Demonstração dos gráficos. Todos os números aqui são amostra de catálogo, rotulados como tal. */
@Component({
  selector: 'app-catalog-charts',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxSection, HxCard, HxBarChart, HxLineChart, HxBreakdown],
  template: `
    <hx-section label="Gráficos · barras">
      <div class="grid">
        <hx-card>
          <p class="sample tag grid">amostra de catálogo</p>
          <hx-bar-chart
            [title]="'Bruto × líquido · ' + (stacked() ? 'empilhado' : 'agrupado')"
            [series]="pair"
            [categories]="months"
            [mode]="stacked() ? 'stacked' : 'grouped'"
          />
          <div class="row">
            <button type="button" class="ghost compact" (click)="stacked.set(!stacked())">
              {{ stacked() ? 'Agrupar' : 'Empilhar' }}
            </button>
          </div>
        </hx-card>
        <hx-card>
          <p class="sample tag grid">amostra de catálogo</p>
          <hx-bar-chart
            title="Negativos e valor desconhecido"
            [series]="signedSeries"
            [categories]="months"
            mode="stacked"
          />
        </hx-card>
        <hx-card>
          <p class="sample tag grid">amostra de catálogo</p>
          <hx-bar-chart title="Seis séries · opacidade, hachura e contorno" [series]="six" [categories]="quarters" [compactAxis]="true" />
        </hx-card>
      </div>
    </hx-section>

    <hx-section label="Gráficos · linhas">
      <div class="grid">
        <hx-card>
          <p class="sample tag grid">amostra de catálogo</p>
          <hx-line-chart title="Evolução com lacuna" [series]="pair" [categories]="months" />
        </hx-card>
        <hx-card>
          <p class="sample tag grid">amostra de catálogo</p>
          <hx-line-chart title="Área · eixo fora do zero" [series]="single" [categories]="months" [area]="true" [fromZero]="false" />
        </hx-card>
        <hx-card>
          <p class="sample tag grid">amostra de catálogo</p>
          <hx-line-chart title="Seis séries · sólido, tracejado e pontilhado" [series]="six" [categories]="quarters" [compactAxis]="true" />
        </hx-card>
      </div>
    </hx-section>

    <hx-section label="Gráficos · composição">
      <div class="grid">
        <hx-card>
          <p class="sample tag grid">amostra de catálogo</p>
          <hx-breakdown title="Taxas por instituição" [items]="fees" sort="desc" />
        </hx-card>
        <hx-card>
          <p class="sample tag grid">amostra de catálogo</p>
          <hx-breakdown title="Com item desconhecido · total parcial" [items]="partialFees" sort="desc" />
        </hx-card>
      </div>
    </hx-section>

    <hx-section label="Gráficos · estados">
      <div class="grid">
        <hx-card>
          <hx-bar-chart title="Carregando" [loading]="true" />
        </hx-card>
        <hx-card>
          <hx-line-chart title="Erro" error="A API respondeu 503. A origem não foi alcançada." />
        </hx-card>
        <hx-card>
          <hx-bar-chart title="Vazio · sem série" />
        </hx-card>
        <hx-card>
          <hx-line-chart
            title="Vazio · série só com desconhecidos"
            [series]="unknownOnly"
            [categories]="months"
            emptyLabel="Sem valores conhecidos"
            emptyMessage="As origens não informaram valor para o período. Nenhum eixo é desenhado com zeros."
          />
        </hx-card>
        <hx-card>
          <hx-breakdown title="Composição vazia" />
        </hx-card>
        <hx-card>
          <hx-breakdown title="Composição carregando" [loading]="true" />
        </hx-card>
      </div>
    </hx-section>
  `,
  styles: `
    .grid {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(min(100%, 420px), 1fr));
      gap: var(--s-4);
    }

    .sample {
      width: fit-content;
      max-width: none;
      margin-bottom: var(--s-4);
    }

    .row {
      display: flex;
      gap: var(--s-2);
      margin-top: var(--s-4);
    }
  `,
})
export class CatalogCharts {
  protected readonly stacked = signal(false);

  protected readonly months = ['jul/2026', 'ago/2026', 'set/2026', 'out/2026', 'nov/2026', 'dez/2026'];
  protected readonly quarters = ['1T/2026', '2T/2026', '3T/2026', '4T/2026'];

  protected readonly pair: readonly ChartSeries[] = [
    {
      key: 'gross',
      label: 'Bruto',
      values: ['18420.500000', '21310.000000', '19875.250000', null, '24630.900000', '26112.400000'],
    },
    {
      key: 'net',
      label: 'Líquido',
      values: ['17210.130000', '19944.870000', '18590.020000', '20115.660000', '23011.450000', '24398.120000'],
    },
  ];

  protected readonly single: readonly ChartSeries[] = [
    {
      key: 'balance',
      label: 'Saldo',
      values: ['41200.000000', '43850.750000', '42990.100000', '45120.000000', '47310.330000', '46880.900000'],
    },
  ];

  protected readonly signedSeries: readonly ChartSeries[] = [
    {
      key: 'in',
      label: 'Entradas',
      values: ['9200.000000', '11850.000000', '10430.000000', '12110.000000', null, '13640.000000'],
    },
    {
      key: 'out',
      label: 'Saídas',
      values: ['-6100.000000', '-7420.500000', '-9980.000000', '-5300.250000', '-8010.000000', '-7755.000000'],
    },
    {
      key: 'fees',
      label: 'Taxas',
      values: ['-412.000000', '-530.900000', '-488.100000', '-601.300000', '-577.000000', '-640.750000'],
    },
  ];

  protected readonly six: readonly ChartSeries[] = ['A', 'B', 'C', 'D', 'E', 'F'].map((name, k) => ({
    key: name,
    label: `Conta ${name}`,
    values: [
      `${(k + 2) * 250000}.000000`,
      `${(k + 3) * 220000}.000000`,
      `${(7 - k) * 240000}.000000`,
      `${(k + 4) * 200000}.000000`,
    ],
  }));

  protected readonly unknownOnly: readonly ChartSeries[] = [
    { key: 'x', label: 'Receita', values: [null, null, null, null, null, null] },
  ];

  protected readonly fees: readonly BreakdownItem[] = [
    { label: 'Adquirente', value: '9731.050000', hint: '482 lançamentos' },
    { label: 'Gateway', value: '1284.300000', hint: '96 lançamentos' },
    { label: 'Banco', value: '412.000000', hint: '31 lançamentos' },
    { label: 'Antecipação', value: '38.900000' },
  ];

  protected readonly partialFees: readonly BreakdownItem[] = [
    { label: 'Adquirente', value: '9731.050000' },
    { label: 'Gateway', value: null, hint: 'origem não informou o valor' },
    { label: 'Banco', value: '412.000000' },
    { label: 'Estorno', value: '-128.400000' },
  ];
}
