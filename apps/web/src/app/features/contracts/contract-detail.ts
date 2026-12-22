import { Component, computed, inject, input, signal } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiProblem, ApiService, apiResource, newIdempotencyKey, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxBreadcrumb,
  HxCard,
  HxCheckbox,
  HxConfirm,
  HxCrumb,
  HxEmpty,
  HxError,
  HxField,
  HxKeyValue,
  HxKeyValueItem,
  HxKeyValueRow,
  HxModal,
  HxOption,
  HxPageHeader,
  HxPermission,
  HxSection,
  HxSelect,
  HxSkeleton,
  ToastService,
  formatCount,
  formatDate,
  formatDateTime,
  formatTaxId,
  isCivilDate,
} from '../../ui';
import { FormState, fetchAll } from '../clients/shared';
import { ClauseForm } from './clause-form';
import { ClauseReview, ClauseTimeline } from './clause-timeline';
import { ContractForm, documentOptions } from './contract-form';
import {
  Amendment,
  CLAUSE_TYPE_OPTIONS,
  Clause,
  ClauseAtQuery,
  ClauseFormMode,
  ClauseUsage,
  Contract,
  DiffRow,
  LibraryDocument,
  Resolution,
  clauseAtErrors,
  clauseAtParams,
  clauseTypeLabel,
  clauseValueLabel,
  contractStatusLabel,
  contractStatusState,
  counterpartyKindLabel,
  criteriaLabel,
  diffVersions,
  entityTypeLabel,
  groupTimeline,
  outcomeState,
  outcomeTitle,
  periodLabel,
  validationLabel,
} from './contract.models';

interface ClauseEditor {
  readonly mode: ClauseFormMode;
  readonly clause: Clause | null;
  readonly amendment: string | null;
}

/** Erros de tela do aditivo. */
export function amendmentErrors(title: string, effectiveFrom: string, contract: Pick<Contract, 'effective_from'>): Record<string, string> {
  const errors: Record<string, string> = {};
  if (title.trim() === '') {
    errors['title'] = 'Informe o título do aditivo.';
  }
  if (!isCivilDate(effectiveFrom)) {
    errors['effective_from'] = 'Informe a data em que o aditivo passa a valer.';
  } else if (effectiveFrom < contract.effective_from) {
    errors['effective_from'] = `O aditivo não pode valer antes do início do contrato (${formatDate(contract.effective_from)}).`;
  }
  return errors;
}

/** Erros de tela do encerramento. */
export function terminationErrors(date: string, reason: string, contract: Pick<Contract, 'effective_from'>): Record<string, string> {
  const errors: Record<string, string> = {};
  if (!isCivilDate(date)) {
    errors['terminated_at'] = 'Informe a data do encerramento.';
  } else if (date < contract.effective_from) {
    errors['terminated_at'] = `O encerramento não pode ser anterior ao início do contrato (${formatDate(contract.effective_from)}).`;
  }
  if (reason.trim() === '') {
    errors['reason'] = 'Registre o motivo do encerramento.';
  }
  return errors;
}

@Component({
  selector: 'app-contract-detail',
  imports: [
    RouterLink, HxBreadcrumb, HxPageHeader, HxCard, HxSection, HxKeyValue, HxKeyValueRow, HxBadge, HxEmpty, HxError,
    HxSkeleton, HxConfirm, HxModal, HxField, HxSelect, HxCheckbox, HxPermission, ContractForm, ClauseForm, ClauseTimeline,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (contract.value(); as c) {
      <hx-page-header eyebrow="Contrato" [title]="c.title" [lead]="c.counterparty_name + ' · ' + kindLabel(c.counterparty_kind)">
        <hx-badge [label]="statusLabel(c.status)" [state]="statusState(c.status)" />
        <ng-container *hxPermission="'contracts.write'">
          <button type="button" class="ghost compact" (click)="editing.set(true)">Editar</button>
          @if (c.status !== 'terminated') {
            <button type="button" class="ghost compact" (click)="openAmendment()">Registrar aditivo</button>
            <button type="button" class="ghost compact" (click)="openTermination()">Encerrar contrato</button>
          }
        </ng-container>
      </hx-page-header>

      @if (c.stale_dependent_count > 0) {
        <div class="alert warn" role="status">
          <p>
            <strong>{{ count(c.stale_dependent_count) }} registro(s) dependente(s) desatualizado(s).</strong>
            Foram calculados com uma versão de cláusula que depois foi corrigida, sucedida ou rejeitada, e precisam ser revistos.
          </p>
          <button type="button" class="ghost compact" (click)="showDependents.set(!showDependents())">
            {{ showDependents() ? 'Ocultar lista' : 'Ver dependentes' }}
          </button>
        </div>
        @if (showDependents()) {
          <hx-card class="block">
            @if (dependents.value(); as list) {
              <ul class="plain">
                @for (u of list.data; track u.id) {
                  <li>
                    <strong>{{ entityLabel(u.entity_type) }}</strong> <span class="mono">{{ u.entity_id }}</span>
                    <span class="micro">
                      usou {{ typeLabel(u.clause_type) }} “{{ u.clause_label }}” v{{ u.clause_version }}
                      {{ u.used_for_date ? 'para o fato de ' + date(u.used_for_date) : 'sem data de fato' }}
                      · desatualizado em {{ dateTime(u.stale_at) }}
                    </span>
                    @if (u.stale_reason) {
                      <span class="micro">{{ u.stale_reason }}</span>
                    }
                  </li>
                } @empty {
                  <li class="micro">Nenhum dependente desatualizado em aberto.</li>
                }
              </ul>
            } @else if (dependents.loading()) {
              <hx-skeleton [count]="3" />
            } @else if (dependents.error(); as problem) {
              <hx-error [title]="problem.title" [detail]="problem.detail">
                <button type="button" class="ghost compact" (click)="dependents.reload()">Tentar de novo</button>
              </hx-error>
            }
          </hx-card>
        }
      }

      <hx-section label="Dados do contrato">
        <hx-card>
          <hx-key-value [items]="facts()" [columns]="3">
            <hx-kv label="Documento de origem">
              @if (c.document; as d) {
                <a [routerLink]="['/documentos', d.id]">{{ d.title }}</a>
                <span class="micro"> · v{{ d.current_version }}{{ d.purged_at ? ' · expurgado' : '' }}</span>
              } @else {
                <span title="Nenhum documento vinculado">—</span>
              }
            </hx-kv>
            @if (c.termination_document; as d) {
              <hx-kv label="Documento do encerramento"><a [routerLink]="['/documentos', d.id]">{{ d.title }}</a></hx-kv>
            }
          </hx-key-value>
          @if (c.status === 'terminated') {
            <p class="alert" role="note">
              Encerrado em {{ date(c.terminated_at) }}. Motivo: {{ c.termination_reason ?? 'não informado' }}.
              As cláusulas continuam valendo para os fatos anteriores ao encerramento.
            </p>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Cláusulas por vigência">
        <hx-card>
          <div class="cluster head">
            <p class="micro">
              {{ count(c.clause_count) }} cláusula(s) em vigor ou futuras · {{ count(c.pending_clause_count) }} aguardando validação.
              Cada alteração cria uma versão nova; a anterior fica no histórico.
            </p>
            <button *hxPermission="'contracts.write'" type="button" class="primary compact" (click)="edit('create', null, null)">
              Nova cláusula
            </button>
          </div>
          @if (clauses.value(); as list) {
            <app-clause-timeline [lineages]="timeline()" [canWrite]="canWrite" [canValidate]="canValidate"
                                 (supersede)="edit('supersede', $event, null)" (correct)="edit('correct', $event, null)"
                                 (compare)="compare($event, list)" (review)="openReview($event)" />
          } @else if (clauses.loading()) {
            <hx-skeleton [count]="6" />
          } @else if (clauses.error(); as problem) {
            <hx-error [title]="problem.title" [detail]="problem.detail">
              <button type="button" class="ghost compact" (click)="clauses.reload()">Tentar de novo</button>
            </hx-error>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Aditivos">
        <hx-card>
          <ul class="plain">
            @for (a of c.amendments ?? []; track a.id) {
              <li>
                <strong>Aditivo nº {{ a.number }} · {{ a.title }}</strong>
                <span class="micro">
                  vale desde {{ date(a.effective_from) }}{{ a.signed_at ? ' · assinado em ' + date(a.signed_at) : '' }}
                  @if (a.document; as d) {
                    · <a [routerLink]="['/documentos', d.id]">{{ d.title }}</a>
                  }
                </span>
                @if (a.summary) {
                  <span class="micro">{{ a.summary }}</span>
                }
                <div class="cluster" *hxPermission="'contracts.write'">
                  <button type="button" class="ghost compact" (click)="applying.set(a); target.set('')">
                    Substituir ou criar cláusula a partir deste aditivo
                  </button>
                </div>
              </li>
            } @empty {
              <li class="micro">Nenhum aditivo registrado.</li>
            }
          </ul>
        </hx-card>
      </hx-section>

      <hx-section label="Qual cláusula valia em…">
        <hx-card>
          <form class="stack" (submit)="ask($event)" novalidate>
            <div class="form-grid">
              <hx-select label="Tipo de cláusula" [options]="types" [(value)]="qType" [required]="true" placeholder="Escolha o tipo"
                         [error]="qErr('type')" />
              <hx-field label="Data do fato" type="date" [(value)]="qDate" [required]="true" [error]="qErr('date')" />
              <hx-field label="Modalidade" [(value)]="qModality" [maxlength]="60" />
              <hx-field label="Bandeira" [(value)]="qBrand" [maxlength]="60" />
              <hx-field label="Parcelas" [(value)]="qInstallments" inputmode="numeric" [error]="qErr('installments')" />
            </div>
            <hx-checkbox [(checked)]="qOnlyValidated" label="Considerar somente cláusula validada" />
            <div class="cluster">
              <button type="submit" class="primary compact" [disabled]="asking()">{{ asking() ? 'Consultando…' : 'Consultar' }}</button>
            </div>
          </form>
          @if (askError(); as problem) {
            <p class="alert" role="alert">{{ problem.detail }}</p>
          }
          @if (answer(); as r) {
            <div class="answer" role="status">
              <hx-badge [label]="outcome(r.outcome)" [state]="outcomeAccent(r.outcome)" />
              <span class="micro">Data consultada: {{ date(r.date) }}</span>
              @if (r.clause; as k) {
                <p>
                  <strong>{{ value(k) }}</strong> · {{ k.label }} · v{{ k.version }} · {{ period(k.valid_from, k.valid_to) }}
                  · {{ validation(k.validation_status) }}
                </p>
                <p class="micro">{{ criteria(k) }}</p>
              } @else {
                <p>{{ r.reason }}</p>
              }
              @for (k of r.candidates ?? []; track k.id) {
                <p class="micro">Candidata: {{ value(k) }} · {{ k.label }} · v{{ k.version }} · {{ criteria(k) }} · {{ validation(k.validation_status) }}</p>
              }
            </div>
          }
        </hx-card>
      </hx-section>

      @if (editing()) {
        <app-contract-form [contract]="c" (closed)="editing.set(false)" (saved)="onContractSaved($event)" />
      }
      @if (editor(); as e) {
        <app-clause-form [contract]="c" [mode]="e.mode" [clause]="e.clause" [amendment]="e.amendment"
                         (closed)="editor.set(null)" (saved)="onClauseSaved()" />
      }

      @if (applying(); as a) {
        <hx-modal [title]="'Aplicar o aditivo nº ' + a.number" (closed)="applying.set(null)">
          <div class="stack">
            <p class="micro">
              Escolha a cláusula que o aditivo altera: ela ganha uma nova versão a partir de {{ date(a.effective_from) }} e a
              versão atual é encerrada na véspera. Para uma condição que não existia, crie uma cláusula nova.
            </p>
            <hx-select label="Cláusula alterada" [options]="supersedable()" [(value)]="target" placeholder="Nova cláusula"
                       emptyHint="Nenhuma cláusula em vigor para suceder." />
            <div class="cluster">
              <button type="button" class="ghost" (click)="applying.set(null)">Cancelar</button>
              <button type="button" class="primary" (click)="applyAmendment(a)">Continuar</button>
            </div>
          </div>
        </hx-modal>
      }

      @if (amending()) {
        <hx-modal title="Registrar aditivo" (closed)="amending.set(false)">
          <form class="stack" (submit)="saveAmendment($event, c)" novalidate autocomplete="off">
            <hx-field label="Título" [(value)]="aTitle" [required]="true" [maxlength]="200" [error]="aErr('title', c)" />
            <div class="form-grid">
              <hx-field label="Vale a partir de" type="date" [(value)]="aFrom" [required]="true" [error]="aErr('effective_from', c)" />
              <hx-field label="Data de assinatura" type="date" [(value)]="aSigned" [error]="aErr('signed_at', c)" />
            </div>
            @if (canReadDocuments) {
              <hx-select label="Documento do aditivo" [options]="documentChoices()" [loading]="documents.loading()" [(value)]="aDocument"
                         placeholder="Nenhum" [error]="aErr('document_id', c)" [hint]="documents.error()?.detail ?? null"
                         emptyHint="Nenhum documento deste cliente na biblioteca." />
            }
            <hx-field label="Resumo do que muda" [(value)]="aSummary" [multiline]="true" [rows]="3" [error]="aErr('summary', c)" />
            <p class="micro">O aditivo, sozinho, não altera cláusula: depois de registrá-lo, substitua as cláusulas que ele muda.</p>
            @if (amendForm.problem(); as problem) {
              <p class="alert" role="alert">{{ problem.detail }}</p>
            }
            <div class="cluster">
              <button type="button" class="ghost" (click)="amending.set(false)">Cancelar</button>
              <button type="submit" class="primary" [disabled]="amendForm.saving()">{{ amendForm.saving() ? 'Salvando…' : 'Salvar' }}</button>
            </div>
          </form>
        </hx-modal>
      }

      @if (reviewing(); as r) {
        <hx-modal [title]="r.decision === 'validate' ? 'Validar cláusula' : 'Rejeitar cláusula'" (closed)="reviewing.set(null)">
          <form class="stack" (submit)="saveReview($event, r)" novalidate>
            <p>
              <strong>{{ value(r.clause) }}</strong> · {{ r.clause.label }} · v{{ r.clause.version }} ·
              {{ period(r.clause.valid_from, r.clause.valid_to) }}
            </p>
            @if (r.clause.text_excerpt) {
              <p class="micro">Trecho: {{ r.clause.text_excerpt }}</p>
            }
            <p class="micro">
              @if (r.decision === 'validate') {
                Ao validar, você confirma que o valor e a vigência conferem com o documento. A cláusula passa a poder fundamentar conclusões.
              } @else {
                A rejeição é definitiva para esta versão e libera o período. Quem a usou é avisado.
              }
            </p>
            <hx-field [label]="r.decision === 'reject' ? 'Motivo da rejeição' : 'Nota (opcional)'" [(value)]="reviewNote" [multiline]="true"
                      [rows]="2" [required]="r.decision === 'reject'" [error]="reviewErr()" />
            @if (reviewForm.problem(); as problem) {
              <p class="alert" role="alert">{{ problem.detail }}</p>
            }
            <div class="cluster">
              <button type="button" class="ghost" (click)="reviewing.set(null)">Cancelar</button>
              <button type="submit" class="primary" [disabled]="reviewForm.saving()">
                {{ r.decision === 'validate' ? 'Validar' : 'Rejeitar' }}
              </button>
            </div>
          </form>
        </hx-modal>
      }

      @if (diff(); as d) {
        <hx-modal [title]="d.title" (closed)="diff.set(null)">
          <table class="diff">
            <thead>
              <tr><th scope="col">Campo</th><th scope="col">{{ d.before }}</th><th scope="col">{{ d.after }}</th></tr>
            </thead>
            <tbody>
              @for (row of d.rows; track row.field) {
                <tr [class.changed]="row.changed">
                  <th scope="row">{{ row.field }}{{ row.changed ? ' (mudou)' : '' }}</th>
                  <td>{{ row.before }}</td>
                  <td>{{ row.after }}</td>
                </tr>
              }
            </tbody>
          </table>
        </hx-modal>
      }

      @if (terminating()) {
        <hx-modal title="Encerrar contrato" (closed)="terminating.set(false)">
          <form class="stack" (submit)="askTermination($event, c)" novalidate>
            <hx-field label="Data do encerramento" type="date" [(value)]="tDate" [required]="true" [error]="tErr('terminated_at', c)" />
            <hx-field label="Motivo" [(value)]="tReason" [multiline]="true" [rows]="3" [required]="true" [error]="tErr('reason', c)" />
            @if (canReadDocuments) {
              <hx-select label="Documento do encerramento" [options]="documentChoices()" [loading]="documents.loading()" [(value)]="tDocument"
                         placeholder="Nenhum" [error]="tErr('termination_document_id', c)" />
            }
            @if (termForm.problem(); as problem) {
              <p class="alert" role="alert">{{ problem.detail }}</p>
            }
            <div class="cluster">
              <button type="button" class="ghost" (click)="terminating.set(false)">Cancelar</button>
              <button type="submit" class="primary" [disabled]="termForm.saving()">Encerrar…</button>
            </div>
          </form>
        </hx-modal>
      }
      @if (confirmingTermination()) {
        <hx-confirm
          title="Encerrar contrato"
          [message]="'Encerrar ' + c.title + ' em ' + date(tDate()) + '? Depois do encerramento, nenhuma cláusula vale para fatos posteriores a essa data, e a vigência e a situação do contrato não podem mais ser alteradas.'"
          confirmLabel="Encerrar contrato" [irreversible]="true" (confirmed)="terminate(c)" (cancelled)="confirmingTermination.set(false)"
        />
      }
    } @else if (contract.loading()) {
      <hx-skeleton [count]="8" />
    } @else if (notFound()) {
      <hx-empty label="Contrato não encontrado" message="O contrato não existe ou pertence a um cliente fora da sua carteira.">
        <a class="btn ghost compact" routerLink="/contratos">Voltar aos contratos</a>
      </hx-empty>
    } @else if (contract.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail">
        <button type="button" class="ghost compact" (click)="contract.reload()">Tentar de novo</button>
      </hx-error>
    }
  `,
  styles: `
    .alert {
      margin: 0 0 var(--s-4);
    }

    .alert.warn {
      display: flex;
      flex-wrap: wrap;
      align-items: center;
      justify-content: space-between;
      gap: var(--s-3);
    }

    .alert p,
    .answer p {
      margin: 0;
    }

    hx-card .alert {
      margin: var(--s-4) 0 0;
    }

    .block {
      display: block;
      margin-bottom: var(--s-6);
    }

    .head {
      justify-content: space-between;
      margin-bottom: var(--s-5);
    }

    .head p {
      margin: 0;
      max-width: 70ch;
    }

    .plain {
      list-style: none;
      margin: 0;
      padding: 0;
      display: grid;
      gap: var(--s-4);
    }

    .plain li {
      display: grid;
      gap: var(--s-1);
    }

    .answer {
      display: grid;
      gap: var(--s-2);
      margin-top: var(--s-5);
      padding-top: var(--s-5);
      border-top: 1px solid var(--line);
    }

    .diff {
      width: 100%;
      border-collapse: collapse;
    }

    .diff th,
    .diff td {
      text-align: left;
      vertical-align: top;
      padding: var(--s-2) var(--s-3);
      border-bottom: 1px solid var(--line);
      overflow-wrap: anywhere;
    }

    .diff tbody th {
      font-weight: 500;
      color: var(--fg-body);
    }

    .diff tr.changed td {
      color: var(--fg);
      font-weight: 600;
    }

    .diff tr:not(.changed) td {
      color: var(--fg-body);
    }
  `,
})
export class ContractDetail {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  /** Parâmetro de rota `:id`. */
  readonly id = input.required<string>();

  protected readonly canWrite = this.auth.can('contracts.write');
  protected readonly canValidate = this.auth.can('contracts.validate');
  protected readonly canReadDocuments = this.auth.can('documents.read');
  protected readonly types = CLAUSE_TYPE_OPTIONS;

  protected readonly contract = apiResource({
    params: () => this.id(),
    load: (id) => this.api.get<Contract>(`/contracts/${id}`),
  });

  protected readonly clauses = apiResource({
    params: () => this.id(),
    load: (id) => this.api.get<{ data: Clause[] }>(`/contracts/${id}/clauses`, { include_history: 'true' }),
  });

  protected readonly showDependents = signal(false);
  protected readonly dependents = apiResource({
    params: () => (this.showDependents() ? this.id() : undefined),
    load: (id) => this.api.get<{ data: ClauseUsage[] }>(`/contracts/${id}/dependents`, { stale: 'true' }),
  });

  /** Documentos do cliente, só carregados quando um formulário que os usa está aberto. */
  protected readonly documents = apiResource({
    params: () => {
      const contract = this.contract.value();
      return this.canReadDocuments && contract && (this.amending() || this.terminating()) ? contract.client_id : undefined;
    },
    load: (clientId: string) => fetchAll<LibraryDocument>(this.api, '/documents', { client_id: clientId }),
  });
  protected readonly documentChoices = computed(() => documentOptions(this.documents.value()?.items ?? []));

  protected readonly timeline = computed(() => groupTimeline(this.clauses.value()?.data ?? []));
  protected readonly notFound = computed(() => this.contract.error()?.status === 404);

  protected readonly crumbs = computed<readonly HxCrumb[]>(() => [
    { label: 'Contratos', route: '/contratos' },
    { label: this.contract.value()?.title ?? 'Contrato' },
  ]);

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const c = this.contract.value();
    if (!c) {
      return [];
    }
    return [
      { label: 'Empresa', value: c.company_name },
      { label: 'Cliente', value: c.client_name },
      { label: 'Contraparte', value: c.counterparty_name },
      { label: 'CNPJ ou CPF da contraparte', value: c.counterparty_tax_id ? formatTaxId(c.counterparty_tax_id) : null, mono: true },
      { label: 'Tipo de contrato', value: c.contract_type },
      { label: 'Conta financeira', value: c.financial_account?.display_name },
      { label: 'Vigência', value: periodLabel(c.effective_from, c.effective_to) },
      { label: 'Assinatura', value: c.signed_at ? formatDate(c.signed_at) : null },
      { label: 'Regra de renovação', value: c.renewal_rule },
      { label: 'Regra de encerramento', value: c.termination_rule },
      { label: 'Observações', value: c.notes },
      { label: 'Cadastrado por', value: c.created_by?.full_name, hint: formatDateTime(c.created_at) },
    ];
  });

  protected readonly editing = signal(false);
  protected readonly editor = signal<ClauseEditor | null>(null);
  protected readonly diff = signal<{ title: string; before: string; after: string; rows: DiffRow[] } | null>(null);

  // Aditivo.
  protected readonly amending = signal(false);
  protected readonly amendForm = new FormState();
  protected readonly aTitle = signal('');
  protected readonly aFrom = signal('');
  protected readonly aSigned = signal('');
  protected readonly aDocument = signal('');
  protected readonly aSummary = signal('');
  private amendmentKey = newIdempotencyKey();
  protected readonly applying = signal<Amendment | null>(null);
  protected readonly target = signal('');

  // Validação.
  protected readonly reviewing = signal<ClauseReview | null>(null);
  protected readonly reviewForm = new FormState();
  protected readonly reviewNote = signal('');

  // Encerramento.
  protected readonly terminating = signal(false);
  protected readonly confirmingTermination = signal(false);
  protected readonly termForm = new FormState();
  protected readonly tDate = signal('');
  protected readonly tReason = signal('');
  protected readonly tDocument = signal('');

  // Consulta "qual cláusula valia em".
  protected readonly qType = signal('');
  protected readonly qDate = signal('');
  protected readonly qModality = signal('');
  protected readonly qBrand = signal('');
  protected readonly qInstallments = signal('');
  protected readonly qOnlyValidated = signal(false);
  protected readonly qSubmitted = signal(false);
  protected readonly asking = signal(false);
  protected readonly askError = signal<ApiProblem | null>(null);
  protected readonly answer = signal<Resolution | null>(null);

  private readonly query = computed<ClauseAtQuery>(() => ({
    type: this.qType(),
    date: this.qDate(),
    modality: this.qModality(),
    brand: this.qBrand(),
    installments: this.qInstallments(),
    onlyValidated: this.qOnlyValidated(),
  }));

  /** Cláusulas que um aditivo pode suceder: a versão em vigor ou futura de cada linhagem. */
  protected readonly supersedable = computed<readonly HxOption[]>(() =>
    this.timeline()
      .filter((g) => (g.head.state === 'current' || g.head.state === 'future') && g.head.validation_status !== 'rejected')
      .map((g) => ({
        value: g.head.id,
        label: `${clauseTypeLabel(g.head.clause_type)} · ${g.head.label} · ${clauseValueLabel(g.head)} · ${criteriaLabel(g.head)}`,
      })),
  );

  protected readonly kindLabel = counterpartyKindLabel;
  protected readonly statusLabel = contractStatusLabel;
  protected readonly statusState = contractStatusState;
  protected readonly typeLabel = clauseTypeLabel;
  protected readonly entityLabel = entityTypeLabel;
  protected readonly value = clauseValueLabel;
  protected readonly criteria = criteriaLabel;
  protected readonly period = periodLabel;
  protected readonly validation = validationLabel;
  protected readonly outcome = outcomeTitle;
  protected readonly outcomeAccent = outcomeState;
  protected readonly date = formatDate;
  protected readonly dateTime = formatDateTime;
  protected readonly count = formatCount;

  /** Depois de qualquer escrita, contagens, cláusulas e dependentes são relidos do servidor. */
  private refresh(): void {
    this.contract.reload();
    this.clauses.reload();
    if (this.showDependents()) {
      this.dependents.reload();
    }
  }

  protected onContractSaved(contract: Contract): void {
    this.editing.set(false);
    // O PATCH não devolve os aditivos: relê o contrato inteiro.
    this.contract.set({ ...contract, amendments: this.contract.value()?.amendments });
    this.contract.reload();
  }

  protected edit(mode: ClauseFormMode, clause: Clause | null, amendment: string | null): void {
    this.editor.set({ mode, clause, amendment });
  }

  protected onClauseSaved(): void {
    this.editor.set(null);
    this.refresh();
  }

  protected compare(clause: Clause, all: { data: Clause[] }): void {
    const previous = all.data.find((c) => c.id === clause.previous_version_id);
    if (!previous) {
      this.toast.push('A versão anterior não está disponível para comparação.', 'warn');
      return;
    }
    this.diff.set({
      title: `${clause.label}: versão ${previous.version} × versão ${clause.version}`,
      before: `Versão ${previous.version}`,
      after: `Versão ${clause.version}`,
      rows: diffVersions(previous, clause),
    });
  }

  protected openAmendment(): void {
    this.aTitle.set('');
    this.aFrom.set('');
    this.aSigned.set('');
    this.aDocument.set('');
    this.aSummary.set('');
    this.amendForm.submitted.set(false);
    this.amendForm.problem.set(null);
    this.amendmentKey = newIdempotencyKey();
    this.amending.set(true);
  }

  protected aErr(field: string, contract: Contract): string | null {
    return this.amendForm.fieldError(field, amendmentErrors(this.aTitle(), this.aFrom(), contract)[field]);
  }

  protected saveAmendment(event: Event, contract: Contract): void {
    event.preventDefault();
    const valid = Object.keys(amendmentErrors(this.aTitle(), this.aFrom(), contract)).length === 0;
    if (!this.amendForm.begin(valid)) {
      return;
    }
    const body = {
      title: this.aTitle().trim(),
      effective_from: this.aFrom(),
      signed_at: this.aSigned() || null,
      document_id: this.aDocument() || null,
      summary: this.aSummary().trim() || null,
    };
    this.api.post<Amendment>(`/contracts/${contract.id}/amendments`, body, { idempotencyKey: this.amendmentKey }).subscribe({
      next: (amendment) => {
        this.amendForm.saving.set(false);
        this.amending.set(false);
        this.toast.push(`Aditivo nº ${amendment.number} registrado.`, 'ok');
        this.contract.reload();
      },
      error: (error: unknown) => this.amendForm.fail(problemOf(error)),
    });
  }

  protected applyAmendment(amendment: Amendment): void {
    const clause = (this.clauses.value()?.data ?? []).find((c) => c.id === this.target()) ?? null;
    this.applying.set(null);
    this.edit(clause ? 'supersede' : 'create', clause, amendment.id);
  }

  protected openReview(review: ClauseReview): void {
    this.reviewNote.set('');
    this.reviewForm.submitted.set(false);
    this.reviewForm.problem.set(null);
    this.reviewing.set(review);
  }

  protected reviewErr(): string | null {
    const required = this.reviewing()?.decision === 'reject' && this.reviewNote().trim() === '';
    return this.reviewForm.fieldError('note', required ? 'Registre o motivo da rejeição.' : null);
  }

  protected saveReview(event: Event, review: ClauseReview): void {
    event.preventDefault();
    const valid = review.decision === 'validate' || this.reviewNote().trim() !== '';
    if (!this.reviewForm.begin(valid)) {
      return;
    }
    const body = { decision: review.decision, note: this.reviewNote().trim() };
    this.api.post<Clause>(`/clauses/${review.clause.id}/validate`, body).subscribe({
      next: () => {
        this.reviewForm.saving.set(false);
        this.reviewing.set(null);
        this.toast.push(review.decision === 'validate' ? 'Cláusula validada.' : 'Cláusula rejeitada.', 'ok');
        this.refresh();
      },
      error: (error: unknown) => this.reviewForm.fail(problemOf(error)),
    });
  }

  protected openTermination(): void {
    this.tDate.set('');
    this.tReason.set('');
    this.tDocument.set('');
    this.termForm.submitted.set(false);
    this.termForm.problem.set(null);
    this.terminating.set(true);
  }

  protected tErr(field: string, contract: Contract): string | null {
    return this.termForm.fieldError(field, terminationErrors(this.tDate(), this.tReason(), contract)[field]);
  }

  protected askTermination(event: Event, contract: Contract): void {
    event.preventDefault();
    this.termForm.submitted.set(true);
    if (Object.keys(terminationErrors(this.tDate(), this.tReason(), contract)).length === 0) {
      this.confirmingTermination.set(true);
    }
  }

  protected terminate(contract: Contract): void {
    this.confirmingTermination.set(false);
    if (!this.termForm.begin(true)) {
      return;
    }
    const body = {
      terminated_at: this.tDate(),
      reason: this.tReason().trim(),
      termination_document_id: this.tDocument() || null,
    };
    this.api.post<Contract>(`/contracts/${contract.id}/terminate`, body).subscribe({
      next: () => {
        this.termForm.saving.set(false);
        this.terminating.set(false);
        this.toast.push('Contrato encerrado.', 'ok');
        this.refresh();
      },
      error: (error: unknown) => this.termForm.fail(problemOf(error)),
    });
  }

  protected qErr(field: string): string | null {
    return this.qSubmitted() ? (clauseAtErrors(this.query())[field] ?? null) : null;
  }

  protected ask(event: Event): void {
    event.preventDefault();
    this.qSubmitted.set(true);
    const query = this.query();
    if (Object.keys(clauseAtErrors(query)).length > 0 || this.asking()) {
      return;
    }
    this.asking.set(true);
    this.askError.set(null);
    this.answer.set(null);
    this.api.get<Resolution>(`/contracts/${this.id()}/clause-at`, clauseAtParams(query)).subscribe({
      next: (resolution) => {
        this.asking.set(false);
        this.answer.set(resolution);
      },
      error: (error: unknown) => {
        this.asking.set(false);
        this.askError.set(problemOf(error));
      },
    });
  }
}
