import { Component, computed, inject, input, output, signal } from '@angular/core';

import { ApiProblem, ApiService, problemOf } from '../../core/api';
import { HxField, HxModal, HxMoneyInput, HxSelect, ToastService } from '../../ui';
import { Extraction, KIND_OPTIONS, UNIT_OPTIONS, manualBody, manualErrors, valueFieldOf } from './documents.models';

/** Mensagens dos códigos de campo próprios desta rota; os demais vêm de `problemOf`. */
const LOCAL_CODES: Readonly<Record<string, string>> = {
  excerpt_not_found: 'O trecho não foi encontrado no texto desta página. Copie o trecho exatamente como está no documento.',
  too_precise: 'Casas decimais demais.',
};

/**
 * Registro manual de uma extração (`POST /documents/{id}/extractions`). A extração nasce como
 * sugestão: só vira fato depois de validada por quem tem `contracts.validate`.
 */
@Component({
  selector: 'app-extraction-form',
  imports: [HxModal, HxField, HxSelect, HxMoneyInput],
  template: `
    <hx-modal title="Registrar extração manual" (closed)="closed.emit()">
      <form class="stack" (submit)="save($event)" novalidate>
        <p class="micro">
          Versão {{ version() }} do documento.
          @if (textReady()) {
            O trecho precisa existir no texto da página indicada: é ele que fica como referência.
          } @else {
            O texto desta versão não foi lido, então o trecho fica registrado como transcrição, sem posição na página.
          }
        </p>
        <div class="form-grid">
          <hx-field label="Página" type="number" [(value)]="pageNumber" min="1" inputmode="numeric"
                    [required]="textReady()" [error]="shown('page_number')" />
          <hx-select label="Tipo de informação" [options]="kinds" [(value)]="kind" [required]="true"
                     placeholder="Escolha" [error]="shown('kind')" />
        </div>
        <hx-field label="Trecho do documento" [(value)]="excerpt" [multiline]="true" [rows]="3" [required]="true"
                  [maxlength]="2000" [error]="shown('excerpt')" hint="Copie a frase como está no documento." />
        <hx-field label="Termo do valor dentro do trecho" [(value)]="matchedText" [maxlength]="300"
                  hint="Opcional. Por exemplo: 2,49% — é o que fica destacado na página." />
        <div class="form-grid">
          <hx-select label="Unidade" [options]="units" [(value)]="unit" [required]="true" placeholder="Escolha"
                     [error]="shown('unit')" />
          @switch (valueField()) {
            @case ('amount') {
              <hx-money-input label="Valor" [(value)]="amount" [currency]="currency() || 'BRL'" [required]="true"
                              [error]="shown('value_amount')" />
              <hx-field label="Moeda" [(value)]="currency" [maxlength]="3" [required]="true" [error]="shown('value_currency')" />
            }
            @case ('rate') {
              <hx-field label="Percentual" [(value)]="rate" inputmode="decimal" [required]="true"
                        [error]="shown('value_rate')" hint="Como está no documento: 2,49 para 2,49%." />
            }
            @case ('quantity') {
              <hx-field label="Quantidade" type="number" [(value)]="quantity" min="0" inputmode="numeric" [required]="true"
                        [error]="shown('value_quantity')" />
            }
            @case ('date') {
              <hx-field label="Data" type="date" [(value)]="date" [required]="true" [error]="shown('value_date')" />
            }
          }
        </div>

        @if (problem(); as p) {
          @if (!hasFieldErrors()) {
            <p class="alert" role="alert">{{ p.detail }}</p>
          }
        }

        <div class="cluster">
          <button type="button" class="ghost" (click)="closed.emit()">Cancelar</button>
          <button type="submit" class="primary" [disabled]="saving()">{{ saving() ? 'Registrando…' : 'Registrar sugestão' }}</button>
        </div>
      </form>
    </hx-modal>
  `,
})
export class ExtractionForm {
  private readonly api = inject(ApiService);
  private readonly toast = inject(ToastService);

  readonly documentId = input.required<string>();
  readonly version = input.required<number>();
  /** O texto da versão foi lido: a API exige a página e confere o trecho contra ela. */
  readonly textReady = input(false);
  readonly presetPage = input<number | null>(null);

  readonly closed = output<void>();
  readonly saved = output<Extraction>();

  protected readonly kinds = KIND_OPTIONS;
  protected readonly units = UNIT_OPTIONS;

  protected readonly pageNumber = signal('');
  protected readonly excerpt = signal('');
  protected readonly matchedText = signal('');
  protected readonly kind = signal('');
  protected readonly unit = signal('');
  protected readonly amount = signal<string | null>(null);
  protected readonly currency = signal('BRL');
  protected readonly rate = signal('');
  protected readonly quantity = signal('');
  protected readonly date = signal('');

  protected readonly saving = signal(false);
  protected readonly submitted = signal(false);
  protected readonly problem = signal<ApiProblem | null>(null);
  private readonly rawCodes = signal<Readonly<Record<string, string>>>({});

  protected readonly valueField = computed(() => valueFieldOf(this.unit()));

  private readonly draft = computed(() => ({
    version: this.version(),
    textReady: this.textReady(),
    pageNumber: this.pageNumber(),
    excerpt: this.excerpt(),
    matchedText: this.matchedText(),
    kind: this.kind(),
    unit: this.unit(),
    amount: this.amount(),
    currency: this.currency(),
    rate: this.rate(),
    quantity: this.quantity(),
    date: this.date(),
  }));

  private readonly localErrors = computed(() => manualErrors(this.draft()));
  protected readonly hasFieldErrors = computed(() => Object.keys(this.problem()?.fields ?? {}).length > 0);

  constructor() {
    queueMicrotask(() => {
      const page = this.presetPage();
      if (page !== null) {
        this.pageNumber.set(String(page));
      }
    });
  }

  /** Erro de API tem precedência; o local só aparece depois da primeira tentativa de envio. */
  protected shown(field: string): string | null {
    const code = this.rawCodes()[field];
    const api = code && LOCAL_CODES[code] ? LOCAL_CODES[code] : (this.problem()?.fields[field] ?? null);
    return api ?? (this.submitted() ? (this.localErrors()[field] ?? null) : null);
  }

  protected save(event: Event): void {
    event.preventDefault();
    this.submitted.set(true);
    this.problem.set(null);
    this.rawCodes.set({});
    if (Object.keys(this.localErrors()).length > 0 || this.saving()) {
      return;
    }
    this.saving.set(true);
    this.api.post<Extraction>(`/documents/${this.documentId()}/extractions`, manualBody(this.draft())).subscribe({
      next: (extraction) => {
        this.saving.set(false);
        this.toast.push('Extração registrada como sugestão. Falta a validação.', 'ok');
        this.saved.emit(extraction);
      },
      error: (error: unknown) => {
        this.saving.set(false);
        this.problem.set(problemOf(error));
        this.rawCodes.set(fieldCodes(error));
      },
    });
  }
}

/** Código cru por campo de um 422, para as mensagens próprias desta rota. */
export function fieldCodes(error: unknown): Record<string, string> {
  const errors = (error as { error?: { errors?: unknown } } | null)?.error?.errors;
  const out: Record<string, string> = {};
  if (Array.isArray(errors)) {
    for (const item of errors as { field?: unknown; code?: unknown }[]) {
      if (typeof item?.field === 'string' && typeof item.code === 'string' && !(item.field in out)) {
        out[item.field] = item.code;
      }
    }
  }
  return out;
}
