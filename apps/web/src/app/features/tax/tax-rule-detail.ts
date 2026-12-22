import { Component, computed, effect, inject, input, signal, untracked } from '@angular/core';
import { Router, RouterLink } from '@angular/router';

import { ApiService, Collection, apiResource, problemOf } from '../../core/api';
import {
  HxBadge, HxBreadcrumb, HxCard, HxCrumb, HxEmpty, HxError, HxField, HxModal, HxOption, HxPageHeader, HxPermission, HxSelect,
  HxSkeleton, HxTimeline, HxTimelineEvent, ToastService, formatDateTime,
} from '../../ui';
import { TaxRuleForm } from './tax-rule-form';
import {
  BASE_LABELS, CHANGE_TYPE_LABELS, REGIME_LABELS, RuleField, TAX_TYPE_LABELS, TaxRule, TaxRuleDetailResponse, TaxRuleHistory,
  VERIFICATION_LABELS, diffRules, formatRate, labelOf, twelveFields, validityLabel, verificationState,
} from './tax.models';

const VERIFY_OPTIONS: readonly HxOption[] = [
  { value: 'verified', label: 'Verificada: conferi com a fonte oficial' },
  { value: 'disputed', label: 'Contestada: há divergência a resolver' },
  { value: 'unverified', label: 'Não verificada: retirar a verificação' },
];

/** Detalhe de uma versão de regra: os doze campos, versões e comparação, histórico e ações de escrita. */
@Component({
  selector: 'app-tax-rule-detail',
  imports: [
    RouterLink, HxBreadcrumb, HxPageHeader, HxCard, HxBadge, HxEmpty, HxError, HxSkeleton, HxSelect, HxField, HxModal, HxTimeline,
    HxPermission, TaxRuleForm,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (rule.loading() && !rule.value()) {
      <hx-card><hx-skeleton [count]="6" /></hx-card>
    } @else if (rule.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail" />
      <button type="button" class="ghost compact" (click)="rule.reload()">Tentar de novo</button>
    } @else if (rule.value(); as r) {
      <hx-page-header eyebrow="Regra tributária" [title]="r.title" [lead]="r.legal_citation">
        <span class="cluster">
          <hx-badge [label]="'Versão ' + r.version" state="neutral" />
          <hx-badge [label]="verificationLabel(r.verification_status)" [state]="verificationState(r.verification_status)" />
          @if (r.replaced_at) {
            <hx-badge label="Substituída por correção" state="neutral" />
          } @else if (r.in_force) {
            <hx-badge label="Em vigor hoje" state="ok" />
          } @else {
            <hx-badge label="Fora de vigência hoje" state="warn" />
          }
        </span>
      </hx-page-header>

      @if (r.replaced_at) {
        <p class="alert warn" role="note">
          Esta versão foi substituída por correção em {{ dateTime(r.replaced_at) }} e não entra mais em análise.
          @if (r.replaced_by_id) {
            <a [routerLink]="['/tributacao/regras', r.replaced_by_id]">Abrir a versão que a substituiu</a>.
          }
        </p>
      } @else if (r.verification_status !== 'verified') {
        <p class="alert warn" role="note">
          Regra {{ verificationLabel(r.verification_status).toLowerCase() }}: enquanto não for verificada contra a fonte oficial,
          a análise que a alcançar fica sem conclusão, sem número.
        </p>
      }

      <hx-card>
        <div class="head">
          <h2 class="eyebrow">Os doze campos da regra</h2>
          @if (!r.replaced_at) {
            <span class="cluster" *hxPermission="'tax.write'">
              <button type="button" class="ghost compact" (click)="openVerify(r)">Verificar</button>
              <button type="button" class="ghost compact" (click)="versioning.set('correct')">Corrigir esta versão</button>
              <button type="button" class="primary compact" (click)="versioning.set('supersede')">Nova versão</button>
            </span>
          }
        </div>
        <dl class="fields">
          @for (field of fields(); track field.key) {
            <div>
              <dt class="micro">{{ field.label }}</dt>
              <dd>
                @if (field.key === 'official_url') {
                  <a [href]="field.value" target="_blank" rel="noopener noreferrer">{{ field.value }} ↗</a>
                } @else if (field.key === 'previous_rule_id' && r.previous_rule_id) {
                  <a [routerLink]="['/tributacao/regras', r.previous_rule_id]">{{ field.value }}</a>
                } @else {
                  {{ field.value }}
                }
              </dd>
            </div>
          }
        </dl>
      </hx-card>

      <hx-card>
        <h2 class="eyebrow">Conteúdo</h2>
        <p class="summary">{{ r.summary }}</p>
        <dl class="fields">
          <div><dt class="micro">Tributo</dt><dd>{{ taxLabel(r.tax_type) }}</dd></div>
          <div><dt class="micro">Alíquota</dt><dd>{{ rate(r) ?? 'Sem alíquota registrada' }}</dd></div>
          <div><dt class="micro">Base de cálculo</dt><dd>{{ baseLabel(r.calculation_base) }}</dd></div>
          <div><dt class="micro">Regimes alcançados</dt><dd>{{ regimes(r) }}</dd></div>
          <div><dt class="micro">Retroatividade</dt><dd>{{ r.retroactive ? 'Sim: ' + (r.retroactive_basis ?? '') : 'Não' }}</dd></div>
          <div><dt class="micro">Verificação</dt>
            <dd>
              {{ r.verified_at ? (r.verified_by_name ?? 'ator não registrado') + ', ' + dateTime(r.verified_at) : 'Nenhum ato de verificação' }}
              {{ r.verification_note ? '· ' + r.verification_note : '' }}
            </dd>
          </div>
          <div><dt class="micro">Cadastro</dt><dd>{{ r.created_by_name ?? 'ator não registrado' }}, {{ dateTime(r.created_at) }}</dd></div>
          @if (r.change_reason) {
            <div><dt class="micro">Motivo desta versão</dt><dd>{{ r.change_reason }}</dd></div>
          }
        </dl>
      </hx-card>

      <hx-card>
        <h2 class="eyebrow">Versões desta regra</h2>
        <ul class="versions">
          @for (v of r.versions; track v.id) {
            <li class="head">
              <span>
                @if (v.id === r.id) {
                  <strong>Versão {{ v.version }} (esta)</strong>
                } @else {
                  <a [routerLink]="['/tributacao/regras', v.id]">Versão {{ v.version }}</a>
                }
                · {{ validity(v) }} · {{ changeLabel(v.change_kind) }}
              </span>
              <span class="cluster">
                <hx-badge [label]="verificationLabel(v.verification_status)" [state]="verificationState(v.verification_status)" />
                @if (v.replaced_at) {
                  <hx-badge label="Substituída por correção" state="neutral" />
                } @else if (v.in_force) {
                  <hx-badge label="Em vigor" state="ok" />
                }
              </span>
            </li>
          }
        </ul>

        @if (r.versions.length > 1) {
          <h3 class="eyebrow">Comparar versões</h3>
          <div class="form-grid">
            <hx-select label="De" [options]="versionOptions()" [(value)]="compareFrom" [allowEmpty]="false" />
            <hx-select label="Para" [options]="versionOptions()" [(value)]="compareTo" [allowEmpty]="false" />
          </div>
          @if (diff(); as rows) {
            @if (rows.length === 0) {
              <p class="micro">{{ compareFrom() === compareTo() ? 'Escolha duas versões diferentes.' : 'As duas versões têm o mesmo conteúdo nos campos comparados.' }}</p>
            } @else {
              <table class="diff">
                <thead><tr><th>Campo</th><th>De</th><th>Para</th></tr></thead>
                <tbody>
                  @for (row of rows; track row.field) {
                    <tr><th scope="row">{{ row.label }}</th><td>{{ row.before }}</td><td>{{ row.after }}</td></tr>
                  }
                </tbody>
              </table>
            }
          }
        } @else {
          <p class="micro">Esta regra tem uma única versão; não há o que comparar.</p>
        }
      </hx-card>

      <hx-card>
        <h2 class="eyebrow">Histórico de alterações</h2>
        <hx-timeline [events]="events()" [loading]="history.loading()" [error]="history.error()?.detail ?? null"
                     emptyLabel="Sem histórico" emptyMessage="Nenhuma alteração registrada para esta regra." />
      </hx-card>

      @if (versioning(); as mode) {
        <app-tax-rule-form [mode]="mode" [base]="r" (closed)="versioning.set(null)" (saved)="onVersion($event)" />
      }

      @if (verifying()) {
        <hx-modal title="Verificação da regra" (closed)="verifying.set(false)">
          <form class="stack" (submit)="verify($event, r)" novalidate>
            <p class="micro">
              Verificar é declarar, em seu nome, que o conteúdo cadastrado confere com a publicação oficial.
              O Hermes não faz essa conferência. O ato fica registrado no histórico.
            </p>
            <hx-select label="Status de validação" [options]="verifyOptions" [(value)]="verifyStatus" [allowEmpty]="false" [error]="verifyErrors()['status']" />
            <hx-field label="Observação" [(value)]="verifyNote" [multiline]="true" [rows]="3" [maxlength]="1000"
                      [required]="verifyStatus() !== 'verified'" [error]="verifyErrors()['note']"
                      hint="O que foi conferido e onde. Obrigatória para contestar ou retirar a verificação." />
            @if (verifyProblem(); as text) {
              <p class="alert" role="alert">{{ text }}</p>
            }
            <div class="cluster">
              <button type="button" class="ghost" (click)="verifying.set(false)">Cancelar</button>
              <button type="submit" class="primary" [disabled]="saving()">{{ saving() ? 'Salvando…' : 'Registrar' }}</button>
            </div>
          </form>
        </hx-modal>
      }
    } @else {
      <hx-empty label="Regra não encontrada" message="A regra não existe ou foi aberta por um endereço inválido." />
    }
  `,
  styles: `
    :host {
      display: grid;
      gap: var(--s-4);
    }
    .head {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      justify-content: space-between;
      gap: var(--s-2);
    }
    .fields {
      display: grid;
      grid-template-columns: repeat(auto-fill, minmax(240px, 1fr));
      gap: var(--s-3);
      margin: var(--s-3) 0 0;
    }
    .fields dd {
      margin: 0;
      overflow-wrap: anywhere;
    }
    .summary {
      white-space: pre-line;
    }
    .versions {
      list-style: none;
      margin: var(--s-3) 0;
      padding: 0;
      display: grid;
      gap: var(--s-2);
    }
    .diff {
      width: 100%;
      border-collapse: collapse;
    }
    .diff th,
    .diff td {
      text-align: left;
      vertical-align: top;
      padding: var(--s-2);
      border-top: 1px solid var(--line);
      overflow-wrap: anywhere;
    }
  `,
})
export class TaxRuleDetail {
  private readonly api = inject(ApiService);
  private readonly router = inject(Router);
  private readonly toast = inject(ToastService);

  readonly id = input.required<string>();

  protected readonly rule = apiResource({
    params: () => this.id(),
    load: (id: string) => this.api.get<TaxRuleDetailResponse>(`/tax/rules/${id}`),
  });

  protected readonly history = apiResource({
    params: () => this.id(),
    load: (id: string) => this.api.get<Collection<TaxRuleHistory>>(`/tax/rules/${id}/history`),
  });

  protected readonly versioning = signal<'supersede' | 'correct' | null>(null);
  protected readonly verifying = signal(false);
  protected readonly verifyStatus = signal('verified');
  protected readonly verifyNote = signal('');
  protected readonly verifySubmitted = signal(false);
  protected readonly verifyProblem = signal<string | null>(null);
  protected readonly saving = signal(false);
  protected readonly verifyOptions = VERIFY_OPTIONS;
  protected readonly compareFrom = signal('');
  protected readonly compareTo = signal('');

  protected readonly verificationState = verificationState;

  protected readonly crumbs = computed<readonly HxCrumb[]>(() => [
    { label: 'Tributação', route: '/tributacao' },
    { label: this.rule.value()?.title ?? 'Regra' },
  ]);

  protected readonly fields = computed<readonly RuleField[]>(() => {
    const rule = this.rule.value();
    if (!rule) {
      return [];
    }
    const previous = rule.versions.find((v) => v.id === rule.previous_rule_id) ?? null;
    return twelveFields(rule, previous, this.history.value()?.data.length ?? null);
  });

  protected readonly versionOptions = computed<readonly HxOption[]>(() =>
    (this.rule.value()?.versions ?? []).map((v) => ({
      value: v.id,
      label: `Versão ${v.version} · ${validityLabel(v.valid_from, v.valid_to)}${v.replaced_at ? ' · substituída' : ''}`,
    })),
  );

  protected readonly diff = computed(() => {
    const versions = this.rule.value()?.versions ?? [];
    const before = versions.find((v) => v.id === this.compareFrom());
    const after = versions.find((v) => v.id === this.compareTo());
    return before && after ? diffRules(before, after) : null;
  });

  protected readonly events = computed<readonly HxTimelineEvent[]>(() =>
    (this.history.value()?.data ?? []).map((h) => ({
      id: h.id,
      at: h.changed_at,
      actor: h.changed_by_name,
      action: `${labelOf(CHANGE_TYPE_LABELS, h.change_type)} · versão ${h.version}`,
      detail: h.reason,
      data: { antes: h.before, depois: h.after },
    })),
  );

  protected readonly verifyErrors = computed<Record<string, string>>(() => {
    const errors: Record<string, string> = {};
    if (this.verifySubmitted() && this.verifyStatus() !== 'verified' && this.verifyNote().trim() === '') {
      errors['note'] = 'Explique o motivo para contestar ou retirar a verificação.';
    }
    return errors;
  });

  constructor() {
    // Comparação padrão: a versão anterior contra a que está aberta.
    effect(() => {
      const rule = this.rule.value();
      if (!rule) {
        return;
      }
      untracked(() => {
        this.compareTo.set(rule.id);
        this.compareFrom.set(rule.previous_rule_id ?? rule.versions.find((v) => v.id !== rule.id)?.id ?? rule.id);
      });
    });
  }

  protected verificationLabel(status: string): string {
    return labelOf(VERIFICATION_LABELS, status);
  }

  protected changeLabel(kind: string): string {
    return labelOf(CHANGE_TYPE_LABELS, kind);
  }

  protected taxLabel(type: string): string {
    return labelOf(TAX_TYPE_LABELS, type);
  }

  protected baseLabel(base: string): string {
    return labelOf(BASE_LABELS, base);
  }

  protected rate(rule: TaxRule): string | null {
    return formatRate(rule.rate);
  }

  protected regimes(rule: TaxRule): string {
    return rule.applies_to_regimes.length ? rule.applies_to_regimes.map((r) => labelOf(REGIME_LABELS, r)).join(', ') : 'Todos os regimes definidos';
  }

  protected validity(rule: TaxRule): string {
    return validityLabel(rule.valid_from, rule.valid_to);
  }

  protected dateTime(value: string | null): string {
    return formatDateTime(value);
  }

  protected openVerify(rule: TaxRule): void {
    this.verifyStatus.set(rule.verification_status === 'verified' ? 'disputed' : 'verified');
    this.verifyNote.set('');
    this.verifySubmitted.set(false);
    this.verifyProblem.set(null);
    this.verifying.set(true);
  }

  protected verify(event: Event, rule: TaxRule): void {
    event.preventDefault();
    this.verifySubmitted.set(true);
    if (Object.keys(this.verifyErrors()).length > 0 || this.saving()) {
      return;
    }
    this.saving.set(true);
    this.verifyProblem.set(null);
    this.api.post<TaxRule>(`/tax/rules/${rule.id}/verify`, { status: this.verifyStatus(), note: this.verifyNote().trim() }).subscribe({
      next: () => {
        this.saving.set(false);
        this.verifying.set(false);
        this.toast.push('Verificação registrada.', 'ok');
        this.rule.reload();
        this.history.reload();
      },
      error: (failure: unknown) => {
        this.saving.set(false);
        this.verifyProblem.set(problemOf(failure).detail);
      },
    });
  }

  protected onVersion(created: TaxRule): void {
    this.versioning.set(null);
    void this.router.navigate(['/tributacao/regras', created.id]);
  }
}
