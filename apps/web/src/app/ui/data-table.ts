import { ChangeDetectionStrategy, Component, computed, input, output, signal } from '@angular/core';

import { HxEmpty, HxError, HxSkeleton } from './states';

export interface HxColumn<T> {
  readonly key: string;
  readonly label: string;
  readonly align?: 'left' | 'right';
  readonly sortable?: boolean;
  readonly value: (row: T) => string;
}

@Component({
  selector: 'hx-data-table',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxEmpty, HxError, HxSkeleton],
  template: `
    <div class="toolbar">
      <label class="search">
        <input
          type="search"
          [value]="query()"
          (input)="onQuery($event)"
          [placeholder]="searchPlaceholder()"
          [disabled]="loading() || !!error()"
        />
      </label>
      <span class="micro">{{ countLabel() }}</span>
    </div>

    @if (error()) {
      <hx-error [detail]="error()!" />
    } @else if (loading()) {
      <hx-skeleton [count]="4" [height]="34" />
    } @else if (filtered().length === 0) {
      <hx-empty [label]="emptyLabel()" [message]="emptyMessage()" />
    } @else {
      <div class="scroll">
        <table>
          <thead>
            <tr>
              @if (selectable()) {
                <th class="pick">
                  <label class="check">
                    <input type="checkbox" [checked]="allPicked()" (change)="toggleAll()" aria-label="Selecionar tudo" />
                  </label>
                </th>
              }
              @for (col of columns(); track col.key) {
                <th
                  [class.right]="col.align === 'right'"
                  [class.sortable]="col.sortable"
                  [attr.aria-sort]="ariaSort(col.key)"
                >
                  @if (col.sortable) {
                    <button type="button" class="sort" (click)="toggleSort(col.key)">
                      {{ col.label }}<span class="arrow">{{ sortMark(col.key) }}</span>
                    </button>
                  } @else {
                    {{ col.label }}
                  }
                </th>
              }
            </tr>
          </thead>
          <tbody>
            @for (row of paged(); track trackKey(row)) {
              <tr [class.picked]="isPicked(row)">
                @if (selectable()) {
                  <td class="pick">
                    <label class="check">
                      <input type="checkbox" [checked]="isPicked(row)" (change)="togglePick(row)" aria-label="Selecionar linha" />
                    </label>
                  </td>
                }
                @for (col of columns(); track col.key) {
                  <td [class.right]="col.align === 'right'" [class.mono]="col.align === 'right'">{{ col.value(row) }}</td>
                }
              </tr>
            }
          </tbody>
        </table>
      </div>

      @if (pageCount() > 1) {
        <div class="pager">
          <button type="button" class="ghost compact" (click)="prev()" [disabled]="page() === 0">Anterior</button>
          <span class="micro">{{ page() + 1 }} / {{ pageCount() }}</span>
          <button type="button" class="ghost compact" (click)="next()" [disabled]="page() >= pageCount() - 1">
            Próxima
          </button>
        </div>
      }
    }
  `,
  styles: `
    :host {
      display: block;
    }

    .toolbar {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: var(--s-4);
      margin-bottom: var(--s-4);
      flex-wrap: wrap;
    }

    .search input {
      width: min(320px, 60vw);
      padding: 9px 14px;
      font-family: inherit;
      font-size: 13px;
      color: var(--fg);
      background: transparent;
      border: 1px solid var(--line);
      border-radius: var(--r-pill);
      transition: border-color var(--d-color) var(--ease);
    }

    .search input:focus {
      outline: none;
      border-color: var(--fg);
    }

    .search input:disabled {
      opacity: 0.4;
    }

    .scroll {
      overflow-x: auto;
    }

    table {
      width: 100%;
      border-collapse: collapse;
      font-size: 13px;
    }

    th,
    td {
      padding: 11px 14px;
      text-align: left;
      border-bottom: 1px solid var(--line);
    }

    th {
      font-family: 'Chakra Petch', 'Inter', sans-serif;
      font-size: 9.5px;
      font-weight: 500;
      letter-spacing: 0.2em;
      text-transform: uppercase;
      color: var(--fg-label);
      white-space: nowrap;
    }

    td {
      color: var(--fg-body);
    }

    .right {
      text-align: right;
    }

    .pick {
      width: 34px;
    }

    .sort {
      padding: 0;
      border: 0;
      background: none;
      font: inherit;
      letter-spacing: inherit;
      text-transform: inherit;
      color: inherit;
      cursor: pointer;
      display: inline-flex;
      gap: 6px;
      align-items: center;
    }

    .sort:hover {
      color: var(--fg);
    }

    .arrow {
      font-size: 8px;
    }

    tbody tr {
      transition: background var(--d-color) var(--ease);
    }

    tbody tr.picked {
      background: color-mix(in srgb, var(--fg) 6%, transparent);
    }

    .pager {
      display: flex;
      align-items: center;
      justify-content: flex-end;
      gap: var(--s-3);
      margin-top: var(--s-4);
    }
  `,
})
export class HxDataTable<T> {
  readonly columns = input.required<readonly HxColumn<T>[]>();
  readonly rows = input<readonly T[]>([]);
  readonly loading = input(false);
  readonly error = input<string | null>(null);
  readonly selectable = input(false);
  readonly pageSize = input(12);
  readonly emptyLabel = input('Sem registros');
  readonly emptyMessage = input('Nenhum dado real foi registrado ainda.');
  readonly searchPlaceholder = input('Filtrar');
  readonly rowKey = input<(row: T) => string>((row) => JSON.stringify(row));

  readonly selectionChange = output<readonly T[]>();

  protected readonly query = signal('');
  protected readonly page = signal(0);
  private readonly sortKey = signal<string | null>(null);
  private readonly sortDir = signal<'asc' | 'desc'>('asc');
  private readonly picked = signal<ReadonlySet<string>>(new Set());

  protected readonly filtered = computed(() => {
    const term = this.query().trim().toLowerCase();
    const cols = this.columns();
    const base =
      term === ''
        ? [...this.rows()]
        : this.rows().filter((row) => cols.some((col) => col.value(row).toLowerCase().includes(term)));

    const key = this.sortKey();
    if (!key) {
      return base;
    }
    const col = cols.find((c) => c.key === key);
    if (!col) {
      return base;
    }
    const dir = this.sortDir() === 'asc' ? 1 : -1;
    return base.sort((a, b) => col.value(a).localeCompare(col.value(b), 'pt-BR', { numeric: true }) * dir);
  });

  protected readonly pageCount = computed(() => Math.max(1, Math.ceil(this.filtered().length / this.pageSize())));

  protected readonly paged = computed(() => {
    const start = Math.min(this.page(), this.pageCount() - 1) * this.pageSize();
    return this.filtered().slice(start, start + this.pageSize());
  });

  protected readonly allPicked = computed(() => {
    const rows = this.filtered();
    return rows.length > 0 && rows.every((row) => this.picked().has(this.rowKey()(row)));
  });

  protected countLabel(): string {
    const total = this.rows().length;
    const shown = this.filtered().length;
    return shown === total ? `${total} registro(s)` : `${shown} de ${total}`;
  }

  protected trackKey(row: T): string {
    return this.rowKey()(row);
  }

  protected onQuery(event: Event): void {
    this.query.set((event.target as HTMLInputElement).value);
    this.page.set(0);
  }

  protected toggleSort(key: string): void {
    if (this.sortKey() === key) {
      this.sortDir.set(this.sortDir() === 'asc' ? 'desc' : 'asc');
      return;
    }
    this.sortKey.set(key);
    this.sortDir.set('asc');
  }

  protected sortMark(key: string): string {
    if (this.sortKey() !== key) {
      return '';
    }
    return this.sortDir() === 'asc' ? '▲' : '▼';
  }

  protected ariaSort(key: string): string {
    if (this.sortKey() !== key) {
      return 'none';
    }
    return this.sortDir() === 'asc' ? 'ascending' : 'descending';
  }

  protected isPicked(row: T): boolean {
    return this.picked().has(this.rowKey()(row));
  }

  protected togglePick(row: T): void {
    const key = this.rowKey()(row);
    const next = new Set(this.picked());
    if (next.has(key)) {
      next.delete(key);
    } else {
      next.add(key);
    }
    this.picked.set(next);
    this.emitSelection();
  }

  protected toggleAll(): void {
    if (this.allPicked()) {
      this.picked.set(new Set());
    } else {
      this.picked.set(new Set(this.filtered().map((row) => this.rowKey()(row))));
    }
    this.emitSelection();
  }

  protected prev(): void {
    this.page.set(Math.max(0, this.page() - 1));
  }

  protected next(): void {
    this.page.set(Math.min(this.pageCount() - 1, this.page() + 1));
  }

  private emitSelection(): void {
    const keys = this.picked();
    this.selectionChange.emit(this.rows().filter((row) => keys.has(this.rowKey()(row))));
  }
}
