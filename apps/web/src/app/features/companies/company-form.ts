import { Component, computed, effect, inject, input, output, signal, untracked } from '@angular/core';

import { ApiService, newIdempotencyKey, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { HxField, HxModal, HxSelect, HxTaxIdInput, ToastService } from '../../ui';
import { clientLookup } from '../clients/client-lookup';
import { WriteFailure, writeFailure } from '../clients/client.models';
import { FormState } from '../clients/shared';
import {
  COMPANY_STATUS_OPTIONS,
  Company,
  CompanyDraft,
  FEDERAL_UNIT_OPTIONS,
  REGIME_CHANGE_LOGGED,
  REGIME_NEVER_PRESUMED,
  TAX_REGIME_OPTIONS,
  UNDEFINED_REGIME,
  companyCreateBody,
  companyDraftErrors,
  companyDraftOf,
  companyPatchBody,
} from './company.models';

/**
 * Criação e edição de empresa. Com `company`, edita. Na criação, `clientId` fixa o cliente
 * (vindo da visão do cliente); sem ele, a pessoa escolhe o cliente num seletor.
 */
@Component({
  selector: 'app-company-form',
  imports: [HxModal, HxField, HxSelect, HxTaxIdInput],
  template: `
    <hx-modal [title]="company() ? 'Editar empresa' : 'Nova empresa'" (closed)="closed.emit()">
      <form class="stack" (submit)="save($event)" novalidate>
        @if (!company()) {
          @if (clientId()) {
            <p class="micro">Cliente: {{ clientName() ?? 'definido pela tela de origem' }}</p>
          } @else {
            <hx-select
              label="Cliente"
              [options]="clients.options()"
              [loading]="clients.loading()"
              [(value)]="pickedClient"
              [required]="true"
              placeholder="Escolha o cliente"
              [error]="err('client_id')"
              [hint]="clients.hint() ?? 'A empresa pertence a um cliente e não muda de cliente depois.'"
              emptyHint="Nenhum cliente visível no seu escopo. Cadastre o cliente antes da empresa."
            />
          }
        }

        <hx-field label="Razão social" [(value)]="legalName" [required]="true" [maxlength]="300" [error]="err('legal_name')" />
        <hx-field label="Nome fantasia" [(value)]="tradeName" [maxlength]="300" [error]="err('trade_name')" />
        <div class="form-grid">
          <hx-tax-id-input label="CNPJ" kind="cnpj" [(value)]="taxId" [required]="true" [error]="err('tax_id')"
                           hint="Aceita o CNPJ numérico e o alfanumérico." />
          <hx-field label="CNAE principal" [(value)]="cnae" [maxlength]="12" inputmode="numeric"
                    [error]="err('main_activity_cnae')" hint="7 dígitos, com ou sem máscara (6201-5/01)." />
        </div>

        <hx-select label="Regime tributário" [options]="regimes" [(value)]="taxRegime" [allowEmpty]="false"
                   [error]="err('tax_regime')" [hint]="regimeHint" />
        @if (regimeChanged()) {
          <p class="alert warn" role="note">{{ regimeLogged }}</p>
          <hx-field label="Motivo da alteração do regime" [(value)]="reason" [required]="true" [multiline]="true"
                    [rows]="2" [error]="err('reason')" />
        }

        <hx-select label="Situação" [options]="statuses" [(value)]="status" [allowEmpty]="false" [error]="err('status')" />

        <fieldset class="stack">
          <legend class="eyebrow">Endereço</legend>
          <div class="form-grid">
            <hx-field label="Logradouro" [(value)]="street" [maxlength]="200" [error]="err('address.street')" />
            <hx-field label="Número" [(value)]="number" [maxlength]="20" [error]="err('address.number')" />
            <hx-field label="Complemento" [(value)]="complement" [maxlength]="120" [error]="err('address.complement')" />
            <hx-field label="Bairro" [(value)]="district" [maxlength]="120" [error]="err('address.district')" />
            <hx-field label="Cidade" [(value)]="city" [maxlength]="120" [error]="err('address.city')" />
            <hx-select label="UF" [options]="units" [(value)]="state" placeholder="Não informada" [error]="err('address.state')" />
            <hx-field label="CEP" [(value)]="postalCode" [maxlength]="10" inputmode="numeric"
                      [error]="err('address.postal_code')" hint="8 dígitos." />
          </div>
        </fieldset>

        @if (failure()?.message; as message) {
          <p class="alert" role="alert">{{ message }}</p>
        }

        <div class="cluster">
          <button type="button" class="ghost" (click)="closed.emit()">Cancelar</button>
          <button type="submit" class="primary" [disabled]="form.saving()">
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
export class CompanyForm {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  readonly company = input<Company | null>(null);
  readonly clientId = input<string | null>(null);
  readonly clientName = input<string | null>(null);
  readonly closed = output<void>();
  readonly saved = output<Company>();

  protected readonly form = new FormState();
  protected readonly regimes = TAX_REGIME_OPTIONS;
  protected readonly statuses = COMPANY_STATUS_OPTIONS;
  protected readonly units = FEDERAL_UNIT_OPTIONS;
  protected readonly regimeLogged = REGIME_CHANGE_LOGGED;
  protected readonly regimeHint = REGIME_NEVER_PRESUMED;

  // O seletor de cliente só existe na criação sem cliente fixado.
  protected readonly clients = clientLookup(
    () => this.company() === null && !this.clientId() && this.auth.can('clients.read'),
  );

  protected readonly pickedClient = signal('');
  protected readonly legalName = signal('');
  protected readonly tradeName = signal('');
  protected readonly taxId = signal('');
  protected readonly taxRegime = signal(UNDEFINED_REGIME);
  protected readonly cnae = signal('');
  protected readonly status = signal('active');
  protected readonly reason = signal('');
  protected readonly street = signal('');
  protected readonly number = signal('');
  protected readonly complement = signal('');
  protected readonly district = signal('');
  protected readonly city = signal('');
  protected readonly state = signal('');
  protected readonly postalCode = signal('');

  private loadedFor: Company | null | undefined;
  private readonly idempotencyKey = newIdempotencyKey();

  protected readonly draft = computed<CompanyDraft>(() => ({
    clientId: this.clientId() ?? this.pickedClient(),
    legalName: this.legalName(),
    tradeName: this.tradeName(),
    taxId: this.taxId(),
    taxRegime: this.taxRegime(),
    cnae: this.cnae(),
    status: this.status(),
    address: {
      street: this.street(),
      number: this.number(),
      complement: this.complement(),
      district: this.district(),
      city: this.city(),
      state: this.state(),
      postalCode: this.postalCode(),
    },
    reason: this.reason(),
  }));

  private readonly errors = computed(() => companyDraftErrors(this.draft(), this.company()));

  protected readonly regimeChanged = computed(() => {
    const original = this.company();
    return original !== null && original.tax_regime !== this.taxRegime();
  });

  protected readonly failure = computed<WriteFailure | null>(() => {
    const problem = this.form.problem();
    // Em empresas o 403 é sempre de permissão do papel: o texto do servidor já explica.
    return problem ? writeFailure(problem, true) : null;
  });

  constructor() {
    effect(() => {
      const company = this.company();
      untracked(() => this.fill(company));
    });
  }

  private fill(company: Company | null): void {
    if (this.loadedFor === company) {
      return;
    }
    this.loadedFor = company;
    if (!company) {
      return;
    }
    const draft = companyDraftOf(company);
    this.legalName.set(draft.legalName);
    this.tradeName.set(draft.tradeName);
    this.taxId.set(draft.taxId);
    this.taxRegime.set(draft.taxRegime);
    this.cnae.set(draft.cnae);
    this.status.set(draft.status);
    this.street.set(draft.address.street);
    this.number.set(draft.address.number);
    this.complement.set(draft.address.complement);
    this.district.set(draft.address.district);
    this.city.set(draft.address.city);
    this.state.set(draft.address.state);
    this.postalCode.set(draft.address.postalCode);
  }

  protected err(field: string): string | null {
    return this.failure()?.fields[field] ?? (this.form.submitted() ? (this.errors()[field] ?? null) : null);
  }

  protected save(event: Event): void {
    event.preventDefault();
    if (!this.form.begin(Object.keys(this.errors()).length === 0)) {
      return;
    }
    const original = this.company();
    const draft = this.draft();
    const request = original
      ? this.api.patch<Company>(`/companies/${original.id}`, companyPatchBody(original, draft))
      : this.api.post<Company>(`/clients/${draft.clientId}/companies`, companyCreateBody(draft), {
          idempotencyKey: this.idempotencyKey,
        });
    request.subscribe({
      next: (company) => {
        this.form.saving.set(false);
        this.toast.push(original ? 'Empresa atualizada.' : 'Empresa criada.', 'ok');
        this.saved.emit(company);
      },
      error: (error: unknown) => this.form.fail(problemOf(error)),
    });
  }
}
