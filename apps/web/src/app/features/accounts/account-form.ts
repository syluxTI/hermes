import { Component, computed, effect, inject, input, output, signal, untracked } from '@angular/core';

import { ApiProblem, ApiService, newIdempotencyKey, problemOf } from '../../core/api';
import { HxField, HxModal, HxMoneyInput, HxOption, HxSegmented, HxSelect, ToastService } from '../../ui';
import { FormState } from '../clients/shared';
import { companyLookup } from '../companies/company-lookup';
import {
  ACCOUNT_KIND_OPTIONS,
  ACCOUNT_STATUS_OPTIONS,
  Account,
  AccountDraft,
  NumberMode,
  OPENING_BALANCE_NOTE,
  accountCreateBody,
  accountDraftErrors,
  accountDraftOf,
  accountPatchBody,
} from './account.models';

export const HISTORY_LOCK_NOTE =
  'Os lançamentos já registrados carregam a empresa e a moeda originais da conta. ' +
  'Para outra empresa ou moeda, cadastre uma nova conta e encerre esta.';

/** Mensagem geral da falha de escrita em conta; `null` quando os campos já dizem tudo. */
export function accountFailureMessage(problem: ApiProblem): string | null {
  if (problem.status === 409) {
    return `${problem.detail} ${HISTORY_LOCK_NOTE}`;
  }
  return Object.keys(problem.fields).length > 0 ? 'Revise os campos destacados.' : problem.detail;
}

/**
 * Criação e edição de conta financeira. Com `account`, edita. Na criação, `companyId` fixa a
 * empresa (vindo do detalhe da empresa). O número da conta nunca é preenchido de volta.
 */
@Component({
  selector: 'app-account-form',
  imports: [HxModal, HxField, HxSelect, HxMoneyInput, HxSegmented],
  template: `
    <hx-modal [title]="account() ? 'Editar conta financeira' : 'Nova conta financeira'" (closed)="closed.emit()">
      <form class="stack" (submit)="save($event)" novalidate autocomplete="off">
        @if (companyId() && !account()) {
          <p class="micro">Empresa: {{ companyName() ?? 'definida pela tela de origem' }}</p>
        } @else {
          <hx-select
            label="Empresa"
            [options]="companies.options()"
            [loading]="companies.loading()"
            [(value)]="company"
            [required]="true"
            [allowEmpty]="!account()"
            placeholder="Escolha a empresa"
            [error]="err('company_id')"
            [hint]="companies.hint() ?? (account() ? 'Só empresas do mesmo cliente; a troca é recusada se a conta já tiver histórico.' : 'Titular da conta. O cliente é sempre o da empresa.')"
            emptyHint="Nenhuma empresa visível no seu escopo. Cadastre a empresa antes da conta."
          />
        }

        <div class="form-grid">
          <hx-select label="Tipo" [options]="kinds" [(value)]="kind" [required]="true" placeholder="Escolha o tipo" [error]="err('kind')" />
          <hx-select label="Situação" [options]="statuses" [(value)]="status" [allowEmpty]="false" [error]="err('status')" />
        </div>
        <hx-field label="Nome de exibição" [(value)]="displayName" [required]="true" [maxlength]="200" [error]="err('display_name')" />
        <div class="form-grid">
          <hx-field label="Instituição" [(value)]="institutionName" [required]="true" [maxlength]="200" [error]="err('institution_name')" />
          <hx-field label="Código da instituição" [(value)]="institutionCode" [maxlength]="20" [error]="err('institution_code')" />
          <hx-field label="Agência" [(value)]="branch" [maxlength]="20" [error]="err('branch')" />
        </div>

        <fieldset class="stack">
          <legend class="eyebrow">Número da conta</legend>
          @if (account(); as current) {
            <p class="micro">
              @if (current.account_number_masked) {
                Número atual: <span class="mono">{{ current.account_number_masked }}</span> (só os 4 últimos caracteres são exibidos).
              } @else {
                Nenhum número cadastrado.
              }
            </p>
            <hx-segmented label="O que fazer com o número" [options]="numberModes()" [(value)]="numberMode" />
          }
          @if (!account() || numberMode() === 'replace') {
            <hx-field
              [label]="account() ? 'Novo número da conta' : 'Número da conta'"
              [(value)]="accountNumber"
              [maxlength]="34"
              autocomplete="off"
              [error]="err('account_number')"
              hint="É cifrado ao salvar e nunca volta a ser exibido por inteiro, nem nesta tela."
            />
          } @else if (numberMode() === 'remove') {
            <p class="alert warn" role="note">Ao salvar, o número cadastrado será apagado desta conta.</p>
          }
        </fieldset>

        <fieldset class="stack">
          <legend class="eyebrow">Moeda e saldo inicial</legend>
          <p class="micro">{{ balanceNote }}</p>
          <div class="form-grid">
            <hx-field label="Moeda" [(value)]="currency" [required]="true" [maxlength]="3" [error]="err('currency')" hint="Código ISO 4217." />
            <hx-money-input #balance label="Saldo inicial" [(value)]="openingBalance" [currency]="currencyCode()"
                            [allowNegative]="true" [error]="err('opening_balance')" hint="Vazio é desconhecido, não zero." />
            <hx-field label="Data do saldo inicial" type="date" [(value)]="openingBalanceDate" [error]="err('opening_balance_date')" />
          </div>
        </fieldset>

        @if (message(); as text) {
          <p class="alert" role="alert">{{ text }}</p>
        }

        <div class="cluster">
          <button type="button" class="ghost" (click)="closed.emit()">Cancelar</button>
          <button type="submit" class="primary" [disabled]="form.saving() || balance.invalid()">
            {{ form.saving() ? 'Salvando…' : 'Salvar' }}
          </button>
        </div>
      </form>
    </hx-modal>
  `,
  styles: `
    fieldset {
      border: 0;
      padding: 0;
      margin: 0;
      min-width: 0;
    }
  `,
})
export class AccountForm {
  private readonly api = inject(ApiService);
  private readonly toast = inject(ToastService);

  readonly account = input<Account | null>(null);
  readonly companyId = input<string | null>(null);
  readonly companyName = input<string | null>(null);
  readonly closed = output<void>();
  readonly saved = output<Account>();

  protected readonly form = new FormState();
  protected readonly kinds = ACCOUNT_KIND_OPTIONS;
  protected readonly statuses = ACCOUNT_STATUS_OPTIONS;
  protected readonly balanceNote = OPENING_BALANCE_NOTE;

  // Edição: só empresas do mesmo cliente. Criação com empresa fixada: sem seletor.
  protected readonly companies = companyLookup(() => {
    const account = this.account();
    if (account) {
      return account.client_id;
    }
    return this.companyId() ? undefined : '';
  });

  protected readonly company = signal('');
  protected readonly kind = signal('');
  protected readonly displayName = signal('');
  protected readonly institutionName = signal('');
  protected readonly institutionCode = signal('');
  protected readonly branch = signal('');
  protected readonly numberMode = signal<string>('keep');
  protected readonly accountNumber = signal('');
  protected readonly currency = signal('BRL');
  protected readonly openingBalance = signal<string | null>(null);
  protected readonly openingBalanceDate = signal('');
  protected readonly status = signal('active');

  private loadedFor: Account | null | undefined;
  private readonly idempotencyKey = newIdempotencyKey();

  protected readonly currencyCode = computed(() => this.currency().trim().toUpperCase() || 'BRL');

  protected readonly numberModes = computed<readonly HxOption[]>(() => {
    const hasNumber = !!this.account()?.account_number_masked;
    return [
      { value: 'keep', label: hasNumber ? 'Manter o atual' : 'Manter sem número' },
      { value: 'replace', label: hasNumber ? 'Substituir número' : 'Informar número' },
      ...(hasNumber ? [{ value: 'remove', label: 'Remover número' }] : []),
    ];
  });

  protected readonly draft = computed<AccountDraft>(() => ({
    companyId: this.account() ? this.company() : (this.companyId() ?? this.company()),
    kind: this.kind(),
    displayName: this.displayName(),
    institutionName: this.institutionName(),
    institutionCode: this.institutionCode(),
    branch: this.branch(),
    numberMode: this.numberMode() as NumberMode,
    accountNumber: this.accountNumber(),
    currency: this.currency(),
    openingBalance: this.openingBalance(),
    openingBalanceDate: this.openingBalanceDate(),
    status: this.status(),
  }));

  private readonly errors = computed(() => accountDraftErrors(this.draft(), this.account()));

  protected readonly message = computed(() => {
    const problem = this.form.problem();
    return problem ? accountFailureMessage(problem) : null;
  });

  constructor() {
    effect(() => {
      const account = this.account();
      untracked(() => this.fill(account));
    });
  }

  private fill(account: Account | null): void {
    if (this.loadedFor === account) {
      return;
    }
    this.loadedFor = account;
    if (!account) {
      return;
    }
    const draft = accountDraftOf(account);
    this.company.set(draft.companyId);
    this.kind.set(draft.kind);
    this.displayName.set(draft.displayName);
    this.institutionName.set(draft.institutionName);
    this.institutionCode.set(draft.institutionCode);
    this.branch.set(draft.branch);
    this.numberMode.set(draft.numberMode);
    this.accountNumber.set('');
    this.currency.set(draft.currency);
    this.openingBalance.set(draft.openingBalance);
    this.openingBalanceDate.set(draft.openingBalanceDate);
    this.status.set(draft.status);
  }

  protected err(field: string): string | null {
    return this.form.fieldError(field, this.errors()[field]);
  }

  protected save(event: Event): void {
    event.preventDefault();
    if (!this.form.begin(Object.keys(this.errors()).length === 0)) {
      return;
    }
    const original = this.account();
    const draft = this.draft();
    const request = original
      ? this.api.patch<Account>(`/financial-accounts/${original.id}`, accountPatchBody(original, draft))
      : this.api.post<Account>('/financial-accounts', accountCreateBody(draft), { idempotencyKey: this.idempotencyKey });
    request.subscribe({
      next: (account) => {
        this.form.saving.set(false);
        // O número digitado não fica na memória do formulário depois de salvo.
        this.accountNumber.set('');
        this.toast.push(original ? 'Conta atualizada.' : 'Conta criada.', 'ok');
        this.saved.emit(account);
      },
      error: (error: unknown) => this.form.fail(problemOf(error)),
    });
  }
}
