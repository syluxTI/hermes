import { Component, computed, effect, inject, input, output, signal, untracked } from '@angular/core';

import { ApiProblem, ApiService, apiResource, newIdempotencyKey, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { HxField, HxModal, HxMoneyInput, HxOption, HxSegmented, HxSelect, ToastService, formatDate } from '../../ui';
import { FormState } from '../clients/shared';
import {
  CLAUSE_TYPE_OPTIONS,
  Clause,
  ClauseDraft,
  ClauseFormMode,
  Contract,
  EMPTY_CLAUSE_DRAFT,
  Extraction,
  UNIT_OPTIONS,
  clauseBody,
  clauseDraftErrors,
  clauseDraftOf,
  clauseTypeLabel,
  draftFromExtraction,
  extractionLabel,
  periodLabel,
  unitFamily,
} from './contract.models';

const TITLES: Readonly<Record<ClauseFormMode, string>> = {
  create: 'Nova cláusula',
  supersede: 'Nova versão: suceder no tempo',
  correct: 'Nova versão: corrigir',
};

/** Documentos do contrato e dos aditivos, sem repetição: é deles que saem as extrações. */
export function sourceDocuments(contract: Contract): HxOption[] {
  const seen = new Set<string>();
  const out: HxOption[] = [];
  const add = (id: string | null, label: string): void => {
    if (id && !seen.has(id)) {
      seen.add(id);
      out.push({ value: id, label });
    }
  };
  add(contract.document_id, `Contrato · ${contract.document?.title ?? 'documento de origem'}`);
  for (const amendment of contract.amendments ?? []) {
    add(amendment.document_id, `Aditivo nº ${amendment.number} · ${amendment.document?.title ?? amendment.title}`);
  }
  return out;
}

/** Mensagem geral da recusa; a sobreposição de vigência (409) ganha explicação própria. */
export function clauseFailureMessage(problem: ApiProblem): string | null {
  if (problem.status === 409) {
    return problem.detail;
  }
  return Object.keys(problem.fields).length > 0 ? 'Revise os campos destacados.' : problem.detail;
}

/**
 * Criação de cláusula e de nova versão (sucessão ou correção). Uma versão nunca é editada: o
 * formulário sempre grava uma linha nova, que nasce aguardando validação humana.
 */
@Component({
  selector: 'app-clause-form',
  imports: [HxModal, HxField, HxSelect, HxSegmented, HxMoneyInput],
  template: `
    <hx-modal [title]="title()" (closed)="closed.emit()">
      <form class="stack" (submit)="save($event)" novalidate autocomplete="off">
        @if (clause(); as current) {
          <p class="micro">
            {{ typeLabel(current.clause_type) }} · versão {{ current.version }} · {{ period(current.valid_from, current.valid_to) }}.
            @if (mode() === 'supersede') {
              A versão atual é encerrada na véspera da data informada e continua valendo para os fatos anteriores.
            } @else {
              A versão atual deixa de valer em todo o período e fica no histórico como substituída.
            }
            Quem usou a versão atual é avisado.
          </p>
        }

        @if (canExtract()) {
          <hx-segmented label="Origem do valor" [options]="sources" [(value)]="source" />
        }
        @if (source() === 'extraction') {
          <hx-select label="Documento" [options]="docOptions()" [(value)]="sourceDocument" placeholder="Escolha o documento"
                     emptyHint="O contrato e seus aditivos não têm documento vinculado." />
          @if (sourceDocument()) {
            <hx-select label="Extração validada" [options]="extractionOptions()" [loading]="extractions.loading()"
                       [value]="extractionId()" (valueChange)="pickExtraction($event)" placeholder="Escolha a extração"
                       [error]="err('extraction_id')" [hint]="extractions.error()?.detail ?? null"
                       emptyHint="Este documento não tem extração confirmada. Confirme a extração na tela do documento." />
          }
          @if (picked(); as e) {
            <blockquote class="excerpt">
              <span class="micro">Trecho{{ e.page_number !== null ? ' · página ' + e.page_number : '' }}{{ e.from_ocr ? ' · lido por OCR' : '' }}</span>
              {{ e.excerpt }}
            </blockquote>
          }
        }

        <div class="form-grid">
          @if (mode() === 'create') {
            <hx-select label="Tipo de cláusula" [options]="types" [(value)]="clauseType" [required]="true"
                       placeholder="Escolha o tipo" [error]="err('clause_type')" />
          }
          <hx-field label="Rótulo" [(value)]="label" [required]="true" [maxlength]="200" [error]="err('label')" />
        </div>

        <div class="form-grid">
          <hx-select label="Unidade" [options]="units" [(value)]="unit" [required]="true" placeholder="Escolha a unidade"
                     [error]="err('unit')" />
          @switch (family()) {
            @case ('percent') {
              <hx-field label="Percentual" [(value)]="rate" [required]="true" inputmode="decimal" [error]="err('value_rate')"
                        hint="Em pontos percentuais: 2,49 significa 2,49%." />
            }
            @case ('currency') {
              <hx-money-input label="Valor" [(value)]="amount" [currency]="currency()" [required]="true" [error]="err('value_amount')" />
              <hx-field label="Moeda" [(value)]="currency" [maxlength]="3" [required]="true" [error]="err('value_currency')" />
            }
            @case ('quantity') {
              <hx-field label="Quantidade" [(value)]="quantity" [required]="true" inputmode="numeric" [error]="err('value_quantity')" />
            }
          }
        </div>
        <hx-field [label]="family() === 'text' ? 'Condição' : 'Condições adicionais'" [(value)]="terms" [multiline]="true" [rows]="2"
                  [required]="family() === 'text'" [error]="err('terms')" />

        <fieldset class="stack">
          <legend class="eyebrow">Aplica-se a</legend>
          <div class="form-grid">
            <hx-field label="Modalidade" [(value)]="modality" [maxlength]="60" [error]="err('modality')" hint="Vazio: qualquer." />
            <hx-field label="Bandeira" [(value)]="brand" [maxlength]="60" [error]="err('brand')" hint="Vazio: qualquer." />
            <hx-field label="Parcelas (mínimo)" [(value)]="installmentsMin" inputmode="numeric" [error]="err('installments_min')" />
            <hx-field label="Parcelas (máximo)" [(value)]="installmentsMax" inputmode="numeric" [error]="err('installments_max')" />
          </div>
        </fieldset>

        <div class="form-grid">
          <hx-field [label]="mode() === 'supersede' ? 'Vale a partir de' : 'Início da vigência'" type="date" [(value)]="validFrom"
                    [required]="true" [error]="err('valid_from')" />
          <hx-field label="Fim da vigência" type="date" [(value)]="validTo" [error]="err('valid_to')" hint="Vazio: sem fim definido." />
          <hx-select label="Aditivo" [options]="amendmentOptions()" [(value)]="amendmentId" placeholder="Nenhum"
                     [error]="err('amendment_id')" emptyHint="Nenhum aditivo registrado." />
        </div>

        @if (source() === 'manual') {
          <fieldset class="stack">
            <legend class="eyebrow">Fonte no documento</legend>
            <div class="form-grid">
              <hx-select label="Documento" [options]="docOptions()" [(value)]="documentId" placeholder="Nenhum"
                         [error]="err('document_id')" emptyHint="O contrato e seus aditivos não têm documento vinculado." />
              <hx-field label="Página" [(value)]="pageNumber" inputmode="numeric" [error]="err('page_number')" />
            </div>
            <hx-field label="Trecho do documento" [(value)]="textExcerpt" [multiline]="true" [rows]="2" [error]="err('text_excerpt')" />
          </fieldset>
        }

        @if (mode() !== 'create') {
          <hx-field label="Motivo da nova versão" [(value)]="changeReason" [multiline]="true" [rows]="2" [required]="true"
                    [error]="err('change_reason')" />
        }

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
  styles: `
    fieldset {
      border: 0;
      padding: 0;
      margin: 0;
      min-width: 0;
    }

    .excerpt {
      margin: 0;
      padding: var(--s-3) var(--s-4);
      border-left: 2px solid var(--line-strong, var(--line));
      color: var(--fg-body);
      white-space: pre-wrap;
    }

    .excerpt .micro {
      display: block;
      margin-bottom: var(--s-1);
    }
  `,
})
export class ClauseForm {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  readonly contract = input.required<Contract>();
  readonly mode = input<ClauseFormMode>('create');
  /** Versão de partida, nas novas versões. */
  readonly clause = input<Clause | null>(null);
  /** Aditivo já escolhido (fluxo "substituir cláusula a partir do aditivo"). */
  readonly amendment = input<string | null>(null);
  readonly closed = output<void>();
  readonly saved = output<Clause>();

  protected readonly form = new FormState();
  protected readonly types = CLAUSE_TYPE_OPTIONS;
  protected readonly units = UNIT_OPTIONS;
  protected readonly typeLabel = clauseTypeLabel;
  protected readonly period = periodLabel;
  protected readonly sources: readonly HxOption[] = [
    { value: 'extraction', label: 'Extração validada' },
    { value: 'manual', label: 'Registro manual' },
  ];

  protected readonly source = signal('manual');
  protected readonly sourceDocument = signal('');
  protected readonly extractionId = signal('');

  protected readonly clauseType = signal('');
  protected readonly label = signal('');
  protected readonly modality = signal('');
  protected readonly brand = signal('');
  protected readonly installmentsMin = signal('');
  protected readonly installmentsMax = signal('');
  protected readonly unit = signal('');
  protected readonly rate = signal('');
  protected readonly amount = signal<string | null>(null);
  protected readonly currency = signal('BRL');
  protected readonly quantity = signal('');
  protected readonly terms = signal('');
  protected readonly validFrom = signal('');
  protected readonly validTo = signal('');
  protected readonly amendmentId = signal('');
  protected readonly documentId = signal('');
  protected readonly pageNumber = signal('');
  protected readonly textExcerpt = signal('');
  protected readonly changeReason = signal('');

  private loaded = false;
  private readonly idempotencyKey = newIdempotencyKey();

  protected readonly title = computed(() => TITLES[this.mode()]);
  protected readonly family = computed(() => unitFamily(this.unit()));
  protected readonly docOptions = computed(() => sourceDocuments(this.contract()));
  /** Extrações são lidas da biblioteca de documentos: exigem `documents.read` e algum documento vinculado. */
  protected readonly canExtract = computed(() => this.auth.can('documents.read') && this.docOptions().length > 0);

  protected readonly amendmentOptions = computed<readonly HxOption[]>(() =>
    (this.contract().amendments ?? []).map((a) => ({
      value: a.id,
      label: `Aditivo nº ${a.number} · ${a.title} · desde ${formatDate(a.effective_from)}`,
    })),
  );

  protected readonly extractions = apiResource({
    params: () => (this.source() === 'extraction' && this.sourceDocument() ? this.sourceDocument() : undefined),
    load: (documentId: string) =>
      this.api.get<{ data: Extraction[] }>(`/documents/${documentId}/extractions`, { status: 'confirmed' }),
  });

  protected readonly extractionOptions = computed<readonly HxOption[]>(() =>
    (this.extractions.value()?.data ?? []).map((e) => ({ value: e.id, label: extractionLabel(e) })),
  );

  protected readonly picked = computed(
    () => (this.extractions.value()?.data ?? []).find((e) => e.id === this.extractionId()) ?? null,
  );

  protected readonly draft = computed<ClauseDraft>(() => {
    const fromExtraction = this.source() === 'extraction';
    return {
      clauseType: this.clauseType(),
      label: this.label(),
      modality: this.modality(),
      brand: this.brand(),
      installmentsMin: this.installmentsMin(),
      installmentsMax: this.installmentsMax(),
      unit: this.unit(),
      rate: this.rate(),
      amount: this.amount(),
      currency: this.currency(),
      quantity: this.quantity(),
      terms: this.terms(),
      validFrom: this.validFrom(),
      validTo: this.validTo(),
      amendmentId: this.amendmentId(),
      extractionId: fromExtraction ? this.extractionId() : '',
      documentId: fromExtraction ? '' : this.documentId(),
      pageNumber: fromExtraction ? '' : this.pageNumber(),
      textExcerpt: fromExtraction ? '' : this.textExcerpt(),
      changeReason: this.changeReason(),
    };
  });

  private readonly errors = computed(() => {
    const errors = clauseDraftErrors(this.draft(), this.mode(), this.clause());
    if (this.source() === 'extraction' && this.extractionId() === '') {
      errors['extraction_id'] = 'Escolha a extração validada, ou mude a origem para registro manual.';
    }
    return errors;
  });

  protected readonly message = computed(() => {
    const problem = this.form.problem();
    return problem ? clauseFailureMessage(problem) : null;
  });

  constructor() {
    effect(() => {
      const clause = this.clause();
      const mode = this.mode();
      const amendment = this.amendment();
      untracked(() => this.fill(clause, mode, amendment));
    });
  }

  private fill(clause: Clause | null, mode: ClauseFormMode, amendment: string | null): void {
    if (this.loaded) {
      return;
    }
    this.loaded = true;
    const draft = clause ? clauseDraftOf(clause, mode) : EMPTY_CLAUSE_DRAFT;
    this.apply(draft);
    this.label.set(draft.label);
    this.modality.set(draft.modality);
    this.brand.set(draft.brand);
    this.installmentsMin.set(draft.installmentsMin);
    this.installmentsMax.set(draft.installmentsMax);
    this.validFrom.set(draft.validFrom);
    this.validTo.set(draft.validTo);
    this.documentId.set(draft.documentId);
    this.pageNumber.set(draft.pageNumber);
    this.textExcerpt.set(draft.textExcerpt);
    this.amendmentId.set(amendment ?? '');
    const chosen = (this.contract().amendments ?? []).find((a) => a.id === amendment);
    if (chosen) {
      // Cláusula trazida por aditivo: a vigência e o documento sugeridos são os do aditivo.
      if (mode !== 'correct') {
        this.validFrom.set(chosen.effective_from);
      }
      this.sourceDocument.set(chosen.document_id ?? '');
    }
    // Versão que já veio de uma extração segue apontando para ela, até a pessoa escolher outra.
    if (clause?.extraction_id && clause.document_id && this.canExtract()) {
      this.source.set('extraction');
      this.sourceDocument.set(clause.document_id);
      this.extractionId.set(clause.extraction_id);
    }
  }

  /** Campos que uma extração preenche: tipo, unidade e valor. */
  private apply(draft: ClauseDraft): void {
    this.clauseType.set(draft.clauseType);
    this.unit.set(draft.unit);
    this.rate.set(draft.rate);
    this.amount.set(draft.amount);
    this.currency.set(draft.currency);
    this.quantity.set(draft.quantity);
    this.terms.set(draft.terms);
  }

  protected pickExtraction(id: string): void {
    this.extractionId.set(id);
    const extraction = (this.extractions.value()?.data ?? []).find((e) => e.id === id);
    if (extraction) {
      this.apply(draftFromExtraction(extraction, this.draft()));
    }
  }

  protected err(field: string): string | null {
    return this.form.fieldError(field, this.errors()[field]);
  }

  protected save(event: Event): void {
    event.preventDefault();
    if (!this.form.begin(Object.keys(this.errors()).length === 0)) {
      return;
    }
    const mode = this.mode();
    const current = this.clause();
    const path = mode === 'create' || !current ? `/contracts/${this.contract().id}/clauses` : `/clauses/${current.id}/versions`;
    this.api.post<Clause>(path, clauseBody(this.draft(), mode), { idempotencyKey: this.idempotencyKey }).subscribe({
      next: (clause) => {
        this.form.saving.set(false);
        this.toast.push(mode === 'create' ? 'Cláusula registrada. Aguarda validação.' : 'Nova versão registrada. Aguarda validação.', 'ok');
        this.saved.emit(clause);
      },
      error: (error: unknown) => this.form.fail(problemOf(error)),
    });
  }
}
