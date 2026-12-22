import { ChangeDetectionStrategy, Component, computed, effect, inject, input, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { Observable } from 'rxjs';

import { apiResource, newIdempotencyKey } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxBreadcrumb,
  HxCard,
  HxCopy,
  HxCrumb,
  HxEmpty,
  HxError,
  HxField,
  HxJsonView,
  HxKeyValue,
  HxKeyValueItem,
  HxKeyValueRow,
  HxModal,
  HxMoney,
  HxMoneyInput,
  HxPageHeader,
  HxSection,
  HxSelect,
  HxSkeleton,
  HxTimeline,
  ToastService,
  formatDate,
  formatDateTime,
  isZeroDecimal,
  todayCivil,
} from '../../ui';
import { AuditsApi } from './audits.api';
import {
  CLOSE_OUTCOME_OPTIONS,
  Errors,
  MIN_TEXT,
  PROOF_OPTIONS,
  RESPONSE_OUTCOME_OPTIONS,
  buildCloseBody,
  buildEventBody,
  buildRecoveryBody,
  buildSubmissionBody,
  classificationLabel,
  classificationTone,
  closeOutcomeLabel,
  disputeStatusLabel,
  disputeStatusTone,
  disputeTimeline,
  failureOf,
  feeTypeLabel,
  lockReasons,
  requiredText,
  validateDisputeForm,
  validateRecovery,
  validateSubmission,
} from './audits.logic';
import { DisputeActions, DisputeDetailData, Lock, Recovery, UpdateDisputeBody } from './audits.model';

/** Usado só se o servidor não mandar `automation`: o aviso nunca some da tela. */
const AUTOMATION_FALLBACK =
  'O Hermes não envia contestações. O envio é feito por uma pessoa, fora do sistema, e registrado aqui com canal, data e protocolo.';

type ActionKind =
  | 'edit'
  | 'send_to_review'
  | 'request_authorization'
  | 'authorize'
  | 'refuse_authorization'
  | 'submit'
  | 'response'
  | 'note'
  | 'recovery'
  | 'reverse'
  | 'close';

interface ActionText {
  readonly title: string;
  readonly explain: string;
  readonly confirm: string;
  readonly done: string;
}

const ACTION_TEXT: Readonly<Record<ActionKind, ActionText>> = {
  edit: {
    title: 'Editar a contestação',
    explain: 'Contraparte, fundamentação e prazo só mudam enquanto a contestação está em rascunho ou em revisão interna.',
    confirm: 'Salvar',
    done: 'Contestação atualizada.',
  },
  send_to_review: {
    title: 'Encaminhar à revisão interna',
    explain: 'O rascunho passa para a revisão interna da equipe. Nada sai do sistema.',
    confirm: 'Encaminhar à revisão interna',
    done: 'Contestação encaminhada à revisão interna.',
  },
  request_authorization: {
    title: 'Pedir autorização',
    explain: 'A contestação fica aguardando a autorização de outra pessoa. Exige fundamentação e evidência documental em cada achado.',
    confirm: 'Pedir autorização',
    done: 'Autorização solicitada.',
  },
  authorize: {
    title: 'Autorizar a contestação',
    explain: 'A autorização congela o dossiê por hash. Exige MFA ativo na sua conta e não pode ser dada por quem participou da preparação. Autorizar não envia nada: libera o registro do envio feito por uma pessoa.',
    confirm: 'Autorizar',
    done: 'Contestação autorizada; dossiê congelado.',
  },
  refuse_authorization: {
    title: 'Recusar a autorização',
    explain: 'A contestação volta à preparação, com o motivo da recusa.',
    confirm: 'Recusar autorização',
    done: 'Autorização recusada.',
  },
  submit: {
    title: 'Registrar envio',
    explain: 'O Hermes NÃO envia nada à contraparte. Este formulário apenas registra um envio que VOCÊ já fez por fora do sistema: informe por qual canal, em que data e o protocolo recebido.',
    confirm: 'Registrar envio',
    done: 'Envio registrado.',
  },
  response: {
    title: 'Registrar resposta',
    explain: 'Registre a resposta recebida da contraparte.',
    confirm: 'Registrar resposta',
    done: 'Resposta registrada.',
  },
  note: {
    title: 'Registrar anotação',
    explain: 'A anotação entra na linha do tempo da contestação, que não pode ser editada.',
    confirm: 'Registrar anotação',
    done: 'Anotação registrada.',
  },
  recovery: {
    title: 'Registrar recuperação',
    explain: 'Sem comprovação não há valor recuperado: indique a transação de crédito, a movimentação ou o documento que prova o recebimento.',
    confirm: 'Registrar recuperação',
    done: 'Recuperação registrada.',
  },
  reverse: {
    title: 'Estornar recuperação',
    explain: 'O estorno anula o valor recuperado deste registro. O registro continua visível, com o motivo.',
    confirm: 'Estornar recuperação',
    done: 'Recuperação estornada.',
  },
  close: {
    title: 'Encerrar a contestação',
    explain: 'Contestação encerrada não recebe mais registros.',
    confirm: 'Encerrar',
    done: 'Contestação encerrada.',
  },
};

/** Campo de texto comum de cada ação; `null` = a ação tem campos próprios. */
const TEXT_FIELD: Readonly<Record<ActionKind, { label: string; what: string; required: boolean } | null>> = {
  edit: null,
  send_to_review: { label: 'Nota (opcional)', what: 'a nota', required: false },
  request_authorization: { label: 'Nota (opcional)', what: 'a nota', required: false },
  authorize: { label: 'Nota da autorização (opcional)', what: 'a nota', required: false },
  refuse_authorization: { label: 'Motivo da recusa', what: 'o motivo', required: true },
  submit: { label: 'Observação (opcional)', what: 'a observação', required: false },
  response: { label: 'Descrição da resposta', what: 'a descrição', required: true },
  note: { label: 'Anotação', what: 'a anotação', required: true },
  recovery: { label: 'Observação (opcional)', what: 'a observação', required: false },
  reverse: { label: 'Motivo do estorno', what: 'o motivo', required: true },
  close: { label: 'Motivo do encerramento', what: 'o motivo', required: true },
};

interface ActionButton {
  readonly kind: ActionKind;
  readonly label: string;
  readonly lock: Lock;
  readonly primary: boolean;
}

const FREE: Lock = { allowed: true, reasons: [] };

/** Detalhe de uma contestação: dossiê, linha do tempo, recuperações e as ações que o estado permite. */
@Component({
  selector: 'app-dispute-detail',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    RouterLink, HxBreadcrumb, HxPageHeader, HxSection, HxCard, HxKeyValue, HxKeyValueRow, HxBadge, HxMoney, HxMoneyInput,
    HxTimeline, HxCopy, HxJsonView, HxSkeleton, HxError, HxEmpty, HxModal, HxField, HxSelect,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (!canRead) {
      <hx-empty label="Sem permissão" message="Seu papel não tem a permissão de ver contestações (disputes.read)." />
    } @else if (dispute.loading() && !dispute.value()) {
      <hx-skeleton [count]="8" />
    } @else if (dispute.error(); as problem) {
      @if (problem.status === 404) {
        <hx-empty label="Contestação não encontrada" message="A contestação não existe ou está fora do seu escopo.">
          <a class="btn ghost compact" routerLink="/auditorias">Voltar às auditorias</a>
        </hx-empty>
      } @else {
        <hx-error [title]="problem.title" [detail]="problem.detail">
          <button type="button" class="ghost compact" (click)="dispute.reload()">Tentar de novo</button>
          <a class="btn ghost compact" routerLink="/auditorias">Voltar às auditorias</a>
        </hx-error>
      }
    } @else if (dispute.value(); as d) {
      <hx-page-header eyebrow="Contestação" [title]="d.code" [lead]="d.counterparty + ' · ' + d.client_name" />

      <p class="alert notice" role="note" data-test="automation">{{ d.automation || automationFallback }}</p>

      <hx-section label="Resumo">
        <hx-card>
          <hx-key-value [items]="facts()" [columns]="3">
            <hx-kv label="Estado"><span data-test="status"><hx-badge [label]="statusLabel(d.status)" [state]="statusTone(d.status)" /></span></hx-kv>
            <hx-kv label="Valor reclamado">
              <span data-test="claimed"><hx-money [value]="d.claimed_amount" [currency]="d.currency" /></span>
            </hx-kv>
            <hx-kv label="Valor recuperado (comprovado)">
              <span data-test="recovered"><hx-money [value]="d.recovered_amount" [currency]="d.currency" /></span>
            </hx-kv>
          </hx-key-value>
          <p class="eyebrow next">Fundamentação</p>
          <p class="text" data-test="grounds">{{ d.grounds || 'Ainda não escrita. É exigida para pedir a autorização.' }}</p>
          @if (d.sent_on) {
            <p class="eyebrow next">Envio registrado</p>
            <p class="text" data-test="submission">
              Enviada por uma pessoa em {{ date(d.sent_on) }}, por {{ d.channel_detail || 'canal não informado' }}@if (d.protocol) {, protocolo {{ d.protocol }}}.
              Registro feito@if (d.submitted_by) { por {{ d.submitted_by.full_name }}} em {{ dateTime(d.submitted_at) }}.
            </p>
          }
          @if (d.status === 'closed') {
            <p class="eyebrow next">Encerramento</p>
            <p class="text">{{ outcomeLabel(d.close_outcome) }}@if (d.closed_by) { · por {{ d.closed_by.full_name }}} em {{ dateTime(d.closed_at) }}. {{ d.close_reason || '' }}</p>
          }
        </hx-card>
      </hx-section>

      @if (buttons().length > 0) {
        <hx-section label="Ações">
          <hx-card>
            <p class="cluster">
              @for (button of buttons(); track button.kind) {
                <button type="button" class="compact" [class.primary]="button.primary" [class.ghost]="!button.primary"
                        [attr.data-action]="button.kind" [disabled]="!button.lock.allowed" (click)="open(button.kind)">{{ button.label }}</button>
              }
            </p>
            @if (blocked().length > 0) {
              <ul class="reasons" data-test="blocked">
                @for (button of blocked(); track button.kind) {
                  <li [attr.data-blocked]="button.kind">{{ button.label }}: {{ reasons(button.lock).join(' ') }}</li>
                }
              </ul>
            }
          </hx-card>
        </hx-section>
      }

      <hx-section label="Achados do dossiê">
        <hx-card>
          @if ((d.findings ?? []).length === 0) {
            <hx-empty label="Nenhum achado" message="A contestação não tem achados. Sem achados não há o que contestar." />
          } @else {
            <div class="scroll">
              <table data-test="findings">
                <caption class="sr-only">Achados que compõem a contestação</caption>
                <thead>
                  <tr>
                    <th scope="col">Data</th><th scope="col">Tipo de taxa</th><th scope="col">Classificação</th>
                    <th scope="col" class="num">Cobrado</th><th scope="col" class="num">Esperado</th>
                    <th scope="col" class="num">Reclamado</th><th scope="col" class="num">Recuperado</th>
                    <th scope="col" class="num">Evidências</th><th scope="col"><span class="sr-only">Abrir</span></th>
                  </tr>
                </thead>
                <tbody>
                  @for (f of d.findings ?? []; track f.id) {
                    <tr [class.revoked]="!f.active" [attr.data-finding]="f.audit_finding_id">
                      <td class="mono struck">{{ date(f.occurred_on) }}</td>
                      <td class="struck">{{ feeTypeLabel(f.fee_type) }}</td>
                      <td>
                        <hx-badge [label]="classificationLabel(f.classification)" [state]="classificationTone(f.classification)" />
                        @if (!f.active) { <span class="tag">retirado</span> }
                      </td>
                      <td class="num"><hx-money [value]="f.charged_value" [currency]="f.currency" /></td>
                      <td class="num"><hx-money [value]="f.expected_value" [currency]="f.currency" absentReason="Valor esperado desconhecido" /></td>
                      <td class="num"><hx-money [value]="f.claimed_amount" [currency]="f.currency" /></td>
                      <td class="num"><hx-money [value]="f.recovered_amount" [currency]="f.currency" /></td>
                      <td class="num mono">{{ f.evidence_count }}</td>
                      <td>@if (canReadAudits) { <a [routerLink]="['/auditorias/achados', f.audit_finding_id]">Abrir</a> }</td>
                    </tr>
                  }
                </tbody>
              </table>
            </div>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Recuperações">
        <hx-card>
          @for (r of d.recoveries ?? []; track r.id) {
            <div class="entry" [class.revoked]="r.reversed_at !== null" [attr.data-recovery]="r.id">
              <p class="head">
                <span class="struck"><hx-money [value]="r.amount" [currency]="r.currency" /> <span class="micro">· recebido em {{ date(r.received_on) }}</span></span>
                @if (r.reversed_at === null && canAuthorize) {
                  <button type="button" class="ghost compact" data-action="reverse" (click)="open('reverse', r)">Estornar</button>
                }
              </p>
              <p class="micro wrap" data-test="proof">
                Comprovação:
                @if (r.credit_transaction_id) { <a [routerLink]="['/transacoes', r.credit_transaction_id]">transação de crédito</a> }
                @if (r.credit_movement_id) { movimentação <span class="mono">{{ r.credit_movement_id }}</span> }
                @if (r.evidence_document_id) { <a [routerLink]="['/documentos', r.evidence_document_id]">documento</a> }
              </p>
              @if ((r.allocations ?? []).length > 0) {
                <p class="micro wrap">
                  Parcelas por achado:
                  @for (a of r.allocations ?? []; track a.audit_finding_id) {
                    <span class="mono">{{ a.audit_finding_id.slice(0, 8) }}…</span> <hx-money [value]="a.amount" [currency]="r.currency" />@if (!$last) {; }
                  }
                </p>
              }
              @if (r.note) { <p class="micro wrap">{{ r.note }}</p> }
              <p class="micro">Registrada por {{ r.recorded_by.full_name }} em {{ dateTime(r.recorded_at) }}</p>
              @if (r.reversed_at !== null) {
                <p class="micro wrap" data-test="reversed">
                  <strong>Estornada</strong> em {{ dateTime(r.reversed_at) }}@if (r.reversed_by) { por {{ r.reversed_by.full_name }}}. Motivo: {{ r.reversal_reason || 'não registrado' }}
                </p>
              }
            </div>
          } @empty {
            <hx-empty label="Nenhuma recuperação" message="Nenhum valor recuperado foi registrado. Só entra aqui o que tem comprovação." />
          }
        </hx-card>
      </hx-section>

      <hx-section label="Dossiê congelado">
        <hx-card data-test="dossier">
          @if (d.dossier_hash) {
            <p class="head">
              <span class="micro wrap">Hash do dossiê: <hx-copy [value]="d.dossier_hash" [truncate]="24" /></span>
              @if (d.dossier_intact === true) {
                <hx-badge label="Dossiê íntegro: o hash confere" state="ok" />
              } @else if (d.dossier_intact === false) {
                <hx-badge label="Hash NÃO confere: dossiê alterado" state="hot" />
              } @else {
                <hx-badge label="Integridade não verificada" state="neutral" />
              }
            </p>
            <p class="micro">Congelado na autorização@if (d.authorized_by) { por {{ d.authorized_by.full_name }}} em {{ dateTime(d.authorized_at) }}.</p>
            <hx-json-view [value]="d.dossier" label="dossiê congelado" [expandDepth]="1" />
          } @else {
            <hx-empty label="Dossiê ainda não congelado" message="O dossiê é congelado por hash no momento da autorização. Antes dela, os achados e as evidências ainda podem mudar." />
          }
        </hx-card>
      </hx-section>

      <hx-section label="Linha do tempo">
        <hx-card>
          <hx-timeline [events]="events()" emptyLabel="Sem eventos" emptyMessage="Nenhum evento foi registrado para esta contestação." />
        </hx-card>
      </hx-section>

      @if (action(); as kind) {
        <hx-modal [title]="text(kind).title" (closed)="close()">
          <form class="stack" (submit)="submit($event)" novalidate>
            <p [class]="kind === 'submit' ? 'alert notice' : 'micro'" [attr.role]="kind === 'submit' ? 'note' : null" data-test="explain">{{ text(kind).explain }}</p>

            @if (kind === 'edit') {
              <hx-field label="Contraparte" [required]="true" [maxlength]="200" [(value)]="counterparty" [error]="shown('counterparty')" />
              <hx-field label="Fundamentação" [multiline]="true" [rows]="5" [maxlength]="4000" [(value)]="grounds" />
              <hx-field label="Prazo (deixe vazio para remover)" type="date" [(value)]="deadline" [error]="shown('deadline')" />
            }
            @if (kind === 'submit') {
              <hx-field label="Canal por onde você enviou" [required]="true" [maxlength]="200" [(value)]="channelDetail" [error]="shown('channel_detail')"
                        hint="Ex.: portal da adquirente, e-mail ao gerente da conta, carta registrada." />
              <hx-field label="Data em que você enviou" type="date" [required]="true" [max]="today" [(value)]="sentOn" [error]="shown('sent_on')" />
              <hx-field label="Protocolo recebido (opcional)" [maxlength]="200" [(value)]="protocol" />
            }
            @if (kind === 'response') {
              <hx-select label="Resultado da resposta (opcional)" placeholder="Não informado" [options]="responseOutcomes" [(value)]="outcome" />
              <hx-field label="Data da resposta (opcional)" type="date" [max]="today" [(value)]="occurredOn" />
            }
            @if (kind === 'recovery') {
              <hx-money-input label="Valor recuperado" [required]="true" [currency]="d.currency" [(value)]="amount" [error]="shown('amount')" />
              <hx-field label="Data do recebimento" type="date" [required]="true" [max]="today" [(value)]="receivedOn" [error]="shown('received_on')" />
              <hx-select label="Comprovação" [required]="true" [options]="proofOptions" [(value)]="proofKind" [error]="shown('proof_kind')" />
              <hx-field label="Identificador da comprovação" [required]="true" [(value)]="proofId" [error]="shown('proof_id')"
                        hint="Identificador (UUID) da transação de crédito, da movimentação ou do documento." />
              @if (activeFindings().length > 1) {
                <p class="eyebrow">Parcela recuperada por achado</p>
                @for (f of activeFindings(); track f.audit_finding_id) {
                  <hx-money-input [label]="feeTypeLabel(f.fee_type) + ' · ' + date(f.occurred_on)" [currency]="d.currency"
                                  [value]="allocations()[f.audit_finding_id] ?? null" (valueChange)="allocate(f.audit_finding_id, $event)" />
                }
                @if (shown('allocations'); as message) { <p class="alert" role="alert">{{ message }}</p> }
              }
            }
            @if (kind === 'reverse' && reversing(); as r) {
              <p class="wrap"><strong>Recuperação:</strong> <hx-money [value]="r.amount" [currency]="r.currency" /> recebida em {{ date(r.received_on) }}</p>
            }
            @if (kind === 'close') {
              @if (hasRecovered()) {
                <p class="micro">Há valor recuperado registrado: o desfecho é o que os valores dizem. Para outro desfecho, estorne a recuperação antes.</p>
              } @else {
                <hx-select label="Desfecho" [required]="true" [options]="closeOutcomes" [(value)]="outcome" [error]="shown('outcome')" />
              }
            }

            @if (field(kind); as f) {
              <hx-field [label]="f.label" [multiline]="true" [rows]="3" [required]="f.required" [maxlength]="4000"
                        [hint]="f.required ? 'Obrigatório, com ao menos ' + minText + ' caracteres. Fica gravado na trilha.' : null"
                        [(value)]="note" [error]="shown('text')" />
            }

            @if (failure(); as message) {
              <div class="alert" role="alert">
                <p>{{ message }}</p>
                @if (stale()) {
                  <p><button type="button" class="ghost compact" (click)="reloadAfterConflict()">Recarregar a contestação</button></p>
                }
              </div>
            }
            <div class="cluster">
              <button type="button" class="ghost" (click)="close()">Cancelar</button>
              <button type="submit" class="primary" [disabled]="saving()">{{ saving() ? 'Salvando…' : text(kind).confirm }}</button>
            </div>
          </form>
        </hx-modal>
      }
    } @else {
      <hx-empty label="Contestação não encontrada" message="A contestação não existe ou está fora do seu escopo.">
        <a class="btn ghost compact" routerLink="/auditorias">Voltar às auditorias</a>
      </hx-empty>
    }
  `,
  styleUrl: './audits.css',
})
export class DisputeDetail {
  private readonly api = inject(AuditsApi);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  /** Parâmetro de rota `:id`. */
  readonly id = input.required<string>();

  protected readonly canRead = this.auth.can('disputes.read');
  protected readonly canPrepare = this.canRead && this.auth.can('disputes.prepare');
  protected readonly canAuthorize = this.canRead && this.auth.can('disputes.authorize');
  protected readonly canReadAudits = this.auth.can('audits.read');

  protected readonly automationFallback = AUTOMATION_FALLBACK;
  protected readonly minText = MIN_TEXT;
  protected readonly today = todayCivil();
  protected readonly proofOptions = PROOF_OPTIONS;
  protected readonly responseOutcomes = RESPONSE_OUTCOME_OPTIONS;
  protected readonly closeOutcomes = CLOSE_OUTCOME_OPTIONS;
  protected readonly statusLabel = disputeStatusLabel;
  protected readonly statusTone = disputeStatusTone;
  protected readonly classificationLabel = classificationLabel;
  protected readonly classificationTone = classificationTone;
  protected readonly feeTypeLabel = feeTypeLabel;
  protected readonly outcomeLabel = closeOutcomeLabel;
  protected readonly date = formatDate;
  protected readonly dateTime = formatDateTime;
  protected readonly reasons = lockReasons;

  protected readonly dispute = apiResource<DisputeDetailData, string>({
    params: () => (this.canRead ? this.id() : undefined),
    load: (id) => this.api.dispute(id),
  });

  protected readonly events = computed(() => disputeTimeline(this.dispute.value()?.events));
  protected readonly activeFindings = computed(() => (this.dispute.value()?.findings ?? []).filter((f) => f.active));
  private readonly activeFindingIds = computed(() => this.activeFindings().map((f) => f.audit_finding_id));
  /** Só para decidir o que mostrar; a comparação é decimal em string, sem `Number`. */
  protected readonly hasRecovered = computed(() => {
    const value = this.dispute.value()?.recovered_amount;
    return typeof value === 'string' && value !== '' && !isZeroDecimal(value);
  });

  protected readonly crumbs = computed<readonly HxCrumb[]>(() => {
    const d = this.dispute.value();
    return [{ label: 'Auditorias', route: '/auditorias' }, { label: d ? `Contestação · ${d.code}` : 'Contestação' }];
  });

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const d = this.dispute.value();
    if (!d) {
      return [];
    }
    return [
      { label: 'Código', value: d.code, mono: true, copy: true },
      { label: 'Contraparte', value: d.counterparty },
      { label: 'Moeda', value: d.currency, mono: true },
      { label: 'Prazo', value: d.deadline === null ? null : formatDate(d.deadline), mono: true, hint: d.deadline === null ? 'Sem prazo definido' : undefined },
      { label: 'Auditoria', value: d.audit_code, mono: true },
      { label: 'Empresa', value: d.company_name },
      { label: 'Achados', value: String(d.finding_count), mono: true },
      { label: 'Responsável', value: d.owner?.full_name },
      { label: 'Criada por', value: d.created_by?.full_name, hint: formatDateTime(d.created_at) },
      { label: 'Preparada por', value: d.prepared_by?.full_name, hint: d.prepared_at ? formatDateTime(d.prepared_at) : undefined },
      { label: 'Autorizada por', value: d.authorized_by?.full_name, hint: d.authorized_at ? `${formatDateTime(d.authorized_at)}${d.authorization_note ? ` · ${d.authorization_note}` : ''}` : 'Ainda não autorizada' },
    ];
  });

  /** Botões que a permissão concede; `actions.*` do servidor só desabilita e explica. */
  protected readonly buttons = computed<readonly ActionButton[]>(() => {
    const actions: DisputeActions | undefined = this.dispute.value()?.actions;
    if (!actions) {
      return [];
    }
    const list: ActionButton[] = [];
    if (this.canPrepare) {
      list.push({ kind: 'edit', label: 'Editar', lock: actions.edit, primary: false });
      list.push({ kind: 'send_to_review', label: 'Encaminhar à revisão interna', lock: actions.send_to_review, primary: false });
      list.push({ kind: 'request_authorization', label: 'Pedir autorização', lock: actions.request_authorization, primary: false });
    }
    if (this.canAuthorize) {
      list.push({ kind: 'authorize', label: 'Autorizar', lock: actions.authorize, primary: true });
      list.push({ kind: 'refuse_authorization', label: 'Recusar autorização', lock: actions.refuse_authorization, primary: false });
    }
    if (this.canPrepare) {
      // Nunca "Enviar": o sistema não envia; a pessoa registra o envio que fez.
      list.push({ kind: 'submit', label: 'Registrar envio', lock: actions.submit, primary: false });
      list.push({ kind: 'response', label: 'Registrar resposta', lock: actions.record_response, primary: false });
      list.push({ kind: 'note', label: 'Registrar anotação', lock: FREE, primary: false });
      list.push({ kind: 'recovery', label: 'Registrar recuperação', lock: actions.record_recovery, primary: false });
      list.push({ kind: 'close', label: 'Encerrar', lock: actions.close, primary: false });
    }
    return list;
  });
  protected readonly blocked = computed(() => this.buttons().filter((button) => !button.lock.allowed));

  // Ação em andamento.
  protected readonly action = signal<ActionKind | null>(null);
  protected readonly reversing = signal<Recovery | null>(null);
  protected readonly note = signal('');
  protected readonly counterparty = signal('');
  protected readonly grounds = signal('');
  protected readonly deadline = signal('');
  protected readonly channelDetail = signal('');
  protected readonly sentOn = signal('');
  protected readonly protocol = signal('');
  protected readonly outcome = signal('');
  protected readonly occurredOn = signal('');
  protected readonly amount = signal<string | null>(null);
  protected readonly receivedOn = signal('');
  protected readonly proofKind = signal('');
  protected readonly proofId = signal('');
  protected readonly allocations = signal<Readonly<Record<string, string | null>>>({});
  protected readonly submitted = signal(false);
  protected readonly saving = signal(false);
  protected readonly failure = signal<string | null>(null);
  protected readonly stale = signal(false);
  /** Uma chave por abertura do formulário de recuperação; reaproveitada em toda nova tentativa dele. */
  private recoveryKey = '';

  private readonly recoveryForm = computed(() => ({
    amount: this.amount(),
    received_on: this.receivedOn(),
    proof_kind: this.proofKind(),
    proof_id: this.proofId(),
    allocations: this.allocations(),
    note: this.note(),
  }));
  private readonly submissionForm = computed(() => ({
    channel_detail: this.channelDetail(),
    sent_on: this.sentOn(),
    protocol: this.protocol(),
    note: this.note(),
  }));

  private readonly errors = computed<Errors>(() => {
    const kind = this.action();
    if (!kind) {
      return {};
    }
    const out: Record<string, string> = {};
    switch (kind) {
      case 'edit':
        Object.assign(out, validateDisputeForm({ counterparty: this.counterparty(), grounds: this.grounds(), deadline: this.deadline() }));
        break;
      case 'submit':
        Object.assign(out, validateSubmission(this.submissionForm(), this.today));
        break;
      case 'recovery':
        Object.assign(out, validateRecovery(this.recoveryForm(), this.activeFindingIds(), this.today));
        break;
      case 'close':
        if (!this.hasRecovered() && this.outcome() === '') {
          out['outcome'] = 'Sem valor recuperado, informe o desfecho: não recuperada ou retirada.';
        }
        break;
      default:
        break;
    }
    const field = TEXT_FIELD[kind];
    if (field?.required) {
      const problem = requiredText(this.note(), field.what);
      if (problem !== null) {
        out['text'] = problem;
      }
    }
    return out;
  });

  constructor() {
    // Outra contestação na mesma tela: nada da anterior permanece.
    effect(() => {
      this.id();
      this.action.set(null);
    });
  }

  protected text(kind: ActionKind): ActionText {
    return ACTION_TEXT[kind];
  }

  protected field(kind: ActionKind): { label: string; required: boolean } | null {
    return TEXT_FIELD[kind];
  }

  protected shown(field: string): string | null {
    return this.submitted() ? (this.errors()[field] ?? null) : null;
  }

  protected allocate(findingId: string, value: string | null): void {
    this.allocations.update((current) => ({ ...current, [findingId]: value }));
  }

  protected open(kind: ActionKind, recovery: Recovery | null = null): void {
    const d = this.dispute.value();
    this.note.set('');
    this.counterparty.set(d?.counterparty ?? '');
    this.grounds.set(d?.grounds ?? '');
    this.deadline.set(d?.deadline ?? '');
    this.channelDetail.set('');
    this.sentOn.set('');
    this.protocol.set('');
    this.outcome.set('');
    this.occurredOn.set('');
    this.amount.set(null);
    this.receivedOn.set('');
    this.proofKind.set('');
    this.proofId.set('');
    this.allocations.set({});
    this.reversing.set(recovery);
    this.submitted.set(false);
    this.failure.set(null);
    this.stale.set(false);
    if (kind === 'recovery') {
      this.recoveryKey = newIdempotencyKey();
    }
    this.action.set(kind);
  }

  protected close(): void {
    if (!this.saving()) {
      this.action.set(null);
    }
  }

  protected submit(event: Event): void {
    event.preventDefault();
    const kind = this.action();
    const d = this.dispute.value();
    if (!kind || !d || this.saving()) {
      return;
    }
    this.submitted.set(true);
    this.failure.set(null);
    if (Object.keys(this.errors()).length > 0) {
      return;
    }
    const request = this.request(kind, d);
    if (!request) {
      return;
    }
    this.saving.set(true);
    request.subscribe({
      next: (detail) => {
        this.saving.set(false);
        this.action.set(null);
        this.toast.push(ACTION_TEXT[kind].done, 'ok');
        this.dispute.set(detail);
      },
      error: (error: unknown) => {
        this.saving.set(false);
        const failure = failureOf(error);
        // 403 `mfa_required`, 422 `segregation_of_duties` e 409: a mensagem é a do servidor.
        this.failure.set(failure.message);
        this.stale.set(failure.stale);
      },
    });
  }

  protected reloadAfterConflict(): void {
    this.action.set(null);
    this.dispute.reload();
  }

  private request(kind: ActionKind, d: DisputeDetailData): Observable<DisputeDetailData> | null {
    const text = this.note().trim();
    switch (kind) {
      case 'edit':
        return this.api.updateDispute(d.id, this.editBody(d));
      case 'send_to_review':
        return this.api.sendToReview(d.id, text);
      case 'request_authorization':
        return this.api.requestAuthorization(d.id, text);
      case 'authorize':
        return this.api.authorize(d.id, text);
      case 'refuse_authorization':
        return this.api.refuseAuthorization(d.id, text);
      case 'submit':
        return this.api.recordSubmission(d.id, buildSubmissionBody(this.submissionForm()));
      case 'response':
        return this.api.addEvent(d.id, buildEventBody('response_recorded', text, this.outcome(), this.occurredOn()));
      case 'note':
        return this.api.addEvent(d.id, buildEventBody('note', text, '', ''));
      case 'recovery':
        return this.api.recordRecovery(d.id, buildRecoveryBody(this.recoveryForm(), this.activeFindingIds()), this.recoveryKey);
      case 'reverse': {
        const recovery = this.reversing();
        return recovery ? this.api.reverseRecovery(d.id, recovery.id, text) : null;
      }
      case 'close':
        return this.api.closeDispute(d.id, buildCloseBody(this.hasRecovered() ? '' : this.outcome(), text));
    }
  }

  private editBody(d: DisputeDetailData): UpdateDisputeBody {
    const body: UpdateDisputeBody = { counterparty: this.counterparty().trim(), grounds: this.grounds().trim() };
    if (this.deadline() !== '') {
      body.deadline = this.deadline();
    } else if (d.deadline !== null) {
      body.clear_deadline = true;
    }
    return body;
  }
}
