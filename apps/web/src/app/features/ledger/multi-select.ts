import { ChangeDetectionStrategy, Component, ElementRef, computed, inject, input, model, signal } from '@angular/core';

import { HxOption } from '../../ui';
import { joinList, splitList } from './ledger.filters';

/**
 * Seleção múltipla para filtros que a API aceita como lista (`kind=sale,charge`). O valor é o
 * texto separado por vírgula, pronto para a query string — o mesmo formato dos links de drilldown.
 * Valor que não está nas opções (link antigo) continua contado e pode ser removido.
 */
@Component({
  selector: 'app-multi-select',
  changeDetection: ChangeDetectionStrategy.OnPush,
  host: { '(document:click)': 'onDocumentClick($event)', '(keydown.escape)': 'open.set(false)' },
  template: `
    <button
      type="button"
      class="trigger"
      [class.filled]="selected().length > 0"
      [attr.aria-expanded]="open()"
      aria-haspopup="true"
      [disabled]="disabled()"
      (click)="open.set(!open())"
    >
      <span class="label">{{ label() }}</span>
      <span class="value">{{ summary() }}</span>
    </button>
    @if (open()) {
      <div class="panel" role="group" [attr.aria-label]="label()">
        @for (option of all(); track option.value) {
          <label class="check">
            <input type="checkbox" [checked]="selected().includes(option.value)" (change)="toggle(option.value)" />
            <span>{{ option.label }}</span>
          </label>
        }
        @if (selected().length > 0) {
          <button type="button" class="ghost compact" (click)="value.set('')">Limpar</button>
        }
      </div>
    }
  `,
  styles: `
    :host {
      position: relative;
      display: block;
      min-width: 168px;
    }

    .trigger {
      width: 100%;
      display: flex;
      flex-direction: column;
      align-items: flex-start;
      gap: 2px;
      padding: 8px 16px 9px;
      border: 1px solid var(--line);
      border-radius: var(--r-input);
      font-weight: 400;
      text-align: left;
    }

    .trigger:focus-visible,
    .trigger[aria-expanded='true'] {
      outline: none;
      border-color: var(--fg);
    }

    .label {
      font-size: 9.6px;
      color: var(--fg-body);
    }

    .value {
      font-size: 14px;
      color: var(--fg-label);
      max-width: 100%;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }

    .filled .value {
      color: var(--fg);
    }

    .panel {
      position: absolute;
      z-index: 5;
      top: calc(100% + 6px);
      left: 0;
      min-width: 100%;
      width: max-content;
      max-height: 300px;
      overflow: auto;
      display: flex;
      flex-direction: column;
      gap: var(--s-3);
      padding: var(--s-4);
      border: 1px solid var(--line);
      border-radius: var(--r-input);
      background: var(--bg);
      box-shadow: var(--shadow);
    }
  `,
})
export class MultiSelect {
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);

  readonly label = input.required<string>();
  readonly options = input<readonly HxOption[]>([]);
  /** Valores escolhidos, separados por vírgula. */
  readonly value = model('');
  readonly placeholder = input('Todos');
  readonly disabled = input(false);

  protected readonly open = signal(false);
  protected readonly selected = computed(() => splitList(this.value()));

  /** Opções mais os valores atuais que não estão na lista, para que sempre possam ser desmarcados. */
  protected readonly all = computed<readonly HxOption[]>(() => {
    const options = this.options();
    const extra = this.selected()
      .filter((value) => !options.some((option) => option.value === value))
      .map((value) => ({ value, label: value }));
    return [...options, ...extra];
  });

  protected readonly summary = computed(() => {
    const chosen = this.selected();
    if (chosen.length === 0) {
      return this.placeholder();
    }
    const labels = chosen.map((value) => this.all().find((option) => option.value === value)?.label ?? value);
    return labels.length <= 2 ? labels.join(', ') : `${labels.length} selecionados`;
  });

  protected toggle(value: string): void {
    const chosen = this.selected();
    const next = chosen.includes(value) ? chosen.filter((item) => item !== value) : [...chosen, value];
    // A ordem segue a das opções, para que a mesma seleção gere sempre a mesma query string.
    const order = this.all().map((option) => option.value);
    this.value.set(joinList([...next].sort((a, b) => order.indexOf(a) - order.indexOf(b))));
  }

  protected onDocumentClick(event: Event): void {
    if (this.open() && !this.host.nativeElement.contains(event.target as Node)) {
      this.open.set(false);
    }
  }
}
