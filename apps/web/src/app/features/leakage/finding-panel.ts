import { ChangeDetectionStrategy, Component, computed, effect, inject, input, output, signal, untracked } from '@angular/core';
import { RouterLink } from '@angular/router';

import { apiResource, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxCopy,
  HxDrawer,
  HxEmpty,
  HxError,
  HxField,
  HxKeyValue,
  HxKeyValueItem,
  HxMoney,
  HxMoneyInput,
  HxSelect,
  HxSkeleton,
  HxTimeline,
  ToastService,
  formatDate,
  formatDateTime,
} from '../../ui';
import { LeakageApi } from './leakage.api';
import {
  DISMISS_OPTIONS,
  NOT_QUANTIFIED,
  PROOF_KIND_OPTIONS,
  PromoteFailure,
  PromoteForm,
  buildPromoteBody,
  detectorLabel,
  dismissKindLabel,
  eventTimeline,
  formatConfidence,
  promoteFailure,
  promoteFields,
  stageLabel,
  stageState,
  validatePromote,
} from './leakage.logic';
import { FindingDetail, Transition } from './leakage.model';

/**
 * Painel lateral do achado de vazamento: fundamentação, sinais correlatos, registros envolvidos,
 * histórico e a mudança de estágio guiada pelos `transitions` que o servidor devolve.
 *
 * A tela só oferece os destinos de `transitions` e só pede os campos de `requires`. Sem
 * `audits.classify` o bloco de mudança de estágio não existe.
 */
@Component({
  selector: 'app-leakage-finding-panel',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    RouterLink, HxDrawer, HxSkeleton, HxError, HxEmpty, HxBadge, HxMoney, HxKeyValue, HxCopy, HxTimeline, HxField, HxSelect,
    HxMoneyInput,
  ],
  template: `
    <hx-drawer title="Achado de vazamento" (closed)="closed.emit()">
      @if (detail.loading() && !detail.value()) {
        <hx-skeleton [count]="6" />
      } @else if (detail.error(); as problem) {
        @if (problem.status === 404) {
          <hx-empty label="Achado não encontrado" message="O achado não existe ou está fora do seu escopo." />
        } @else {
          <hx-error [title]="problem.title" [detail]="problem.detail">
            <button type="button" class="ghost compact" (click)="detail.reload()">Tentar de novo</button>
          </hx-error>
        }
      } @else if (detail.value(); as f) {
        <div class="stack">
          <h2 class="title">{{ detectorLabel(f.detector_key) }}</h2>
          <div class="cluster">
            <hx-badge [label]="stageLabel(f.stage)" [state]="stageState(f.stage)" />
            @if (f.is_recurring) {
              <hx-badge label="Perda recorrente" state="warn" />
            }
            @if (f.stage === 'dismissed' && f.dismiss_kind) {
              <span class="micro">Descarte: {{ dismissKindLabel(f.dismiss_kind) }}</span>
            }
          </div>

          @if (f.condition_cleared) {
            <p class="alert" role="alert" data-test="condition-cleared">
              A condição que gerou este achado deixou de existir nos dados. Ele foi mantido porque já tinha decisão humana: revise se o
              estágio atual ainda se sustenta.
            </p>
          }

          <section data-test="amounts">
            <p class="eyebrow">Valor do achado</p>
            @if (f.amount === null) {
              <p class="absent" data-test="amount" title="Perda não quantificável com os dados disponíveis: não é zero">{{ notQuantified }}</p>
            } @else {
              <p data-test="amount">
                <hx-money [value]="f.amount" [currency]="f.currency" />
                <hx-badge [label]="f.amount_is_estimate ? 'Estimado' : 'Apurado'" [state]="f.amount_is_estimate ? 'warn' : 'neutral'" />
              </p>
              @if (f.amount_is_estimate) {
                <p class="micro" data-test="estimation-method">
                  Método da estimativa: {{ f.estimation_method || 'não informado' }}
                </p>
              }
            }
            @if (f.stage === 'recovered' || f.recovered_amount !== null) {
              <p class="eyebrow next">Valor recuperado (comprovado)</p>
              <p data-test="recovered">
                <hx-money [value]="f.recovered_amount" [currency]="f.currency" absentReason="Valor recuperado não informado" />
              </p>
            }
          </section>

          <hx-key-value [items]="facts()" [columns]="2" />

          <section>
            <p class="eyebrow">Fundamentação</p>
            <p class="text" data-test="rationale">{{ f.rationale || 'O detector não registrou fundamentação.' }}</p>
          </section>

          <section data-test="signals">
            <p class="eyebrow">Sinais correlatos (detectores agrupados neste achado)</p>
            @for (s of f.signals ?? []; track s.id) {
              <div class="entry">
                <div class="cluster">
                  <strong>{{ detectorLabel(s.detector_key) }}</strong>
                  <hx-badge [label]="s.is_primary ? 'Principal' : 'Correlato'" [state]="s.is_primary ? 'cold' : 'neutral'" />
                  @if (!s.active) {
                    <hx-badge label="Inativo" />
                  }
                </div>
                <p class="micro">
                  v{{ s.detector_version }} · detectado em {{ dateTime(s.detected_at) }} ·
                  @if (s.amount === null) {
                    {{ notQuantified }}
                  } @else {
                    <hx-money [value]="s.amount" [currency]="s.currency" />
                  }
                </p>
                <p class="text">{{ s.rationale }}</p>
              </div>
            } @empty {
              <p class="micro">Nenhum sinal registrado para este achado.</p>
            }
          </section>

          <section data-test="records">
            <p class="eyebrow">Registros envolvidos</p>
            <ul class="plain stack">
              @for (id of f.transaction_ids ?? []; track id) {
                <li><a [routerLink]="['/transacoes', id]">Transação</a> <hx-copy [value]="id" [truncate]="13" /></li>
              }
              @for (id of f.movement_ids ?? []; track id) {
                <li>Movimentação <hx-copy [value]="id" [truncate]="13" /></li>
              }
              @if (f.audit_finding_id; as id) {
                <li><a [routerLink]="['/auditorias/achados', id]">Achado de auditoria de origem</a></li>
              }
              @if (f.recovery_dispute_id; as id) {
                <li><a [routerLink]="['/auditorias/contestacoes', id]">Contestação que registrou a recuperação</a></li>
              }
              @if (f.recovery_transaction_id; as id) {
                <li><a [routerLink]="['/transacoes', id]">Comprovação: transação de crédito</a></li>
              }
              @if (f.recovery_movement_id; as id) {
                <li>Comprovação: movimentação <hx-copy [value]="id" [truncate]="13" /></li>
              }
              @if (f.recovery_document_id; as id) {
                <li><a [routerLink]="['/documentos', id]">Comprovação: documento</a></li>
              }
            </ul>
            @if (!hasRecords()) {
              <p class="micro">Nenhum registro financeiro ligado a este achado.</p>
            }
          </section>

          @if (canClassify) {
            <section data-test="promote">
              <p class="eyebrow">Mudar estágio</p>
              @if (transitions().length === 0) {
                <p class="micro" data-test="no-transitions">{{ noTransitionText() }}</p>
              } @else {
                <div class="cluster" role="group" aria-label="Estágios de destino permitidos">
                  @for (t of transitions(); track t.target_stage) {
                    <button type="button" class="ghost compact" [class.on]="target()?.target_stage === t.target_stage"
                            [attr.aria-pressed]="target()?.target_stage === t.target_stage" [attr.data-target]="t.target_stage" (click)="pick(t)">
                      {{ t.label || stageLabel(t.target_stage) }}
                    </button>
                  }
                </div>
                @if (target(); as t) {
                  <form class="stack next" (submit)="submit($event)" novalidate data-test="promote-form">
                    <p class="micro">
                      De “{{ stageLabel(f.stage) }}” para “{{ t.label || stageLabel(t.target_stage) }}”. A mudança fica registrada com autor, instante e
                      justificativa.
                    </p>
                    @if (fields().amount) {
                      <hx-money-input [label]="fields().amountRequired ? 'Valor estimado' : 'Valor apurado (opcional)'" [currency]="f.currency"
                                      [required]="fields().amountRequired" [(value)]="amount" [error]="shown('amount')"
                                      [hint]="fields().amountRequired ? 'Será sempre exibido como estimado, com o método abaixo.' : 'Se informado, substitui a estimativa pelo valor apurado na análise. Vazio mantém o valor atual.'" />
                    }
                    @if (fields().estimationMethod) {
                      <hx-field label="Método da estimativa" [multiline]="true" [rows]="3" [required]="true" [(value)]="estimationMethod"
                                [error]="shown('estimation_method')" />
                    }
                    @if (fields().dismissKind) {
                      <hx-select label="Tipo de descarte" [required]="true" [options]="dismissOptions" [(value)]="dismissKind"
                                 [error]="shown('dismiss_kind')" />
                    }
                    @if (fields().recovered) {
                      <hx-money-input label="Valor recuperado" [currency]="f.currency" [required]="true" [(value)]="recoveredAmount"
                                      [error]="shown('recovered_amount')" hint="O que foi comprovadamente recebido — nunca uma estimativa." />
                    }
                    @if (fields().proof) {
                      <hx-select label="Comprovação" [required]="true" [allowEmpty]="false" [options]="proofOptions" [(value)]="proofKind" />
                      <hx-field label="Identificador da comprovação" [required]="true" [(value)]="proofId" [error]="shown('proof')"
                                hint="Identificador (UUID) do crédito ou do documento, do mesmo cliente." />
                    }
                    <hx-field label="Justificativa" [multiline]="true" [rows]="3" [required]="true" [(value)]="justification"
                              [error]="shown('justification')" hint="Ao menos 10 caracteres." />
                    @if (failure()?.message; as message) {
                      <p class="alert" role="alert" data-test="promote-error">{{ message }}</p>
                      @if (failure()?.conflict) {
                        <button type="button" class="ghost compact" (click)="reloadAfterConflict()">Recarregar achado</button>
                      }
                    }
                    <div class="cluster">
                      <button type="button" class="ghost" (click)="pick(null)">Cancelar</button>
                      <button type="submit" class="primary" [disabled]="saving()">{{ saving() ? 'Registrando…' : 'Registrar mudança' }}</button>
                    </div>
                  </form>
                }
              }
            </section>
          }

          <section data-test="history">
            <p class="eyebrow">Histórico</p>
            <hx-timeline [events]="timeline()" emptyMessage="Nenhum evento registrado para este achado." />
          </section>
        </div>
      } @else {
        <hx-empty label="Achado não encontrado" message="O achado não existe ou está fora do seu escopo." />
      }
    </hx-drawer>
  `,
  styleUrl: './leakage.css',
})
export class LeakageFindingPanel {
  private readonly api = inject(LeakageApi);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  readonly id = input.required<string>();
  readonly closed = output<void>();
  /** Emitido quando o estágio mudou: indicadores e lista precisam recarregar. */
  readonly changed = output<FindingDetail>();

  protected readonly canClassify = this.auth.can('audits.classify');

  protected readonly detectorLabel = detectorLabel;
  protected readonly stageLabel = stageLabel;
  protected readonly stageState = stageState;
  protected readonly dismissKindLabel = dismissKindLabel;
  protected readonly dateTime = formatDateTime;
  protected readonly notQuantified = NOT_QUANTIFIED;
  protected readonly dismissOptions = DISMISS_OPTIONS;
  protected readonly proofOptions = PROOF_KIND_OPTIONS;

  protected readonly detail = apiResource<FindingDetail, string>({
    params: () => this.id() || undefined,
    load: (id) => this.api.finding(id),
  });

  /** Só os destinos que o servidor devolveu. */
  protected readonly transitions = computed<readonly Transition[]>(() => this.detail.value()?.transitions ?? []);
  protected readonly timeline = computed(() => eventTimeline(this.detail.value()?.events));

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const f = this.detail.value();
    if (!f) {
      return [];
    }
    return [
      { label: 'Cliente', value: f.client_name },
      { label: 'Empresa', value: f.company_name },
      { label: 'Data do fato', value: formatDate(f.occurred_on) },
      { label: 'Confiança do detector', value: formatConfidence(f.confidence) },
      { label: 'Detector', value: `${detectorLabel(f.detector_key)} · v${f.detector_version}` },
      { label: 'Detectado em', value: formatDateTime(f.detected_at) },
      {
        label: 'Estágio desde',
        value: formatDateTime(f.stage_changed_at),
        hint: f.stage_changed_by ? `por ${f.stage_changed_by.full_name}` : 'definido pelo motor de detecção',
      },
      { label: 'Identificador', value: f.id, mono: true, copy: true },
    ];
  });

  protected readonly hasRecords = computed(() => {
    const f = this.detail.value();
    return (
      !!f &&
      ((f.transaction_ids?.length ?? 0) > 0 ||
        (f.movement_ids?.length ?? 0) > 0 ||
        !!f.audit_finding_id ||
        !!f.recovery_dispute_id ||
        !!f.recovery_transaction_id ||
        !!f.recovery_movement_id ||
        !!f.recovery_document_id)
    );
  });

  protected readonly noTransitionText = computed(() => {
    const f = this.detail.value();
    return f && (f.stage === 'disputed' || f.recovery_dispute_id)
      ? 'Este achado integra uma contestação: o estágio é conduzido pela contestação, não por aqui.'
      : 'O servidor não oferece mudança de estágio para este achado no estado atual.';
  });

  // Formulário da mudança de estágio.
  protected readonly target = signal<Transition | null>(null);
  protected readonly justification = signal('');
  protected readonly amount = signal<string | null>(null);
  protected readonly estimationMethod = signal('');
  protected readonly dismissKind = signal('');
  protected readonly recoveredAmount = signal<string | null>(null);
  protected readonly proofKind = signal('transaction');
  protected readonly proofId = signal('');
  protected readonly submitted = signal(false);
  protected readonly saving = signal(false);
  protected readonly failure = signal<PromoteFailure | null>(null);

  protected readonly fields = computed(() => promoteFields(this.target()));

  private readonly form = computed<PromoteForm>(() => ({
    justification: this.justification(),
    amount: this.amount(),
    estimation_method: this.estimationMethod(),
    dismiss_kind: this.dismissKind(),
    recovered_amount: this.recoveredAmount(),
    proof_kind: this.proofKind(),
    proof_id: this.proofId(),
  }));

  private readonly localErrors = computed(() => {
    const target = this.target();
    return target ? validatePromote(this.form(), target) : {};
  });

  constructor() {
    // Trocar de achado descarta o formulário em andamento.
    effect(() => {
      this.id();
      untracked(() => this.pick(null));
    });
  }

  /** Erro de API do campo; erro de tela só depois da primeira tentativa de envio. */
  protected shown(field: string): string | null {
    return this.failure()?.fields[field] ?? (this.submitted() ? (this.localErrors()[field] ?? null) : null);
  }

  protected pick(transition: Transition | null): void {
    this.target.set(transition);
    this.justification.set('');
    this.amount.set(null);
    this.estimationMethod.set('');
    this.dismissKind.set('');
    this.recoveredAmount.set(null);
    this.proofKind.set('transaction');
    this.proofId.set('');
    this.submitted.set(false);
    this.failure.set(null);
  }

  protected reloadAfterConflict(): void {
    this.pick(null);
    this.detail.reload();
  }

  protected submit(event: Event): void {
    event.preventDefault();
    const target = this.target();
    const current = this.detail.value();
    if (!target || !current) {
      return;
    }
    this.submitted.set(true);
    this.failure.set(null);
    if (Object.keys(this.localErrors()).length > 0 || this.saving()) {
      return;
    }
    this.saving.set(true);
    this.api.promote(current.id, buildPromoteBody(this.form(), target)).subscribe({
      next: (fresh) => {
        this.saving.set(false);
        this.detail.set(fresh);
        this.pick(null);
        this.toast.push(`Achado movido para “${stageLabel(fresh.stage)}”.`, 'ok');
        this.changed.emit(fresh);
      },
      error: (error: unknown) => {
        this.saving.set(false);
        this.failure.set(promoteFailure(error, problemOf(error)));
      },
    });
  }
}
