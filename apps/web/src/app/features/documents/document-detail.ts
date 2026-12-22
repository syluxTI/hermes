import { Component, DestroyRef, computed, effect, inject, input, signal, untracked } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiService, apiResource, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxBreadcrumb,
  HxCard,
  HxCheckbox,
  HxCopy,
  HxCrumb,
  HxEmpty,
  HxError,
  HxField,
  HxKeyValue,
  HxKeyValueItem,
  HxKeyValueRow,
  HxPageHeader,
  HxPermission,
  HxSegmented,
  HxSkeleton,
  ToastService,
  formatBytes,
  formatDate,
  formatDateTime,
  routeFilters,
} from '../../ui';
import { DocumentEdit } from './document-edit';
import { DocumentUpload } from './document-upload';
import {
  DocumentVersion,
  Extraction,
  LibraryDocument,
  PagesResult,
  ReprocessResult,
  ReviewDecision,
  TextSegment,
  canReprocess,
  confidenceLabel,
  contractRoleLabel,
  decisionsFor,
  docTypeLabel,
  extractionAccent,
  extractionStatusLabel,
  extractionValue,
  highlightSegments,
  isReading,
  kindLabel,
  methodLabel,
  retentionView,
  reviewBlocker,
  reviewBody,
  textStatusAccent,
  textStatusDetail,
  textStatusLabel,
} from './documents.models';
import { ExtractionForm } from './extraction-form';

const POLL_MS = 4000;

const DECISION_LABELS: Readonly<Record<ReviewDecision, string>> = {
  confirm: 'Confirmar',
  reject: 'Rejeitar',
  revert: 'Voltar a sugestão',
};

const STATUS_FILTERS = [
  { value: '', label: 'Todas' },
  { value: 'suggested', label: 'A validar' },
  { value: 'confirmed', label: 'Confirmadas' },
  { value: 'rejected', label: 'Rejeitadas' },
];

@Component({
  selector: 'app-document-detail',
  imports: [
    RouterLink, HxBreadcrumb, HxPageHeader, HxCard, HxKeyValue, HxKeyValueRow, HxBadge, HxCopy, HxSkeleton, HxError,
    HxEmpty, HxPermission, HxSegmented, HxField, HxCheckbox, DocumentUpload, DocumentEdit, ExtractionForm,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (doc.value(); as d) {
      <hx-page-header [eyebrow]="typeLabel(d.doc_type)" [title]="d.title">
        @if (shown(); as v) {
          <button type="button" class="ghost compact" [disabled]="downloading() || v.content_purged_at !== null"
                  (click)="download(d, v)">
            {{ downloading() ? 'Baixando…' : 'Baixar original (v' + v.version + ')' }}
          </button>
        }
        @if (d.purged_at === null) {
          <button *hxPermission="'documents.write'" type="button" class="ghost compact" (click)="dialog.set('edit')">Editar dados</button>
          <button *hxPermission="'documents.write'" type="button" class="primary compact" (click)="dialog.set('version')">Nova versão</button>
        }
      </hx-page-header>

      @if (d.purged_at !== null) {
        <p class="alert warn" role="status">
          Conteúdo expurgado em {{ dateTime(d.purged_at) }}. {{ d.purge_reason }}
          Restam os metadados, o checksum, as extrações e a trilha.
        </p>
      }

      <hx-card>
        <hx-key-value [items]="facts()" [columns]="3">
          <hx-kv label="Retenção">
            <hx-badge [label]="retention(d).label" [state]="retention(d).accent" />
            <p class="micro">{{ d.retention.explanation }}</p>
          </hx-kv>
          <hx-kv label="Contratos que usam este documento">
            @for (contract of d.contracts ?? []; track contract.id + contract.role) {
              <p>
                <a [routerLink]="['/contratos', contract.id]">{{ contract.title }}</a>
                <span class="micro"> · {{ contract.counterparty_name }} · {{ roleLabel(contract.role) }}</span>
              </p>
            } @empty {
              <span class="micro">Nenhum contrato aponta para este documento.</span>
            }
          </hx-kv>
        </hx-key-value>
      </hx-card>

      <hx-card>
        <header class="cluster head">
          <h2>Versões</h2>
          <span class="micro">Cada envio é uma versão. Nenhuma versão é alterada ou apagada por um envio novo.</span>
        </header>
        <ul class="versions">
          @for (v of d.versions ?? []; track v.id) {
            <li [class.on]="shown()?.id === v.id">
              <button type="button" class="ghost compact" [attr.aria-pressed]="shown()?.id === v.id" (click)="pickVersion(d, v)">
                v{{ v.version }}
              </button>
              <div class="grow">
                <p>
                  <span class="mono">{{ v.file_name }}</span>
                  <span class="micro"> · {{ bytes(v.file_size) }} · {{ dateTime(v.created_at) }}
                    @if (v.uploaded_by) { · {{ v.uploaded_by.full_name }} }
                  </span>
                </p>
                @if (v.note) {
                  <p class="micro">{{ v.note }}</p>
                }
                <p class="micro">SHA-256 <hx-copy [value]="v.checksum_sha256" [truncate]="17" label="Copiar SHA-256" /></p>
              </div>
              <hx-badge [label]="textLabel(v.text_status)" [state]="textAccent(v.text_status)" />
              @if (v.version === d.current_version) {
                <hx-badge label="Corrente" state="neutral" [dot]="false" />
              }
            </li>
          }
        </ul>
      </hx-card>

      @if (shown(); as v) {
        <hx-card>
          <header class="cluster head">
            <h2>Texto da versão {{ v.version }}</h2>
            <hx-badge [label]="textLabel(v.text_status)" [state]="textAccent(v.text_status)" />
            @if (v.ocr_applied) {
              <hx-badge [label]="'OCR' + (confidence(v.ocr_confidence) ? ' · confiança ' + confidence(v.ocr_confidence) : ' · confiança desconhecida')" state="warn" />
            }
            @if (reprocessable(v)) {
              <button *hxPermission="'documents.write'" type="button" class="ghost compact" [disabled]="reprocessing()"
                      (click)="reprocess(d, v)">
                {{ reprocessing() ? 'Reprocessando…' : (v.text_status === 'ready' ? 'Reaplicar extrator' : 'Tentar a leitura de novo') }}
              </button>
            }
          </header>
          <p class="micro" aria-live="polite">
            {{ statusDetail(v) }}
            @if (v.page_count !== null) { · {{ v.page_count }} página(s) }
            @if (v.ocr_engine) { · motor {{ v.ocr_engine }} }
            @if (v.extractor_version) { · extrator {{ v.extractor_version }} }
          </p>
          @for (warning of v.warnings ?? []; track $index) {
            <p class="alert warn">{{ warning }}</p>
          }

          @if (pages.error(); as problem) {
            <hx-error [title]="problem.title" [detail]="problem.detail">
              <button type="button" class="ghost compact" (click)="pages.reload()">Tentar de novo</button>
            </hx-error>
          } @else if (pageList().length > 0) {
            <nav class="cluster pager" aria-label="Páginas do documento">
              <button type="button" class="ghost compact" [disabled]="pageIndex() === 0" (click)="goPage(pageIndex() - 1)">Anterior</button>
              <span class="mono">Página {{ currentPage()?.page_number }} de {{ pageList().length }}</span>
              <button type="button" class="ghost compact" [disabled]="pageIndex() >= pageList().length - 1" (click)="goPage(pageIndex() + 1)">Próxima</button>
              @if (currentPage()?.from_ocr) {
                <hx-badge [label]="'Página lida por OCR' + (confidence(currentPage()?.ocr_confidence) ? ' · ' + confidence(currentPage()?.ocr_confidence) : '')" state="warn" />
              }
            </nav>
            @if (currentPage()?.text === null) {
              <hx-empty label="Texto expurgado" message="O texto desta página foi apagado junto com o original, ao fim do prazo de retenção." />
            } @else {
              <pre class="page" tabindex="0" [attr.aria-label]="'Texto da página ' + currentPage()?.page_number">@for (segment of segments(); track $index) {@if (segment.extraction; as e) {<mark
                    [class]="'m-' + e.status" [class.sel]="selected() === e.id" [title]="kind(e.kind) + ' · ' + statusLabel(e.status)"
                    (click)="select(e)">{{ segment.text }}</mark>} @else {{{ segment.text }}}}</pre>
              <p class="micro">Os termos destacados são as extrações desta página. Clique em um destaque para ver a extração.</p>
            }
          } @else if (pages.loading()) {
            <hx-skeleton [count]="6" />
          } @else if (v.text_status === 'ready') {
            <hx-empty label="Sem texto" message="A leitura terminou sem nenhuma página de texto." />
          }
        </hx-card>

        <hx-card>
          <header class="cluster head">
            <h2>Extrações da versão {{ v.version }}</h2>
            <hx-segmented [options]="statusFilters" [(value)]="statusFilter" label="Filtrar extrações por estado" />
            @if (d.purged_at === null) {
              <button *hxPermission="'documents.write'" type="button" class="ghost compact" (click)="dialog.set('extraction')">
                Registrar extração manual
              </button>
            }
          </header>
          <p class="micro">
            Sugestão não é fato: nada extraído é usado em contrato, cálculo ou relatório antes de ser confirmado por uma pessoa.
            @if (!canValidate) { Seu papel não valida extrações (exige a permissão de validar contratos). }
          </p>

          @if (extractions.error(); as problem) {
            <hx-error [title]="problem.title" [detail]="problem.detail">
              <button type="button" class="ghost compact" (click)="extractions.reload()">Tentar de novo</button>
            </hx-error>
          } @else if (extractions.value() === undefined) {
            <hx-skeleton [count]="4" />
          } @else {
            <ul class="extractions">
              @for (e of visibleExtractions(); track e.id) {
                <li [class.sel]="selected() === e.id" [attr.id]="'ext-' + e.id">
                  <div class="cluster">
                    <strong>{{ kind(e.kind) }}</strong>
                    @if (value(e); as text) {
                      <span class="mono value">{{ text }}</span>
                    } @else {
                      <span class="micro">sem valor numérico</span>
                    }
                    <hx-badge [label]="statusLabel(e.status)" [state]="accent(e.status)" />
                    @if (e.from_ocr) {
                      <hx-badge [label]="e.ocr_confirmed ? 'OCR conferido' : 'Lido por OCR'" state="warn" />
                    }
                    @if (e.in_use) {
                      <hx-badge label="Usada em cláusula" state="cold" />
                    }
                  </div>
                  <blockquote>{{ e.excerpt }}</blockquote>
                  <p class="micro">
                    @if (e.page_number !== null) {
                      <button type="button" class="link" (click)="select(e)">Página {{ e.page_number }}</button> ·
                    }
                    @if (!e.excerpt_located) { transcrição sem posição na página · }
                    {{ method(e.extraction_method) }}
                    @if (e.extractor_version) { ({{ e.extractor_version }}) }
                    · confiança {{ confidence(e.confidence) ?? 'desconhecida' }}
                    @if (e.created_by) { · registrada por {{ e.created_by.full_name }} }
                  </p>
                  @if (e.reviewed_by) {
                    <p class="micro">
                      {{ statusLabel(e.status) }} por {{ e.reviewed_by.full_name }} em {{ dateTime(e.reviewed_at) }}
                      @if (e.review_note) { — {{ e.review_note }} }
                    </p>
                  }

                  @if (canValidate && d.purged_at === null) {
                    @if (reviewing()?.id === e.id) {
                      <form class="stack review" (submit)="submitReview($event, d, e)" novalidate>
                        <hx-field [label]="reviewing()?.decision === 'confirm' ? 'Observação (opcional)' : 'Motivo'"
                                  [(value)]="reviewNote" [maxlength]="1000" [required]="reviewing()?.decision !== 'confirm'" />
                        @if (reviewing()?.decision === 'confirm' && e.from_ocr) {
                          <hx-checkbox [(checked)]="confirmOcr"
                                       label="Conferi este valor com o documento original (leitura por OCR)" />
                        }
                        @if (reviewError(); as message) {
                          <p class="alert" role="alert">{{ message }}</p>
                        }
                        <div class="cluster">
                          <button type="button" class="ghost compact" (click)="cancelReview()">Cancelar</button>
                          <button type="submit" class="primary compact" [disabled]="reviewSaving() || blocker(e) !== null">
                            {{ reviewSaving() ? 'Registrando…' : decisionLabel(reviewing()?.decision) }}
                          </button>
                          @if (blocker(e); as reason) {
                            <span class="micro">{{ reason }}</span>
                          }
                        </div>
                      </form>
                    } @else {
                      <div class="cluster">
                        @for (decision of decisions(e); track decision) {
                          <button type="button" class="ghost compact" (click)="startReview(e, decision)">{{ decisionLabel(decision) }}</button>
                        } @empty {
                          <span class="micro">Em uso por cláusula contratual: não pode voltar a sugestão.</span>
                        }
                      </div>
                    }
                  }
                </li>
              } @empty {
                <li>
                  <hx-empty label="Nenhuma extração" [message]="emptyExtractions(v)" />
                </li>
              }
            </ul>
          }
        </hx-card>
      }

      @if (canReadLogs) {
        <p class="micro">
          <a [routerLink]="['/logs']" [queryParams]="{ entity_type: 'document', entity_id: d.id }">Ver a trilha de atividades deste documento</a>
        </p>
      }

      @switch (dialog()) {
        @case ('version') {
          <app-document-upload [documentId]="d.id" (closed)="dialog.set(null)" (saved)="onNewVersion($event)" />
        }
        @case ('edit') {
          <app-document-edit [document]="d" (closed)="dialog.set(null)" (saved)="onEdited($event)" />
        }
        @case ('extraction') {
          @if (shown(); as v) {
            <app-extraction-form [documentId]="d.id" [version]="v.version" [textReady]="v.text_status === 'ready'"
                                 [presetPage]="currentPage()?.page_number ?? null"
                                 (closed)="dialog.set(null)" (saved)="onExtractionSaved($event)" />
          }
        }
      }
    } @else if (doc.loading()) {
      <hx-skeleton [count]="6" />
    } @else if (doc.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail">
        <button type="button" class="ghost compact" (click)="doc.reload()">Tentar de novo</button>
      </hx-error>
    } @else {
      <hx-empty label="Documento não encontrado" message="O documento não existe ou está fora do seu escopo." />
    }
  `,
  styles: `
    hx-card {
      display: block;
      margin-bottom: var(--s-4);
    }

    .head {
      margin-bottom: var(--s-3);
    }

    h2 {
      font-size: 16px;
      margin-right: auto;
    }

    ul {
      list-style: none;
      margin: 0;
      padding: 0;
    }

    .versions li,
    .extractions li {
      display: flex;
      gap: var(--s-3);
      align-items: flex-start;
      padding: var(--s-3);
      border-bottom: 1px solid var(--line);
    }

    .extractions li {
      flex-direction: column;
      gap: var(--s-2);
    }

    li.on,
    li.sel {
      background: color-mix(in srgb, var(--fg) 5%, transparent);
    }

    .grow {
      flex: 1;
      min-width: 0;
      overflow-wrap: anywhere;
    }

    .pager {
      margin: var(--s-3) 0;
    }

    .page {
      max-height: 480px;
      overflow: auto;
      padding: var(--s-4);
      border: 1px solid var(--line);
      border-radius: var(--r-input);
      white-space: pre-wrap;
      overflow-wrap: anywhere;
      font-size: 12.5px;
      line-height: 1.7;
      color: var(--fg-body);
    }

    mark {
      cursor: pointer;
      padding: 1px 2px;
      border-radius: 3px;
      color: var(--fg);
      background: color-mix(in srgb, var(--warn) 28%, transparent);
    }

    mark.m-confirmed {
      background: color-mix(in srgb, var(--ok) 28%, transparent);
    }

    mark.sel {
      outline: 2px solid var(--fg);
    }

    blockquote {
      margin: 0;
      padding-left: var(--s-3);
      border-left: 2px solid var(--line);
      font-size: 13px;
      white-space: pre-wrap;
      overflow-wrap: anywhere;
    }

    .value {
      color: var(--fg);
    }

    .link {
      height: auto;
      padding: 0;
      border: 0;
      background: none;
      color: inherit;
      font: inherit;
      text-decoration: underline;
    }

    .review {
      align-self: stretch;
    }
  `,
})
export class DocumentDetail {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  /** Parâmetro de rota `:id`. */
  readonly id = input.required<string>();

  /** `?version=N&page=N`: é o que permite um link de cláusula abrir na página da fonte. */
  protected readonly view = routeFilters({ version: '', page: '' });

  protected readonly canValidate = this.auth.can('contracts.validate');
  protected readonly canReadLogs = this.auth.can('logs.read');
  protected readonly statusFilters = STATUS_FILTERS;

  protected readonly doc = apiResource({
    params: () => this.id(),
    load: (id) => this.api.get<LibraryDocument>(`/documents/${id}`),
  });

  /** Versão em exibição: a da URL, se existir; senão a corrente. */
  protected readonly shown = computed<DocumentVersion | null>(() => {
    const d = this.doc.value();
    if (!d) {
      return null;
    }
    const wanted = Number.parseInt(this.view.value().version, 10);
    return (d.versions ?? []).find((v) => v.version === wanted) ?? d.current ?? null;
  });

  private readonly versionKey = computed(() => {
    const v = this.shown();
    return v ? { id: this.id(), version: v.version } : undefined;
  }, { equal: (a, b) => a?.id === b?.id && a?.version === b?.version });

  protected readonly pages = apiResource({
    params: () => this.versionKey(),
    load: (key) => this.api.get<PagesResult>(`/documents/${key.id}/pages`, { version: key.version }),
  });

  protected readonly extractions = apiResource({
    params: () => this.versionKey(),
    load: (key) => this.api.get<{ data: Extraction[] }>(`/documents/${key.id}/extractions`, { version: key.version }),
  });

  protected readonly pageList = computed(() => this.pages.value()?.pages ?? []);
  protected readonly pageIndex = computed(() => {
    const wanted = Number.parseInt(this.view.value().page, 10);
    const index = this.pageList().findIndex((p) => p.page_number === wanted);
    return index < 0 ? 0 : index;
  });
  protected readonly currentPage = computed(() => this.pageList()[this.pageIndex()] ?? null);

  protected readonly segments = computed<readonly TextSegment[]>(() => {
    const page = this.currentPage();
    return page && page.text !== null ? highlightSegments(page.text, this.extractions.value()?.data ?? [], page.page_number) : [];
  });

  protected readonly statusFilter = signal('');
  protected readonly visibleExtractions = computed(() => {
    const status = this.statusFilter();
    return (this.extractions.value()?.data ?? []).filter((e) => status === '' || e.status === status);
  });

  protected readonly selected = signal<string | null>(null);
  protected readonly dialog = signal<'version' | 'edit' | 'extraction' | null>(null);
  protected readonly downloading = signal(false);
  protected readonly reprocessing = signal(false);

  protected readonly reviewing = signal<{ id: string; decision: ReviewDecision } | null>(null);
  protected readonly reviewNote = signal('');
  protected readonly confirmOcr = signal(false);
  protected readonly reviewSaving = signal(false);
  protected readonly reviewError = signal<string | null>(null);

  protected readonly crumbs = computed<readonly HxCrumb[]>(() => [
    { label: 'Documentos', route: '/documentos' },
    { label: this.doc.value()?.title ?? 'Documento' },
  ]);

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const d = this.doc.value();
    return d
      ? [
          { label: 'Tipo', value: docTypeLabel(d.doc_type) },
          { label: 'Empresa', value: d.company_name },
          { label: 'Cliente', value: d.client_name },
          { label: 'Emissão', value: d.issued_at ? formatDate(d.issued_at) : null },
          { label: 'Competência', value: d.reference_date ? formatDate(d.reference_date) : null },
          { label: 'Conta financeira', value: d.financial_account_name },
          { label: 'Enviado por', value: d.uploaded_by?.full_name, hint: formatDateTime(d.created_at) },
          { label: 'Versão corrente', value: `v${d.current_version}`, mono: true },
          { label: 'Observações', value: d.notes },
        ]
      : [];
  });

  protected readonly typeLabel = docTypeLabel;
  protected readonly textLabel = textStatusLabel;
  protected readonly textAccent = textStatusAccent;
  protected readonly statusDetail = textStatusDetail;
  protected readonly statusLabel = extractionStatusLabel;
  protected readonly accent = extractionAccent;
  protected readonly kind = kindLabel;
  protected readonly method = methodLabel;
  protected readonly value = extractionValue;
  protected readonly confidence = confidenceLabel;
  protected readonly retention = retentionView;
  protected readonly roleLabel = contractRoleLabel;
  protected readonly decisions = decisionsFor;
  protected readonly reprocessable = canReprocess;
  protected readonly bytes = formatBytes;
  protected readonly dateTime = formatDateTime;

  constructor() {
    // Enquanto a leitura do texto está em andamento, a tela consulta de novo sozinha.
    const timer = setInterval(() => {
      if (isReading(this.shown()) && !this.doc.loading() && this.dialog() === null) {
        this.refresh();
      }
    }, POLL_MS);
    inject(DestroyRef).onDestroy(() => clearInterval(timer));

    // Quando a leitura termina, o texto e as sugestões passam a existir: busca os dois.
    let lastStatus: string | undefined;
    effect(() => {
      const status = this.shown()?.text_status;
      if (lastStatus !== undefined && status !== undefined && status !== lastStatus) {
        untracked(() => {
          this.pages.reload();
          this.extractions.reload();
        });
      }
      lastStatus = status;
    });
  }

  protected decisionLabel(decision: ReviewDecision | undefined): string {
    return decision ? DECISION_LABELS[decision] : '';
  }

  protected emptyExtractions(v: DocumentVersion): string {
    if (this.statusFilter() !== '') {
      return 'Nenhuma extração neste estado.';
    }
    if (isReading(v)) {
      return 'A leitura do texto ainda não terminou. As sugestões aparecem quando ela acabar.';
    }
    return v.text_status === 'ready'
      ? 'O extrator por regras não reconheceu valores, percentuais, prazos ou condições neste texto. Registre manualmente o que for relevante.'
      : 'Sem texto lido, não há sugestões automáticas. É possível registrar extrações manualmente, como transcrição.';
  }

  protected pickVersion(d: LibraryDocument, v: DocumentVersion): void {
    this.cancelReview();
    this.selected.set(null);
    this.view.set({ version: v.version === d.current_version ? '' : String(v.version), page: '' });
  }

  protected goPage(index: number): void {
    const page = this.pageList()[index];
    if (page) {
      this.view.set({ page: String(page.page_number) });
    }
  }

  /** Seleciona a extração: leva o texto à página dela e a lista ao item. */
  protected select(e: Extraction): void {
    this.selected.set(e.id);
    if (e.page_number !== null && e.page_number !== this.currentPage()?.page_number) {
      this.view.set({ page: String(e.page_number) });
    }
    if (this.statusFilter() !== '' && this.statusFilter() !== e.status) {
      this.statusFilter.set('');
    }
    queueMicrotask(() => document.getElementById(`ext-${e.id}`)?.scrollIntoView({ block: 'nearest' }));
  }

  protected download(d: LibraryDocument, v: DocumentVersion): void {
    if (this.downloading()) {
      return;
    }
    this.downloading.set(true);
    this.api.downloadAndSave(`/documents/${d.id}/download`, { version: v.version }, v.file_name).subscribe({
      next: () => this.downloading.set(false),
      error: (error: unknown) => {
        this.downloading.set(false);
        this.toast.push(problemOf(error).detail, 'hot');
      },
    });
  }

  protected reprocess(d: LibraryDocument, v: DocumentVersion): void {
    if (this.reprocessing()) {
      return;
    }
    this.reprocessing.set(true);
    this.api.post<ReprocessResult>(`/documents/${d.id}/reprocess`, {}, { query: { version: v.version } }).subscribe({
      next: (result) => {
        this.reprocessing.set(false);
        this.toast.push(
          result.queued
            ? 'A leitura do texto voltou para a fila.'
            : result.new_suggestions > 0
              ? `${result.new_suggestions} sugestão(ões) nova(s). As existentes não foram alteradas.`
              : 'O extrator não encontrou nada novo. Nenhuma extração foi alterada.',
          'ok',
        );
        this.refresh();
        this.extractions.reload();
      },
      error: (error: unknown) => {
        this.reprocessing.set(false);
        this.toast.push(problemOf(error).detail, 'hot');
      },
    });
  }

  protected startReview(e: Extraction, decision: ReviewDecision): void {
    this.reviewing.set({ id: e.id, decision });
    this.reviewNote.set('');
    this.confirmOcr.set(false);
    this.reviewError.set(null);
  }

  protected cancelReview(): void {
    this.reviewing.set(null);
    this.reviewError.set(null);
  }

  protected blocker(e: Extraction): string | null {
    const review = this.reviewing();
    return review
      ? reviewBlocker({ decision: review.decision, note: this.reviewNote(), fromOcr: e.from_ocr, confirmOcr: this.confirmOcr() })
      : null;
  }

  protected submitReview(event: Event, d: LibraryDocument, e: Extraction): void {
    event.preventDefault();
    const review = this.reviewing();
    if (!review || this.reviewSaving() || this.blocker(e) !== null) {
      return;
    }
    const body = reviewBody({ decision: review.decision, note: this.reviewNote(), fromOcr: e.from_ocr, confirmOcr: this.confirmOcr() });
    this.reviewSaving.set(true);
    this.reviewError.set(null);
    this.api.post<Extraction>(`/documents/${d.id}/extractions/${e.id}/validate`, body).subscribe({
      next: (updated) => {
        this.reviewSaving.set(false);
        this.reviewing.set(null);
        this.replaceExtraction(updated);
        this.toast.push(`Extração: ${extractionStatusLabel(updated.status).toLowerCase()}.`, 'ok');
        this.refresh();
      },
      error: (error: unknown) => {
        this.reviewSaving.set(false);
        this.reviewError.set(problemOf(error).detail);
        // 409: outra pessoa decidiu antes. Mostra o estado real.
        if (problemOf(error).status === 409) {
          this.extractions.reload();
        }
      },
    });
  }

  protected onNewVersion(d: LibraryDocument): void {
    this.dialog.set(null);
    this.view.set({ version: '', page: '' });
    this.doc.set(d);
    this.refresh();
  }

  protected onEdited(_: LibraryDocument): void {
    this.dialog.set(null);
    // A resposta do PATCH não traz versões e contratos: recarrega o detalhe completo.
    this.refresh();
  }

  protected onExtractionSaved(e: Extraction): void {
    this.dialog.set(null);
    const current = this.extractions.value();
    this.extractions.set({ data: [...(current?.data ?? []), e] });
    this.selected.set(e.id);
    this.refresh();
  }

  private replaceExtraction(updated: Extraction): void {
    const current = this.extractions.value();
    if (current) {
      this.extractions.set({ data: current.data.map((e) => (e.id === updated.id ? updated : e)) });
    }
  }

  private refresh(): void {
    this.doc.reload();
  }
}
