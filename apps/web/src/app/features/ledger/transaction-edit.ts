import { ChangeDetectionStrategy, Component, computed, effect, inject, input, output, signal, untracked } from '@angular/core';

import { ApiProblem, ApiService, problemOf } from '../../core/api';
import { HxField, HxModal, HxSelect, HxTaxIdInput, ToastService } from '../../ui';
import { accountOptions, filterOptionsResource } from './filter-options';
import { KIND_LABELS, STATUS_LABELS, Transaction, optionsOf } from './ledger.models';
import {
  ClassificationForm,
  FormErrors,
  buildPatchBody,
  classificationOf,
  ledgerFieldErrors,
  validateClassification,
} from './manual-transaction';

/** Edição de classificação (`PATCH /transactions/:id`). Só o que mudou é enviado, sempre com motivo. */
@Component({
  selector: 'app-transaction-edit',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxModal, HxField, HxSelect, HxTaxIdInput],
  template: `
    <hx-modal title="Editar classificação" (closed)="closed.emit()">
      <form class="stack" (submit)="save($event)" novalidate>
        <p class="alert cold">
          Valores, moeda, sentido, datas de ocorrência e liquidação e a origem são <strong>imutáveis</strong>.
          Correção de valor se faz por lançamento de ajuste, nunca editando o registro. A situação de conciliação
          é alterada pela conciliação.
        </p>

        <div class="form-grid">
          <hx-select label="Tipo" [options]="kinds" [allowEmpty]="false" [value]="form().kind" (valueChange)="put('kind', $event)" [error]="shown('kind')" />
          <hx-select label="Situação" [options]="statuses" [allowEmpty]="false" [value]="form().status" (valueChange)="put('status', $event)" [error]="shown('status')" />
          <hx-field label="Competência" type="date" [required]="true" [value]="form().competence_date"
                    (valueChange)="put('competence_date', $event)" [error]="shown('competence_date')" />
          <hx-select label="Conta financeira" [options]="accounts()" placeholder="Sem conta vinculada" [loading]="options.loading()"
                     [value]="form().financial_account_id" (valueChange)="put('financial_account_id', $event)" [error]="shown('financial_account_id')" />
          <hx-field label="Contraparte" [maxlength]="500" [value]="form().counterparty_name"
                    (valueChange)="put('counterparty_name', $event)" [error]="shown('counterparty_name')" />
          <hx-tax-id-input #doc label="CNPJ ou CPF da contraparte" [value]="form().counterparty_tax_id"
                           (valueChange)="put('counterparty_tax_id', $event)" [error]="shown('counterparty_tax_id')" />
          <hx-field label="Parcela nº" type="number" min="1" step="1" [value]="form().installment_number"
                    (valueChange)="put('installment_number', $event)" [error]="shown('installment_number')" />
          <hx-field label="Total de parcelas" type="number" min="1" step="1" [value]="form().installment_total"
                    (valueChange)="put('installment_total', $event)" [error]="shown('installment_total')" />
          <hx-field label="Referência externa" [maxlength]="500" [value]="form().external_reference"
                    (valueChange)="put('external_reference', $event)" [error]="shown('external_reference')" />
        </div>
        <hx-field label="Descrição" [maxlength]="500" [value]="form().description" (valueChange)="put('description', $event)" [error]="shown('description')" />
        <hx-field label="Motivo da alteração" [multiline]="true" [rows]="3" [required]="true" [maxlength]="1000"
                  hint="Fica gravado na trilha, junto com o antes e o depois."
                  [value]="form().reason" (valueChange)="put('reason', $event)" [error]="shown('reason')" />

        @if (problem(); as p) {
          <p class="alert" role="alert">{{ p.detail }}</p>
        }

        <div class="cluster">
          <button type="button" class="ghost" (click)="closed.emit()">Cancelar</button>
          <button type="submit" class="primary" [disabled]="saving() || doc.invalid()">{{ saving() ? 'Salvando…' : 'Salvar alteração' }}</button>
        </div>
      </form>
    </hx-modal>
  `,
})
export class TransactionEdit {
  private readonly api = inject(ApiService);
  private readonly toast = inject(ToastService);

  readonly transaction = input.required<Transaction>();
  readonly closed = output<void>();
  readonly saved = output<Transaction>();

  protected readonly options = filterOptionsResource(this.api);
  protected readonly form = signal<ClassificationForm>({
    kind: '', status: '', competence_date: '', description: '', counterparty_name: '', counterparty_tax_id: '',
    external_reference: '', installment_number: '', installment_total: '', financial_account_id: '', reason: '',
  });
  protected readonly saving = signal(false);
  protected readonly submitted = signal(false);
  protected readonly problem = signal<ApiProblem | null>(null);
  private readonly apiErrors = signal<FormErrors>({});

  protected readonly kinds = optionsOf(KIND_LABELS);
  protected readonly statuses = optionsOf(STATUS_LABELS);
  protected readonly accounts = computed(() =>
    accountOptions(this.options.value(), '', this.transaction().company_id, this.form().financial_account_id),
  );
  protected readonly localErrors = computed(() => validateClassification(this.form(), this.transaction()));

  constructor() {
    effect(() => {
      const transaction = this.transaction();
      untracked(() => this.form.set(classificationOf(transaction)));
    });
  }

  protected put<K extends keyof ClassificationForm>(key: K, value: string): void {
    this.form.update((current) => ({ ...current, [key]: value }));
  }

  protected shown(field: string): string | null {
    return this.apiErrors()[field] ?? (this.submitted() ? (this.localErrors()[field] ?? null) : null);
  }

  protected save(event: Event): void {
    event.preventDefault();
    this.submitted.set(true);
    if (this.saving() || Object.keys(this.localErrors()).length > 0) {
      return;
    }
    this.saving.set(true);
    this.problem.set(null);
    this.apiErrors.set({});
    const original = this.transaction();
    this.api.patch<Transaction>(`/transactions/${original.id}`, buildPatchBody(this.form(), original)).subscribe({
      next: (transaction) => {
        this.saving.set(false);
        this.toast.push('Classificação alterada.', 'ok');
        this.saved.emit(transaction);
      },
      error: (error: unknown) => {
        this.saving.set(false);
        const problem = problemOf(error);
        this.problem.set(problem);
        this.apiErrors.set(ledgerFieldErrors(error, problem.detail, problem.fields));
      },
    });
  }
}
