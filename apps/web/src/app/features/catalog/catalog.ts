import { Component, inject, signal, viewChild } from '@angular/core';

import { ThemeService } from '../../core/theme/theme.service';
import { CatalogCharts } from './sections/catalog-charts';
import { CatalogForms } from './sections/catalog-forms';
import { CatalogStructure } from './sections/catalog-structure';
import {
  HxCard,
  HxColumn,
  HxConfirm,
  HxCurtain,
  HxDataTable,
  HxDiff,
  HxDropzone,
  HxEmpty,
  HxError,
  HxKpi,
  HxLogView,
  HxModal,
  HxMoney,
  HxPageHeader,
  HxProgress,
  HxSection,
  HxSkeleton,
  HxSparkline,
  HxStatus,
  HxStepper,
  HxTooltip,
  LogLine,
  ToastService,
} from '../../ui';

interface DemoRow {
  id: string;
  descricao: string;
  competencia: string;
  valor: string;
  situacao: string;
}

@Component({
  selector: 'app-catalog',
  imports: [
    HxPageHeader,
    HxSection,
    HxCard,
    HxCurtain,
    HxEmpty,
    HxError,
    HxSkeleton,
    HxProgress,
    HxMoney,
    HxDiff,
    HxStatus,
    HxSparkline,
    HxKpi,
    HxDataTable,
    HxModal,
    HxConfirm,
    HxStepper,
    HxDropzone,
    HxLogView,
    HxTooltip,
    CatalogForms,
    CatalogStructure,
    CatalogCharts,
  ],
  templateUrl: './catalog.html',
  styleUrl: './catalog.css',
})
export class Catalog {
  private readonly themes = inject(ThemeService);
  private readonly toast = inject(ToastService);

  readonly theme = this.themes.theme;
  readonly modalOpen = signal(false);
  readonly confirmOpen = signal(false);
  readonly progress = signal(42);
  readonly step = signal(1);

  readonly series = [12, 18, 14, 22, 19, 26, 24, 31, 28, 35];

  readonly steps = ['Enviar arquivo', 'Mapear colunas', 'Validar', 'Promover'];

  readonly logs: readonly LogLine[] = [
    { at: '14:02:11', level: 'neutral', text: 'importação iniciada · arquivo extrato-11-2026.ofx' },
    { at: '14:02:12', level: 'cold', text: 'formato detectado: OFX 2.1.1' },
    { at: '14:02:14', level: 'ok', text: '482 registros lidos · 0 duplicados' },
    { at: '14:02:15', level: 'warn', text: '3 registros sem contraparte identificada' },
    { at: '14:02:16', level: 'hot', text: 'linha 207 rejeitada · valor não numérico' },
  ];

  readonly demoColumns: readonly HxColumn<DemoRow>[] = [
    { key: 'descricao', label: 'Descrição', sortable: true, value: (r) => r.descricao },
    { key: 'competencia', label: 'Competência', sortable: true, value: (r) => r.competencia },
    { key: 'valor', label: 'Valor', align: 'right', sortable: true, value: (r) => r.valor },
    { key: 'situacao', label: 'Situação', value: (r) => r.situacao },
  ];

  readonly demoRows: readonly DemoRow[] = [
    { id: '1', descricao: 'Taxa de antecipação', competencia: '11/2026', valor: '1.284,30', situacao: 'conciliado' },
    { id: '2', descricao: 'Tarifa de boleto', competencia: '11/2026', valor: '38,90', situacao: 'divergente' },
    { id: '3', descricao: 'MDR crédito parcelado', competencia: '11/2026', valor: '9.731,05', situacao: 'conciliado' },
    { id: '4', descricao: 'Estorno não identificado', competencia: '10/2026', valor: '-412,00', situacao: 'pendente' },
  ];

  readonly rowKey = (row: DemoRow): string => row.id;

  private readonly curtain = viewChild<HxCurtain>('curtain');

  playCurtain(): void {
    this.curtain()?.play();
  }

  toggleTheme(): void {
    this.themes.toggle();
  }

  bumpProgress(): void {
    this.progress.set(this.progress() >= 100 ? 0 : this.progress() + 19);
  }

  nextStep(): void {
    this.step.set((this.step() + 1) % this.steps.length);
  }

  fire(state: 'ok' | 'warn' | 'hot' | 'cold' | 'neutral'): void {
    this.toast.push(`Notificação de exemplo · ${state}`, state);
  }
}
