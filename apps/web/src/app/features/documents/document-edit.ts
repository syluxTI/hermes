import { Component, computed, inject, input, output, signal } from '@angular/core';

import { ApiProblem, ApiService, problemOf } from '../../core/api';
import { HxField, HxModal, HxSelect, ToastService, isCivilDate } from '../../ui';
import { DOC_TYPE_OPTIONS, LibraryDocument } from './documents.models';

export interface MetadataDraft {
  readonly title: string;
  readonly docType: string;
  readonly notes: string;
  readonly issuedAt: string;
  readonly referenceDate: string;
}

export function metadataDraftOf(doc: LibraryDocument): MetadataDraft {
  return {
    title: doc.title,
    docType: doc.doc_type,
    notes: doc.notes ?? '',
    issuedAt: doc.issued_at ?? '',
    referenceDate: doc.reference_date ?? '',
  };
}

/**
 * Corpo de `PATCH /documents/{id}`: só os campos que mudaram. Campo esvaziado vai como `null`
 * (apaga o valor); campo intocado não é enviado.
 */
export function metadataPatch(before: MetadataDraft, after: MetadataDraft): Record<string, string | null> {
  const patch: Record<string, string | null> = {};
  if (after.title.trim() !== before.title) {
    patch['title'] = after.title.trim();
  }
  if (after.docType !== before.docType) {
    patch['doc_type'] = after.docType;
  }
  if (after.notes.trim() !== before.notes) {
    patch['notes'] = after.notes.trim() === '' ? null : after.notes.trim();
  }
  if (after.issuedAt !== before.issuedAt) {
    patch['issued_at'] = after.issuedAt === '' ? null : after.issuedAt;
  }
  if (after.referenceDate !== before.referenceDate) {
    patch['reference_date'] = after.referenceDate === '' ? null : after.referenceDate;
  }
  return patch;
}

/** Edição dos metadados. O conteúdo do documento não é editável: muda-se enviando uma versão nova. */
@Component({
  selector: 'app-document-edit',
  imports: [HxModal, HxField, HxSelect],
  template: `
    <hx-modal title="Editar dados do documento" (closed)="closed.emit()">
      <form class="stack" (submit)="save($event)" novalidate>
        <hx-field label="Título" [(value)]="title" [required]="true" [maxlength]="300" [error]="shown('title', titleError())" />
        <div class="form-grid">
          <hx-select label="Tipo de documento" [options]="docTypes" [(value)]="docType" [allowEmpty]="false"
                     [error]="apiError('doc_type')"
                     hint="O tipo define a base do prazo de guarda (fiscal ou contratual)." />
          <hx-field label="Data de emissão" type="date" [(value)]="issuedAt" [error]="shown('issued_at', dateError(issuedAt()))" />
          <hx-field label="Data de competência" type="date" [(value)]="referenceDate"
                    [error]="shown('reference_date', dateError(referenceDate()))" />
        </div>
        <hx-field label="Observações" [(value)]="notes" [multiline]="true" [rows]="3" [maxlength]="2000" [error]="apiError('notes')" />
        <p class="micro">O arquivo não é alterado por esta edição. Para trocar o conteúdo, envie uma versão nova.</p>

        @if (problem(); as p) {
          @if (!hasFieldErrors()) {
            <p class="alert" role="alert">{{ p.detail }}</p>
          }
        }
        <div class="cluster">
          <button type="button" class="ghost" (click)="closed.emit()">Cancelar</button>
          <button type="submit" class="primary" [disabled]="saving() || !changed()">{{ saving() ? 'Salvando…' : 'Salvar' }}</button>
          @if (!changed()) {
            <span class="micro">Nada foi alterado.</span>
          }
        </div>
      </form>
    </hx-modal>
  `,
})
export class DocumentEdit {
  private readonly api = inject(ApiService);
  private readonly toast = inject(ToastService);

  readonly document = input.required<LibraryDocument>();
  readonly closed = output<void>();
  readonly saved = output<LibraryDocument>();

  protected readonly docTypes = DOC_TYPE_OPTIONS;
  protected readonly title = signal('');
  protected readonly docType = signal('');
  protected readonly notes = signal('');
  protected readonly issuedAt = signal('');
  protected readonly referenceDate = signal('');

  protected readonly saving = signal(false);
  protected readonly submitted = signal(false);
  protected readonly problem = signal<ApiProblem | null>(null);
  private before: MetadataDraft | null = null;
  private readonly ready = signal(false);

  private readonly draft = computed<MetadataDraft>(() => ({
    title: this.title(),
    docType: this.docType(),
    notes: this.notes(),
    issuedAt: this.issuedAt(),
    referenceDate: this.referenceDate(),
  }));

  protected readonly titleError = computed(() => (this.title().trim() === '' ? 'Informe o título.' : null));
  protected readonly changed = computed(() => this.ready() && this.before !== null && Object.keys(metadataPatch(this.before, this.draft())).length > 0);
  protected readonly hasFieldErrors = computed(() => Object.keys(this.problem()?.fields ?? {}).length > 0);

  constructor() {
    queueMicrotask(() => {
      const draft = metadataDraftOf(this.document());
      this.before = draft;
      this.title.set(draft.title);
      this.docType.set(draft.docType);
      this.notes.set(draft.notes);
      this.issuedAt.set(draft.issuedAt);
      this.referenceDate.set(draft.referenceDate);
      this.ready.set(true);
    });
  }

  protected dateError(value: string): string | null {
    return value === '' || isCivilDate(value) ? null : 'Data inválida.';
  }

  protected apiError(field: string): string | null {
    return this.problem()?.fields[field] ?? null;
  }

  protected shown(field: string, local: string | null): string | null {
    return this.apiError(field) ?? (this.submitted() ? local : null);
  }

  protected save(event: Event): void {
    event.preventDefault();
    this.submitted.set(true);
    if (this.before === null || this.saving() || this.titleError() !== null ||
        this.dateError(this.issuedAt()) !== null || this.dateError(this.referenceDate()) !== null) {
      return;
    }
    const patch = metadataPatch(this.before, this.draft());
    if (Object.keys(patch).length === 0) {
      return;
    }
    this.saving.set(true);
    this.problem.set(null);
    this.api.patch<LibraryDocument>(`/documents/${this.document().id}`, patch).subscribe({
      next: (doc) => {
        this.saving.set(false);
        this.toast.push('Dados do documento atualizados.', 'ok');
        this.saved.emit(doc);
      },
      error: (error: unknown) => {
        this.saving.set(false);
        this.problem.set(problemOf(error));
      },
    });
  }
}
