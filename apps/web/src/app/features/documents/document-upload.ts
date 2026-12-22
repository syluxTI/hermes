import { Component, DestroyRef, computed, inject, input, output, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { HttpErrorResponse } from '@angular/common/http';
import { Subscription } from 'rxjs';

import { ApiProblem, ApiService, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { HxDropzone, HxField, HxModal, HxProgress, HxSelect, ToastService, formatBytes } from '../../ui';
import { clientLookup } from '../clients/client-lookup';
import { companyLookup } from '../companies/company-lookup';
import {
  DEFAULT_MAX_UPLOAD_BYTES,
  DOC_TYPE_OPTIONS,
  LibraryDocument,
  buildUploadForm,
  uploadBlocker,
} from './documents.models';

interface DuplicateOf {
  readonly id: string;
  readonly title: string;
  readonly version: number;
}

/** Lê `duplicate_of` do 409 `duplicate_document` (campo extra do problema, fora do RFC 7807). */
export function duplicateOf(error: unknown): DuplicateOf | null {
  if (!(error instanceof HttpErrorResponse) || error.status !== 409) {
    return null;
  }
  const raw = (error.error as { duplicate_of?: unknown } | null)?.duplicate_of as Partial<DuplicateOf> | undefined;
  return raw && typeof raw.id === 'string' && typeof raw.title === 'string' && typeof raw.version === 'number'
    ? { id: raw.id, title: raw.title, version: raw.version }
    : null;
}

/**
 * Envio de um documento novo (`POST /documents`) ou de uma versão nova de um documento existente
 * (`POST /documents/{id}/versions`, quando `documentId` é informado).
 */
@Component({
  selector: 'app-document-upload',
  imports: [RouterLink, HxModal, HxDropzone, HxField, HxSelect, HxProgress],
  template: `
    <hx-modal [title]="documentId() ? 'Nova versão do documento' : 'Enviar documento'" (closed)="close()">
      <form class="stack" (submit)="send($event)" novalidate>
        <hx-dropzone
          label="Arraste o arquivo ou clique para escolher"
          [hint]="dropHint"
          accept=""
          [multiple]="false"
          [disabled]="sending()"
          (picked)="files.set($event)"
        />
        @if (problem()?.fields?.['file']; as fileError) {
          <p class="alert" role="alert">{{ fileError }}</p>
        }

        @if (documentId()) {
          <hx-field label="Nota da versão" [(value)]="note" [maxlength]="500"
                    hint="Opcional. Por exemplo: via assinada, cópia mais legível." />
          <p class="micro">
            A versão anterior continua guardada, sem alteração, e pode ser baixada a qualquer momento.
          </p>
        } @else {
          <div class="form-grid">
            @if (canReadCompanies) {
              <hx-select label="Empresa" [options]="companies.options()" [(value)]="companyId" [loading]="companies.loading()"
                         placeholder="Escolha a empresa" [hint]="companies.hint()" [error]="apiError('company_id')"
                         emptyHint="Nenhuma empresa visível no seu escopo." />
            }
            @if (canReadClients && companyId() === '') {
              <hx-select label="Cliente (documento sem empresa)" [options]="clients.options()" [(value)]="clientId"
                         [loading]="clients.loading()" placeholder="Escolha o cliente" [hint]="clients.hint()"
                         [error]="apiError('client_id')" emptyHint="Nenhum cliente visível no seu escopo." />
            }
            <hx-select label="Tipo de documento" [options]="docTypes" [(value)]="docType" [required]="true"
                       placeholder="Escolha o tipo" [error]="apiError('doc_type')" />
            <hx-field label="Título" [(value)]="title" [maxlength]="300" [error]="apiError('title')"
                      hint="Em branco, o título é o nome do arquivo." />
            <hx-field label="Data de emissão" type="date" [(value)]="issuedAt" [error]="apiError('issued_at')" />
            <hx-field label="Data de competência" type="date" [(value)]="referenceDate" [error]="apiError('reference_date')"
                      hint="Base do prazo de guarda fiscal. Sem ela (e sem emissão), o prazo fica desconhecido." />
          </div>
          @if (!canReadCompanies && !canReadClients) {
            <p class="alert warn" role="alert">
              Seu papel não lista empresas nem clientes, então não é possível indicar o dono do documento.
            </p>
          }
          <hx-field label="Observações" [(value)]="notes" [multiline]="true" [rows]="2" [maxlength]="2000" />
        }

        @if (progress() !== null) {
          <hx-progress [value]="progress() ?? 0" label="Enviando" />
        }
        @if (duplicate(); as dup) {
          <div class="alert warn" role="alert">
            <p>{{ problem()?.detail }}</p>
            <a class="btn ghost compact" [routerLink]="['/documentos', dup.id]" (click)="closed.emit()">
              Abrir "{{ dup.title }}" (versão {{ dup.version }})
            </a>
          </div>
        } @else if (problem(); as p) {
          @if (!hasFieldErrors()) {
            <p class="alert" role="alert">{{ p.detail }}</p>
          }
        }

        <div class="cluster">
          <button type="button" class="ghost" (click)="close()">{{ sending() ? 'Cancelar envio' : 'Cancelar' }}</button>
          <button type="submit" class="primary" [disabled]="sending() || blocker() !== null">
            {{ sending() ? 'Enviando…' : 'Enviar' }}
          </button>
          @if (blocker(); as reason) {
            <span class="micro">{{ reason }}</span>
          }
        </div>
        <p class="micro">
          O original é guardado exatamente como enviado, identificado pelo SHA-256, e nunca é alterado.
          A leitura do texto acontece depois, em segundo plano.
        </p>
      </form>
    </hx-modal>
  `,
})
export class DocumentUpload {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  /** Com valor, o envio cria uma versão nova desse documento. */
  readonly documentId = input<string | null>(null);
  readonly presetClientId = input('');
  readonly presetCompanyId = input('');

  readonly closed = output<void>();
  readonly saved = output<LibraryDocument>();

  protected readonly canReadClients = this.auth.can('clients.read');
  protected readonly canReadCompanies = this.auth.can('companies.read');
  protected readonly clients = clientLookup(() => this.canReadClients && this.documentId() === null);
  protected readonly companies = companyLookup(() =>
    this.canReadCompanies && this.documentId() === null ? this.presetClientId() : undefined,
  );

  protected readonly docTypes = DOC_TYPE_OPTIONS;
  protected readonly dropHint = `PDF, planilha, texto ou imagem · um arquivo · limite padrão de ${formatBytes(DEFAULT_MAX_UPLOAD_BYTES)}`;

  protected readonly files = signal<readonly File[]>([]);
  protected readonly companyId = signal('');
  protected readonly clientId = signal('');
  protected readonly docType = signal('');
  protected readonly title = signal('');
  protected readonly notes = signal('');
  protected readonly note = signal('');
  protected readonly issuedAt = signal('');
  protected readonly referenceDate = signal('');

  protected readonly sending = signal(false);
  protected readonly progress = signal<number | null>(null);
  protected readonly problem = signal<ApiProblem | null>(null);
  protected readonly duplicate = signal<DuplicateOf | null>(null);
  private pending: Subscription | null = null;

  protected readonly blocker = computed(() => {
    const files = this.files();
    const base = {
      fileCount: files.length,
      fileSize: files[0]?.size ?? 0,
      issuedAt: this.issuedAt(),
      referenceDate: this.referenceDate(),
    };
    return this.documentId()
      ? uploadBlocker({ ...base, companyId: 'versão', clientId: '', docType: 'versão' })
      : uploadBlocker({ ...base, companyId: this.companyId(), clientId: this.clientId(), docType: this.docType() });
  });

  protected readonly hasFieldErrors = computed(() => Object.keys(this.problem()?.fields ?? {}).length > 0);

  constructor() {
    inject(DestroyRef).onDestroy(() => this.pending?.unsubscribe());
    queueMicrotask(() => {
      this.companyId.set(this.presetCompanyId());
      this.clientId.set(this.presetClientId());
    });
  }

  protected apiError(field: string): string | null {
    return this.problem()?.fields[field] ?? null;
  }

  protected close(): void {
    // Fechar durante o envio cancela a requisição: nada fica pela metade no servidor (o envio é atômico).
    this.pending?.unsubscribe();
    this.closed.emit();
  }

  protected send(event: Event): void {
    event.preventDefault();
    if (this.blocker() !== null || this.sending()) {
      return;
    }
    const file = this.files()[0];
    const id = this.documentId();
    let path = '/documents';
    let form: FormData;
    if (id) {
      path = `/documents/${id}/versions`;
      form = new FormData();
      if (this.note().trim() !== '') {
        form.set('note', this.note().trim());
      }
      form.set('file', file, file.name);
    } else {
      form = buildUploadForm({
        file,
        companyId: this.companyId(),
        clientId: this.clientId(),
        docType: this.docType(),
        title: this.title(),
        notes: this.notes(),
        issuedAt: this.issuedAt(),
        referenceDate: this.referenceDate(),
        financialAccountId: '',
      });
    }
    this.sending.set(true);
    this.progress.set(0);
    this.problem.set(null);
    this.duplicate.set(null);
    this.pending = this.api.upload<LibraryDocument>(path, form).subscribe({
      next: (event) => {
        if (event.kind === 'progress') {
          this.progress.set(event.percent ?? 0);
          return;
        }
        this.sending.set(false);
        this.progress.set(null);
        this.toast.push(id ? 'Versão nova guardada. A leitura do texto foi para a fila.' : 'Documento guardado. A leitura do texto foi para a fila.', 'ok');
        this.saved.emit(event.body);
      },
      error: (error: unknown) => {
        this.sending.set(false);
        this.progress.set(null);
        this.problem.set(problemOf(error));
        this.duplicate.set(duplicateOf(error));
      },
    });
  }
}
