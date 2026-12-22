import { Component, computed, effect, inject, input, output, signal, untracked } from '@angular/core';

import { ApiService, problemOf } from '../../core/api';
import { HxCheckbox, HxField, HxModal, HxSelect, ToastService } from '../../ui';
import { FormState } from '../clients/shared';
import {
  BASE_OPTIONS,
  DEFINED_REGIME_OPTIONS,
  RuleDraft,
  RuleMode,
  SCOPE_OPTIONS,
  SOURCE_OPTIONS,
  TAX_TYPE_OPTIONS,
  TaxRule,
  emptyRuleDraft,
  ruleBody,
  ruleDraftErrors,
  ruleDraftOf,
} from './tax.models';

const TITLES: Readonly<Record<RuleMode, string>> = {
  create: 'Nova regra tributária',
  supersede: 'Nova versão da regra (sucede a vigência)',
  correct: 'Corrigir esta versão da regra',
};

/**
 * Cadastro de regra e de nova versão. Nada vem preenchido por conta do sistema: cada campo é
 * transcrito da fonte oficial por quem cadastra, e a versão nasce "não verificada".
 */
@Component({
  selector: 'app-tax-rule-form',
  imports: [HxModal, HxField, HxSelect, HxCheckbox],
  template: `
    <hx-modal [title]="title()" (closed)="closed.emit()">
      <form class="stack" (submit)="save($event)" novalidate autocomplete="off">
        <p class="alert warn" role="note">
          Transcreva da publicação oficial. O Hermes não confere o conteúdo com a fonte: a regra nasce não verificada
          e só entra em cálculo depois que alguém com permissão a verificar.
        </p>

        @if (mode() === 'create') {
          <hx-field label="Identificador" [(value)]="ruleKey" [required]="true" [maxlength]="80" [error]="err('rule_key')"
                    hint="Chave estável da regra entre versões. Letras minúsculas, dígitos, ponto, hífen ou sublinhado." />
        } @else {
          <p class="micro">Regra <span class="mono">{{ base()?.rule_key }}</span>, a partir da versão {{ base()?.version }}.</p>
          <hx-field label="Motivo da alteração" [(value)]="changeReason" [multiline]="true" [rows]="2" [required]="true"
                    [maxlength]="1000" [error]="err('change_reason')" />
        }

        <hx-field label="Título" [(value)]="ruleTitle" [required]="true" [maxlength]="300" [error]="err('title')" />
        <hx-field label="Dispositivo legal" [(value)]="legalCitation" [required]="true" [maxlength]="500" [error]="err('legal_citation')"
                  hint="Norma, número, ano e artigo, como publicado." />
        <hx-field label="Resumo" [(value)]="summary" [multiline]="true" [rows]="3" [required]="true" [maxlength]="4000" [error]="err('summary')" />

        <div class="form-grid">
          <hx-select label="Tributo" [options]="taxTypes" [(value)]="taxType" [required]="true" placeholder="Escolha" [error]="err('tax_type')" />
          <hx-select label="Abrangência" [options]="scopes" [(value)]="scope" [required]="true" placeholder="Escolha" [error]="err('scope')" />
          @if (scope() === 'state' || scope() === 'municipal') {
            <hx-field [label]="scope() === 'state' ? 'UF' : 'Município (código IBGE)'" [(value)]="scopeCode" [required]="true"
                      [maxlength]="7" [error]="err('scope_code')" />
          }
        </div>

        <fieldset class="stack">
          <legend class="eyebrow">Fonte oficial</legend>
          <div class="form-grid">
            <hx-select label="Fonte" [options]="sources" [(value)]="source" [required]="true" placeholder="Escolha" [error]="err('source')" />
            <hx-field label="Publicação" type="date" [(value)]="publishedAt" [required]="true" [error]="err('published_at')" />
          </div>
          <hx-field label="Link oficial" type="url" [(value)]="officialUrl" [required]="true" [maxlength]="2000" [error]="err('official_url')"
                    hint="Endereço https da publicação na própria fonte." />
        </fieldset>

        <fieldset class="stack">
          <legend class="eyebrow">Vigência</legend>
          <div class="form-grid">
            <hx-field label="Vigência inicial" type="date" [(value)]="validFrom" [required]="true" [error]="err('valid_from')" />
            <hx-field label="Vigência final" type="date" [(value)]="validTo" [error]="err('valid_to')" hint="Vazio: sem data final na norma." />
          </div>
          <hx-checkbox label="A norma determina aplicação retroativa" [(checked)]="retroactive" />
          @if (retroactive()) {
            <hx-field label="Dispositivo que determina a retroatividade" [(value)]="retroactiveBasis" [required]="true"
                      [maxlength]="500" [error]="err('retroactive_basis')" />
          }
        </fieldset>

        <fieldset class="stack">
          <legend class="eyebrow">Cálculo de apoio</legend>
          <div class="form-grid">
            <hx-select label="Base de cálculo" [options]="bases" [(value)]="calculationBase" [allowEmpty]="false" [error]="err('calculation_base')" />
            <hx-field label="Alíquota (%)" [(value)]="rate" inputmode="decimal" [maxlength]="14" [error]="err('rate')"
                      hint="Como está na norma, por exemplo 2,49. Vazio: a regra não tem alíquota única." />
          </div>
          <p class="micro">Regimes alcançados (nenhum marcado = todos os regimes definidos):</p>
          <div class="cluster">
            @for (option of regimeOptions; track option.value) {
              <hx-checkbox [label]="option.label" [checked]="regimes().includes(option.value)" (checkedChange)="toggleRegime(option.value, $event)" />
            }
          </div>
          @if (err('applies_to_regimes'); as text) {
            <p class="field-error">{{ text }}</p>
          }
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
export class TaxRuleForm {
  private readonly api = inject(ApiService);
  private readonly toast = inject(ToastService);

  readonly mode = input<RuleMode>('create');
  /** Versão de partida para suceder ou corrigir. */
  readonly base = input<TaxRule | null>(null);
  readonly closed = output<void>();
  readonly saved = output<TaxRule>();

  protected readonly form = new FormState();
  protected readonly scopes = SCOPE_OPTIONS;
  protected readonly taxTypes = TAX_TYPE_OPTIONS;
  protected readonly sources = SOURCE_OPTIONS;
  protected readonly bases = BASE_OPTIONS;
  protected readonly regimeOptions = DEFINED_REGIME_OPTIONS;

  protected readonly ruleKey = signal('');
  protected readonly ruleTitle = signal('');
  protected readonly legalCitation = signal('');
  protected readonly summary = signal('');
  protected readonly scope = signal('');
  protected readonly scopeCode = signal('');
  protected readonly taxType = signal('');
  protected readonly source = signal('');
  protected readonly officialUrl = signal('');
  protected readonly publishedAt = signal('');
  protected readonly validFrom = signal('');
  protected readonly validTo = signal('');
  protected readonly rate = signal('');
  protected readonly calculationBase = signal('none');
  protected readonly regimes = signal<readonly string[]>([]);
  protected readonly retroactive = signal(false);
  protected readonly retroactiveBasis = signal('');
  protected readonly changeReason = signal('');

  protected readonly title = computed(() => TITLES[this.mode()]);

  protected readonly draft = computed<RuleDraft>(() => ({
    mode: this.mode(),
    ruleKey: this.ruleKey(),
    title: this.ruleTitle(),
    legalCitation: this.legalCitation(),
    summary: this.summary(),
    scope: this.scope(),
    scopeCode: this.scopeCode(),
    taxType: this.taxType(),
    source: this.source(),
    officialUrl: this.officialUrl(),
    publishedAt: this.publishedAt(),
    validFrom: this.validFrom(),
    validTo: this.validTo(),
    rate: this.rate(),
    calculationBase: this.calculationBase(),
    regimes: this.regimes(),
    retroactive: this.retroactive(),
    retroactiveBasis: this.retroactiveBasis(),
    changeReason: this.changeReason(),
  }));

  private readonly errors = computed(() =>
    ruleDraftErrors(this.draft(), this.mode() === 'supersede' ? (this.base()?.valid_from ?? null) : null),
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
      untracked(() => this.fill(base && mode !== 'create' ? ruleDraftOf(base, mode) : emptyRuleDraft()));
    });
  }

  private fill(draft: RuleDraft): void {
    if (this.filled) {
      return;
    }
    this.filled = true;
    this.ruleKey.set(draft.ruleKey);
    this.ruleTitle.set(draft.title);
    this.legalCitation.set(draft.legalCitation);
    this.summary.set(draft.summary);
    this.scope.set(draft.scope);
    this.scopeCode.set(draft.scopeCode);
    this.taxType.set(draft.taxType);
    this.source.set(draft.source);
    this.officialUrl.set(draft.officialUrl);
    this.publishedAt.set(draft.publishedAt);
    this.validFrom.set(draft.validFrom);
    this.validTo.set(draft.validTo);
    this.rate.set(draft.rate);
    this.calculationBase.set(draft.calculationBase);
    this.regimes.set(draft.regimes);
    this.retroactive.set(draft.retroactive);
    this.retroactiveBasis.set(draft.retroactiveBasis);
  }

  protected toggleRegime(regime: string, on: boolean): void {
    const rest = this.regimes().filter((item) => item !== regime);
    this.regimes.set(on ? [...rest, regime] : rest);
  }

  protected err(field: string): string | null {
    return this.form.fieldError(field, this.errors()[field]);
  }

  protected save(event: Event): void {
    event.preventDefault();
    if (!this.form.begin(Object.keys(this.errors()).length === 0)) {
      return;
    }
    const base = this.base();
    const path = this.mode() === 'create' || !base ? '/tax/rules' : `/tax/rules/${base.id}/versions`;
    this.api.post<TaxRule>(path, ruleBody(this.draft())).subscribe({
      next: (rule) => {
        this.form.saving.set(false);
        this.toast.push(this.mode() === 'create' ? 'Regra cadastrada como não verificada.' : 'Nova versão registrada como não verificada.', 'ok');
        this.saved.emit(rule);
      },
      error: (error: unknown) => this.form.fail(problemOf(error)),
    });
  }
}
