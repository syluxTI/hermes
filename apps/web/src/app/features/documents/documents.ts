import { Component, computed, effect, inject, signal } from '@angular/core';
import { Router } from '@angular/router';

import { ApiService, Collection, cursorList } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxCard,
  HxCell,
  HxCheckbox,
  HxColumn,
  HxDataTable,
  HxFilterBar,
  HxLoadMore,
  HxPageHeader,
  HxPermission,
  HxSearch,
  HxSelect,
  formatBytes,
  formatCount,
  formatDate,
  formatDateTime,
  routeFilters,
} from '../../ui';
import { clientLookup } from '../clients/client-lookup';
import { companyLookup } from '../companies/company-lookup';
import { DocumentUpload } from './document-upload';
import {
  DOCUMENT_FILTER_DEFAULTS,
  DOC_TYPE_OPTIONS,
  LibraryDocument,
  RETENTION_OPTIONS,
  TEXT_STATUS_OPTIONS,
  docTypeLabel,
  documentQuery,
  retentionView,
  textStatusAccent,
  textStatusLabel,
} from './documents.models';

/** Resumo das extrações na lista: o que aguarda validação humana vem primeiro. */
export function extractionSummary(doc: Pick<LibraryDocument, 'extraction_counts'>): string {
  const counts = doc.extraction_counts;
  const parts: string[] = [];
  if (counts.suggested > 0) {
    parts.push(`${formatCount(counts.suggested)} a validar`);
  }
  if (counts.confirmed > 0) {
    parts.push(`${formatCount(counts.confirmed)} confirmada(s)`);
  }
  return parts.join(' · ');
}

@Component({
  selector: 'app-documents',
  imports: [
    HxPageHeader, HxCard, HxFilterBar, HxSearch, HxSelect, HxCheckbox, HxDataTable, HxCell, HxBadge, HxLoadMore,
    HxPermission, DocumentUpload,
  ],
  template: `
    <hx-page-header
      eyebrow="Documentos"
      title="Biblioteca de documentos"
      lead="Contratos, aditivos, notas, comprovantes e tabelas de taxas. O original é guardado sem alteração; o que se extrai dele só vale depois de validado por uma pessoa."
    >
      <button *hxPermission="'documents.write'" type="button" class="primary compact" (click)="uploading.set(true)">
        Enviar documento
      </button>
    </hx-page-header>

    <hx-card>
      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <hx-search [value]="filters.value().q" (valueChange)="filters.set({ q: $event })"
                   placeholder="Buscar título ou nome do arquivo" label="Buscar documento" />
        <hx-checkbox label="Buscar também no texto lido" [checked]="filters.value().in_text === 'true'"
                     (checkedChange)="filters.set({ in_text: $event ? 'true' : '' })" [disabled]="filters.value().q === ''" />
        @if (canReadClients) {
          <hx-select label="Cliente" [options]="clients.options()" [loading]="clients.loading()" placeholder="Todos"
                     [value]="filters.value().client_id" (valueChange)="filters.set({ client_id: $event, company_id: '' })"
                     [hint]="clients.hint()" emptyHint="Nenhum cliente visível no seu escopo." />
        }
        @if (canReadCompanies) {
          <hx-select label="Empresa" [options]="companies.options()" [loading]="companies.loading()" placeholder="Todas"
                     [value]="filters.value().company_id" (valueChange)="filters.set({ company_id: $event })"
                     [hint]="companies.hint()" emptyHint="Nenhuma empresa visível." />
        }
        <hx-select label="Tipo" [options]="docTypes" placeholder="Todos"
                   [value]="filters.value().doc_type" (valueChange)="filters.set({ doc_type: $event })" />
        <hx-select label="Leitura do texto" [options]="textStatuses" placeholder="Qualquer estado"
                   [value]="filters.value().text_status" (valueChange)="filters.set({ text_status: $event })" />
        <hx-select label="Retenção" [options]="retentions" placeholder="Qualquer"
                   [value]="filters.value().retention" (valueChange)="filters.set({ retention: $event })" />
        <hx-checkbox label="Só com extração a validar" [checked]="filters.value().pending_extractions === 'true'"
                     (checkedChange)="filters.set({ pending_extractions: $event ? 'true' : '' })" />
      </hx-filter-bar>

      @if (linkedFilter(); as linked) {
        <p class="alert" role="status">
          {{ linked }}
          <button type="button" class="ghost compact" (click)="clearLinked()">Ver todos</button>
        </p>
      }

      <hx-data-table
        [columns]="columns"
        [rows]="list.items()"
        [rowKey]="rowKey"
        [serverSide]="true"
        [loading]="list.loading()"
        [error]="list.error()?.detail ?? null"
        [clickable]="true"
        (rowClick)="open($event)"
        emptyLabel="Nenhum documento"
        [emptyMessage]="emptyMessage()"
      >
        <ng-template hxCell="text_status" [hxCellOf]="list.items()" let-row>
          @if (row.current; as current) {
            <hx-badge [label]="textLabel(current.text_status)" [state]="textAccent(current.text_status)" />
            @if (current.ocr_applied) {
              <hx-badge label="OCR" state="warn" />
            }
          } @else {
            <span class="micro">—</span>
          }
        </ng-template>
        <ng-template hxCell="extractions" [hxCellOf]="list.items()" let-row>
          @if (summary(row); as text) {
            <hx-badge [label]="text" [state]="row.extraction_counts.suggested > 0 ? 'warn' : 'ok'" />
          } @else {
            <span class="micro">—</span>
          }
        </ng-template>
        <ng-template hxCell="retention" [hxCellOf]="list.items()" let-row>
          <span class="micro" [title]="row.retention.explanation">{{ retention(row).label }}</span>
        </ng-template>
      </hx-data-table>

      @if (list.error()) {
        <div class="retry">
          <button type="button" class="ghost compact" (click)="reload()">Tentar de novo</button>
        </div>
      }

      <hx-load-more [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
                    [error]="list.moreError()?.detail ?? null" noun="documento(s)" (more)="list.loadMore()" />
    </hx-card>

    @if (uploading()) {
      <app-document-upload [presetClientId]="filters.value().client_id" [presetCompanyId]="filters.value().company_id"
                           (closed)="uploading.set(false)" (saved)="open($event)" />
    }
  `,
  styles: `
    .retry {
      display: flex;
      justify-content: center;
      margin-top: var(--s-4);
    }

    .alert {
      display: flex;
      align-items: center;
      gap: var(--s-3);
      margin-bottom: var(--s-3);
    }
  `,
})
export class Documents {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);

  protected readonly docTypes = DOC_TYPE_OPTIONS;
  protected readonly textStatuses = TEXT_STATUS_OPTIONS;
  protected readonly retentions = RETENTION_OPTIONS;
  protected readonly canReadClients = this.auth.can('clients.read');
  protected readonly canReadCompanies = this.auth.can('companies.read');
  protected readonly uploading = signal(false);

  // Filtros vivem na URL: é o que permite chegar aqui a partir de um contrato, conta ou transação.
  protected readonly filters = routeFilters({ ...DOCUMENT_FILTER_DEFAULTS });
  protected readonly clients = clientLookup(() => this.canReadClients);
  protected readonly companies = companyLookup(() => (this.canReadCompanies ? this.filters.value().client_id : undefined));

  protected readonly list = cursorList<LibraryDocument, Record<string, string>>((params, cursor) =>
    this.api.get<Collection<LibraryDocument>>('/documents', { ...params, cursor, limit: 50 }),
  );

  private readonly query = computed(() => documentQuery(this.filters.value()), {
    equal: (a, b) => JSON.stringify(a) === JSON.stringify(b),
  });

  /** Filtros que só chegam por link de outra tela (não têm controle na barra). */
  protected readonly linkedFilter = computed(() => {
    const value = this.filters.value();
    if (value.contract_id !== '') {
      return 'Mostrando só os documentos vinculados a um contrato.';
    }
    if (value.financial_account_id !== '') {
      return 'Mostrando só os documentos vinculados a uma conta financeira.';
    }
    return value.transaction_id !== '' ? 'Mostrando só os documentos vinculados a uma transação.' : null;
  });

  protected readonly emptyMessage = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhum documento corresponde aos filtros aplicados.'
      : 'Nenhum documento foi enviado no seu escopo. Envie o contrato, a nota ou o comprovante para guardar o original e extrair as informações.',
  );

  protected readonly columns: readonly HxColumn<LibraryDocument>[] = [
    { key: 'title', label: 'Documento', value: (d) => d.title },
    { key: 'doc_type', label: 'Tipo', value: (d) => docTypeLabel(d.doc_type) },
    { key: 'company_name', label: 'Empresa', value: (d) => d.company_name ?? d.client_name ?? '—' },
    { key: 'issued_at', label: 'Emissão', mono: true, value: (d) => formatDate(d.issued_at) },
    { key: 'version', label: 'Versão', mono: true, value: (d) => `v${d.current_version}` },
    { key: 'size', label: 'Tamanho', mono: true, value: (d) => formatBytes(d.current?.file_size) },
    { key: 'text_status', label: 'Leitura', value: (d) => (d.current ? textStatusLabel(d.current.text_status) : '—') },
    { key: 'extractions', label: 'Extrações', value: (d) => extractionSummary(d) },
    { key: 'retention', label: 'Retenção', value: (d) => retentionView(d).label },
    { key: 'created_at', label: 'Enviado em', mono: true, value: (d) => formatDateTime(d.created_at) },
  ];

  protected readonly rowKey = (doc: LibraryDocument): string => doc.id;
  protected readonly textLabel = textStatusLabel;
  protected readonly textAccent = textStatusAccent;
  protected readonly summary = extractionSummary;
  protected readonly retention = retentionView;

  constructor() {
    effect(() => this.list.reload(this.query()));
  }

  protected reload(): void {
    this.list.reload(this.query());
  }

  protected clearLinked(): void {
    this.filters.set({ contract_id: '', financial_account_id: '', transaction_id: '' });
  }

  protected open(doc: LibraryDocument): void {
    this.uploading.set(false);
    void this.router.navigate(['/documentos', doc.id]);
  }
}
