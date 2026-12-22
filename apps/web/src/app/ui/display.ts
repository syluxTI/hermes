import { ChangeDetectionStrategy, Component, computed, input, signal } from '@angular/core';

import { formatDateTime, formatRelative } from '../core/format';
import { HxEmpty, HxError, HxSkeleton } from './states';
import type { AccentState } from './values';

/** Copia texto para a área de transferência; devolve `false` se o navegador recusar. */
export async function copyText(text: string): Promise<boolean> {
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Sem permissão ou contexto inseguro: tenta o caminho antigo abaixo.
  }
  try {
    const area = document.createElement('textarea');
    area.value = text;
    area.setAttribute('readonly', '');
    area.style.position = 'fixed';
    area.style.opacity = '0';
    document.body.appendChild(area);
    area.select();
    const done = document.execCommand('copy');
    area.remove();
    return done;
  } catch {
    return false;
  }
}

/** Encurta pelo meio (`a1b2c3…d4e5f6`), preservando início e fim de hashes e ids. */
export function truncateMiddle(value: string, max: number): string {
  if (!Number.isFinite(max) || max < 3 || value.length <= max) {
    return value;
  }
  const keep = Math.trunc(max) - 1;
  const head = Math.ceil(keep / 2);
  return `${value.slice(0, head)}…${value.slice(value.length - (keep - head))}`;
}

type CopyState = 'idle' | 'done' | 'failed';

@Component({
  selector: 'hx-copy',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <span class="text" [class.mono]="mono()" [attr.title]="value()">{{ shown() }}</span>
    <button type="button" class="act" [attr.aria-label]="label() + ': ' + value()" (click)="copy()">
      <svg viewBox="0 0 16 16" width="12" height="12" aria-hidden="true">
        <rect x="5.5" y="5.5" width="8" height="8" rx="2" fill="none" stroke="currentColor" stroke-width="1.5" />
        <path d="M10.5 3.5v-1h-8v8h1" fill="none" stroke="currentColor" stroke-width="1.5" />
      </svg>
    </button>
    <span class="micro note" aria-live="polite">{{ note() }}</span>
  `,
  styles: `
    :host {
      display: inline-flex;
      align-items: center;
      gap: var(--s-2);
      max-width: 100%;
      min-width: 0;
    }

    .text {
      overflow-wrap: anywhere;
      color: var(--fg-body);
    }

    .act {
      flex: none;
      width: 24px;
      height: 24px;
      padding: 0;
      display: inline-grid;
      place-items: center;
      border: 1px solid var(--line);
      border-radius: 50%;
      color: var(--fg-body);
    }

    .act:hover {
      color: var(--fg);
      border-color: var(--fg);
    }

    .note:empty {
      display: none;
    }
  `,
})
export class HxCopy {
  /** Texto copiado, sempre integral. */
  readonly value = input.required<string>();
  /** Nome acessível da ação. */
  readonly label = input('Copiar');
  /** Texto mostrado no lugar do valor (o que se copia continua sendo `value`). */
  readonly display = input<string | null>(null);
  /** Tamanho máximo exibido; acima dele o texto é encurtado pelo meio. */
  readonly truncate = input<number | null>(null);
  readonly mono = input(true);

  private readonly state = signal<CopyState>('idle');
  private timer: ReturnType<typeof setTimeout> | null = null;

  protected readonly shown = computed(() => {
    const text = this.display() ?? this.value();
    const max = this.truncate();
    return max === null ? text : truncateMiddle(text, max);
  });

  protected readonly note = computed(() => {
    const state = this.state();
    return state === 'done' ? 'copiado' : state === 'failed' ? 'não foi possível copiar' : '';
  });

  protected async copy(): Promise<void> {
    const done = await copyText(this.value());
    this.state.set(done ? 'done' : 'failed');
    if (this.timer) {
      clearTimeout(this.timer);
    }
    this.timer = setTimeout(() => this.state.set('idle'), 1600);
  }
}

@Component({
  selector: 'hx-badge',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @if (dot()) {
      <span class="dot" [class]="state()" aria-hidden="true"></span>
    }
    <span>{{ label() }}<ng-content /></span>
  `,
  styles: `
    :host {
      display: inline-flex;
      align-items: center;
      gap: 7px;
      padding: 4px 10px;
      border: 1px solid var(--line);
      border-radius: var(--r-pill);
      font-family: 'Chakra Petch', 'Inter', sans-serif;
      font-size: 9.5px;
      font-weight: 500;
      letter-spacing: 0.18em;
      text-transform: uppercase;
      white-space: nowrap;
      color: var(--fg-body);
    }

    .dot {
      width: 5px;
      height: 5px;
    }
  `,
})
export class HxBadge {
  /** Rótulo; alternativamente projete o texto como conteúdo. */
  readonly label = input('');
  readonly state = input<AccentState>('neutral');
  readonly dot = input(true);
}

export interface HxKeyValueItem {
  readonly label: string;
  /** `null`, `undefined` ou vazio é "não informado": travessão, nunca texto inventado. */
  readonly value: string | null | undefined;
  readonly mono?: boolean;
  /** Mostra o valor com botão de copiar. */
  readonly copy?: boolean;
  /** Explicação curta sob o valor. */
  readonly hint?: string;
}

const PAIR_STYLES = `
  dt {
    font-family: 'Chakra Petch', 'Inter', sans-serif;
    font-size: 9.5px;
    font-weight: 500;
    letter-spacing: 0.2em;
    text-transform: uppercase;
    color: var(--fg-label);
  }

  dd {
    margin: 5px 0 0;
    font-size: 13.5px;
    color: var(--fg);
    overflow-wrap: anywhere;
  }

  .absent {
    color: var(--fg-label);
  }

  .hint {
    display: block;
    margin-top: 3px;
    font-size: 11.5px;
    color: var(--fg-label);
  }
`;

@Component({
  selector: 'hx-kv',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <dt>{{ label() }}</dt>
    <dd><ng-content /></dd>
  `,
  styles: `
    :host {
      display: block;
      min-width: 0;
    }
    ${PAIR_STYLES}
  `,
})
export class HxKeyValueRow {
  readonly label = input.required<string>();
}

@Component({
  selector: 'hx-key-value',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxCopy],
  template: `
    <dl [attr.data-columns]="columns()">
      @for (item of items(); track item.label) {
        <div class="pair">
          <dt>{{ item.label }}</dt>
          <dd [class.mono]="item.mono">
            @if (isAbsent(item)) {
              <span class="absent" title="Não informado">—</span>
            } @else if (item.copy) {
              <hx-copy [value]="item.value!" [mono]="item.mono ?? false" />
            } @else {
              {{ item.value }}
            }
            @if (item.hint) {
              <span class="hint">{{ item.hint }}</span>
            }
          </dd>
        </div>
      }
      <ng-content />
    </dl>
  `,
  styles: `
    :host {
      display: block;
    }

    dl {
      margin: 0;
      display: grid;
      grid-template-columns: 1fr;
      gap: var(--s-5) var(--s-6);
    }

    @media (min-width: 640px) {
      dl[data-columns='2'],
      dl[data-columns='3'] {
        grid-template-columns: repeat(2, minmax(0, 1fr));
      }
    }

    @media (min-width: 980px) {
      dl[data-columns='3'] {
        grid-template-columns: repeat(3, minmax(0, 1fr));
      }
    }

    .pair {
      min-width: 0;
    }
    ${PAIR_STYLES}
  `,
})
export class HxKeyValue {
  readonly items = input<readonly HxKeyValueItem[]>([]);
  readonly columns = input<1 | 2 | 3>(2);

  protected isAbsent(item: HxKeyValueItem): boolean {
    return item.value === null || item.value === undefined || item.value.trim() === '';
  }
}

export type JsonKind = 'object' | 'array' | 'string' | 'number' | 'boolean' | 'null';

export interface JsonLine {
  /** Caminho único do nó (`/a/0/b`); a raiz é `''`. */
  readonly path: string;
  readonly depth: number;
  /** Chave do objeto ou índice do array; `null` na raiz. */
  readonly key: string | null;
  readonly kind: JsonKind;
  /** Texto do valor para tipos simples; resumo (`3 campos`, `2 itens`) para objeto e array. */
  readonly text: string;
  /** Quantidade de filhos, só em objeto e array. */
  readonly count: number | null;
  /** Estado de expansão, só em objeto e array com filhos. */
  readonly open: boolean | null;
}

function kindOf(value: unknown): JsonKind {
  if (value === null || value === undefined) {
    return 'null';
  }
  if (Array.isArray(value)) {
    return 'array';
  }
  switch (typeof value) {
    case 'object':
      return 'object';
    case 'number':
    case 'bigint':
      return 'number';
    case 'boolean':
      return 'boolean';
    default:
      return 'string';
  }
}

function summarize(kind: 'object' | 'array', count: number): string {
  if (kind === 'array') {
    return count === 1 ? '1 item' : `${count} itens`;
  }
  return count === 1 ? '1 campo' : `${count} campos`;
}

/**
 * Achata um valor JSON nas linhas visíveis da árvore. `isOpen(path, depth)` decide se um nó
 * objeto/array mostra os filhos. Nenhum valor é convertido: número e string saem como vieram.
 */
export function flattenJson(value: unknown, isOpen: (path: string, depth: number) => boolean): JsonLine[] {
  const lines: JsonLine[] = [];
  const walk = (node: unknown, key: string | null, path: string, depth: number): void => {
    const kind = kindOf(node);
    if (kind !== 'object' && kind !== 'array') {
      const text = kind === 'null' ? 'null' : kind === 'string' ? `"${String(node)}"` : String(node);
      lines.push({ path, depth, key, kind, text, count: null, open: null });
      return;
    }
    const entries: [string, unknown][] =
      kind === 'array'
        ? (node as unknown[]).map((item, index) => [String(index), item])
        : Object.entries(node as Record<string, unknown>);
    const open = entries.length > 0 ? isOpen(path, depth) : null;
    lines.push({ path, depth, key, kind, text: summarize(kind, entries.length), count: entries.length, open });
    if (open) {
      for (const [childKey, child] of entries) {
        walk(child, childKey, `${path}/${encodeURIComponent(childKey)}`, depth + 1);
      }
    }
  };
  walk(value, null, '', 0);
  return lines;
}

@Component({
  selector: 'hx-json-view',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxEmpty],
  template: `
    @if (blank()) {
      <hx-empty class="compact" label="Sem conteúdo" message="Nenhum dado foi registrado neste campo." />
    } @else {
      <header>
        <span class="eyebrow">{{ label() ?? 'JSON' }}</span>
        <span class="micro" aria-live="polite">{{ note() }}</span>
        <button type="button" class="ghost compact" (click)="copy()">Copiar JSON</button>
      </header>
      <div class="tree mono" role="group" [attr.aria-label]="label() ?? 'JSON'" [style.max-height.px]="maxHeight()">
        @for (line of lines(); track line.path) {
          <div class="line" [style.padding-left.px]="line.depth * 16">
            @if (line.open !== null) {
              <button
                type="button"
                class="fold"
                [attr.aria-expanded]="line.open"
                [attr.aria-label]="(line.open ? 'Recolher ' : 'Expandir ') + (line.key ?? 'raiz')"
                (click)="toggle(line)"
              >
                {{ line.open ? '−' : '+' }}
              </button>
            } @else {
              <span class="fold" aria-hidden="true"></span>
            }
            @if (line.key !== null) {
              <span class="key">{{ line.key }}</span>
            }
            <span class="val" [class]="line.kind">{{ line.text }}</span>
          </div>
        }
      </div>
    }
  `,
  styles: `
    :host {
      display: block;
    }

    hx-empty.compact {
      padding: var(--s-5);
    }

    header {
      display: flex;
      align-items: center;
      gap: var(--s-3);
      margin-bottom: var(--s-2);
    }

    header .eyebrow {
      flex: 1;
    }

    .tree {
      overflow: auto;
      padding: var(--s-3);
      border: 1px solid var(--line);
      border-radius: var(--r-input);
      font-size: 11.5px;
      line-height: 1.7;
    }

    .line {
      display: flex;
      align-items: baseline;
      gap: var(--s-2);
    }

    .fold {
      flex: none;
      width: 16px;
      height: 16px;
      padding: 0;
      border: 0;
      border-radius: 5px;
      font: inherit;
      line-height: 16px;
      text-align: center;
      color: var(--fg-body);
    }

    .key {
      flex: none;
      color: var(--fg-label);
    }

    .key::after {
      content: ':';
    }

    .val {
      min-width: 0;
      overflow-wrap: anywhere;
      white-space: pre-wrap;
      color: var(--fg-body);
    }

    .val.number,
    .val.boolean {
      color: var(--fg);
      font-weight: 500;
    }

    .val.null,
    .val.object,
    .val.array {
      color: var(--fg-label);
    }
  `,
})
export class HxJsonView {
  /** Qualquer valor JSON já desserializado. `null`/`undefined` mostra o estado vazio. */
  readonly value = input<unknown>(null);
  readonly label = input<string | null>(null);
  /** Níveis abertos inicialmente (0 = só a raiz recolhida). */
  readonly expandDepth = input(1);
  /** Altura máxima da árvore em px; acima disso rola. */
  readonly maxHeight = input(360);

  private readonly overrides = signal<ReadonlyMap<string, boolean>>(new Map());
  protected readonly note = signal('');
  private timer: ReturnType<typeof setTimeout> | null = null;

  protected readonly blank = computed(() => this.value() === null || this.value() === undefined);

  protected readonly lines = computed(() => {
    const overrides = this.overrides();
    const depthLimit = this.expandDepth();
    return flattenJson(this.value(), (path, depth) => overrides.get(path) ?? depth < depthLimit);
  });

  protected toggle(line: JsonLine): void {
    const next = new Map(this.overrides());
    next.set(line.path, !line.open);
    this.overrides.set(next);
  }

  protected async copy(): Promise<void> {
    const done = await copyText(JSON.stringify(this.value(), null, 2));
    this.note.set(done ? 'copiado' : 'não foi possível copiar');
    if (this.timer) {
      clearTimeout(this.timer);
    }
    this.timer = setTimeout(() => this.note.set(''), 1600);
  }
}

export interface HxTimelineEvent {
  readonly id: string;
  /** Instante RFC 3339. */
  readonly at: string;
  /** Quem fez. Ausente é exibido como "ator não registrado", nunca presumido. */
  readonly actor?: string | null;
  readonly action: string;
  /** Texto exibido ao expandir. */
  readonly detail?: string | null;
  readonly state?: AccentState;
  /** Carga exibida em `HxJsonView` ao expandir (ex.: before/after). */
  readonly data?: unknown;
}

@Component({
  selector: 'hx-timeline',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxEmpty, HxError, HxSkeleton, HxJsonView],
  template: `
    @if (error()) {
      <hx-error [detail]="error()!" />
    } @else if (loading()) {
      <hx-skeleton [count]="4" [height]="30" />
    } @else if (events().length === 0) {
      <hx-empty [label]="emptyLabel()" [message]="emptyMessage()" />
    } @else {
      <ol>
        @for (event of events(); track event.id) {
          <li>
            <span class="dot" [class]="event.state ?? 'neutral'" aria-hidden="true"></span>
            <div class="body">
              <p class="action">{{ event.action }}</p>
              <p class="meta micro">
                <span [class.absent]="!event.actor">{{ event.actor || 'ator não registrado' }}</span>
                <span aria-hidden="true">·</span>
                <time [attr.datetime]="event.at" [attr.title]="relative(event.at)">{{ when(event.at) }}</time>
              </p>
              @if (expandable(event)) {
                <button
                  type="button"
                  class="more"
                  [attr.aria-expanded]="isOpen(event.id)"
                  (click)="toggle(event.id)"
                >
                  {{ isOpen(event.id) ? 'Ocultar detalhe' : 'Ver detalhe' }}
                </button>
                @if (isOpen(event.id)) {
                  <div class="detail">
                    @if (event.detail) {
                      <p>{{ event.detail }}</p>
                    }
                    @if (hasData(event)) {
                      <hx-json-view [value]="event.data" label="Dados do evento" />
                    }
                  </div>
                }
              }
            </div>
          </li>
        }
      </ol>
    }
  `,
  styles: `
    :host {
      display: block;
    }

    ol {
      list-style: none;
      margin: 0;
      padding: 0;
    }

    li {
      position: relative;
      display: flex;
      gap: var(--s-4);
      padding-bottom: var(--s-5);
    }

    li:not(:last-child)::before {
      content: '';
      position: absolute;
      left: 3px;
      top: 16px;
      bottom: 0;
      width: 1px;
      background: var(--line);
    }

    .dot {
      margin-top: 7px;
    }

    .body {
      flex: 1;
      min-width: 0;
    }

    .action {
      max-width: none;
      font-size: 13.5px;
      color: var(--fg);
    }

    .meta {
      display: flex;
      gap: var(--s-2);
      flex-wrap: wrap;
      max-width: none;
      margin-top: 2px;
      letter-spacing: 0.04em;
    }

    .more {
      margin-top: var(--s-2);
      padding: 0;
      border: 0;
      border-radius: var(--r-grid);
      font-size: 12px;
      font-weight: 500;
      color: var(--fg-body);
      text-decoration: underline;
      text-underline-offset: 3px;
    }

    .more:hover {
      color: var(--fg);
    }

    .detail {
      margin-top: var(--s-3);
      display: grid;
      gap: var(--s-3);
    }

    .detail p {
      max-width: 72ch;
      font-size: 12.5px;
      overflow-wrap: anywhere;
    }
  `,
})
export class HxTimeline {
  readonly events = input<readonly HxTimelineEvent[]>([]);
  readonly loading = input(false);
  readonly error = input<string | null>(null);
  readonly emptyLabel = input('Sem eventos');
  readonly emptyMessage = input('Nenhum evento foi registrado ainda.');

  private readonly opened = signal<ReadonlySet<string>>(new Set());

  protected when(at: string): string {
    return formatDateTime(at);
  }

  protected relative(at: string): string {
    return formatRelative(at);
  }

  protected hasData(event: HxTimelineEvent): boolean {
    return event.data !== null && event.data !== undefined;
  }

  protected expandable(event: HxTimelineEvent): boolean {
    return !!event.detail || this.hasData(event);
  }

  protected isOpen(id: string): boolean {
    return this.opened().has(id);
  }

  protected toggle(id: string): void {
    const next = new Set(this.opened());
    if (next.has(id)) {
      next.delete(id);
    } else {
      next.add(id);
    }
    this.opened.set(next);
  }
}
