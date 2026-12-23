import { ChangeDetectionStrategy, Component, computed, inject, output, signal } from '@angular/core';

import { ApiProblem, ApiService, newIdempotencyKey, problemOf } from '../../core/api';
import {
  HxField,
  HxModal,
  HxMoney,
  HxMoneyInput,
  HxOption,
  HxSegmented,
  HxSelect,
  HxTaxIdInput,
  ToastService,
} from '../../ui';
import { accountOptions, companyOptions, filterOptionsResource } from './filter-options';
import { KIND_LABELS, STATUS_LABELS, Transaction, optionsOf } from './ledger.models';
import {
  FormErrors,
  ManualTransactionForm,
  buildManualBody,
  checkIdentity,
  emptyManualForm,
  idempotencySession,
  ledgerFieldErrors,
  validateManual,
} from './manual-transaction';

/**
 * Lançamento manual de transação (`POST /transactions`, permissão `transactions.write`).
 * Valores opcionais deixados em branco seguem como desconhecidos — nunca como zero.
 */
@Component({
  selector: 'app-transaction-form',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxModal, HxField, HxSelect, HxSegmented, HxMoneyInput, HxMoney, HxTaxIdInput],
  template: `
    <hx-modal title="Lançamento manual" (closed)="closed.emit()">
      <form class="stack" (submit)="save($event)" novalidate>
        <p class="micro">
          Use para registrar o que não veio por arquivo nem por integração. O lançamento fica marcado como manual,
          com a sua justificativa, e entra na trilha de auditoria.
        </p>

        <div class="form-grid">
          <hx-select label="Empresa" [options]="companies()" [loading]="options.loading()" [required]="true"
                     emptyHint="Nenhuma empresa cadastrada no seu escopo."
                     [value]="form().company_id" (valueChange)="pickCompany($event)" [error]="shown('company_id')" />
          <hx-select label="Conta financeira" [options]="accounts()" placeholder="Sem conta vinculada"
                     emptyHint="Nenhuma conta desta empresa."
                     [value]="form().financial_account_id" (valueChange)="pickAccount($event)" [error]="shown('financial_account_id')" />
        </div>

        <div>
          <hx-segmented label="Sentido" [options]="directions" [value]="form().direction" (valueChange)="put('direction', $event)" />
          @if (shown('direction'); as message) {
            <span class="field-error" role="alert">{{ message }}</span>
          }
        </div>

        <div class="form-grid">
          <hx-select label="Tipo" [options]="kinds" [allowEmpty]="false" [value]="form().kind" (valueChange)="put('kind', $event)" [error]="shown('kind')" />
          <hx-select label="Situação" [options]="statuses" [allowEmpty]="false" [value]="form().status" (valueChange)="put('status', $event)" [error]="shown('status')" />
        </div>

        <p class="eyebrow">Valores</p>
        <div class="form-grid">
          <hx-field label="Moeda" [value]="form().currency" (valueChange)="put('currency', $event.toUpperCase())"
                    [required]="true" [maxlength]="3" [error]="shown('currency')" />
          <hx-money-input #gross label="Valor bruto" [required]="true" [currency]="form().currency"
                          [value]="form().gross_amount" (valueChange)="put('gross_amount', $event)" [error]="shown('gross_amount')" />
          <hx-money-input #net label="Valor líquido" [currency]="form().currency" hint="Em branco = desconhecido"
                          [value]="form().net_amount" (valueChange)="put('net_amount', $event)" [error]="shown('net_amount')" />
          <hx-money-input #fee label="Taxa" [currency]="form().currency" hint="Em branco = desconhecida"
                          [value]="form().fee_amount" (valueChange)="put('fee_amount', $event)" [error]="shown('fee_amount')" />
          <hx-money-input #tax label="Imposto" [currency]="form().currency" hint="Em branco = desconhecido"
                          [value]="form().tax_amount" (valueChange)="put('tax_amount', $event)" [error]="shown('tax_amount')" />
          <hx-money-input #discount label="Desconto" [currency]="form().currency" hint="Em branco = desconhecido"
                          [value]="form().discount_amount" (valueChange)="put('discount_amount', $event)" [error]="shown('discount_amount')" />
        </div>
        <p class="micro">
          Campo em branco é gravado como <strong>desconhecido</strong>, não como zero. Digite 0,00 só quando o valor for
          de fato zero. Valores são sempre positivos: o sentido diz se é entrada ou saída.
          @if (identity().expectedNet !== null) {
            Com os valores informados, o líquido esperado é
            <hx-money [value]="identity().expectedNet" [currency]="form().currency" />.
          } @else {
            A conferência líquido = bruto − taxa − imposto − desconto só é feita quando os quatro valores são informados.
          }
        </p>

        <p class="eyebrow">Datas (horário de Brasília)</p>
        <div class="form-grid">
          <hx-field label="Ocorrência" type="datetime-local" [required]="true"
                    [value]="form().occurred_at" (valueChange)="put('occurred_at', $event)" [error]="shown('occurred_at')" />
          <hx-field label="Liquidação" type="datetime-local" hint="Em branco se ainda não liquidou"
                    [value]="form().settled_at" (valueChange)="put('settled_at', $event)" [error]="shown('settled_at')" />
          <hx-field label="Competência" type="date" hint="Em branco usa a data da ocorrência"
                    [value]="form().competence_date" (valueChange)="put('competence_date', $event)" [error]="shown('competence_date')" />
        </div>

        <p class="eyebrow">Identificação</p>
        <div class="form-grid">
          <hx-field label="Contraparte" [maxlength]="500" [value]="form().counterparty_name"
                    (valueChange)="put('counterparty_name', $event)" [error]="shown('counterparty_name')" />
          <hx-tax-id-input #doc label="CNPJ ou CPF da contraparte" [value]="form().counterparty_tax_id"
                           (valueChange)="put('counterparty_tax_id', $event)" [error]="shown('counterparty_tax_id')" />
          <hx-field label="Parcela nº" type="number" min="1" step="1" inputmode="numeric" [value]="form().installment_number"
                    (valueChange)="put('installment_number', $event)" [error]="shown('installment_number')" />
          <hx-field label="Total de parcelas" type="number" min="1" step="1" inputmode="numeric" [value]="form().installment_total"
                    (valueChange)="put('installment_total', $event)" [error]="shown('installment_total')" />
          <hx-field label="Referência externa" [maxlength]="500" hint="Nota, pedido, NSU…" [value]="form().external_reference"
                    (valueChange)="put('external_reference', $event)" [error]="shown('external_reference')" />
        </div>
        <hx-field label="Descrição" [maxlength]="500" [value]="form().description"
                  (valueChange)="put('description', $event)" [error]="shown('description')" />
        <hx-field label="Justificativa" [multiline]="true" [rows]="3" [required]="true" [maxlength]="1000"
                  hint="Por que este lançamento é manual. Fica gravada no registro e na trilha."
                  [value]="form().justification" (valueChange)="put('justification', $event)" [error]="shown('justification')" />

        @if (problem(); as p) {
          <div class="alert" role="alert">
            <p>{{ p.detail }}</p>
            @if (p.status === 409) {
              <p class="micro">
                Um envio anterior deste formulário já foi registrado com outro conteúdo. Confira a lista de transações
                antes de lançar de novo; para um novo lançamento, feche e abra o formulário.
              </p>
            } @else if (p.status === 0 || p.status >= 500) {
              <p class="micro">Pode reenviar com segurança: a mesma chave de idempotência impede lançamento em dobro.</p>
            }
          </div>
        }

        <div class="cluster">
          <button type="button" class="ghost" (click)="closed.emit()">Cancelar</button>
          <button type="submit" class="primary"
                  [disabled]="saving() || gross.invalid() || net.invalid() || fee.invalid() || tax.invalid() || discount.invalid() || doc.invalid()">
            {{ saving() ? 'Lançando…' : 'Lançar transação' }}
          </button>
        </div>
      </form>
    </hx-modal>
  `,
  styles: `
    .alert p + p {
      margin-top: var(--s-2);
    }
  `,
})
export class TransactionForm {
  private readonly api = inject(ApiService);
  private readonly toast = inject(ToastService);

  readonly closed = output<void>();
  readonly saved = output<Transaction>();

  protected readonly options = filterOptionsResource(this.api);
  protected readonly form = signal<ManualTransactionForm>(emptyManualForm());
  protected readonly saving = signal(false);
  protected readonly submitted = signal(false);
  protected readonly problem = signal<ApiProblem | null>(null);
  private readonly apiErrors = signal<FormErrors>({});
  // Uma chave por abertura do formulário, reutilizada em todo reenvio.
  private readonly idempotency = idempotencySession(newIdempotencyKey);

  protected readonly directions: readonly HxOption[] = [
    { value: 'inflow', label: 'Entrada' },
    { value: 'outflow', label: 'Saída' },
  ];
  protected readonly kinds = optionsOf(KIND_LABELS);
  protected readonly statuses = optionsOf(STATUS_LABELS);

  protected readonly companies = computed(() => companyOptions(this.options.value(), ''));
  protected readonly accounts = computed(() =>
    this.form().company_id === '' ? [] : accountOptions(this.options.value(), '', this.form().company_id),
  );
  protected readonly localErrors = computed(() => validateManual(this.form()));
  protected readonly identity = computed(() => checkIdentity(this.form()));

  protected put<K extends keyof ManualTransactionForm>(key: K, value: ManualTransactionForm[K]): void {
    this.form.update((current) => ({ ...current, [key]: value }));
    if (key in this.apiErrors()) {
      this.apiErrors.update((errors) => {
        const next = { ...errors };
        delete next[key];
        return next;
      });
    }
  }

  protected pickCompany(companyId: string): void {
    this.form.update((current) => ({
      ...current,
      company_id: companyId,
      financial_account_id: '',
    }));
  }

  /** A moeda da conta escolhida vira a moeda do lançamento (pode ser alterada). */
  protected pickAccount(accountId: string): void {
    const account = this.options.value()?.accounts.find((a) => a.id === accountId);
    this.form.update((current) => ({
      ...current,
      financial_account_id: accountId,
      currency: account?.currency ?? current.currency,
    }));
  }

  /** Erro de API tem precedência; erro de tela só depois da primeira tentativa de envio. */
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
    this.api
      .post<Transaction>('/transactions', buildManualBody(this.form()), { idempotencyKey: this.idempotency.current() })
      .subscribe({
        next: (transaction) => {
          this.saving.set(false);
          this.idempotency.complete();
          this.toast.push('Transação lançada.', 'ok');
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
