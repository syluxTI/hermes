import {
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  Directive,
  ElementRef,
  Signal,
  afterNextRender,
  computed,
  inject,
  input,
  signal,
} from '@angular/core';

import {
  MaybeDecimal,
  UNKNOWN_TITLE,
  compareDecimal,
  formatMoney,
  isDecimal,
  isZeroDecimal,
  percentOf,
  sumDecimals,
  toChartNumber,
} from '../core/format';
import {
  ChartExtent,
  ChartSeries,
  chartExtent,
  formatAxisTick,
  hasKnownValue,
  knownRuns,
  labelStep,
  niceScale,
  position,
  seriesNumbers,
  stackOffsets,
  stackedExtent,
  styleIndex,
  valueAt,
} from './charts-geometry';
import { HxEmpty, HxError, HxSkeleton } from './states';

export type { ChartSeries, ChartValue } from './charts-geometry';

export interface ChartLegendItem {
  readonly label: string;
  /** Classe do símbolo: `b0`–`b5` (barra) ou `l0`–`l5` (linha). */
  readonly swatch: string;
}

export interface ChartTable {
  readonly caption: string;
  /** Primeira coluna é a categoria; as demais são valores. */
  readonly columns: readonly string[];
  readonly rows: readonly { readonly label: string; readonly cells: readonly string[] }[];
}

export interface ChartTip {
  readonly left: number;
  readonly title: string;
  readonly rows: readonly { readonly label: string; readonly value: string; readonly swatch: string | null }[];
  readonly note: string | null;
}

const EMPTY_MESSAGE =
  'Nenhum registro real corresponde aos filtros aplicados. Nada é desenhado antes de existir dado.';

/**
 * Moldura comum dos gráficos: título, moeda, legenda, estados (carregando, erro, vazio), dica
 * flutuante e a tabela alternativa. Enquanto o gráfico está visível a tabela continua no DOM,
 * oculta só visualmente, para leitores de tela; o botão alterna qual dos dois aparece.
 */
@Component({
  selector: 'hx-chart-frame',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxEmpty, HxError, HxSkeleton],
  template: `
    <header>
      <div>
        @if (title()) {
          <p class="eyebrow">{{ title() }}</p>
        }
        <p class="micro">valores em {{ currency() }}</p>
      </div>
      @if (ready() && table()) {
        <button type="button" class="ghost compact" (click)="asTable.set(!asTable())" [attr.aria-pressed]="asTable()">
          {{ asTable() ? 'Ver gráfico' : 'Ver tabela' }}
        </button>
      }
    </header>

    @if (error()) {
      <hx-error [detail]="error()!" />
    } @else if (loading()) {
      <hx-skeleton [count]="1" [height]="height()" aria-label="Carregando gráfico" />
    } @else if (empty()) {
      <hx-empty [label]="emptyLabel()" [message]="emptyMessage()" />
    } @else {
      @if (legend().length > 0) {
        <ul class="legend">
          @for (item of legend(); track $index) {
            <li><i [class]="'sw ' + item.swatch" aria-hidden="true"></i>{{ item.label }}</li>
          }
        </ul>
      }
      <div class="plot" [hidden]="asTable()">
        <ng-content />
        @if (tip(); as t) {
          <div class="tip" aria-hidden="true" [style.left.px]="t.left">
            <p class="eyebrow">{{ t.title }}</p>
            @for (row of t.rows; track $index) {
              <p class="row">
                @if (row.swatch) {
                  <i [class]="'sw ' + row.swatch"></i>
                }
                <span>{{ row.label }}</span>
                <b>{{ row.value }}</b>
              </p>
            }
            @if (t.note) {
              <p class="micro">{{ t.note }}</p>
            }
          </div>
        }
      </div>
      @if (table(); as tb) {
        <div class="alt" [class.sr]="!asTable()">
          <table>
            <caption>
              {{
                tb.caption
              }}
            </caption>
            <thead>
              <tr>
                @for (col of tb.columns; track $index) {
                  <th scope="col" [class.right]="$index > 0">{{ col }}</th>
                }
              </tr>
            </thead>
            <tbody>
              @for (row of tb.rows; track $index) {
                <tr>
                  <th scope="row">{{ row.label }}</th>
                  @for (cell of row.cells; track $index) {
                    <td class="right">{{ cell }}</td>
                  }
                </tr>
              }
            </tbody>
          </table>
        </div>
      }
    }
  `,
  styles: `
    :host {
      display: block;
    }

    header {
      display: flex;
      align-items: flex-start;
      justify-content: space-between;
      gap: var(--s-3);
      margin-bottom: var(--s-4);
    }

    .legend {
      list-style: none;
      margin: 0 0 var(--s-3);
      padding: 0;
      display: flex;
      flex-wrap: wrap;
      gap: var(--s-2) var(--s-4);
      font-size: 12px;
      color: var(--fg-body);
    }

    .legend li,
    .row {
      display: flex;
      align-items: center;
      gap: 7px;
    }

    .sw {
      flex: none;
      width: 14px;
      height: 8px;
      border-radius: 2px;
      --c: color-mix(in srgb, var(--fg) 62%, transparent);
    }

    .b0 {
      background: var(--fg);
    }

    .b1 {
      background: var(--c);
    }

    .b2 {
      background: color-mix(in srgb, var(--fg) 30%, transparent);
    }

    .b3,
    .b4,
    .b5 {
      border: 1px solid var(--c);
      background: repeating-linear-gradient(45deg, var(--c) 0 1px, transparent 1px 4px);
    }

    .b4 {
      background: repeating-linear-gradient(-45deg, var(--c) 0 1px, transparent 1px 4px);
    }

    .b5 {
      background: color-mix(in srgb, var(--fg) 13%, transparent);
    }

    .l0,
    .l1,
    .l2,
    .l3,
    .l4,
    .l5 {
      height: 0;
      border-radius: 0;
      border-top: 1.5px solid var(--fg);
    }

    .l1,
    .l4 {
      border-top-color: var(--c);
    }

    .l2 {
      border-top-color: color-mix(in srgb, var(--fg) 30%, transparent);
    }

    .l3,
    .l4 {
      border-top-style: dashed;
    }

    .l5 {
      border-top-style: dotted;
    }

    .plot {
      position: relative;
    }

    .tip {
      position: absolute;
      top: 0;
      z-index: 2;
      transform: translateX(-50%);
      min-width: 170px;
      padding: 10px 12px;
      border: 1px solid var(--line);
      border-radius: var(--r-grid);
      background: var(--bg);
      box-shadow: var(--shadow);
      pointer-events: none;
      font-size: 12px;
    }

    .row {
      margin-top: 5px;
      max-width: none;
      white-space: nowrap;
    }

    .row b {
      flex: 1;
      text-align: right;
      padding-left: var(--s-3);
      font: 500 11.5px 'IBM Plex Mono', ui-monospace, monospace;
      font-variant-numeric: tabular-nums;
      color: var(--fg);
    }

    .tip .micro {
      margin-top: 6px;
      letter-spacing: 0.04em;
      max-width: 30ch;
    }

    .sr {
      position: absolute;
      width: 1px;
      height: 1px;
      overflow: hidden;
      clip-path: inset(50%);
      white-space: nowrap;
    }

    .alt {
      overflow-x: auto;
    }

    table {
      width: 100%;
      border-collapse: collapse;
      font-size: 12.5px;
    }

    caption {
      text-align: left;
      padding-bottom: var(--s-2);
      font-size: 11.5px;
      color: var(--fg-label);
    }

    th,
    td {
      padding: 8px 12px;
      text-align: left;
      font-weight: 400;
      color: var(--fg-body);
      border-bottom: 1px solid var(--line);
      white-space: nowrap;
    }

    thead th {
      font-size: 10.5px;
      letter-spacing: 0.06em;
      color: var(--fg-label);
    }

    .right {
      text-align: right;
    }

    td {
      font-family: 'IBM Plex Mono', ui-monospace, monospace;
      font-variant-numeric: tabular-nums;
    }
  `,
})
export class HxChartFrame {
  readonly title = input<string | null>(null);
  readonly currency = input('BRL');
  readonly loading = input(false);
  readonly error = input<string | null>(null);
  readonly empty = input(false);
  readonly emptyLabel = input('Sem dados no período');
  readonly emptyMessage = input(EMPTY_MESSAGE);
  readonly height = input(280);
  readonly legend = input<readonly ChartLegendItem[]>([]);
  readonly table = input<ChartTable | null>(null);
  readonly tip = input<ChartTip | null>(null);

  protected readonly asTable = signal(false);
  protected readonly ready = computed(() => !this.error() && !this.loading() && !this.empty());
}

let chartSeq = 0;

function round(value: number): number {
  return Math.round(value * 100) / 100;
}

/** Entradas, escala, eixo, dica e navegação por teclado comuns a barras e linhas. */
@Directive()
abstract class HxChartBase {
  /** Séries a desenhar. Todas na moeda de `currency`: moedas diferentes vão em instâncias diferentes. */
  readonly series = input<readonly ChartSeries[]>([]);
  /** Rótulos do eixo X, já em pt-BR (ex.: `nov/2026`). */
  readonly categories = input<readonly string[]>([]);
  readonly currency = input('BRL');
  readonly title = input<string | null>(null);
  /** Cabeçalho da primeira coluna da tabela alternativa. */
  readonly categoryLabel = input('Período');
  readonly loading = input(false);
  readonly error = input<string | null>(null);
  readonly emptyLabel = input('Sem dados no período');
  readonly emptyMessage = input(EMPTY_MESSAGE);
  /** Altura do gráfico em pixels. */
  readonly height = input(280);
  /** Abrevia marcas do eixo em mil/mi/bi quando a abreviação é exata. */
  readonly compactAxis = input(false);

  protected abstract readonly rawExtent: Signal<ChartExtent | null>;
  protected abstract readonly swatchKind: 'b' | 'l';

  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  protected readonly uid = `hx-chart-${++chartSeq}`;
  protected readonly width = signal(640);
  protected readonly active = signal<number | null>(null);
  protected readonly cursor = signal(0);

  protected readonly count = computed(() => this.categories().length);
  protected readonly matrix = computed(() => this.series().map((s) => seriesNumbers(s, this.count())));
  protected readonly empty = computed(() => this.count() === 0 || !hasKnownValue(this.series(), this.count()));

  protected readonly scale = computed(() => {
    const extent = this.empty() ? null : this.rawExtent();
    return extent ? niceScale(extent.min, extent.max) : null;
  });

  private readonly tickLabels = computed(() => {
    const scale = this.scale();
    return scale
      ? scale.ticks.map((tick) => ({
          label: formatAxisTick(tick, scale.tickScale, this.compactAxis()),
          value: toChartNumber(tick) ?? 0,
          zero: isZeroDecimal(tick),
        }))
      : [];
  });

  protected readonly box = computed(() => {
    const longest = Math.max(0, ...this.tickLabels().map((t) => t.label.length));
    const left = Math.min(140, Math.max(44, longest * 6.6 + 16));
    return { left, right: Math.max(left + 40, this.width() - 8), top: 12, bottom: this.height() - 28 };
  });

  protected readonly band = computed(() => {
    const { left, right } = this.box();
    return (right - left) / Math.max(1, this.count());
  });

  protected readonly ticks = computed(() => this.tickLabels().map((t) => ({ ...t, y: round(this.y(t.value)) })));

  protected readonly bands = computed(() => {
    const band = this.band();
    const step = labelStep(band);
    const { left } = this.box();
    return this.categories().map((label, index) => ({
      label,
      x: round(left + index * band),
      cx: round(left + (index + 0.5) * band),
      show: index % step === 0,
      aria: this.describe(index),
    }));
  });

  protected readonly legend = computed<ChartLegendItem[]>(() =>
    this.series().map((s, k) => ({ label: s.label, swatch: this.swatchKind + styleIndex(k) })),
  );

  protected readonly tip = computed<ChartTip | null>(() => {
    const index = this.active();
    if (index === null || index >= this.count() || !this.scale()) {
      return null;
    }
    const total = this.totalAt(index);
    const rows = this.series().map((s, k) => ({
      label: s.label,
      value: this.money(valueAt(s, index)),
      swatch: this.swatchKind + styleIndex(k),
    }));
    const center = this.box().left + (index + 0.5) * this.band();
    return {
      left: Math.min(Math.max(center, 96), Math.max(96, this.width() - 96)),
      title: this.categories()[index],
      rows: total ? [...rows, { label: 'Total', value: total.text, swatch: null }] : rows,
      note: total?.partial ? 'Categoria parcial: há valor desconhecido, que não entra na pilha nem no total.' : null,
    };
  });

  protected readonly table = computed<ChartTable>(() => {
    const series = this.series();
    const withTotal = this.totalAt(0) !== null;
    return {
      caption: `${this.title() ?? 'Gráfico'} · valores em ${this.currency()}`,
      columns: [this.categoryLabel(), ...series.map((s) => s.label), ...(withTotal ? ['Total'] : [])],
      rows: this.categories().map((label, index) => ({
        label,
        cells: [
          ...series.map((s) => formatMoney(valueAt(s, index))),
          ...(withTotal ? [this.totalAt(index)?.text ?? formatMoney(null)] : []),
        ],
      })),
    };
  });

  protected readonly viewBox = computed(() => `0 0 ${this.width()} ${this.height()}`);

  constructor() {
    const destroyRef = inject(DestroyRef);
    afterNextRender(() => {
      const element = this.host.nativeElement;
      const measure = (): void => {
        const width = Math.floor(element.clientWidth);
        if (width > 0) {
          this.width.set(width);
        }
      };
      measure();
      if (typeof ResizeObserver === 'function') {
        const observer = new ResizeObserver(measure);
        observer.observe(element);
        destroyRef.onDestroy(() => observer.disconnect());
      }
    });
  }

  /** Total exibido por categoria; `null` quando o gráfico não soma séries. */
  protected totalAt(_index: number): { text: string; partial: boolean } | null {
    return null;
  }

  protected y(value: number): number {
    const scale = this.scale();
    const { top, bottom } = this.box();
    return scale ? position(value, scale, bottom, top) : bottom;
  }

  protected money(value: MaybeDecimal): string {
    return isDecimal(value) ? formatMoney(value, { currency: this.currency() }) : formatMoney(null);
  }

  private describe(index: number): string {
    const parts = this.series().map((s) => {
      const value = valueAt(s, index);
      return `${s.label} ${value === null ? 'valor desconhecido' : this.money(value)}`;
    });
    const total = this.totalAt(index);
    if (total) {
      parts.push(`Total ${total.partial ? 'desconhecido, categoria parcial' : total.text}`);
    }
    return `${this.categories()[index]}: ${parts.join('; ')}`;
  }

  protected onFocus(index: number): void {
    this.cursor.set(index);
    this.active.set(index);
  }

  protected onKey(event: KeyboardEvent, index: number): void {
    const last = this.count() - 1;
    const target =
      event.key === 'ArrowRight'
        ? Math.min(last, index + 1)
        : event.key === 'ArrowLeft'
          ? Math.max(0, index - 1)
          : event.key === 'Home'
            ? 0
            : event.key === 'End'
              ? last
              : null;
    if (event.key === 'Escape') {
      this.active.set(null);
      return;
    }
    if (target === null) {
      return;
    }
    event.preventDefault();
    this.host.nativeElement.querySelectorAll<SVGElement>('.hit')[target]?.focus();
  }
}

const FRAME_OPEN = `
  <hx-chart-frame
    [title]="title()"
    [currency]="currency()"
    [loading]="loading()"
    [error]="error()"
    [empty]="empty()"
    [emptyLabel]="emptyLabel()"
    [emptyMessage]="emptyMessage()"
    [height]="height()"
    [legend]="legend()"
    [table]="table()"
    [tip]="tip()"
  >
    @if (scale()) {
      <svg
        [attr.viewBox]="viewBox()"
        [attr.height]="height()"
        role="group"
        [attr.aria-label]="(title() ?? 'Gráfico') + ', valores em ' + currency() + '. Use as setas para percorrer as categorias.'"
        (mouseleave)="active.set(null)"
      >
        @for (t of ticks(); track $index) {
          <line class="grid" [class.zero]="t.zero" [attr.x1]="box().left" [attr.x2]="box().right" [attr.y1]="t.y" [attr.y2]="t.y" />
          <text class="tick" [attr.x]="box().left - 8" [attr.y]="t.y" text-anchor="end" dominant-baseline="middle">{{ t.label }}</text>
        }
        @for (b of bands(); track $index) {
          <rect class="band" [class.on]="active() === $index" [attr.x]="b.x" [attr.y]="box().top" [attr.width]="band()" [attr.height]="box().bottom - box().top" />
          @if (b.show) {
            <text class="tick" [attr.x]="b.cx" [attr.y]="height() - 8" text-anchor="middle">{{ b.label }}</text>
          }
        }
`;

const FRAME_CLOSE = `
        @for (b of bands(); track $index) {
          <rect
            class="hit"
            role="img"
            [attr.tabindex]="cursor() === $index ? 0 : -1"
            [attr.aria-label]="b.aria"
            [attr.x]="b.x"
            [attr.y]="box().top"
            [attr.width]="band()"
            [attr.height]="box().bottom - box().top"
            (mouseenter)="active.set($index)"
            (focus)="onFocus($index)"
            (blur)="active.set(null)"
            (keydown)="onKey($event, $index)"
          />
        }
      </svg>
    }
  </hx-chart-frame>
`;

const MARK_STYLES = `
  :host {
    display: block;
    --c1: color-mix(in srgb, var(--fg) 62%, transparent);
    --c2: color-mix(in srgb, var(--fg) 30%, transparent);
  }

  svg {
    display: block;
    width: 100%;
    overflow: visible;
  }

  .grid {
    stroke: var(--line);
  }

  .grid.zero {
    stroke: var(--c2);
  }

  .tick {
    font: 10.5px 'IBM Plex Mono', ui-monospace, monospace;
    font-variant-numeric: tabular-nums;
    fill: var(--fg-label);
  }

  .band,
  .hit {
    fill: transparent;
  }

  .band {
    transition: fill var(--d-color) var(--ease);
  }

  .band.on {
    fill: color-mix(in srgb, var(--fg) 6%, transparent);
  }

  .hit {
    outline: none;
  }

  .hit:focus-visible {
    stroke: var(--fg);
  }

  .hatch {
    stroke: var(--c1);
  }

  .b0 {
    fill: var(--fg);
  }

  .b1 {
    fill: var(--c1);
  }

  .b2 {
    fill: var(--c2);
  }

  .b3,
  .b4,
  .b5 {
    stroke: var(--c1);
  }

  .b5 {
    fill: color-mix(in srgb, var(--fg) 13%, transparent);
  }

  .ln {
    fill: none;
    stroke-width: 1.5;
    stroke-linejoin: round;
    stroke-linecap: round;
  }

  .l0,
  .l3,
  .l5 {
    stroke: var(--fg);
  }

  .l1,
  .l4 {
    stroke: var(--c1);
  }

  .l2 {
    stroke: var(--c2);
  }

  .ln.l3,
  .ln.l4 {
    stroke-dasharray: 6 4;
  }

  .ln.l5 {
    stroke-dasharray: 1 5;
  }

  .area {
    fill: color-mix(in srgb, var(--fg) 7%, transparent);
  }

  .pt {
    fill: var(--bg);
    stroke-width: 1.5;
  }
`;

interface BarMark {
  readonly x: number;
  readonly y: number;
  readonly w: number;
  readonly h: number;
  readonly cls: string;
  readonly fill: string | null;
}

/**
 * Barras verticais, agrupadas ou empilhadas, com linha de base no zero e suporte a negativos.
 * Valor desconhecido não gera barra. No modo empilhado a categoria com algum desconhecido é
 * marcada como parcial e o total exibido fica desconhecido (não soma lacuna como zero).
 */
@Component({
  selector: 'hx-bar-chart',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxChartFrame],
  template:
    FRAME_OPEN +
    `
        <defs>
          <pattern [attr.id]="uid + '-a'" width="5" height="5" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
            <line class="hatch" x1="0" y1="0" x2="0" y2="5" />
          </pattern>
          <pattern [attr.id]="uid + '-b'" width="5" height="5" patternUnits="userSpaceOnUse" patternTransform="rotate(-45)">
            <line class="hatch" x1="0" y1="0" x2="0" y2="5" />
          </pattern>
        </defs>
        @for (bar of bars(); track $index) {
          <rect [attr.class]="bar.cls" [attr.fill]="bar.fill" [attr.x]="bar.x" [attr.y]="bar.y" [attr.width]="bar.w" [attr.height]="bar.h" rx="2" />
        }
    ` +
    FRAME_CLOSE,
  styles: MARK_STYLES,
})
export class HxBarChart extends HxChartBase {
  /** `grouped`: uma barra por série, lado a lado. `stacked`: séries empilhadas por categoria. */
  readonly mode = input<'grouped' | 'stacked'>('grouped');

  protected readonly swatchKind = 'b' as const;

  protected readonly rawExtent = computed(() =>
    this.mode() === 'stacked'
      ? stackedExtent(this.matrix(), this.count())
      : chartExtent(this.matrix().flat(), true),
  );

  protected readonly bars = computed<BarMark[]>(() => {
    if (!this.scale()) {
      return [];
    }
    const matrix = this.matrix();
    const band = this.band();
    const { left } = this.box();
    const zero = this.y(0);
    const marks: BarMark[] = [];
    const push = (x: number, from: number, to: number, k: number, nonZero: boolean): void => {
      const style = styleIndex(k);
      const height = Math.abs(to - from);
      marks.push({
        x: round(x),
        y: round(Math.min(from, to)),
        w: 0,
        h: round(nonZero ? Math.max(1, height) : height),
        cls: `b${style}`,
        fill: style === 3 ? `url(#${this.uid}-a)` : style === 4 ? `url(#${this.uid}-b)` : null,
      });
    };

    if (this.mode() === 'stacked') {
      const width = Math.min(band * 0.62, 40);
      for (let i = 0; i < this.count(); i++) {
        stackOffsets(matrix.map((row) => row[i])).forEach((slice, k) => {
          if (slice) {
            push(left + i * band + (band - width) / 2, this.y(slice.from), this.y(slice.to), k, slice.to !== slice.from);
          }
        });
      }
      return marks.map((m) => ({ ...m, w: round(width) }));
    }

    const each = Math.min((band * 0.72) / Math.max(1, matrix.length), 30);
    const start = (band - each * matrix.length) / 2;
    matrix.forEach((row, k) =>
      row.forEach((value, i) => {
        if (value !== null) {
          push(left + i * band + start + k * each + 0.5, zero, this.y(value), k, value !== 0);
        }
      }),
    );
    return marks.map((m) => ({ ...m, w: round(Math.max(1, each - 1)) }));
  });

  protected override totalAt(index: number): { text: string; partial: boolean } | null {
    if (this.mode() !== 'stacked') {
      return null;
    }
    const total = sumDecimals(this.series().map((s) => valueAt(s, index)));
    return total === null
      ? { text: 'desconhecido (parcial)', partial: true }
      : { text: this.money(total), partial: false };
  }
}

interface LineMark {
  readonly cls: string;
  readonly d: string;
  readonly area: string;
  readonly points: readonly { readonly i: number; readonly x: number; readonly y: number }[];
}

/**
 * Linhas (e, com `area`, áreas) para várias séries. Cada ponto conhecido é marcado; valor
 * desconhecido quebra a linha em vez de ligar os vizinhos ou cair a zero.
 */
@Component({
  selector: 'hx-line-chart',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxChartFrame],
  template:
    FRAME_OPEN +
    `
        @for (line of lines(); track $index) {
          @if (area()) {
            <path class="area" [attr.d]="line.area" />
          }
          <path [attr.class]="'ln ' + line.cls" [attr.d]="line.d" />
          @for (p of line.points; track p.i) {
            <circle [attr.class]="'pt ' + line.cls" [attr.cx]="p.x" [attr.cy]="p.y" [attr.r]="active() === p.i ? 4 : 2.5" />
          }
        }
    ` +
    FRAME_CLOSE,
  styles: MARK_STYLES,
})
export class HxLineChart extends HxChartBase {
  /** Preenche a região entre a linha e a base. */
  readonly area = input(false);
  /** Ancora o eixo Y no zero. Com `false` o domínio acompanha os valores. */
  readonly fromZero = input(true);

  protected readonly swatchKind = 'l' as const;

  protected readonly rawExtent = computed(() => chartExtent(this.matrix().flat(), this.fromZero()));

  protected readonly lines = computed<LineMark[]>(() => {
    const scale = this.scale();
    if (!scale) {
      return [];
    }
    const band = this.band();
    const { left } = this.box();
    const base = round(this.y(Math.min(scale.max, Math.max(scale.min, 0))));
    const cx = (i: number): number => round(left + (i + 0.5) * band);
    return this.matrix().map((row, k) => {
      const runs = knownRuns(row);
      const trace = (run: readonly number[]): string =>
        run.map((i, j) => `${j === 0 ? 'M' : 'L'}${cx(i)} ${round(this.y(row[i] as number))}`).join(' ');
      return {
        cls: `l${styleIndex(k)}`,
        d: runs
          .filter((run) => run.length > 1)
          .map(trace)
          .join(' '),
        area: runs
          .filter((run) => run.length > 1)
          .map((run) => `${trace(run)} L${cx(run[run.length - 1])} ${base} L${cx(run[0])} ${base} Z`)
          .join(' '),
        points: runs.flat().map((i) => ({ i, x: cx(i), y: round(this.y(row[i] as number)) })),
      };
    });
  });
}

export interface BreakdownItem {
  readonly label: string;
  /** String decimal; `null` = desconhecido (linha aparece com travessão, sem barra). */
  readonly value: string | null;
  /** Texto secundário sob o rótulo (ex.: quantidade de lançamentos). */
  readonly hint?: string | null;
}

/**
 * Composição por categoria em barras horizontais. A barra é proporcional à maior magnitude; a
 * participação é exata (`percentOf`). Havendo item desconhecido, o total passa a "total parcial"
 * e as participações são declaradas como calculadas sobre o total conhecido.
 */
@Component({
  selector: 'hx-breakdown',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxChartFrame],
  template: `
    <hx-chart-frame
      [title]="title()"
      [currency]="currency()"
      [loading]="loading()"
      [error]="error()"
      [empty]="empty()"
      [emptyLabel]="emptyLabel()"
      [emptyMessage]="emptyMessage()"
      [height]="140"
    >
      <table>
        <caption class="sr">
          {{
            (title() ?? 'Composição') + ' · valores em ' + currency()
          }}
        </caption>
        <thead class="sr">
          <tr>
            <th scope="col">{{ categoryLabel() }}</th>
            <td></td>
            <th scope="col">Valor</th>
            @if (showShare()) {
              <th scope="col">{{ shareLabel() }}</th>
            }
          </tr>
        </thead>
        <tbody>
          @for (row of rows(); track $index) {
            <tr>
              <th scope="row">
                {{ row.label }}
                @if (row.hint) {
                  <span class="micro">{{ row.hint }}</span>
                }
              </th>
              <td class="barcell" aria-hidden="true">
                <div class="track"><i [style.transform]="'scaleX(' + row.ratio + ')'"></i></div>
              </td>
              <td class="num" [class.absent]="row.unknown" [attr.title]="row.unknown ? unknownTitle : null">{{ row.value }}</td>
              @if (showShare()) {
                <td class="num share">{{ row.share }}</td>
              }
            </tr>
          }
        </tbody>
        <tfoot>
          <tr>
            <th scope="row">{{ partial() ? 'Total parcial' : 'Total' }}</th>
            <td class="barcell"></td>
            <td class="num">{{ totalText() }}</td>
            @if (showShare()) {
              <td></td>
            }
          </tr>
        </tfoot>
      </table>
      @if (partial()) {
        <p class="note">
          Total parcial: {{ unknownCount() }} item(ns) com valor desconhecido não entram na soma.
          @if (showShare()) {
            As participações são calculadas sobre o total conhecido.
          }
        </p>
      }
    </hx-chart-frame>
  `,
  styles: `
    :host {
      display: block;
    }

    table {
      width: 100%;
      border-collapse: collapse;
      font-size: 13px;
    }

    th,
    td {
      padding: 9px 0;
      text-align: left;
      font-weight: 400;
      color: var(--fg-body);
      border-bottom: 1px solid var(--line);
      vertical-align: middle;
    }

    th {
      padding-right: var(--s-4);
    }

    th .micro {
      display: block;
      letter-spacing: 0.04em;
    }

    .barcell {
      width: 42%;
    }

    .track {
      height: 3px;
      border-radius: 2px;
      background: var(--line);
      overflow: hidden;
    }

    .track i {
      display: block;
      height: 100%;
      border-radius: 2px;
      background: var(--fg);
      transform-origin: left;
      transition: transform var(--d-transform) var(--ease);
    }

    .num {
      padding-left: var(--s-4);
      text-align: right;
      white-space: nowrap;
      font-family: 'IBM Plex Mono', ui-monospace, monospace;
      font-size: 12.5px;
      font-variant-numeric: tabular-nums;
      color: var(--fg);
    }

    .share,
    .absent {
      color: var(--fg-label);
    }

    tfoot th,
    tfoot td {
      border-bottom: 0;
      color: var(--fg);
    }

    .note {
      margin-top: var(--s-3);
      max-width: none;
      font-size: 12px;
      color: var(--fg-label);
    }

    .sr {
      position: absolute;
      width: 1px;
      height: 1px;
      overflow: hidden;
      clip-path: inset(50%);
      white-space: nowrap;
    }

    @media (max-width: 560px) {
      .barcell {
        display: none;
      }
    }
  `,
})
export class HxBreakdown {
  /** Itens da composição, todos na moeda de `currency`. */
  readonly items = input<readonly BreakdownItem[]>([]);
  readonly currency = input('BRL');
  readonly title = input<string | null>(null);
  readonly categoryLabel = input('Categoria');
  /** Ordenação por valor; desconhecidos ficam sempre no fim. `none` mantém a ordem recebida. */
  readonly sort = input<'none' | 'desc' | 'asc'>('none');
  /** Casas exibidas no valor (2 por padrão; 6 mostra o valor integral). */
  readonly scale = input(2);
  /** Exibe a coluna de participação percentual. */
  readonly showShare = input(true);
  readonly loading = input(false);
  readonly error = input<string | null>(null);
  readonly emptyLabel = input('Sem composição a exibir');
  readonly emptyMessage = input(EMPTY_MESSAGE);

  protected readonly unknownTitle = UNKNOWN_TITLE;

  private readonly clean = computed(() =>
    this.items().map((item) => ({ ...item, value: isDecimal(item.value) ? item.value : null })),
  );

  protected readonly unknownCount = computed(() => this.clean().filter((item) => item.value === null).length);
  protected readonly partial = computed(() => this.unknownCount() > 0);
  protected readonly empty = computed(() => this.unknownCount() === this.clean().length);

  private readonly knownTotal = computed(() =>
    sumDecimals(
      this.clean()
        .map((item) => item.value)
        .filter((value) => value !== null),
    ),
  );

  protected readonly totalText = computed(() =>
    formatMoney(this.knownTotal(), { currency: this.currency(), scale: this.scale() }),
  );

  protected readonly shareLabel = computed(() =>
    this.partial() ? 'Participação no total parcial' : 'Participação',
  );

  protected readonly rows = computed(() => {
    const items = [...this.clean()];
    const direction = this.sort();
    if (direction !== 'none') {
      items.sort((a, b) => {
        if (a.value === null || b.value === null) {
          return a.value === b.value ? 0 : a.value === null ? 1 : -1;
        }
        const order = compareDecimal(a.value, b.value) ?? 0;
        return direction === 'asc' ? order : -order;
      });
    }
    const sizes = items.map((item) => Math.abs(toChartNumber(item.value) ?? 0));
    const largest = Math.max(0, ...sizes);
    const total = this.knownTotal();
    return items.map((item, index) => ({
      label: item.label,
      hint: item.hint ?? null,
      unknown: item.value === null,
      ratio: largest > 0 ? round(sizes[index] / largest) : 0,
      value: formatMoney(item.value, { scale: this.scale() }),
      share: (item.value === null ? null : percentOf(item.value, total)) ?? '—',
    }));
  });
}
