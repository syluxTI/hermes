import { Component, WritableSignal, computed, effect, inject, input, output, signal, untracked } from '@angular/core';

import { ApiService, newIdempotencyKey, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { HxField, HxModal, HxTaxIdInput, ToastService } from '../../ui';
import {
  Client,
  ClientDraft,
  MAX_CONTACTS,
  RESTRICTED_SCOPE,
  WriteFailure,
  clientCreateBody,
  clientDraftErrors,
  clientDraftOf,
  clientPatchBody,
  contactBodyIndexes,
  writeFailure,
} from './client.models';
import { FormState } from './shared';

interface ContactRow {
  readonly id: number;
  readonly name: WritableSignal<string>;
  readonly role: WritableSignal<string>;
  readonly email: WritableSignal<string>;
  readonly phone: WritableSignal<string>;
}

type ContactPart = 'name' | 'role' | 'email' | 'phone';

/** Criação e edição de cliente. Com `client`, edita (o CNPJ fica travado: é imutável no servidor). */
@Component({
  selector: 'app-client-form',
  imports: [HxModal, HxField, HxTaxIdInput],
  template: `
    <hx-modal [title]="client() ? 'Editar cliente' : 'Novo cliente'" (closed)="closed.emit()">
      <form class="stack" (submit)="save($event)" novalidate>
        @if (!unrestricted) {
          <p class="alert warn" role="note">{{ restrictedNote }}</p>
        }

        <hx-field label="Razão social" [(value)]="legalName" [required]="true" [maxlength]="300" [error]="err('legal_name')" />
        <hx-field label="Nome fantasia" [(value)]="tradeName" [maxlength]="300" [error]="err('trade_name')" />
        <hx-tax-id-input
          label="CNPJ"
          kind="cnpj"
          [(value)]="taxId"
          [required]="true"
          [disabled]="!!client()"
          [error]="err('tax_id')"
          [hint]="client() ? 'O CNPJ do cliente não pode ser alterado.' : 'Aceita o CNPJ numérico e o alfanumérico.'"
        />

        <fieldset class="stack">
          <legend class="eyebrow">Contatos</legend>
          @for (row of contacts(); track row.id; let i = $index) {
            <div class="contact">
              <div class="form-grid">
                <hx-field label="Nome" [(value)]="row.name" [maxlength]="200" [error]="contactErr(i, 'name')" />
                <hx-field label="Função" [(value)]="row.role" [maxlength]="120" [error]="contactErr(i, 'role')" />
                <hx-field label="E-mail" type="email" [(value)]="row.email" [maxlength]="254" [error]="contactErr(i, 'email')" />
                <hx-field label="Telefone" type="tel" [(value)]="row.phone" [error]="contactErr(i, 'phone')" />
              </div>
              <button type="button" class="ghost compact" (click)="removeContact(row.id)" [attr.aria-label]="'Remover contato ' + (i + 1)">
                Remover contato
              </button>
            </div>
          } @empty {
            <p class="micro">Nenhum contato informado. Contatos são opcionais.</p>
          }
          @if (err('contacts'); as message) {
            <p class="alert" role="alert">{{ message }}</p>
          }
          <div>
            <button type="button" class="ghost compact" (click)="addContact()" [disabled]="contacts().length >= maxContacts">
              Adicionar contato
            </button>
          </div>
        </fieldset>

        <hx-field label="Observações" [(value)]="notes" [multiline]="true" [rows]="3" [error]="err('notes')" />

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

    .contact {
      display: flex;
      flex-direction: column;
      align-items: flex-start;
      gap: var(--s-3);
      padding-bottom: var(--s-4);
      border-bottom: 1px solid var(--line);
    }

    .contact .form-grid {
      width: 100%;
    }
  `,
})
export class ClientForm {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  readonly client = input<Client | null>(null);
  readonly closed = output<void>();
  readonly saved = output<Client>();

  protected readonly form = new FormState();
  protected readonly maxContacts = MAX_CONTACTS;
  protected readonly restrictedNote = RESTRICTED_SCOPE;
  protected readonly unrestricted = this.auth.principal()?.unrestricted_scope ?? false;

  protected readonly legalName = signal('');
  protected readonly tradeName = signal('');
  protected readonly taxId = signal('');
  protected readonly notes = signal('');
  protected readonly contacts = signal<readonly ContactRow[]>([]);

  private rowSeq = 0;
  private loadedFor: Client | null | undefined;
  // A mesma chave em todas as tentativas deste formulário: reenviar após falha de rede não duplica.
  private readonly idempotencyKey = newIdempotencyKey();

  protected readonly draft = computed<ClientDraft>(() => ({
    legalName: this.legalName(),
    tradeName: this.tradeName(),
    taxId: this.taxId(),
    contacts: this.contacts().map((row) => ({
      name: row.name(),
      role: row.role(),
      email: row.email(),
      phone: row.phone(),
    })),
    notes: this.notes(),
  }));

  private readonly errors = computed(() => clientDraftErrors(this.draft(), this.client() !== null));
  private readonly bodyIndexes = computed(() => contactBodyIndexes(this.draft().contacts));

  protected readonly failure = computed<WriteFailure | null>(() => {
    const problem = this.form.problem();
    return problem ? writeFailure(problem, this.unrestricted) : null;
  });

  constructor() {
    // Os campos são preenchidos uma vez por cliente recebido; digitação posterior não é sobrescrita.
    effect(() => {
      const client = this.client();
      untracked(() => this.fill(client));
    });
  }

  private fill(client: Client | null): void {
    if (this.loadedFor === client) {
      return;
    }
    this.loadedFor = client;
    if (!client) {
      return;
    }
    const draft = clientDraftOf(client);
    this.legalName.set(draft.legalName);
    this.tradeName.set(draft.tradeName);
    this.taxId.set(draft.taxId);
    this.notes.set(draft.notes);
    this.contacts.set(draft.contacts.map((c) => this.row(c.name, c.role, c.email, c.phone)));
  }

  private row(name = '', role = '', email = '', phone = ''): ContactRow {
    return { id: ++this.rowSeq, name: signal(name), role: signal(role), email: signal(email), phone: signal(phone) };
  }

  protected addContact(): void {
    this.contacts.update((rows) => [...rows, this.row()]);
  }

  protected removeContact(id: number): void {
    this.contacts.update((rows) => rows.filter((row) => row.id !== id));
  }

  protected err(field: string): string | null {
    return this.failure()?.fields[field] ?? (this.form.submitted() ? (this.errors()[field] ?? null) : null);
  }

  protected contactErr(index: number, part: ContactPart): string | null {
    const bodyIndex = this.bodyIndexes()[index];
    const fromApi = bodyIndex === null ? undefined : this.failure()?.fields[`contacts[${bodyIndex}].${part}`];
    return fromApi ?? (this.form.submitted() ? (this.errors()[`contacts[${index}].${part}`] ?? null) : null);
  }

  protected save(event: Event): void {
    event.preventDefault();
    if (!this.form.begin(Object.keys(this.errors()).length === 0)) {
      return;
    }
    const original = this.client();
    // `silent`: o 403 de carteira restrita é explicado aqui, sem o aviso genérico do interceptor.
    const request = original
      ? this.api.patch<Client>(`/clients/${original.id}`, clientPatchBody(original, this.draft()), { silent: true })
      : this.api.post<Client>('/clients', clientCreateBody(this.draft()), {
          silent: true,
          idempotencyKey: this.idempotencyKey,
        });
    request.subscribe({
      next: (client) => {
        this.form.saving.set(false);
        this.toast.push(original ? 'Cliente atualizado.' : 'Cliente criado em implantação.', 'ok');
        this.saved.emit(client);
      },
      error: (error: unknown) => this.form.fail(problemOf(error)),
    });
  }
}
