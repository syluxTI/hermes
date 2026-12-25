import {
  ChangeDetectionStrategy,
  Component,
  ElementRef,
  Injector,
  afterNextRender,
  computed,
  effect,
  inject,
  input,
  signal,
  viewChild,
} from '@angular/core';

import { UNKNOWN_TITLE, absDecimal, formatMoney, isNegativeDecimal, isZeroDecimal, parseDecimal } from '../core/format';

export type AccentState = 'neutral' | 'ok' | 'warn' | 'hot' | 'cold';

/**
 * Formatação textual por truncamento, mantida por compatibilidade. Para dinheiro use `formatMoney`
 * (`core/format`), que valida a entrada e arredonda meio para cima na apresentação (BR-003).
 */
export function formatDecimalString(raw: string, scale: number): string {
  const trimmed = raw.trim();
  if (trimmed === '') {
    return '—';
  }
  const negative = trimmed.startsWith('-');
  const digits = negative ? trimmed.slice(1) : trimmed;
  const [whole, fraction = ''] = digits.split('.');
  const padded = (fraction + '0'.repeat(scale)).slice(0, scale);
  const grouped = whole.replace(/\B(?=(\d{3})+(?!\d))/g, '.');
  const body = scale > 0 ? `${grouped},${padded}` : grouped;
  return negative ? `-${body}` : body;
}

@Component({
  selector: 'hx-money',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @if (unknown()) {
      <span class="absent" [attr.title]="absentReason()" [attr.aria-label]="absentReason()">—</span>
    } @else {
      @if (showCurrency()) {
        <span class="currency">{{ currency() }}</span>
      }
      <span class="amount" [attr.title]="exact()">{{ formatted() }}</span>
    }
  `,
  styles: `
    :host {
      display: inline-flex;
      align-items: baseline;
      justify-content: flex-end;
      gap: 6px;
      font-family: 'IBM Plex Mono', ui-monospace, monospace;
      font-variant-numeric: tabular-nums;
      white-space: nowrap;
    }

    .currency {
      font-size: 10.5px;
      color: var(--fg-label);
      letter-spacing: 0.08em;
    }

    .absent {
      color: var(--fg-label);
    }
  `,
})
export class HxMoney {
  /** String decimal da API. `null`/`undefined` (ou texto que não é decimal) = desconhecido → travessão. */
  readonly value = input<string | null | undefined>(null);
  readonly currency = input('BRL');
  /** Casas exibidas: 2 por padrão (arredondamento meio para cima, só na apresentação); 6 = valor integral. */
  readonly scale = input(2);
  readonly showCurrency = input(true);
  /** `always` antepõe `+` a valores positivos (variações). */
  readonly sign = input<'auto' | 'always'>('auto');
  /** Explicação exibida como `title` do travessão. */
  readonly absentReason = input(UNKNOWN_TITLE);

  readonly unknown = computed(() => parseDecimal(this.value()) === null);
  readonly formatted = computed(() => formatMoney(this.value(), { scale: this.scale(), sign: this.sign() }));
  /** Valor integral armazenado, mostrado ao passar o mouse quando a exibição arredonda. */
  protected readonly exact = computed(() =>
    this.scale() >= 6 ? null : `${this.currency()} ${formatMoney(this.value(), { scale: 6 })}`,
  );
}

@Component({
  selector: 'hx-diff',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <span class="sign" [attr.aria-label]="direction() === 'up' ? 'aumento' : direction() === 'down' ? 'redução' : 'estável'">{{
      symbol()
    }}</span>
    <span class="amount">{{ formatted() }}</span>
  `,
  host: { '[attr.data-direction]': 'direction()' },
  styles: `
    :host {
      display: inline-flex;
      align-items: baseline;
      gap: 5px;
      font-family: 'IBM Plex Mono', ui-monospace, monospace;
      font-variant-numeric: tabular-nums;
      color: var(--fg-body);
    }

    .sign {
      font-size: 11px;
    }

    :host([data-direction='up']) .sign {
      color: var(--ok);
    }

    :host([data-direction='down']) .sign {
      color: var(--warn);
    }
  `,
})
export class HxDiff {
  readonly value = input<string | null | undefined>(null);
  readonly scale = input(2);

  readonly direction = computed<'up' | 'down' | 'flat'>(() => {
    const raw = this.value();
    if (parseDecimal(raw) === null || isZeroDecimal(raw)) {
      return 'flat';
    }
    return isNegativeDecimal(raw) ? 'down' : 'up';
  });

  readonly symbol = computed(() => {
    const dir = this.direction();
    return dir === 'up' ? '▲' : dir === 'down' ? '▼' : '=';
  });

  readonly formatted = computed(() => formatMoney(absDecimal(this.value()), { scale: this.scale() }));
}

@Component({
  selector: 'hx-status',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <span class="dot" [class]="state()" [class.pulse]="pulse()"></span>
    <span class="label">{{ label() }}</span>
  `,
  styles: `
    :host {
      display: inline-flex;
      align-items: center;
      gap: 7px;
      font-family: 'Chakra Petch', 'Inter', sans-serif;
      font-size: 9.5px;
      font-weight: 500;
      letter-spacing: 0.2em;
      text-transform: uppercase;
      color: var(--fg-label);
    }
  `,
})
export class HxStatus {
  readonly label = input.required<string>();
  readonly state = input<AccentState>('neutral');
  readonly pulse = input(false);
}

@Component({
  selector: 'hx-sparkline',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @if (points().length < 2) {
      <span class="micro">sem série</span>
    } @else {
      <svg [attr.viewBox]="'0 0 ' + width() + ' ' + height()" preserveAspectRatio="none" aria-hidden="true">
        <polyline [attr.points]="path()" fill="none" stroke="currentColor" stroke-width="1" vector-effect="non-scaling-stroke" />
      </svg>
    }
  `,
  styles: `
    :host {
      display: inline-block;
      width: 108px;
      height: 26px;
      color: var(--fg-body);
    }

    svg {
      width: 100%;
      height: 100%;
      display: block;
    }
  `,
})
export class HxSparkline {
  readonly points = input<readonly number[]>([]);
  readonly width = input(108);
  readonly height = input(26);

  path(): string {
    const data = this.points();
    const max = Math.max(...data);
    const min = Math.min(...data);
    const span = max - min || 1;
    const stepX = this.width() / (data.length - 1);
    return data
      .map((n, i) => {
        const x = i * stepX;
        const y = this.height() - ((n - min) / span) * (this.height() - 2) - 1;
        return `${x.toFixed(1)},${y.toFixed(1)}`;
      })
      .join(' ');
  }
}

@Component({
  selector: 'hx-kpi',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <p class="eyebrow">{{ label() }}</p>
    @if (value() === null) {
      <p class="absent">—</p>
      <p class="micro">{{ absentReason() }}</p>
    } @else {
      <div class="row">
        <p #alvo class="value" [class.full]="revealed()">{{ value() }}</p>
        @if (truncated()) {
          <button
            type="button"
            class="peek"
            [attr.aria-label]="revealed() ? 'Encurtar o número' : 'Ver o número completo'"
            [attr.aria-expanded]="revealed()"
            [attr.title]="revealed() ? 'Encurtar' : value()"
            (click)="toggle($event)"
          >
            @if (revealed()) {
              <svg viewBox="0 0 24 24" width="15" height="15" aria-hidden="true">
                <path d="M3 3l18 18" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" />
                <path d="M10.6 5.2A9.6 9.6 0 0 1 12 5c5 0 9 4.5 9 7 0 .9-.6 2.1-1.6 3.2M6.4 7.2C4.3 8.6 3 10.6 3 12c0 2.5 4 7 9 7 1.5 0 2.9-.4 4.1-1" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" />
              </svg>
            } @else {
              <svg viewBox="0 0 24 24" width="15" height="15" aria-hidden="true">
                <path d="M3 12s3.6-7 9-7 9 7 9 7-3.6 7-9 7-9-7-9-7Z" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linejoin="round" />
                <circle cx="12" cy="12" r="2.6" fill="none" stroke="currentColor" stroke-width="1.7" />
              </svg>
            }
          </button>
        }
      </div>
      @if (caption()) {
        <p class="micro">{{ caption() }}</p>
      }
    }
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      gap: var(--s-2);
      padding: var(--s-5);
      border: 1px solid var(--line);
      border-radius: var(--r-input);
    }

    .row {
      display: flex;
      align-items: flex-start;
      gap: var(--s-2);
      min-width: 0;
    }

    .value {
      flex: 1;
      min-width: 0;
      font-family: 'IBM Plex Mono', ui-monospace, monospace;
      font-variant-numeric: tabular-nums;
      font-size: 28px;
      color: var(--fg);
      letter-spacing: -0.02em;
      white-space: nowrap;
      overflow: hidden;
      text-overflow: ellipsis;
    }

    .value.full {
      white-space: normal;
      overflow-wrap: anywhere;
      overflow: visible;
      font-size: 20px;
      line-height: 1.3;
    }

    .peek {
      flex: none;
      margin-top: 5px;
      padding: 4px;
      background: none;
      border: 0;
      border-radius: var(--r-grid);
      color: var(--fg-label);
      cursor: pointer;
      display: inline-grid;
      place-items: center;
      transition: color var(--d-color) var(--ease), background var(--d-color) var(--ease);
    }

    .peek:hover {
      color: var(--fg);
      background: color-mix(in srgb, var(--fg) 8%, transparent);
    }

    .absent {
      font-family: 'IBM Plex Mono', ui-monospace, monospace;
      font-size: 28px;
      color: var(--fg-label);
    }
  `,
})
export class HxKpi {
  readonly label = input.required<string>();
  readonly value = input<string | null>(null);
  readonly caption = input<string | null>(null);
  readonly absentReason = input('sem dado real registrado');

  protected readonly revealed = signal(false);
  protected readonly truncated = signal(false);

  private readonly alvo = viewChild<ElementRef<HTMLElement>>('alvo');

  constructor() {
    effect(() => {
      this.value();
      this.revealed.set(false);
      afterNextRender(() => this.measure(), { injector: this.injector });
    });
  }

  private readonly injector = inject(Injector);

  protected toggle(event: Event): void {
    event.preventDefault();
    event.stopPropagation();
    this.revealed.update((on) => !on);
  }

  private measure(): void {
    const el = this.alvo()?.nativeElement;
    if (!el) {
      return;
    }
    if (typeof ResizeObserver === 'function' && !this.watching) {
      this.watching = true;
      new ResizeObserver(() => this.check(el)).observe(el);
    }
    this.check(el);
  }

  private check(el: HTMLElement): void {
    if (this.revealed()) {
      return;
    }
    this.truncated.set(el.scrollWidth > el.clientWidth + 1);
  }

  private watching = false;
}
