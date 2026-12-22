/**
 * Controles de formulário.
 *
 * Padrão único da biblioteca: **Signals**. Cada controle expõe o valor por `model()` — use
 * `[(value)]="campo"` com um `signal` do componente de tela — e recebe `error` (texto pronto, por
 * exemplo `problema.fields['tax_id']`), `hint`, `disabled` e `required`. Não há
 * `ControlValueAccessor`: validação de tela é `computed` sobre os signals; erro de API por campo é
 * o mapa `ApiProblem.fields`. Veja `ui/README.md`.
 */
import {
  ChangeDetectionStrategy,
  Component,
  ElementRef,
  computed,
  effect,
  input,
  model,
  output,
  signal,
  untracked,
  viewChild,
} from '@angular/core';

import {
  TaxIdKind,
  cleanTaxId,
  isCivilDate,
  isNegativeDecimal,
  isValidCnpj,
  isValidCpf,
  maskTaxId,
  parseMoneyInput,
  toMoneyInput,
} from '../core/format';

let sequence = 0;

function nextId(prefix: string): string {
  return `hx-${prefix}-${++sequence}`;
}

export interface HxOption {
  readonly value: string;
  readonly label: string;
  readonly disabled?: boolean;
}

export type HxFieldType = 'text' | 'email' | 'password' | 'number' | 'date' | 'datetime-local' | 'tel' | 'url';

const MESSAGE_STYLES = `
  :host {
    display: block;
    min-width: 0;
  }

  .field-hint,
  .field-error {
    display: block;
    margin-top: 6px;
    font-size: 11.5px;
  }

  .field-hint {
    color: var(--fg-label);
  }
`;

@Component({
  selector: 'hx-field',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <label class="field" [class.invalid]="!!error()" [class.lifted]="lifted()">
      @if (multiline()) {
        <textarea
          #control
          [id]="id"
          [value]="value()"
          [attr.name]="name()"
          [attr.rows]="rows()"
          [attr.maxlength]="maxlength()"
          [attr.autocomplete]="autocomplete()"
          [disabled]="disabled()"
          [readOnly]="readonly()"
          [required]="required()"
          [attr.aria-invalid]="error() ? 'true' : null"
          [attr.aria-describedby]="describedBy()"
          placeholder=" "
          (input)="onInput($event)"
          (blur)="blurred.emit()"
        ></textarea>
      } @else {
        <input
          #control
          [id]="id"
          [type]="type()"
          [value]="value()"
          [attr.name]="name()"
          [attr.maxlength]="maxlength()"
          [attr.min]="min()"
          [attr.max]="max()"
          [attr.step]="step()"
          [attr.inputmode]="inputmode()"
          [attr.autocomplete]="autocomplete()"
          [disabled]="disabled()"
          [readOnly]="readonly()"
          [required]="required()"
          [attr.aria-invalid]="error() ? 'true' : null"
          [attr.aria-describedby]="describedBy()"
          placeholder=" "
          (input)="onInput($event)"
          (change)="onInput($event)"
          (blur)="blurred.emit()"
        />
      }
      <span>{{ label() }}{{ required() ? ' *' : '' }}</span>
    </label>
    @if (error()) {
      <span class="field-error" [id]="id + '-msg'" aria-live="polite">{{ error() }}</span>
    } @else if (hint()) {
      <span class="field-hint" [id]="id + '-msg'">{{ hint() }}</span>
    }
  `,
  styles: MESSAGE_STYLES,
})
export class HxField {
  readonly label = input.required<string>();
  readonly value = model('');
  readonly type = input<HxFieldType>('text');
  readonly multiline = input(false);
  readonly rows = input(4);
  readonly error = input<string | null | undefined>(null);
  readonly hint = input<string | null>(null);
  readonly disabled = input(false);
  readonly readonly = input(false);
  readonly required = input(false);
  readonly name = input<string | null>(null);
  readonly autocomplete = input<string | null>(null);
  readonly inputmode = input<string | null>(null);
  readonly maxlength = input<number | null>(null);
  readonly min = input<string | null>(null);
  readonly max = input<string | null>(null);
  readonly step = input<string | null>(null);
  readonly blurred = output<void>();

  protected readonly id = nextId('field');
  private readonly control = viewChild<ElementRef<HTMLInputElement | HTMLTextAreaElement>>('control');

  protected readonly lifted = computed(() => this.type() === 'date' || this.type() === 'datetime-local');
  protected readonly describedBy = computed(() => (this.error() || this.hint() ? `${this.id}-msg` : null));

  focus(): void {
    this.control()?.nativeElement.focus();
  }

  protected onInput(event: Event): void {
    this.value.set((event.target as HTMLInputElement | HTMLTextAreaElement).value);
  }
}

@Component({
  selector: 'hx-select',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <label class="field select" [class.invalid]="!!error()">
      <select
        [id]="id"
        [class.filled]="value() !== '' || !!placeholder() || loading()"
        [attr.name]="name()"
        [disabled]="disabled() || loading()"
        [required]="required()"
        [attr.aria-busy]="loading() ? 'true' : null"
        [attr.aria-invalid]="error() ? 'true' : null"
        [attr.aria-describedby]="error() || hint() ? id + '-msg' : null"
        (change)="onChange($event)"
      >
        @if (allowEmpty() || value() === '') {
          <option value="" [selected]="value() === ''" [disabled]="!allowEmpty()">
            {{ loading() ? 'Carregando…' : placeholder() }}
          </option>
        }
        @for (option of options(); track option.value) {
          <option [value]="option.value" [selected]="option.value === value()" [disabled]="option.disabled ?? false">
            {{ option.label }}
          </option>
        }
      </select>
      <span>{{ label() }}{{ required() ? ' *' : '' }}</span>
      <i aria-hidden="true"></i>
    </label>
    @if (error()) {
      <span class="field-error" [id]="id + '-msg'" aria-live="polite">{{ error() }}</span>
    } @else if (hint()) {
      <span class="field-hint" [id]="id + '-msg'">{{ hint() }}</span>
    } @else if (!loading() && options().length === 0) {
      <span class="field-hint" [id]="id + '-msg'">{{ emptyHint() }}</span>
    }
  `,
  styles: `
    ${MESSAGE_STYLES}

    select {
      padding-right: 40px;
    }

    i {
      position: absolute;
      right: 18px;
      top: 21px;
      width: 7px;
      height: 7px;
      border-right: 1px solid var(--fg-body);
      border-bottom: 1px solid var(--fg-body);
      transform: rotate(45deg);
      pointer-events: none;
    }

    option {
      background: var(--bg);
      color: var(--fg);
    }
  `,
})
export class HxSelect {
  readonly label = input.required<string>();
  readonly options = input<readonly HxOption[]>([]);
  readonly value = model('');
  /** Texto da opção vazia (ex.: "Todas"). Com texto, o rótulo fica sempre elevado. */
  readonly placeholder = input('');
  /** Permite voltar à opção vazia. Desligue em campo obrigatório já preenchido. */
  readonly allowEmpty = input(true);
  readonly loading = input(false);
  readonly error = input<string | null | undefined>(null);
  readonly hint = input<string | null>(null);
  readonly emptyHint = input('Nenhuma opção disponível.');
  readonly disabled = input(false);
  readonly required = input(false);
  readonly name = input<string | null>(null);

  protected readonly id = nextId('select');

  protected onChange(event: Event): void {
    this.value.set((event.target as HTMLSelectElement).value);
  }
}

/** Mensagem de erro de um intervalo de datas civis, ou `null` se é válido (lados vazios são válidos). */
export function dateRangeError(from: string, to: string): string | null {
  if ((from !== '' && !isCivilDate(from)) || (to !== '' && !isCivilDate(to))) {
    return 'Data inválida.';
  }
  return from !== '' && to !== '' && to < from ? 'A data final não pode ser anterior à inicial.' : null;
}

@Component({
  selector: 'hx-date-range',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="pair" role="group" [attr.aria-label]="label()">
      <label class="field lifted" [class.invalid]="!!message()">
        <input
          type="date"
          [value]="from()"
          [attr.min]="min()"
          [attr.max]="to() || max()"
          [disabled]="disabled()"
          [attr.aria-invalid]="message() ? 'true' : null"
          [attr.aria-describedby]="message() ? id : null"
          (change)="from.set(read($event))"
        />
        <span>{{ fromLabel() }}</span>
      </label>
      <label class="field lifted" [class.invalid]="!!message()">
        <input
          type="date"
          [value]="to()"
          [attr.min]="from() || min()"
          [attr.max]="max()"
          [disabled]="disabled()"
          [attr.aria-invalid]="message() ? 'true' : null"
          [attr.aria-describedby]="message() ? id : null"
          (change)="to.set(read($event))"
        />
        <span>{{ toLabel() }}</span>
      </label>
    </div>
    @if (message()) {
      <span class="field-error" [id]="id" aria-live="polite">{{ message() }}</span>
    }
  `,
  styles: `
    ${MESSAGE_STYLES}

    .pair {
      display: grid;
      grid-template-columns: repeat(2, minmax(136px, 1fr));
      gap: var(--s-2);
    }

    @media (max-width: 420px) {
      .pair {
        grid-template-columns: 1fr;
      }
    }
  `,
})
export class HxDateRange {
  /** Data civil `AAAA-MM-DD` ou `''`. */
  readonly from = model('');
  readonly to = model('');
  readonly label = input('Período');
  readonly fromLabel = input('De');
  readonly toLabel = input('Até');
  readonly min = input<string | null>(null);
  readonly max = input<string | null>(null);
  readonly disabled = input(false);
  /** Erro externo (API); tem precedência sobre a validação de ordem. */
  readonly error = input<string | null | undefined>(null);

  protected readonly id = nextId('range');

  /** `true` quando a ordem ou o formato das datas é inválido. Leia por referência de template. */
  readonly invalid = computed(() => dateRangeError(this.from(), this.to()) !== null);
  protected readonly message = computed(() => this.error() || dateRangeError(this.from(), this.to()));

  protected read(event: Event): string {
    return (event.target as HTMLInputElement).value;
  }
}

@Component({
  selector: 'hx-money-input',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <label class="field money-field" [class.invalid]="!!message()">
      <input
        type="text"
        inputmode="decimal"
        autocomplete="off"
        [id]="id"
        [value]="text()"
        [attr.name]="name()"
        [disabled]="disabled()"
        [required]="required()"
        [attr.aria-invalid]="message() ? 'true' : null"
        [attr.aria-describedby]="message() || hint() ? id + '-msg' : null"
        placeholder=" "
        (input)="onInput($event)"
        (blur)="onBlur()"
      />
      <span>{{ label() }}{{ required() ? ' *' : '' }}</span>
      <b class="mono" aria-hidden="true">{{ currency() }}</b>
    </label>
    @if (message()) {
      <span class="field-error" [id]="id + '-msg'" aria-live="polite">{{ message() }}</span>
    } @else if (hint()) {
      <span class="field-hint" [id]="id + '-msg'">{{ hint() }}</span>
    }
  `,
  styles: `
    ${MESSAGE_STYLES}

    input {
      padding-right: 58px;
      font-family: 'IBM Plex Mono', ui-monospace, monospace;
      font-variant-numeric: tabular-nums;
    }

    b {
      position: absolute;
      right: 16px;
      top: 19px;
      font-size: 10.5px;
      font-weight: 400;
      letter-spacing: 0.08em;
      color: var(--fg-label);
      pointer-events: none;
    }
  `,
})
export class HxMoneyInput {
  readonly label = input.required<string>();
  /**
   * String decimal canônica com ponto e 6 casas (`"1234.560000"`), ou `null` quando o campo está
   * vazio **ou inválido** (consulte `invalid()` para distinguir). Nunca passa por `number`.
   */
  readonly value = model<string | null>(null);
  readonly currency = input('BRL');
  /** Os valores do núcleo são magnitudes ≥ 0; ligue só onde o sinal faz sentido (saldo). */
  readonly allowNegative = input(false);
  readonly error = input<string | null | undefined>(null);
  readonly hint = input<string | null>(null);
  readonly disabled = input(false);
  readonly required = input(false);
  readonly name = input<string | null>(null);

  protected readonly id = nextId('money');
  protected readonly text = signal('');
  private readonly problem = signal<string | null>(null);
  private emitted: string | null = null;

  /** `true` quando o texto digitado não é um valor aceito. */
  readonly invalid = computed(() => this.problem() !== null);
  protected readonly message = computed(() => this.error() || this.problem());

  constructor() {
    effect(() => {
      const incoming = this.value();
      if (incoming !== this.emitted) {
        this.emitted = incoming;
        untracked(() => {
          this.text.set(toMoneyInput(incoming));
          this.problem.set(null);
        });
      }
    });
  }

  protected onInput(event: Event): void {
    const raw = (event.target as HTMLInputElement).value;
    this.text.set(raw);
    const parsed = parseMoneyInput(raw);
    if (parsed === undefined) {
      this.commit(null, 'Valor inválido. Use o formato 1.234,56.');
    } else if (parsed !== null && !this.allowNegative() && isNegativeDecimal(parsed)) {
      this.commit(null, 'O valor não pode ser negativo.');
    } else {
      this.commit(parsed, null);
    }
  }

  protected onBlur(): void {
    if (this.problem() === null && this.emitted !== null) {
      this.text.set(toMoneyInput(this.emitted));
    }
  }

  private commit(value: string | null, problem: string | null): void {
    this.problem.set(problem);
    this.emitted = value;
    this.value.set(value);
  }
}

@Component({
  selector: 'hx-tax-id-input',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <label class="field" [class.invalid]="!!message()">
      <input
        type="text"
        autocomplete="off"
        autocapitalize="characters"
        spellcheck="false"
        class="mono-input"
        [id]="id"
        [value]="masked()"
        [attr.name]="name()"
        [attr.inputmode]="kind() === 'cpf' ? 'numeric' : 'text'"
        [attr.maxlength]="kind() === 'cpf' ? 14 : 18"
        [disabled]="disabled()"
        [required]="required()"
        [attr.aria-invalid]="message() ? 'true' : null"
        [attr.aria-describedby]="message() || hint() ? id + '-msg' : null"
        placeholder=" "
        (input)="onInput($event)"
        (blur)="touched.set(true)"
      />
      <span>{{ label() }}{{ required() ? ' *' : '' }}</span>
    </label>
    @if (message()) {
      <span class="field-error" [id]="id + '-msg'" aria-live="polite">{{ message() }}</span>
    } @else if (hint()) {
      <span class="field-hint" [id]="id + '-msg'">{{ hint() }}</span>
    }
  `,
  styles: `
    ${MESSAGE_STYLES}

    .mono-input {
      font-family: 'IBM Plex Mono', ui-monospace, monospace;
      font-variant-numeric: tabular-nums;
    }
  `,
})
export class HxTaxIdInput {
  readonly label = input('CNPJ ou CPF');
  /** Valor **sem máscara**, em maiúsculas (`"12ABC34501DE35"`), como a API espera. */
  readonly value = model('');
  /** `any` aceita CPF (11 dígitos) ou CNPJ (14 posições, inclusive alfanumérico). */
  readonly kind = input<TaxIdKind | 'any'>('any');
  readonly error = input<string | null | undefined>(null);
  readonly hint = input<string | null>(null);
  readonly disabled = input(false);
  readonly required = input(false);
  readonly name = input<string | null>(null);

  protected readonly id = nextId('taxid');
  protected readonly touched = signal(false);

  private readonly fixedKind = computed<TaxIdKind | undefined>(() => {
    const kind = this.kind();
    return kind === 'any' ? undefined : kind;
  });

  protected readonly masked = computed(() => maskTaxId(this.value(), this.fixedKind()));

  private readonly problem = computed<string | null>(() => {
    const clean = this.value();
    if (clean === '') {
      return null;
    }
    const kind = this.kind();
    const isCpfShape = /^\d{11}$/.test(clean);
    if (clean.length === 14 && kind !== 'cpf') {
      return isValidCnpj(clean) ? null : 'CNPJ inválido: dígito verificador não confere.';
    }
    if (isCpfShape && kind !== 'cnpj') {
      return isValidCpf(clean) ? null : 'CPF inválido: dígito verificador não confere.';
    }
    return kind === 'cpf'
      ? 'CPF incompleto: são 11 dígitos.'
      : kind === 'cnpj'
        ? 'CNPJ incompleto: são 14 posições.'
        : 'Documento incompleto: CPF tem 11 dígitos e CNPJ, 14 posições.';
  });

  /** `true` quando há valor e ele não é um documento válido. Vazio não é inválido (use `required`). */
  readonly invalid = computed(() => this.problem() !== null);

  protected readonly message = computed(() => {
    if (this.error()) {
      return this.error();
    }
    const problem = this.problem();
    if (problem === null) {
      return null;
    }
    const complete = this.value().length === 14 || (this.kind() === 'cpf' && this.value().length === 11);
    return this.touched() || complete ? problem : null;
  });

  protected onInput(event: Event): void {
    const target = event.target as HTMLInputElement;
    const kind = this.fixedKind();
    const clean = cleanTaxId(maskTaxId(target.value, kind));
    this.value.set(clean);
    const masked = maskTaxId(clean, kind);
    if (target.value !== masked) {
      target.value = masked;
    }
  }
}

@Component({
  selector: 'hx-search',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <input
      type="search"
      [value]="text()"
      [placeholder]="placeholder()"
      [disabled]="disabled()"
      [attr.aria-label]="label()"
      (input)="onInput($event)"
      (keydown.enter)="flush()"
      (keydown.escape)="clear()"
    />
    @if (text() !== '') {
      <button type="button" class="circular" (click)="clear()" [disabled]="disabled()" aria-label="Limpar busca">×</button>
    }
  `,
  styles: `
    :host {
      position: relative;
      display: inline-flex;
      align-items: center;
      width: min(320px, 100%);
    }

    input {
      width: 100%;
      padding: 9px 40px 9px 14px;
      font-family: inherit;
      font-size: 13px;
      color: var(--fg);
      background: transparent;
      border: 1px solid var(--line);
      border-radius: var(--r-pill);
      transition: border-color var(--d-color) var(--ease);
    }

    input::-webkit-search-cancel-button {
      display: none;
    }

    input:focus {
      outline: none;
      border-color: var(--fg);
    }

    input:disabled {
      opacity: 0.4;
      cursor: not-allowed;
    }

    button {
      position: absolute;
      right: 5px;
      width: 26px;
      height: 26px;
      border-color: transparent;
    }
  `,
})
export class HxSearch {
  /** Termo já com debounce aplicado: só muda depois de `debounce` ms sem digitação, ou no Enter. */
  readonly value = model('');
  readonly placeholder = input('Buscar');
  readonly label = input('Buscar');
  readonly debounce = input(300);
  readonly disabled = input(false);

  protected readonly text = signal('');
  private timer: ReturnType<typeof setTimeout> | null = null;
  private emitted = '';

  constructor() {
    effect(() => {
      const incoming = this.value();
      if (incoming !== this.emitted) {
        this.emitted = incoming;
        untracked(() => this.text.set(incoming));
      }
    });
  }

  protected onInput(event: Event): void {
    this.text.set((event.target as HTMLInputElement).value);
    this.cancel();
    this.timer = setTimeout(() => this.flush(), this.debounce());
  }

  protected flush(): void {
    this.cancel();
    const term = this.text().trim();
    if (term !== this.emitted) {
      this.emitted = term;
      this.value.set(term);
    }
  }

  protected clear(): void {
    this.text.set('');
    this.flush();
  }

  private cancel(): void {
    if (this.timer !== null) {
      clearTimeout(this.timer);
      this.timer = null;
    }
  }
}

@Component({
  selector: 'hx-segmented',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @for (option of options(); track option.value; let i = $index) {
      <button
        type="button"
        role="radio"
        [class.on]="option.value === value()"
        [attr.aria-checked]="option.value === value()"
        [attr.tabindex]="isTabStop(option, i) ? 0 : -1"
        [disabled]="disabled() || (option.disabled ?? false)"
        (click)="value.set(option.value)"
        (keydown)="onKey($event, i)"
      >
        {{ option.label }}
      </button>
    }
  `,
  host: { role: 'radiogroup', '[attr.aria-label]': 'label()', '[class.disabled]': 'disabled()' },
  styles: `
    :host {
      display: inline-flex;
      gap: 2px;
      padding: 3px;
      border: 1px solid var(--line);
      border-radius: var(--r-pill);
      max-width: 100%;
      overflow-x: auto;
    }

    button {
      padding: 6px 14px;
      font-size: 12.5px;
      font-weight: 500;
      color: var(--fg-body);
      white-space: nowrap;
    }

    button.on {
      background: color-mix(in srgb, var(--fg) 10%, transparent);
      color: var(--fg);
    }

    @media (hover: hover) {
      button:hover:not(:disabled) {
        color: var(--fg);
      }
    }
  `,
})
export class HxSegmented {
  readonly options = input.required<readonly HxOption[]>();
  readonly value = model('');
  readonly label = input<string | null>(null);
  readonly disabled = input(false);

  protected isTabStop(option: HxOption, index: number): boolean {
    const current = this.options().some((o) => o.value === this.value());
    return current ? option.value === this.value() : index === 0;
  }

  protected onKey(event: KeyboardEvent, index: number): void {
    const step = event.key === 'ArrowRight' || event.key === 'ArrowDown' ? 1 : event.key === 'ArrowLeft' || event.key === 'ArrowUp' ? -1 : 0;
    if (step === 0) {
      return;
    }
    event.preventDefault();
    const options = this.options();
    for (let hop = 1; hop <= options.length; hop++) {
      const next = (index + step * hop + options.length * hop) % options.length;
      if (!options[next].disabled) {
        this.value.set(options[next].value);
        const buttons = (event.currentTarget as HTMLElement).parentElement?.querySelectorAll('button');
        (buttons?.[next] as HTMLElement | undefined)?.focus();
        return;
      }
    }
  }
}

@Component({
  selector: 'hx-checkbox',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <label class="check" [class.off]="disabled()">
      <input
        type="checkbox"
        [checked]="checked()"
        [indeterminate]="indeterminate()"
        [disabled]="disabled()"
        [attr.name]="name()"
        [attr.aria-label]="ariaLabel()"
        (change)="checked.set(read($event))"
      />
      <span><ng-content />{{ label() }}</span>
    </label>
  `,
  styles: `
    :host {
      display: inline-flex;
    }

    .off {
      cursor: not-allowed;
    }

    input:indeterminate {
      background: var(--fg);
      border-color: var(--fg);
    }

    input:indeterminate::after {
      content: '';
      width: 8px;
      height: 1px;
      background: var(--bg);
    }
  `,
})
export class HxCheckbox {
  readonly checked = model(false);
  readonly label = input('');
  readonly indeterminate = input(false);
  readonly disabled = input(false);
  readonly name = input<string | null>(null);
  /** Para caixa sem texto visível (ex.: seleção de linha). */
  readonly ariaLabel = input<string | null>(null);

  protected read(event: Event): boolean {
    return (event.target as HTMLInputElement).checked;
  }
}

@Component({
  selector: 'hx-toggle',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <label class="toggle" [class.off]="disabled()">
      <input
        type="checkbox"
        role="switch"
        [checked]="checked()"
        [disabled]="disabled()"
        [attr.name]="name()"
        [attr.aria-label]="ariaLabel()"
        (change)="checked.set(read($event))"
      />
      <span><ng-content />{{ label() }}</span>
    </label>
  `,
  styles: `
    :host {
      display: inline-flex;
    }

    .off {
      cursor: not-allowed;
    }
  `,
})
export class HxToggle {
  readonly checked = model(false);
  readonly label = input('');
  readonly disabled = input(false);
  readonly name = input<string | null>(null);
  readonly ariaLabel = input<string | null>(null);

  protected read(event: Event): boolean {
    return (event.target as HTMLInputElement).checked;
  }
}
