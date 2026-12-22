import { ChangeDetectionStrategy, Component, computed, effect, inject, input, signal } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { Observable } from 'rxjs';

import { apiResource, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxBreadcrumb,
  HxCard,
  HxCheckbox,
  HxCrumb,
  HxEmpty,
  HxError,
  HxField,
  HxKeyValue,
  HxKeyValueItem,
  HxKeyValueRow,
  HxModal,
  HxMoney,
  HxOption,
  HxPageHeader,
  HxSection,
  HxSelect,
  HxSkeleton,
  HxTimeline,
  ToastService,
  formatDateTime,
  formatMoney,
} from '../../ui';
import { CriteriaTable, RecordLinks, SideBySide } from './match-parts';
import { ReconciliationApi } from './reconciliation.api';
import {
  DIRECTION_LABELS,
  KIND_LABELS,
  MAX_JUSTIFICATION,
  MIN_JUSTIFICATION,
  anchorRecord,
  basisLabel,
  buildManualMatch,
  canApproveItem,
  canManualMatch,
  canRejectItem,
  canUnmatch,
  candidateBlock,
  candidateIsPending,
  cardinalityLabel,
  compareSides,
  decidesByCandidate,
  decisionFailure,
  decisionLabel,
  endKindLabel,
  eventTimeline,
  formatConfidence,
  formatDayDifference,
  historyEntries,
  justificationError,
  manualSelectionError,
  matchTypeLabel,
  originLabel,
  reasonLabel,
  reviewLabel,
  reviewState,
  statusLabel,
  statusState,
} from './reconciliation.logic';
import { Candidate, ItemDetail, RecordCandidates, RecordHistory, RecordKind, RecordRef } from './reconciliation.model';

type ActionKind = 'approve' | 'reject' | 'approve_candidate' | 'reject_candidate' | 'reject_all' | 'unmatch' | 'match';

interface PendingAction {
  readonly kind: ActionKind;
  readonly candidate: Candidate | null;
}

interface ActionText {
  readonly title: string;
  readonly explain: string;
  readonly confirm: string;
  readonly done: string;
}

const ACTION_TEXT: Readonly<Record<ActionKind, ActionText>> = {
  approve: {
    title: 'Aprovar resultado',
    explain: 'A aprovação confirma este resultado e o tira do alcance das próximas execuções.',
    confirm: 'Aprovar',
    done: 'Resultado aprovado.',
  },
  reject: {
    title: 'Rejeitar resultado',
    explain: 'A rejeição encerra este resultado. Em uma associação, o par fica marcado para o motor não o refazer; em uma duplicidade, o registro deixa de ser tratado como duplicado.',
    confirm: 'Rejeitar',
    done: 'Resultado rejeitado.',
  },
  approve_candidate: {
    title: 'Aprovar candidato',
    explain: 'A sugestão vira uma associação decidida por você. Os resultados anteriores dos dois registros são encerrados e um novo resultado é criado.',
    confirm: 'Aprovar candidato',
    done: 'Candidato aprovado: associação criada.',
  },
  reject_candidate: {
    title: 'Rejeitar candidato',
    explain: 'O par fica marcado como "não se corresponde" e o motor não volta a sugeri-lo.',
    confirm: 'Rejeitar candidato',
    done: 'Candidato rejeitado.',
  },
  reject_all: {
    title: 'Rejeitar todos os candidatos pendentes',
    explain: 'Todos os candidatos ainda pendentes são rejeitados. Sem candidato pendente, o resultado passa a "sem correspondência".',
    confirm: 'Rejeitar todos',
    done: 'Candidatos pendentes rejeitados.',
  },
  unmatch: {
    title: 'Desassociar',
    explain: 'A associação é desfeita e os registros voltam a ficar sem correspondência. O resultado atual é encerrado e fica no histórico.',
    confirm: 'Desassociar',
    done: 'Associação desfeita.',
  },
  match: {
    title: 'Associar manualmente',
    explain: 'A associação passa a valer por decisão sua. Os critérios e a confiança ficam registrados como informação; diferença de valor acima da tolerância fica registrada como divergência.',
    confirm: 'Associar',
    done: 'Associação manual criada.',
  },
};

function recordSummary(record: RecordRef): string {
  const text = record.description.trim() || record.counterparty_name?.trim() || 'Sem descrição';
  return `${KIND_LABELS[record.kind] ?? record.kind} · ${text} · ${formatMoney(record.amount, { currency: record.currency })} · ${formatDateTime(record.occurred_at)}`;
}

function recordKey(key: string): [RecordKind, string] {
  const [kind, id] = key.split(':');
  return [kind as RecordKind, id];
}

/** Detalhe de um resultado da conciliação: lado a lado, pontuação, candidatos, decisões e histórico. */
@Component({
  selector: 'app-match-detail',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    RouterLink, HxBreadcrumb, HxPageHeader, HxSection, HxCard, HxKeyValue, HxKeyValueRow, HxBadge, HxMoney, HxTimeline,
    HxSkeleton, HxError, HxEmpty, HxModal, HxField, HxSelect, HxCheckbox, CriteriaTable, SideBySide, RecordLinks,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (!canRead) {
      <hx-empty label="Sem permissão" message="Seu papel não tem a permissão de ver a conciliação (reconciliation.read)." />
    } @else if (item.loading() && !item.value()) {
      <hx-skeleton [count]="8" />
    } @else if (item.error(); as problem) {
      @if (problem.status === 404) {
        <hx-empty label="Resultado não encontrado" message="O resultado não existe ou está fora do seu escopo.">
          <a class="btn ghost compact" routerLink="/conciliacao">Voltar à conciliação</a>
        </hx-empty>
      } @else {
        <hx-error [title]="problem.title" [detail]="problem.detail">
          <button type="button" class="ghost compact" (click)="item.reload()">Tentar de novo</button>
          <a class="btn ghost compact" routerLink="/conciliacao">Voltar à conciliação</a>
        </hx-error>
      }
    } @else if (item.value(); as it) {
      <hx-page-header eyebrow="Resultado da conciliação" [title]="statusLabel(it.status)" [lead]="lead()">
        @if (canApprove && approvable()) {
          <button type="button" class="primary compact" data-action="approve" (click)="open('approve')">Aprovar resultado</button>
        }
        @if (canApprove && rejectable()) {
          <button type="button" class="ghost compact" data-action="reject" (click)="open('reject')">Rejeitar resultado</button>
        }
        @if (canMatch && unmatchable()) {
          <button type="button" class="ghost compact" data-action="unmatch" (click)="open('unmatch')">Desassociar</button>
        }
      </hx-page-header>

      @if (!it.active) {
        <div class="alert warn" role="status">
          <p>
            <strong>Resultado encerrado.</strong> {{ endKindLabel(it.end_kind) }}
            @if (it.ended_at) { em {{ dateTime(it.ended_at) }} }
            @if (it.ended_by) { por {{ it.ended_by.full_name }} }.
            Ele fica guardado como histórico e não aceita mais decisão.
          </p>
          @if (it.end_reason) {
            <p>Motivo: {{ it.end_reason }}</p>
          }
          <p class="cluster">
            @if (it.replaced_by_item_id) {
              <a [routerLink]="['/conciliacao/itens', it.replaced_by_item_id]">Abrir o resultado que o substituiu</a>
            }
            @if (it.superseded_by_run_id) {
              <a [routerLink]="['/conciliacao/execucoes', it.superseded_by_run_id]">Abrir a execução que o substituiu</a>
            }
          </p>
        </div>
      } @else if (it.status === 'critical_inconsistency') {
        <div class="alert critical" role="alert">
          <p><strong>Inconsistência crítica.</strong> {{ it.justification || 'O motor não registrou a justificativa.' }}</p>
        </div>
      }
      @if (it.review_state === 'pending' && it.active && !canApprove) {
        <p class="alert cold" role="status">Este resultado aguarda decisão humana. Aprovar ou rejeitar exige a permissão reconciliation.approve.</p>
      }

      <hx-section label="Resultado">
        <hx-card>
          <hx-key-value [items]="facts()" [columns]="3">
            <hx-kv label="Estado"><hx-badge [label]="statusLabel(it.status)" [state]="statusState(it.status)" /></hx-kv>
            <hx-kv label="Revisão"><hx-badge [label]="reviewLabel(it.review_state)" [state]="reviewStateOf(it.review_state)" /></hx-kv>
            <hx-kv label="Diferença exata (movimentação − esperado)">
              <span data-test="difference"><hx-money [value]="it.amount_difference" [currency]="it.currency" [scale]="6" sign="always"
                        absentReason="Sem diferença apurada: o resultado não associa os dois lados" /></span>
            </hx-kv>
            <hx-kv label="Valor considerado da transação">
              <hx-money [value]="it.transaction_amount" [currency]="it.currency" [scale]="6" absentReason="Sem transação neste resultado" />
            </hx-kv>
            <hx-kv label="Valor considerado da movimentação">
              <hx-money [value]="it.movement_amount" [currency]="it.currency" [scale]="6" absentReason="Sem movimentação neste resultado" />
            </hx-kv>
          </hx-key-value>

          <p class="eyebrow next">Justificativa do motor</p>
          <p class="text" data-test="justification">{{ it.justification || 'Nenhuma justificativa registrada.' }}</p>
          @if (it.remarks) {
            <p class="eyebrow next">Ressalvas</p>
            <p class="text" data-test="remarks">{{ it.remarks }}</p>
          }
          @if (it.review_notes) {
            <p class="eyebrow next">Justificativa da decisão humana</p>
            <p class="text">{{ it.review_notes }}</p>
          }
          @if (it.duplicate_of_transaction_id) {
            <p class="next"><a [routerLink]="['/transacoes', it.duplicate_of_transaction_id]">Abrir a transação da qual esta seria duplicata</a></p>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Transação × movimentação">
        <hx-card>
          <div class="grid">
            <div>
              <p class="eyebrow">Transações ({{ it.transactions?.length ?? 0 }})</p>
              @for (record of it.transactions ?? []; track record.id) {
                <p class="entry"><span class="block wrap">{{ summary(record) }}</span><app-record-links [record]="record" /></p>
              } @empty {
                <p class="micro">Este resultado não tem transação associada.</p>
              }
            </div>
            <div>
              <p class="eyebrow">Movimentações ({{ it.movements?.length ?? 0 }})</p>
              @for (record of it.movements ?? []; track record.id) {
                <p class="entry"><span class="block wrap">{{ summary(record) }}</span><app-record-links [record]="record" /></p>
              } @empty {
                <p class="micro">Este resultado não tem movimentação associada.</p>
              }
            </div>
          </div>
          <div class="next">
            <app-side-by-side [rows]="diff()" />
          </div>
          <p class="micro next">
            Texto é comparado sem diferenciar maiúsculas, acentos e espaços; data, pelo dia civil. Campo desconhecido de
            um lado é "não comparável": não se afirma diferença sobre o que não se conhece.
          </p>
        </hx-card>
      </hx-section>

      <hx-section label="Pontuação por critério">
        <hx-card>
          <p class="head">
            <span><span class="big" data-test="confidence">{{ confidence(it.confidence) }}</span>
              <span class="micro">{{ it.confidence === null ? 'sem confiança calculada para este resultado' : 'confiança (soma das contribuições, limitada a 100%)' }}</span></span>
          </p>
          <app-criteria-table [criteria]="it.criteria" />
        </hx-card>
      </hx-section>

      <hx-section label="Candidatos alternativos">
        <hx-card>
          @if (storedCandidates().length === 0) {
            <hx-empty label="Nenhum candidato gravado" message="O motor não gravou contrapartes alternativas para este resultado." />
          } @else {
            @if (canApprove && byCandidate() && pendingCandidates() > 0) {
              <p class="head">
                <span class="micro">Este resultado aguarda revisão: a decisão é por candidato.</span>
                <button type="button" class="ghost compact" data-action="reject_all" (click)="open('reject_all')">Rejeitar todos os pendentes</button>
              </p>
            }
            @for (c of storedCandidates(); track c.rank) {
              <div class="entry" [attr.data-candidate]="c.id">
                <p class="head">
                  <span class="wrap"><strong>{{ c.rank }}º</strong> · {{ summary(c.record) }}</span>
                  <span class="cluster">
                    <span class="mono">{{ confidence(c.confidence) }}</span>
                    <hx-badge [label]="decisionLabel(c.decision)" [state]="c.decision === 'accepted' ? 'ok' : c.decision === 'rejected' ? 'warn' : 'cold'" />
                  </span>
                </p>
                <p class="micro wrap">
                  {{ matchTypeLabel(c.match_type) }} · diferença {{ money(c.amount_difference, c.record.currency) }} ·
                  {{ dayDifference(c.date_difference_days) }} · {{ c.value_agrees ? 'valor dentro da tolerância' : 'valor fora da tolerância' }}
                  @if (c.decided_by) { · decidido por {{ c.decided_by.full_name }} em {{ dateTime(c.decided_at) }} }
                </p>
                @if (c.decision_notes) {
                  <p class="micro wrap">Justificativa da decisão: {{ c.decision_notes }}</p>
                }
                @if (c.decision === 'pending' && block(c); as reason) {
                  <p class="micro wrap">
                    {{ reason }}
                    @if (c.active_item; as other) {
                      <a [routerLink]="['/conciliacao/itens', other.id]">Abrir o resultado vigente dela</a>
                    }
                  </p>
                }
                <app-record-links [record]="c.record" />
                <details class="next">
                  <summary>Explicação por critério</summary>
                  <app-criteria-table [criteria]="c.criteria" emptyMessage="O motor não gravou a avaliação por critério deste candidato." />
                </details>
                @if (canApprove && byCandidate() && isPending(c)) {
                  <p class="cluster next">
                    <button type="button" class="primary compact" data-action="approve_candidate" (click)="open('approve_candidate', c)">Aprovar este candidato</button>
                    <button type="button" class="ghost compact" data-action="reject_candidate" (click)="open('reject_candidate', c)">Rejeitar este candidato</button>
                  </p>
                }
              </div>
            }
          }
        </hx-card>
      </hx-section>

      @if (canMatch && manualMatchable()) {
        <hx-section label="Associação manual">
          <hx-card>
            @if (!liveRequested()) {
              <p class="micro">Este resultado tem um lado só. Busque as contrapartes possíveis, pontuadas agora com as regras vigentes, e escolha a que corresponde.</p>
              <p class="next"><button type="button" class="ghost compact" data-action="search" (click)="liveRequested.set(true)">Buscar candidatos</button></p>
            } @else if (live.loading()) {
              <hx-skeleton [count]="4" />
            } @else if (live.error(); as problem) {
              <hx-error title="Busca de candidatos indisponível" [detail]="problem.detail">
                <button type="button" class="ghost compact" (click)="live.reload()">Tentar de novo</button>
              </hx-error>
            } @else if (liveCandidates().length === 0) {
              <hx-empty label="Nenhuma contraparte possível" message="Não há registro do outro lado, na janela e na moeda deste registro, que alcance o piso de candidato." />
            } @else {
              @if (live.value()?.truncated) {
                <p class="alert warn">A janela tinha mais contrapartes do que o limite avaliado: a lista pode não trazer todas.</p>
              }
              @for (c of liveCandidates(); track c.record.id) {
                <div class="entry" [attr.data-live]="c.record.id">
                  <hx-checkbox [label]="c.rank + 'º · ' + summary(c.record)" [checked]="selected().includes(c.record.id)"
                               [disabled]="block(c) !== null" (checkedChange)="toggle(c.record.id, $event)" />
                  <p class="micro wrap">
                    Confiança {{ confidence(c.confidence) }} · diferença {{ money(c.amount_difference, c.record.currency) }} ·
                    {{ dayDifference(c.date_difference_days) }}
                  </p>
                  @if (block(c); as reason) {
                    <p class="micro wrap">
                      {{ reason }}
                      @if (c.active_item; as other) {
                        <a [routerLink]="['/conciliacao/itens', other.id]">Abrir o resultado vigente dela</a>
                      }
                    </p>
                  }
                  <details>
                    <summary>Explicação por critério</summary>
                    <app-criteria-table [criteria]="c.criteria" />
                  </details>
                </div>
              }
              @if (selectionMessage(); as message) {
                <p class="micro next" role="status">{{ message }}</p>
              }
              <p class="next">
                <button type="button" class="primary compact" data-action="match" [disabled]="selectionError() !== null" (click)="open('match')">
                  Associar selecionados
                </button>
              </p>
            }
          </hx-card>
        </hx-section>
      }

      <hx-section label="Histórico de decisões deste resultado">
        <hx-card>
          <hx-timeline [events]="events()" emptyLabel="Sem decisões humanas"
                       emptyMessage="Nenhuma pessoa decidiu sobre este resultado ainda." />
        </hx-card>
      </hx-section>

      <hx-section label="Histórico do registro">
        <hx-card>
          @if (recordOptions().length > 1) {
            <hx-select label="Registro" [options]="recordOptions()" [allowEmpty]="false"
                       [value]="historyTarget()?.id ?? ''" (valueChange)="historyChoice.set($event)" />
          }
          @if (!historyTarget()) {
            <hx-empty label="Sem registro" message="Este resultado não referencia transação nem movimentação." />
          } @else if (history.loading() && !history.value()) {
            <hx-skeleton [count]="3" />
          } @else if (history.error(); as problem) {
            <hx-error title="Histórico indisponível" [detail]="problem.detail">
              <button type="button" class="ghost compact" (click)="history.reload()">Tentar de novo</button>
            </hx-error>
          } @else {
            @for (entry of historyRows(); track entry.id) {
              <div class="entry" [attr.data-history]="entry.id">
                <p class="head">
                  <span class="cluster">
                    <hx-badge [label]="entry.statusLabel" [state]="entry.state" />
                    <span class="micro">{{ entry.origin }} · criado em {{ dateTime(entry.createdAt) }}@if (entry.createdBy) { por {{ entry.createdBy }} }</span>
                  </span>
                  @if (entry.current) {
                    <span class="tag">este resultado</span>
                  } @else {
                    <a [routerLink]="['/conciliacao/itens', entry.id]">Abrir</a>
                  }
                </p>
                @if (entry.ending) {
                  <p class="micro wrap">
                    {{ entry.ending }}@if (entry.endedAt) { em {{ dateTime(entry.endedAt) }} }@if (entry.endedBy) { por {{ entry.endedBy }} }.
                    @if (entry.endReason) { Motivo: {{ entry.endReason }} }
                  </p>
                } @else {
                  <p class="micro">Vigente.</p>
                }
                @for (event of entry.events; track event.id) {
                  <p class="micro wrap">{{ dateTime(event.at) }} · {{ event.actor ?? 'ator não registrado' }} · {{ event.action }}@if (event.detail) { · {{ event.detail }} }</p>
                }
              </div>
            } @empty {
              <hx-empty label="Sem histórico" message="Nenhum resultado de conciliação foi registrado para este registro." />
            }
          }
        </hx-card>
      </hx-section>

      @if (action(); as a) {
        <hx-modal [title]="text(a.kind).title" (closed)="close()">
          <form class="stack" (submit)="submit($event)" novalidate>
            <p class="micro">{{ text(a.kind).explain }}</p>
            @if (a.candidate; as c) {
              <p class="wrap"><strong>Candidato:</strong> {{ summary(c.record) }} · confiança {{ confidence(c.confidence) }}</p>
            }
            @if (a.kind === 'match') {
              <p class="wrap"><strong>{{ selected().length }}</strong> registro(s) escolhido(s) para associar.</p>
            }
            <hx-field label="Justificativa" [multiline]="true" [rows]="3" [required]="true" [maxlength]="maxJustification"
                      [hint]="'Obrigatória, com ao menos ' + minJustification + ' caracteres. Fica gravada na trilha de auditoria.'"
                      [value]="justification()" (valueChange)="justification.set($event)" [error]="shownJustificationError()" />
            @if (failure(); as message) {
              <div class="alert" role="alert">
                <p>{{ message }}</p>
                @if (stale()) {
                  <p><button type="button" class="ghost compact" (click)="reloadAfterConflict()">Recarregar o resultado</button></p>
                }
              </div>
            }
            <div class="cluster">
              <button type="button" class="ghost" (click)="close()">Cancelar</button>
              <button type="submit" class="primary" [disabled]="saving()">{{ saving() ? 'Enviando…' : text(a.kind).confirm }}</button>
            </div>
          </form>
        </hx-modal>
      }
    } @else {
      <hx-empty label="Resultado não encontrado" message="O resultado não existe ou está fora do seu escopo.">
        <a class="btn ghost compact" routerLink="/conciliacao">Voltar à conciliação</a>
      </hx-empty>
    }
  `,
  styleUrl: './reconciliation.css',
})
export class MatchDetail {
  private readonly api = inject(ReconciliationApi);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly toast = inject(ToastService);

  /** Parâmetro de rota `:id`. */
  readonly id = input.required<string>();

  protected readonly canRead = this.auth.can('reconciliation.read');
  protected readonly canApprove = this.auth.can('reconciliation.approve');
  protected readonly canMatch = this.auth.can('reconciliation.match');

  protected readonly minJustification = MIN_JUSTIFICATION;
  protected readonly maxJustification = MAX_JUSTIFICATION;
  protected readonly statusLabel = statusLabel;
  protected readonly statusState = statusState;
  protected readonly reviewLabel = reviewLabel;
  protected readonly reviewStateOf = reviewState;
  protected readonly endKindLabel = endKindLabel;
  protected readonly decisionLabel = decisionLabel;
  protected readonly matchTypeLabel = matchTypeLabel;
  protected readonly confidence = formatConfidence;
  protected readonly dayDifference = formatDayDifference;
  protected readonly dateTime = formatDateTime;
  protected readonly summary = recordSummary;
  protected readonly block = candidateBlock;
  protected readonly isPending = candidateIsPending;

  protected readonly item = apiResource<ItemDetail, string>({
    params: () => (this.canRead ? this.id() : undefined),
    load: (id) => this.api.item(id),
  });

  protected readonly approvable = computed(() => this.has(canApproveItem));
  protected readonly rejectable = computed(() => this.has(canRejectItem));
  protected readonly unmatchable = computed(() => this.has(canUnmatch));
  protected readonly manualMatchable = computed(() => this.has(canManualMatch));
  protected readonly byCandidate = computed(() => this.has(decidesByCandidate));

  protected readonly diff = computed(() => {
    const it = this.item.value();
    return it ? compareSides(it) : [];
  });
  protected readonly storedCandidates = computed(() => [...(this.item.value()?.candidates ?? [])].sort((a, b) => a.rank - b.rank));
  protected readonly pendingCandidates = computed(() => this.storedCandidates().filter(candidateIsPending).length);
  protected readonly events = computed(() => eventTimeline(this.item.value()?.events));

  protected readonly lead = computed(() => {
    const it = this.item.value();
    return it ? `${reasonLabel(it.reason_code)} · ${it.client_name}` : null;
  });
  protected readonly crumbs = computed<readonly HxCrumb[]>(() => {
    const it = this.item.value();
    const crumbs: HxCrumb[] = [{ label: 'Conciliação', route: '/conciliacao' }];
    if (it?.run_id) {
      crumbs.push({ label: 'Execução', route: `/conciliacao/execucoes/${it.run_id}` });
    }
    crumbs.push({ label: it ? `Resultado · ${statusLabel(it.status)}` : 'Resultado' });
    return crumbs;
  });

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const it = this.item.value();
    if (!it) {
      return [];
    }
    const first = it.transactions?.[0] ?? it.movements?.[0];
    return [
      { label: 'Identificador', value: it.id, mono: true, copy: true },
      { label: 'Motivo', value: reasonLabel(it.reason_code), hint: it.reason_code },
      { label: 'Tipo de correspondência', value: matchTypeLabel(it.match_type) },
      { label: 'Cardinalidade', value: cardinalityLabel(it.cardinality), hint: it.cardinality === 'none' ? undefined : it.cardinality },
      { label: 'Origem do resultado', value: originLabel(it.origin) },
      { label: 'Confiança', value: it.confidence === null ? null : formatConfidence(it.confidence), mono: true, hint: it.confidence === null ? 'Não calculada: desconhecida, não zero' : undefined },
      { label: 'Diferença de datas', value: it.date_difference_days === null ? null : formatDayDifference(it.date_difference_days), hint: 'Movimentação em relação à data de referência da transação' },
      { label: 'Base do valor', value: it.amount_basis ? basisLabel(it.amount_basis) : null },
      { label: 'Moeda', value: it.currency, mono: true },
      { label: 'Sentido', value: first ? (DIRECTION_LABELS[first.direction] ?? first.direction) : null },
      { label: 'Empresa', value: first?.company_name },
      { label: 'Criado em', value: formatDateTime(it.created_at), hint: it.created_by ? `por ${it.created_by.full_name}` : undefined },
      { label: 'Revisado por', value: it.reviewed_by?.full_name, hint: it.reviewed_at ? formatDateTime(it.reviewed_at) : undefined },
    ];
  });

  // Histórico do registro: um registro por vez (o resultado pode agrupar vários).
  protected readonly historyChoice = signal('');
  private readonly records = computed<RecordRef[]>(() => {
    const it = this.item.value();
    return it ? [...(it.transactions ?? []), ...(it.movements ?? [])] : [];
  });
  protected readonly recordOptions = computed<readonly HxOption[]>(() =>
    this.records().map((record) => ({ value: record.id, label: recordSummary(record) })),
  );
  protected readonly historyTarget = computed<RecordRef | null>(
    () => this.records().find((record) => record.id === this.historyChoice()) ?? this.records()[0] ?? null,
  );
  // A chave é texto para o recurso só recarregar quando o registro muda de fato.
  protected readonly history = apiResource<RecordHistory, string>({
    params: () => {
      const target = this.historyTarget();
      return target ? `${target.kind}:${target.id}` : undefined;
    },
    load: (key) => this.api.history(...recordKey(key)),
  });
  protected readonly historyRows = computed(() => historyEntries(this.history.value()?.items, this.id()));

  // Associação manual: candidatos pontuados ao vivo, buscados só a pedido.
  protected readonly liveRequested = signal(false);
  protected readonly selected = signal<readonly string[]>([]);
  protected readonly live = apiResource<RecordCandidates, string>({
    params: () => {
      const it = this.item.value();
      const anchor = it && this.liveRequested() && this.canMatch && canManualMatch(it) ? anchorRecord(it) : null;
      return anchor ? `${anchor.kind}:${anchor.id}` : undefined;
    },
    load: (key) => this.api.candidates(...recordKey(key)),
  });
  protected readonly liveCandidates = computed(() => [...(this.live.value()?.candidates ?? [])].sort((a, b) => a.rank - b.rank));
  protected readonly selectionError = computed(() => {
    const it = this.item.value();
    return it ? manualSelectionError(it, this.selected()) : 'Resultado não carregado.';
  });
  protected readonly selectionMessage = computed(() => (this.selected().length === 0 ? null : this.selectionError()));

  // Decisão em andamento (modal com justificativa obrigatória).
  protected readonly action = signal<PendingAction | null>(null);
  protected readonly justification = signal('');
  protected readonly submitted = signal(false);
  protected readonly saving = signal(false);
  protected readonly failure = signal<string | null>(null);
  protected readonly stale = signal(false);
  private readonly apiJustificationError = signal<string | null>(null);

  protected readonly shownJustificationError = computed(
    () => this.apiJustificationError() ?? (this.submitted() ? justificationError(this.justification()) : null),
  );

  constructor() {
    // Outro resultado na mesma tela (navegação após aprovar sugestão): nada do anterior permanece.
    effect(() => {
      this.id();
      this.historyChoice.set('');
      this.liveRequested.set(false);
      this.selected.set([]);
      this.action.set(null);
    });
  }

  protected text(kind: ActionKind): ActionText {
    return ACTION_TEXT[kind];
  }

  protected money(value: string | null, currency: string): string {
    return formatMoney(value, { currency, sign: 'always' });
  }

  protected toggle(id: string, checked: boolean): void {
    this.selected.update((list) => (checked ? [...list.filter((other) => other !== id), id] : list.filter((other) => other !== id)));
  }

  protected open(kind: ActionKind, candidate: Candidate | null = null): void {
    this.justification.set('');
    this.submitted.set(false);
    this.failure.set(null);
    this.stale.set(false);
    this.apiJustificationError.set(null);
    this.action.set({ kind, candidate });
  }

  protected close(): void {
    if (!this.saving()) {
      this.action.set(null);
    }
  }

  protected submit(event: Event): void {
    event.preventDefault();
    const action = this.action();
    const it = this.item.value();
    if (!action || !it || this.saving()) {
      return;
    }
    this.submitted.set(true);
    this.apiJustificationError.set(null);
    this.failure.set(null);
    // Justificativa obrigatória: sem ela nada é enviado.
    if (justificationError(this.justification()) !== null) {
      return;
    }
    const request = this.request(action, it, this.justification().trim());
    if (!request) {
      this.failure.set('Escolha o candidato antes de decidir.');
      return;
    }
    this.saving.set(true);
    request.subscribe({
      next: (detail) => {
        this.saving.set(false);
        this.action.set(null);
        this.toast.push(ACTION_TEXT[action.kind].done, 'ok');
        this.selected.set([]);
        this.liveRequested.set(false);
        if (detail.id !== this.id()) {
          // Aprovação de sugestão e associação manual criam um resultado novo: é ele que passa a valer.
          void this.router.navigate(['/conciliacao/itens', detail.id]);
          return;
        }
        this.item.set(detail);
        this.history.reload();
      },
      error: (error: unknown) => {
        this.saving.set(false);
        const failure = decisionFailure(error, problemOf(error));
        this.apiJustificationError.set(failure.justification);
        this.failure.set(failure.message);
        this.stale.set(failure.stale);
      },
    });
  }

  protected reloadAfterConflict(): void {
    this.action.set(null);
    this.liveRequested.set(false);
    this.selected.set([]);
    this.item.reload();
    this.history.reload();
  }

  private has(check: (item: ItemDetail) => boolean): boolean {
    const it = this.item.value();
    return it ? check(it) : false;
  }

  private request(action: PendingAction, it: ItemDetail, justification: string): Observable<ItemDetail> | null {
    switch (action.kind) {
      case 'approve':
        return this.api.approve(it.id, { justification });
      case 'reject':
      case 'reject_all':
        return this.api.reject(it.id, { justification });
      case 'approve_candidate':
        return action.candidate?.id ? this.api.approve(it.id, { justification, candidate_id: action.candidate.id }) : null;
      case 'reject_candidate':
        return action.candidate?.id ? this.api.reject(it.id, { justification, candidate_id: action.candidate.id }) : null;
      case 'unmatch':
        return this.api.unmatch(it.id, justification);
      case 'match':
        return this.api.manualMatch(buildManualMatch(it, this.selected(), justification));
    }
  }
}
