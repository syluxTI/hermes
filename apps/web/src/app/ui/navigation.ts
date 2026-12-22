import {
  ChangeDetectionStrategy,
  Component,
  ElementRef,
  Signal,
  computed,
  effect,
  inject,
  input,
  model,
  output,
  signal,
  viewChild,
} from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { ActivatedRoute, Router, RouterLink, RouterLinkActive } from '@angular/router';

import { AuthService } from '../core/auth/auth.service';
import { formatCount } from '../core/format';

export interface HxTab {
  readonly label: string;
  /** Com `route`, a aba é um link (`routerLink`); sem ela, a aba controla `value`. */
  readonly route?: string;
  /** Identificador no modo estado. Padrão: o próprio `label`. */
  readonly value?: string;
  /** Contagem exibida ao lado do rótulo. `null`/ausente não exibe nada (nunca zero inventado). */
  readonly count?: number | null;
  readonly disabled?: boolean;
  /** Permissão RBAC exigida; sem ela a aba não é renderizada. */
  readonly permission?: string | null;
}

@Component({
  selector: 'hx-tabs',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, RouterLinkActive],
  template: `
    @if (routed()) {
      <nav [attr.aria-label]="ariaLabel()">
        @for (tab of visible(); track keyOf(tab)) {
          @if (tab.disabled || !tab.route) {
            <span class="tab off" aria-disabled="true">{{ tab.label }}</span>
          } @else {
            <a
              class="tab"
              [routerLink]="tab.route"
              routerLinkActive="on"
              ariaCurrentWhenActive="page"
              [routerLinkActiveOptions]="{ exact: exact() }"
            >
              {{ tab.label }}
              @if (hasCount(tab)) {
                <span class="count mono">{{ countOf(tab) }}</span>
              }
            </a>
          }
        }
      </nav>
    } @else {
      <div role="tablist" [attr.aria-label]="ariaLabel()" (keydown)="onKey($event)">
        @for (tab of visible(); track keyOf(tab)) {
          <button
            type="button"
            role="tab"
            class="tab"
            [class.on]="keyOf(tab) === current()"
            [attr.aria-selected]="keyOf(tab) === current()"
            [attr.tabindex]="keyOf(tab) === current() ? 0 : -1"
            [attr.data-key]="keyOf(tab)"
            [disabled]="tab.disabled"
            (click)="pick(tab)"
          >
            {{ tab.label }}
            @if (hasCount(tab)) {
              <span class="count mono">{{ countOf(tab) }}</span>
            }
          </button>
        }
      </div>
    }
  `,
  styles: `
    :host {
      display: block;
      margin-bottom: var(--s-5);
    }

    nav,
    [role='tablist'] {
      display: flex;
      gap: var(--s-1);
      flex-wrap: wrap;
      padding-bottom: var(--s-3);
      border-bottom: 1px solid var(--line);
    }

    .tab {
      display: inline-flex;
      align-items: center;
      gap: var(--s-2);
      padding: 8px 16px;
      border: 0;
      border-radius: var(--r-pill);
      background: transparent;
      font: inherit;
      font-size: 13px;
      font-weight: 400;
      letter-spacing: 0;
      color: var(--fg-body);
      text-decoration: none;
      white-space: nowrap;
      cursor: pointer;
      transition: color var(--d-color) var(--ease), background var(--d-color) var(--ease);
    }

    .tab.on {
      color: var(--fg);
      background: color-mix(in srgb, var(--fg) 10%, transparent);
    }

    .tab.off,
    .tab:disabled {
      opacity: 0.4;
      cursor: not-allowed;
    }

    .count {
      font-size: 11px;
      color: var(--fg-label);
    }

    @media (hover: hover) {
      .tab:hover:not(:disabled):not(.off) {
        color: var(--fg);
      }
    }
  `,
})
export class HxTabs {
  private readonly auth = inject(AuthService);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);

  readonly tabs = input.required<readonly HxTab[]>();
  /** Aba selecionada no modo estado (abas sem `route`). */
  readonly value = model<string>();
  /** No modo rota, exige correspondência exata da URL para marcar a aba ativa. */
  readonly exact = input(false);
  readonly ariaLabel = input('Seções', { alias: 'aria-label' });

  protected readonly visible = computed(() =>
    this.tabs().filter((tab) => !tab.permission || this.auth.can(tab.permission)),
  );

  protected readonly routed = computed(() => this.visible().some((tab) => tab.route !== undefined));

  protected readonly current = computed(() => {
    const tabs = this.visible();
    const chosen = this.value();
    if (chosen !== undefined && tabs.some((tab) => this.keyOf(tab) === chosen)) {
      return chosen;
    }
    const first = tabs.find((tab) => !tab.disabled);
    return first ? this.keyOf(first) : null;
  });

  protected keyOf(tab: HxTab): string {
    return tab.value ?? tab.route ?? tab.label;
  }

  protected hasCount(tab: HxTab): boolean {
    return typeof tab.count === 'number';
  }

  protected countOf(tab: HxTab): string {
    return formatCount(tab.count);
  }

  protected pick(tab: HxTab): void {
    if (!tab.disabled) {
      this.value.set(this.keyOf(tab));
    }
  }

  protected onKey(event: KeyboardEvent): void {
    const enabled = this.visible().filter((tab) => !tab.disabled);
    const index = enabled.findIndex((tab) => this.keyOf(tab) === this.current());
    const target = nextIndex(event.key, index, enabled.length, 'horizontal');
    if (target === null) {
      return;
    }
    event.preventDefault();
    const tab = enabled[target];
    this.pick(tab);
    const buttons = this.host.nativeElement.querySelectorAll<HTMLElement>('[role="tab"]');
    Array.from(buttons)
      .find((el) => el.dataset['key'] === this.keyOf(tab))
      ?.focus();
  }
}

/**
 * Índice de destino para navegação por setas em listas com foco itinerante (abas e menus).
 * Devolve `null` quando a tecla não é de navegação ou a lista está vazia.
 */
export function nextIndex(
  key: string,
  current: number,
  length: number,
  axis: 'horizontal' | 'vertical',
): number | null {
  if (length === 0) {
    return null;
  }
  const forward = axis === 'horizontal' ? 'ArrowRight' : 'ArrowDown';
  const backward = axis === 'horizontal' ? 'ArrowLeft' : 'ArrowUp';
  switch (key) {
    case forward:
      return current < 0 ? 0 : (current + 1) % length;
    case backward:
      return current < 0 ? length - 1 : (current - 1 + length) % length;
    case 'Home':
      return 0;
    case 'End':
      return length - 1;
    default:
      return null;
  }
}

export interface HxCrumb {
  readonly label: string;
  /** Destino do `routerLink`. O último item nunca é link: é a página atual. */
  readonly route?: string | readonly unknown[];
}

@Component({
  selector: 'hx-breadcrumb',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink],
  template: `
    <nav aria-label="Trilha">
      <ol>
        @for (item of items(); track $index; let last = $last) {
          <li>
            @if (item.route && !last) {
              <a [routerLink]="item.route">{{ item.label }}</a>
            } @else {
              <span [attr.aria-current]="last ? 'page' : null">{{ item.label }}</span>
            }
            @if (!last) {
              <span class="sep" aria-hidden="true">/</span>
            }
          </li>
        }
      </ol>
    </nav>
  `,
  styles: `
    :host {
      display: block;
      margin-bottom: var(--s-4);
    }

    ol {
      list-style: none;
      margin: 0;
      padding: 0;
      display: flex;
      flex-wrap: wrap;
      gap: var(--s-2);
      font-size: 12.5px;
      color: var(--fg-label);
    }

    li {
      display: inline-flex;
      align-items: center;
      gap: var(--s-2);
    }

    a {
      color: var(--fg-body);
      text-decoration: none;
      transition: color var(--d-color) var(--ease);
    }

    a:hover,
    [aria-current] {
      color: var(--fg);
    }
  `,
})
export class HxBreadcrumb {
  readonly items = input.required<readonly HxCrumb[]>();
}

@Component({
  selector: 'hx-filter-bar',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="controls" role="group" aria-label="Filtros" [attr.aria-busy]="busy()">
      <ng-content />
    </div>
    <div class="meta">
      <span class="micro" aria-live="polite">{{ summary() }}</span>
      <button type="button" class="ghost compact" [disabled]="activeCount() === 0 || busy()" (click)="cleared.emit()">
        Limpar filtros
      </button>
    </div>
  `,
  styles: `
    :host {
      display: flex;
      align-items: flex-end;
      justify-content: space-between;
      gap: var(--s-4);
      flex-wrap: wrap;
      margin-bottom: var(--s-5);
    }

    .controls {
      display: flex;
      align-items: flex-end;
      gap: var(--s-3);
      flex-wrap: wrap;
      flex: 1;
      min-width: min(100%, 280px);
    }

    .meta {
      display: flex;
      align-items: center;
      gap: var(--s-3);
      flex: none;
    }
  `,
})
export class HxFilterBar {
  /** Quantidade de filtros diferentes do padrão (use `routeFilters(...).activeCount`). */
  readonly activeCount = input(0);
  /** Lista recarregando: desabilita o "limpar" e marca `aria-busy`. */
  readonly busy = input(false);
  readonly cleared = output<void>();

  protected readonly summary = computed(() => {
    const count = this.activeCount();
    if (count === 0) {
      return 'nenhum filtro ativo';
    }
    return count === 1 ? '1 filtro ativo' : `${count} filtros ativos`;
  });
}

/** Lê os filtros a partir de uma fonte de query params; chave ausente assume o padrão. */
export function readFilters<T extends Record<string, string>>(defaults: T, get: (key: string) => string | null): T {
  const out: Record<string, string> = {};
  for (const key of Object.keys(defaults)) {
    out[key] = get(key) ?? defaults[key];
  }
  return out as T;
}

/** Filtros não vazios, prontos para a query string da API (padrões não vazios incluídos). */
export function filterParams<T extends Record<string, string>>(value: T): Record<string, string> {
  const out: Record<string, string> = {};
  for (const key of Object.keys(value)) {
    const text = value[key].trim();
    if (text !== '') {
      out[key] = text;
    }
  }
  return out;
}

/** Quantos filtros diferem do padrão. `ignore` exclui chaves que não são filtro (ordenação, aba). */
export function countActiveFilters<T extends Record<string, string>>(
  value: T,
  defaults: T,
  ignore: readonly string[] = [],
): number {
  return Object.keys(defaults).filter((key) => !ignore.includes(key) && value[key] !== defaults[key]).length;
}

/**
 * Query params a escrever na URL: só o que difere do padrão. Chave igual ao padrão (ou vazia)
 * vai como `null`, o que a remove da URL sob `queryParamsHandling: 'merge'`.
 */
export function filterQueryPatch<T extends Record<string, string>>(
  value: T,
  defaults: T,
): Record<string, string | null> {
  const out: Record<string, string | null> = {};
  for (const key of Object.keys(defaults)) {
    const text = value[key];
    out[key] = text === defaults[key] || text.trim() === '' ? null : text;
  }
  return out;
}

export interface RouteFiltersOptions<T> {
  /** Chaves que não contam como "filtro ativo" (ex.: ordenação). */
  readonly ignoreInCount?: readonly (keyof T & string)[];
}

export interface RouteFilters<T extends Record<string, string>> {
  /** Estado atual dos filtros, derivado dos query params da rota. */
  readonly value: Signal<T>;
  /** Filtros não vazios, prontos para a API. */
  readonly params: Signal<Record<string, string>>;
  readonly activeCount: Signal<number>;
  set(patch: Partial<T>): void;
  reset(): void;
}

/**
 * Filtros sincronizados com os query params da rota ativa (a URL é a fonte da verdade: recarregar
 * ou compartilhar o link preserva o filtro). Chame em contexto de injeção (campo ou construtor do
 * componente da rota). Todo valor é string; o padrão de um filtro "sem escolha" é `''`.
 */
export function routeFilters<T extends Record<string, string>>(
  defaults: T,
  options: RouteFiltersOptions<T> = {},
): RouteFilters<T> {
  const route = inject(ActivatedRoute);
  const router = inject(Router);
  const query = toSignal(route.queryParamMap, { initialValue: route.snapshot.queryParamMap });

  const value = computed(() => readFilters(defaults, (key) => query().get(key)), {
    equal: (a, b) => Object.keys(defaults).every((key) => a[key] === b[key]),
  });

  const write = (next: T): void => {
    void router.navigate([], {
      relativeTo: route,
      queryParams: filterQueryPatch(next, defaults),
      queryParamsHandling: 'merge',
      replaceUrl: true,
    });
  };

  return {
    value,
    params: computed(() => filterParams(value())),
    activeCount: computed(() => countActiveFilters(value(), defaults, options.ignoreInCount)),
    set: (patch) => {
      const next: Record<string, string> = { ...value() };
      for (const [key, text] of Object.entries(patch)) {
        if (typeof text === 'string' && key in defaults) {
          next[key] = text;
        }
      }
      write(next as T);
    },
    reset: () => write(defaults),
  };
}

@Component({
  selector: 'hx-load-more',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @if (loading()) {
      <span class="micro" role="status">carregando mais {{ noun() }}…</span>
    } @else if (error()) {
      <span class="err" role="alert"><span class="dot hot"></span>{{ error() }}</span>
      <button type="button" class="ghost compact" (click)="more.emit()">Tentar de novo</button>
    } @else if (count() > 0) {
      @if (hasMore()) {
        <span class="micro">{{ countLabel() }} carregado(s)</span>
        <button type="button" class="ghost compact" (click)="more.emit()">Carregar mais</button>
      } @else {
        <span class="micro">Fim da lista · {{ countLabel() }}</span>
      }
    }
  `,
  host: { '[attr.aria-busy]': 'loading()', '[class.blank]': 'blank()' },
  styles: `
    :host {
      display: flex;
      align-items: center;
      justify-content: center;
      gap: var(--s-4);
      flex-wrap: wrap;
      min-height: 36px;
      margin-top: var(--s-4);
    }

    :host(.blank) {
      display: none;
    }

    .err {
      display: inline-flex;
      align-items: center;
      gap: var(--s-2);
      font-size: 12.5px;
      color: var(--fg-body);
    }
  `,
})
export class HxLoadMore {
  /** Página seguinte em carregamento (`cursorList.loadingMore`). */
  readonly loading = input(false);
  readonly hasMore = input(false);
  /** Itens já carregados na lista. */
  readonly count = input(0);
  /** Falha ao carregar a página seguinte. */
  readonly error = input<string | null>(null);
  readonly noun = input('registro(s)');
  readonly more = output<void>();

  protected readonly blank = computed(() => !this.loading() && !this.error() && this.count() === 0);
  protected readonly countLabel = computed(() => `${formatCount(this.count())} ${this.noun()}`);
}

export interface HxMenuItem {
  readonly key: string;
  readonly label: string;
  readonly disabled?: boolean;
  /** Ação destrutiva: marcada com um ponto `--hot`, nunca com área colorida. */
  readonly danger?: boolean;
  /** Permissão RBAC exigida; sem ela o item não aparece. */
  readonly permission?: string | null;
}

@Component({
  selector: 'hx-menu',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @if (visible().length > 0) {
      <button
        #trigger
        type="button"
        class="circular"
        aria-haspopup="menu"
        [attr.aria-expanded]="open()"
        [attr.aria-label]="label()"
        [disabled]="disabled()"
        (click)="toggle()"
        (keydown)="onTriggerKey($event)"
      >
        ⋯
      </button>
      @if (open()) {
        <div #panel class="panel" role="menu" popover="manual" [attr.aria-label]="label()" (keydown)="onMenuKey($event)">
          @for (item of visible(); track item.key) {
            <button
              type="button"
              role="menuitem"
              tabindex="-1"
              [disabled]="item.disabled"
              (click)="choose(item)"
            >
              <span>{{ item.label }}</span>
              @if (item.danger) {
                <span class="dot hot" aria-hidden="true"></span>
              }
            </button>
          }
        </div>
      }
    }
  `,
  host: {
    '(document:click)': 'onDocumentClick($event)',
    '(window:resize)': 'close(false)',
    '(window:scroll)': 'close(false)',
  },
  styles: `
    :host {
      display: inline-block;
    }

    .panel {
      position: fixed;
      inset: auto;
      margin: 0;
      min-width: 190px;
      max-width: min(320px, 90vw);
      padding: var(--s-2);
      display: flex;
      flex-direction: column;
      gap: 2px;
      background: var(--bg);
      color: var(--fg);
      border: 1px solid var(--line);
      border-radius: var(--r-input);
      box-shadow: var(--shadow);
      z-index: var(--z-modal);
    }

    [role='menuitem'] {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: var(--s-4);
      width: 100%;
      padding: 9px 12px;
      border: 0;
      border-radius: var(--r-grid);
      font-size: 13px;
      font-weight: 400;
      text-align: left;
      color: var(--fg-body);
    }

    [role='menuitem']:hover:not(:disabled),
    [role='menuitem']:focus-visible {
      background: color-mix(in srgb, var(--fg) 7%, transparent);
      color: var(--fg);
      outline-offset: -1px;
    }
  `,
})
export class HxMenu {
  private readonly auth = inject(AuthService);
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  private readonly trigger = viewChild<ElementRef<HTMLButtonElement>>('trigger');
  private readonly panel = viewChild<ElementRef<HTMLElement>>('panel');

  readonly items = input.required<readonly HxMenuItem[]>();
  /** Nome acessível do gatilho e do menu. */
  readonly label = input('Ações');
  readonly disabled = input(false);
  /** Emite a `key` do item escolhido. */
  readonly picked = output<string>();

  protected readonly open = signal(false);
  private focusLast = false;

  protected readonly visible = computed(() =>
    this.items().filter((item) => !item.permission || this.auth.can(item.permission)),
  );

  constructor() {
    effect(() => {
      const panel = this.panel()?.nativeElement;
      if (panel) {
        this.place(panel);
      }
    });
  }

  protected toggle(): void {
    if (this.open()) {
      this.close(true);
    } else {
      this.show(false);
    }
  }

  protected close(refocus: boolean): void {
    if (!this.open()) {
      return;
    }
    this.open.set(false);
    if (refocus) {
      this.trigger()?.nativeElement.focus();
    }
  }

  protected onTriggerKey(event: KeyboardEvent): void {
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault();
      this.show(event.key === 'ArrowUp');
    } else if (event.key === 'Escape') {
      this.close(true);
    }
  }

  protected onMenuKey(event: KeyboardEvent): void {
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      this.close(true);
      return;
    }
    if (event.key === 'Tab') {
      this.close(false);
      return;
    }
    const buttons = this.enabledButtons();
    const index = buttons.indexOf(document.activeElement as HTMLButtonElement);
    const target = nextIndex(event.key, index, buttons.length, 'vertical');
    if (target !== null) {
      event.preventDefault();
      buttons[target].focus();
    }
  }

  protected choose(item: HxMenuItem): void {
    this.close(true);
    this.picked.emit(item.key);
  }

  protected onDocumentClick(event: Event): void {
    if (this.open() && !this.host.nativeElement.contains(event.target as Node)) {
      this.close(false);
    }
  }

  private show(last: boolean): void {
    this.focusLast = last;
    this.open.set(true);
  }

  private enabledButtons(): HTMLButtonElement[] {
    const panel = this.panel()?.nativeElement;
    return panel ? Array.from(panel.querySelectorAll<HTMLButtonElement>('[role="menuitem"]:not(:disabled)')) : [];
  }

  // A camada superior (popover) tira o painel de dentro de cartões com `backdrop-filter` e de
  // contêineres com `overflow`, que de outro modo prenderiam ou cortariam o `position: fixed`.
  private place(panel: HTMLElement): void {
    if (typeof panel.showPopover === 'function' && !panel.matches(':popover-open')) {
      panel.showPopover();
    }
    const anchor = this.trigger()?.nativeElement.getBoundingClientRect();
    if (anchor) {
      const gap = 6;
      const below = anchor.bottom + gap + panel.offsetHeight <= innerHeight;
      const top = below ? anchor.bottom + gap : Math.max(gap, anchor.top - gap - panel.offsetHeight);
      const left = Math.min(Math.max(gap, anchor.right - panel.offsetWidth), innerWidth - panel.offsetWidth - gap);
      panel.style.top = `${top}px`;
      panel.style.left = `${Math.max(gap, left)}px`;
    }
    const buttons = this.enabledButtons();
    (this.focusLast ? buttons[buttons.length - 1] : buttons[0])?.focus();
  }
}
