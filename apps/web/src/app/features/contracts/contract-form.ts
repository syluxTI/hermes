import { Component, computed, effect, inject, input, output, signal, untracked } from '@angular/core';

import { ApiService, apiResource, newIdempotencyKey, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { HxField, HxModal, HxOption, HxSelect, HxTaxIdInput, ToastService, formatTaxId } from '../../ui';
import { FormState, fetchAll } from '../clients/shared';
import { Company } from '../companies/company.models';
import {
  COUNTERPARTY_KIND_OPTIONS,
  Contract,
  ContractDraft,
  EDITABLE_STATUS_OPTIONS,
  EMPTY_CONTRACT_DRAFT,
  LibraryDocument,
  contractCreateBody,
  contractDraftErrors,
  contractDraftOf,
  contractPatchBody,
} from './contract.models';

/** Opções de documento para os seletores: título e versão atual; documento expurgado não entra. */
export function documentOptions(documents: readonly LibraryDocument[]): HxOption[] {
  return documents
    .filter((d) => d.purged_at === null)
    .map((d) => ({ value: d.id, label: `${d.title} · v${d.current_version}` }));
}

/**
 * Criação e edição de contrato. Com `contract`, edita (a empresa não muda). O documento de origem é
 * escolhido entre os documentos do cliente da empresa, quando a pessoa tem `documents.read`.
 */
@Component({
  selector: 'app-contract-form',
  imports: [HxModal, HxField, HxSelect, HxTaxIdInput],
  template: `
    <hx-modal [title]="contract() ? 'Editar contrato' : 'Novo contrato'" (closed)="closed.emit()">
      <form class="stack" (submit)="save($event)" novalidate autocomplete="off">
        @if (contract(); as current) {
          <p class="micro">Empresa: {{ current.company_name ?? '—' }}</p>
        } @else {
          <hx-select label="Empresa" [options]="companyOptions()" [loading]="companies.loading()" [(value)]="company"
                     [required]="true" placeholder="Escolha a empresa" [error]="err('company_id')"
                     [hint]="companies.error()?.detail ?? 'Parte contratante. O cliente é sempre o da empresa.'"
                     emptyHint="Nenhuma empresa visível no seu escopo." />
        }
        <hx-field label="Título" [(value)]="title" [required]="true" [maxlength]="200" [error]="err('title')" />
        <div class="form-grid">
          <hx-field label="Contraparte" [(value)]="counterpartyName" [required]="true" [maxlength]="200"
                    [error]="err('counterparty_name')" />
          <hx-select label="Tipo de contraparte" [options]="kinds" [(value)]="counterpartyKind" [required]="true"
                     placeholder="Escolha o tipo" [error]="err('counterparty_kind')" />
          <hx-tax-id-input label="CNPJ ou CPF da contraparte" [(value)]="counterpartyTaxId" [error]="err('counterparty_tax_id')" />
          <hx-field label="Tipo de contrato" [(value)]="contractType" [maxlength]="100" [error]="err('contract_type')"
                    hint="Texto livre, por exemplo: credenciamento." />
        </div>
        <div class="form-grid">
          <hx-field label="Início da vigência" type="date" [(value)]="effectiveFrom" [required]="true" [error]="err('effective_from')" />
          <hx-field label="Fim da vigência" type="date" [(value)]="effectiveTo" [error]="err('effective_to')"
                    hint="Vazio: sem fim definido." />
          <hx-field label="Data de assinatura" type="date" [(value)]="signedAt" [error]="err('signed_at')" />
          @if (contract()) {
            <hx-select label="Situação" [options]="statuses" [(value)]="status" [allowEmpty]="false" [error]="err('status')" />
          }
        </div>
        @if (canReadDocuments) {
          <hx-select label="Documento de origem" [options]="documentChoices()" [loading]="documents.loading()"
                     [(value)]="documentId" placeholder="Nenhum" [error]="err('document_id')"
                     [hint]="documents.error()?.detail ?? documentHint()"
                     emptyHint="Nenhum documento deste cliente na biblioteca." />
        } @else {
          <p class="micro">Seu papel não lê a biblioteca de documentos: o documento de origem não pode ser escolhido aqui.</p>
        }
        <hx-field label="Regra de renovação" [(value)]="renewalRule" [multiline]="true" [rows]="2" [error]="err('renewal_rule')" />
        <hx-field label="Regra de encerramento" [(value)]="terminationRule" [multiline]="true" [rows]="2" [error]="err('termination_rule')" />
        <hx-field label="Observações" [(value)]="notes" [multiline]="true" [rows]="2" [error]="err('notes')" />

        @if (message(); as text) {
          <p class="alert" role="alert">{{ text }}</p>
        }
        <div class="cluster">
          <button type="button" class="ghost" (click)="closed.emit()">Cancelar</button>
          <button type="submit" class="primary" [disabled]="form.saving()">{{ form.saving() ? 'Salvando…' : 'Salvar' }}</button>
        </div>
      </form>
    </hx-modal>
  `,
})
export class ContractForm {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  readonly contract = input<Contract | null>(null);
  /** Empresa sugerida na criação (filtro ativo da lista). */
  readonly companyId = input<string | null>(null);
  readonly closed = output<void>();
  readonly saved = output<Contract>();

  protected readonly form = new FormState();
  protected readonly kinds = COUNTERPARTY_KIND_OPTIONS;
  protected readonly statuses = EDITABLE_STATUS_OPTIONS;
  protected readonly canReadDocuments = this.auth.can('documents.read');

  protected readonly company = signal('');
  protected readonly title = signal('');
  protected readonly counterpartyName = signal('');
  protected readonly counterpartyTaxId = signal('');
  protected readonly counterpartyKind = signal('');
  protected readonly contractType = signal('');
  protected readonly documentId = signal('');
  protected readonly signedAt = signal('');
  protected readonly effectiveFrom = signal('');
  protected readonly effectiveTo = signal('');
  protected readonly renewalRule = signal('');
  protected readonly terminationRule = signal('');
  protected readonly notes = signal('');
  protected readonly status = signal('active');

  private financialAccountId = '';
  private loaded = false;
  private readonly idempotencyKey = newIdempotencyKey();

  protected readonly companies = apiResource({
    params: () => (this.contract() ? undefined : true),
    load: () => fetchAll<Company>(this.api, '/companies'),
  });

  protected readonly companyOptions = computed<readonly HxOption[]>(() =>
    (this.companies.value()?.items ?? []).map((c) => ({ value: c.id, label: `${c.legal_name} · ${formatTaxId(c.tax_id)}` })),
  );

  /** Cliente dono do contrato: o do próprio contrato na edição, o da empresa escolhida na criação. */
  private readonly clientId = computed(() => {
    const contract = this.contract();
    if (contract) {
      return contract.client_id;
    }
    return this.companies.value()?.items.find((c) => c.id === this.company())?.client_id;
  });

  protected readonly documents = apiResource({
    params: () => (this.canReadDocuments ? this.clientId() : undefined),
    load: (clientId: string) => fetchAll<LibraryDocument>(this.api, '/documents', { client_id: clientId }),
  });

  protected readonly documentChoices = computed(() => documentOptions(this.documents.value()?.items ?? []));

  protected readonly documentHint = computed(() => {
    if (!this.clientId()) {
      return 'Escolha a empresa para listar os documentos do cliente.';
    }
    return this.documents.value()?.truncated
      ? 'A lista mostra só os primeiros documentos; há mais no servidor.'
      : 'Contrato assinado já enviado à biblioteca de documentos.';
  });

  protected readonly draft = computed<ContractDraft>(() => ({
    ...EMPTY_CONTRACT_DRAFT,
    companyId: this.contract()?.company_id ?? this.company(),
    title: this.title(),
    counterpartyName: this.counterpartyName(),
    counterpartyTaxId: this.counterpartyTaxId(),
    counterpartyKind: this.counterpartyKind(),
    contractType: this.contractType(),
    financialAccountId: this.financialAccountId,
    documentId: this.documentId(),
    signedAt: this.signedAt(),
    effectiveFrom: this.effectiveFrom(),
    effectiveTo: this.effectiveTo(),
    renewalRule: this.renewalRule(),
    terminationRule: this.terminationRule(),
    notes: this.notes(),
    status: this.status(),
  }));

  private readonly errors = computed(() => contractDraftErrors(this.draft(), !this.contract()));

  protected readonly message = computed(() => {
    const problem = this.form.problem();
    if (!problem) {
      return null;
    }
    return Object.keys(problem.fields).length > 0 ? 'Revise os campos destacados.' : problem.detail;
  });

  constructor() {
    effect(() => {
      const contract = this.contract();
      const suggested = this.companyId();
      untracked(() => this.fill(contract, suggested));
    });
  }

  private fill(contract: Contract | null, suggested: string | null): void {
    if (this.loaded) {
      return;
    }
    this.loaded = true;
    if (!contract) {
      this.company.set(suggested ?? '');
      return;
    }
    const draft = contractDraftOf(contract);
    this.title.set(draft.title);
    this.counterpartyName.set(draft.counterpartyName);
    this.counterpartyTaxId.set(draft.counterpartyTaxId);
    this.counterpartyKind.set(draft.counterpartyKind);
    this.contractType.set(draft.contractType);
    this.financialAccountId = draft.financialAccountId;
    this.documentId.set(draft.documentId);
    this.signedAt.set(draft.signedAt);
    this.effectiveFrom.set(draft.effectiveFrom);
    this.effectiveTo.set(draft.effectiveTo);
    this.renewalRule.set(draft.renewalRule);
    this.terminationRule.set(draft.terminationRule);
    this.notes.set(draft.notes);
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
    const original = this.contract();
    const draft = this.draft();
    const request = original
      ? this.api.patch<Contract>(`/contracts/${original.id}`, contractPatchBody(original, draft))
      : this.api.post<Contract>('/contracts', contractCreateBody(draft), { idempotencyKey: this.idempotencyKey });
    request.subscribe({
      next: (contract) => {
        this.form.saving.set(false);
        this.toast.push(original ? 'Contrato atualizado.' : 'Contrato criado.', 'ok');
        this.saved.emit(contract);
      },
      error: (error: unknown) => this.form.fail(problemOf(error)),
    });
  }
}
