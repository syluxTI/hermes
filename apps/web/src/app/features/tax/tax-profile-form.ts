import { Component, computed, effect, inject, input, output, signal, untracked } from '@angular/core';

import { ApiService, apiResource, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { HxField, HxModal, HxOption, HxSelect, ToastService, formatDate } from '../../ui';
import { FormState, fetchAll } from '../clients/shared';
import {
  DocumentRef,
  ProfileDraft,
  ProfileMode,
  REGIME_OPTIONS,
  TaxProfile,
  emptyProfileDraft,
  profileBody,
  profileDraftErrors,
  profileDraftOf,
} from './tax.models';

const TITLES: Readonly<Record<ProfileMode, string>> = {
  create: 'Primeiro perfil tributário',
  supersede: 'Nova versão do perfil',
  correct: 'Corrigir versão do perfil',
};

/**
 * Registro de perfil tributário: primeira versão, nova vigência (sucede a anterior) ou correção de
 * uma versão. O regime nunca vem preenchido por presunção: sem versão anterior, nasce "não definido".
 */
@Component({
  selector: 'app-tax-profile-form',
  imports: [HxModal, HxField, HxSelect],
  template: `
    <hx-modal [title]="title()" (closed)="closed.emit()">
      <form class="stack" (submit)="save($event)" novalidate autocomplete="off">
        <p class="micro">
          Empresa: {{ companyName() ?? 'selecionada na tela' }}.
          @switch (mode()) {
            @case ('supersede') { A versão em vigor é encerrada na véspera do início desta; nada é apagado. }
            @case ('correct') { A versão corrigida continua no histórico, marcada como substituída. }
            @default { O regime só é definido com declaração do cliente e documento de origem. }
          }
        </p>

        <div class="form-grid">
          <hx-select label="Regime tributário" [options]="regimes" [(value)]="regime" [allowEmpty]="false"
                     [error]="err('regime')" hint="Escolha conforme o documento de origem. O Hermes não presume regime." />
          <hx-field label="Início da vigência" type="date" [(value)]="effectiveFrom" [required]="true" [error]="err('effective_from')" />
          <hx-field label="Fim da vigência" type="date" [(value)]="effectiveTo" [error]="err('effective_to')"
                    hint="Vazio: vigência sem data final." />
        </div>

        <fieldset class="stack">
          <legend class="eyebrow">Origem da informação</legend>
          <hx-field label="Declarado por" [(value)]="declaredByName" [maxlength]="200" [required]="regime() !== 'undefined'"
                    [error]="err('declared_by_name')" hint="Pessoa do cliente (ou contador responsável) que declarou o regime." />
          @if (canReadDocuments) {
            <hx-select label="Documento de origem" [options]="documentOptions()" [loading]="documents.loading()"
                       [(value)]="sourceDocumentId" [required]="regime() !== 'undefined'" placeholder="Nenhum"
                       [error]="err('source_document_id')" [hint]="documentHint()"
                       emptyHint="Nenhum documento desta empresa. Envie o documento em Documentos antes de definir o regime." />
          } @else {
            <p class="alert warn" role="note">
              Seu papel não lista documentos, então não é possível escolher o documento de origem.
              Sem ele, o regime só pode ser registrado como não definido.
            </p>
          }
          <hx-field label="Motivo deste registro" [(value)]="reason" [multiline]="true" [rows]="2" [required]="true"
                    [maxlength]="1000" [error]="err('reason')" />
        </fieldset>

        <fieldset class="stack">
          <legend class="eyebrow">Cadastro fiscal</legend>
          <div class="form-grid">
            <hx-field label="CNAE principal" [(value)]="mainCnae" [maxlength]="10" inputmode="numeric" [error]="err('main_cnae')" />
            <hx-field label="CNAEs secundários" [(value)]="secondaryCnaes" [error]="err('secondary_cnaes')" hint="Separe por vírgula." />
            <hx-field label="Inscrição estadual" [(value)]="stateRegistration" [maxlength]="30" [error]="err('state_registration')" />
            <hx-field label="Inscrição municipal" [(value)]="municipalRegistration" [maxlength]="30" [error]="err('municipal_registration')" />
            <hx-field label="UF do ICMS" [(value)]="icmsState" [maxlength]="2" [error]="err('icms_state')" />
            <hx-field label="Município do ISS (IBGE)" [(value)]="issMunicipality" [maxlength]="7" inputmode="numeric" [error]="err('iss_municipality')" />
          </div>
          <hx-field label="Classificações fiscais" [(value)]="classifications" [error]="err('classifications')" hint="Separe por vírgula." />
          <hx-field label="Observações sobre retenções" [(value)]="withholdingNotes" [multiline]="true" [rows]="2"
                    [maxlength]="2000" [error]="err('withholding_notes')" />
        </fieldset>

        @if (message(); as text) {
          <p class="alert" role="alert">{{ text }}</p>
        }
        <div class="cluster">
          <button type="button" class="ghost" (click)="closed.emit()">Cancelar</button>
          <button type="submit" class="primary" [disabled]="form.saving()">{{ form.saving() ? 'Salvando…' : 'Registrar' }}</button>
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
export class TaxProfileForm {
  private readonly api = inject(ApiService);
  private readonly toast = inject(ToastService);
  private readonly auth = inject(AuthService);

  readonly companyId = input.required<string>();
  readonly companyName = input<string | null>(null);
  readonly mode = input.required<ProfileMode>();
  /** Versão de partida: a corrigida (correção) ou a vigente (sucessão). */
  readonly base = input<TaxProfile | null>(null);
  readonly closed = output<void>();
  readonly saved = output<TaxProfile>();

  protected readonly form = new FormState();
  protected readonly regimes = REGIME_OPTIONS;
  protected readonly canReadDocuments = this.auth.can('documents.read');

  protected readonly regime = signal('undefined');
  protected readonly effectiveFrom = signal('');
  protected readonly effectiveTo = signal('');
  protected readonly mainCnae = signal('');
  protected readonly secondaryCnaes = signal('');
  protected readonly stateRegistration = signal('');
  protected readonly municipalRegistration = signal('');
  protected readonly icmsState = signal('');
  protected readonly issMunicipality = signal('');
  protected readonly classifications = signal('');
  protected readonly withholdingNotes = signal('');
  protected readonly declaredByName = signal('');
  protected readonly reason = signal('');
  protected readonly sourceDocumentId = signal('');

  protected readonly documents = apiResource({
    params: () => (this.canReadDocuments ? this.companyId() : undefined),
    load: (companyId: string) => fetchAll<DocumentRef>(this.api, '/documents', { company_id: companyId }),
  });

  protected readonly documentOptions = computed<readonly HxOption[]>(() =>
    (this.documents.value()?.items ?? [])
      .filter((doc) => doc.purged_at === null)
      .map((doc) => ({ value: doc.id, label: doc.issued_at ? `${doc.title} · ${formatDate(doc.issued_at)}` : doc.title })),
  );

  protected readonly documentHint = computed(() => {
    const problem = this.documents.error();
    if (problem) {
      return `Não foi possível carregar os documentos: ${problem.detail}`;
    }
    return this.documents.value()?.truncated
      ? 'A lista mostra só os primeiros documentos da empresa; há mais no servidor.'
      : 'Documento já enviado em Documentos que comprova a declaração.';
  });

  protected readonly title = computed(() => TITLES[this.mode()]);

  protected readonly draft = computed<ProfileDraft>(() => ({
    mode: this.mode(),
    companyId: this.companyId(),
    targetId: this.mode() === 'correct' ? (this.base()?.id ?? '') : '',
    regime: this.regime(),
    effectiveFrom: this.effectiveFrom(),
    effectiveTo: this.effectiveTo(),
    mainCnae: this.mainCnae(),
    secondaryCnaes: this.secondaryCnaes(),
    stateRegistration: this.stateRegistration(),
    municipalRegistration: this.municipalRegistration(),
    icmsState: this.icmsState(),
    issMunicipality: this.issMunicipality(),
    classifications: this.classifications(),
    withholdingNotes: this.withholdingNotes(),
    declaredByName: this.declaredByName(),
    reason: this.reason(),
    sourceDocumentId: this.sourceDocumentId(),
  }));

  private readonly errors = computed(() =>
    profileDraftErrors(this.draft(), this.mode() === 'supersede' ? (this.base()?.effective_from ?? null) : null),
  );

  protected readonly message = computed(() => {
    const problem = this.form.problem();
    if (!problem) {
      return null;
    }
    return this.form.hasFieldErrors() && problem.status === 422 ? 'Revise os campos destacados.' : problem.detail;
  });

  private filled = false;

  constructor() {
    effect(() => {
      const base = this.base();
      const mode = this.mode();
      untracked(() => this.fill(base ? profileDraftOf(base, mode) : emptyProfileDraft(this.companyId(), mode)));
    });
  }

  private fill(draft: ProfileDraft): void {
    if (this.filled) {
      return;
    }
    this.filled = true;
    this.regime.set(draft.regime);
    this.effectiveFrom.set(draft.effectiveFrom);
    this.effectiveTo.set(draft.effectiveTo);
    this.mainCnae.set(draft.mainCnae);
    this.secondaryCnaes.set(draft.secondaryCnaes);
    this.stateRegistration.set(draft.stateRegistration);
    this.municipalRegistration.set(draft.municipalRegistration);
    this.icmsState.set(draft.icmsState);
    this.issMunicipality.set(draft.issMunicipality);
    this.classifications.set(draft.classifications);
    this.withholdingNotes.set(draft.withholdingNotes);
    this.declaredByName.set(draft.declaredByName);
    this.sourceDocumentId.set(draft.sourceDocumentId);
  }

  protected err(field: string): string | null {
    return this.form.fieldError(field, this.errors()[field]);
  }

  protected save(event: Event): void {
    event.preventDefault();
    if (!this.form.begin(Object.keys(this.errors()).length === 0)) {
      return;
    }
    this.api.post<TaxProfile>('/tax/profiles', profileBody(this.draft())).subscribe({
      next: (profile) => {
        this.form.saving.set(false);
        this.toast.push('Perfil tributário registrado.', 'ok');
        this.saved.emit(profile);
      },
      error: (error: unknown) => this.form.fail(problemOf(error)),
    });
  }
}
