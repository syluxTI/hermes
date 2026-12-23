import { ChangeDetectionStrategy, Component, computed, effect, inject, input, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { Observable } from 'rxjs';

import { apiResource } from '../../core/api';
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
  HxKeyValue,
  HxKeyValueItem,
  HxModal,
  HxMoney,
  HxOption,
  HxPageHeader,
  HxSection,
  HxSelect,
  HxSkeleton,
  HxTimeline,
  ToastService,
  formatDate,
  formatDateTime,
} from '../../ui';
import { AuditsApi } from './audits.api';
import {
  BASIS_OPTIONS,
  EVIDENCE_TYPE_OPTIONS,
  Errors,
  MIN_TEXT,
  CLASSIFICATION_OPTIONS,
  auditStatusLabel,
  buildEvidenceBody,
  classificationLabel,
  classificationTone,
  evidenceTargets,
  evidenceTypeLabel,
  expectedSourceLabel,
  failureOf,
  feeTypeLabel,
  findingStatusLabel,
  findingStatusTone,
  formatConfidence,
  formatPercent,
  historyTimeline,
  lockReasons,
  originLabel,
  requiredText,
  validateClassify,
  validateEvidence,
} from './audits.logic';
import { Evidence, FindingDetailData, Lock, Locks } from './audits.model';

type ActionKind = 'classify' | 'confirm_irregular' | 'approve' | 'reject' | 'reopen' | 'resolve' | 'evidence' | 'revoke';

interface ActionText {
  readonly title: string;
  readonly explain: string;
  readonly confirm: string;
  readonly done: string;
}

const ACTION_TEXT: Readonly<Record<ActionKind, ActionText>> = {
  classify: {
    title: 'Classificar o achado',
    explain: 'A classificação é uma revisão humana e fica na trilha com a fundamentação. "Sem base documental" não fundamenta "possivelmente indevida", e comparação com o mercado é contexto, nunca base.',
    confirm: 'Classificar',
    done: 'Achado classificado.',
  },
  confirm_irregular: {
    title: 'Confirmar irregularidade',
    explain: 'Irregularidade confirmada exige evidência documental, revisão anterior feita por OUTRA pessoa e a sua permissão de aprovação. A decisão fica na trilha com a fundamentação.',
    confirm: 'Confirmar irregularidade',
    done: 'Irregularidade confirmada.',
  },
  approve: {
    title: 'Aprovar o achado',
    explain: 'A aprovação confirma a classificação revisada. Quem revisou o achado não pode aprová-lo.',
    confirm: 'Aprovar',
    done: 'Achado aprovado.',
  },
  reject: {
    title: 'Devolver ao revisor',
    explain: 'O achado volta para quem revisa, com o motivo da devolução.',
    confirm: 'Devolver',
    done: 'Achado devolvido ao revisor.',
  },
  reopen: {
    title: 'Reabrir o achado',
    explain: 'O achado volta a aguardar revisão. A classificação e as evidências permanecem no histórico.',
    confirm: 'Reabrir',
    done: 'Achado reaberto.',
  },
  resolve: {
    title: 'Resolver reavaliação',
    explain: 'Registre o que foi conferido: a base usada pelo achado mudou (cláusula substituída ou nova execução) e alguém precisa dizer se a conclusão se mantém.',
    confirm: 'Resolver reavaliação',
    done: 'Reavaliação resolvida.',
  },
  evidence: {
    title: 'Anexar evidência',
    explain: 'A evidência é imutável: o que foi anexado não muda mais; só pode ser revogada, com motivo. Referência de mercado é contexto e nunca base.',
    confirm: 'Anexar evidência',
    done: 'Evidência anexada.',
  },
  revoke: {
    title: 'Revogar evidência',
    explain: 'A evidência não é apagada: continua visível, riscada, com o motivo da revogação.',
    confirm: 'Revogar evidência',
    done: 'Evidência revogada.',
  },
};

/** Rótulo do campo de texto de cada ação e se ele é obrigatório (≥ 10 caracteres). */
const TEXT_FIELD: Readonly<Record<ActionKind, { label: string; what: string; required: boolean }>> = {
  classify: { label: 'Fundamentação', what: 'a fundamentação', required: true },
  confirm_irregular: { label: 'Fundamentação', what: 'a fundamentação', required: true },
  approve: { label: 'Nota da aprovação (opcional)', what: 'a nota', required: false },
  reject: { label: 'Motivo da devolução', what: 'o motivo', required: true },
  reopen: { label: 'Motivo da reabertura', what: 'o motivo', required: true },
  resolve: { label: 'O que foi conferido', what: 'a nota da reavaliação', required: true },
  evidence: { label: 'Nota', what: 'a nota', required: false },
  revoke: { label: 'Motivo da revogação', what: 'o motivo', required: true },
};

interface ActionButton {
  readonly kind: ActionKind;
  readonly label: string;
  readonly lock: Lock;
  readonly primary: boolean;
}

/** Detalhe de um achado: os doze campos, cálculo explicado, evidências, histórico e decisões. */
@Component({
  selector: 'app-finding-detail',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    RouterLink, HxBreadcrumb, HxPageHeader, HxSection, HxCard, HxKeyValue, HxBadge, HxMoney, HxTimeline, HxCopy,
    HxSkeleton, HxError, HxEmpty, HxModal, HxField, HxSelect,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (!canRead) {
      <hx-empty label="Sem permissão" message="Seu papel não tem a permissão de ver auditorias (audits.read)." />
    } @else if (finding.loading() && !finding.value()) {
      <hx-skeleton [count]="8" />
    } @else if (finding.error(); as problem) {
      @if (problem.status === 404) {
        <hx-empty label="Achado não encontrado" message="O achado não existe ou está fora do seu escopo.">
          <a class="btn ghost compact" routerLink="/auditorias">Voltar às auditorias</a>
        </hx-empty>
      } @else {
        <hx-error [title]="problem.title" [detail]="problem.detail">
          <button type="button" class="ghost compact" (click)="finding.reload()">Tentar de novo</button>
          <a class="btn ghost compact" routerLink="/auditorias">Voltar às auditorias</a>
        </hx-error>
      }
    } @else if (finding.value(); as f) {
      <hx-page-header eyebrow="Achado de auditoria" [title]="classificationLabel(f.classification)" [lead]="lead()">
        @for (button of buttons(); track button.kind) {
          <button type="button" class="compact" [class.primary]="button.primary" [class.ghost]="!button.primary"
                  [attr.data-action]="button.kind" [disabled]="!button.lock.allowed" (click)="open(button.kind)">{{ button.label }}</button>
        }
      </hx-page-header>

      @if (blocked().length > 0) {
        <div class="alert cold" role="status" data-test="blocked">
          <p><strong>Ações indisponíveis agora</strong></p>
          <ul class="reasons">
            @for (button of blocked(); track button.kind) {
              <li [attr.data-blocked]="button.kind">{{ button.label }}: {{ reasons(button.lock).join(' ') }}</li>
            }
          </ul>
        </div>
      }
      @if (canClassify && !canApprove) {
        <p class="alert cold" role="status" data-test="irregular-permission">
          Confirmar irregularidade exige também a permissão de aprovação (audits.approve), que o seu papel não tem.
        </p>
      }
      @if (!f.active) {
        <p class="alert warn" role="status">
          <strong>Achado encerrado.</strong> @if (f.ended_at) { Em {{ dateTime(f.ended_at) }}. } {{ f.end_reason || '' }}
          Ele fica guardado como histórico e não recebe mais decisões.
        </p>
      }

      @if (f.needs_reevaluation || staleUses().length > 0) {
        <div class="alert warn" role="alert" data-test="reevaluation">
          <p><strong>Pendência de reavaliação.</strong> {{ f.reevaluation_reason || 'A base usada por este achado mudou.' }}</p>
          @for (use of staleUses(); track use.id) {
            <p class="micro wrap" [attr.data-stale]="use.id">
              Cláusula "{{ use.clause_label }}" (versão {{ use.clause_version }}) ficou desatualizada@if (use.stale_at) { em {{ dateTime(use.stale_at) }} }:
              {{ use.stale_reason || 'motivo não registrado' }}.
              <a [routerLink]="['/contratos', use.contract_id]">Abrir o contrato</a>
            </p>
          }
          @if (canClassify) {
            <p><button type="button" class="ghost compact" data-action="resolve" (click)="open('resolve')">Resolver reavaliação</button></p>
          }
        </div>
      }

      <hx-section label="Os doze campos do achado">
        <hx-card>
          <div class="grid" data-test="twelve">
            <div data-field="expected_value">
              <p class="eyebrow">Valor esperado</p>
              <hx-money [value]="f.expected_value" [currency]="f.currency" [scale]="6" absentReason="Valor esperado desconhecido: nenhuma fonte o estabelece" />
              @if (f.expected_value === null) { <span class="micro block">desconhecido (não é zero)</span> }
            </div>
            <div data-field="charged_value">
              <p class="eyebrow">Valor cobrado</p>
              <hx-money [value]="f.charged_value" [currency]="f.currency" [scale]="6" />
            </div>
            <div data-field="difference_value">
              <p class="eyebrow">Diferença (cobrado − esperado)</p>
              <hx-money [value]="f.difference_value" [currency]="f.currency" [scale]="6" sign="always" absentReason="Sem valor esperado não há diferença apurada" />
              @if (f.difference_value === null) { <span class="micro block">não apurada</span> }
            </div>
            <div data-field="origin">
              <p class="eyebrow">Origem</p>
              <p>{{ originLabel(f.origin) }}</p>
            </div>
            <div data-field="rule">
              <p class="eyebrow">Regra e versão</p>
              <p class="mono wrap">{{ f.rule_key }} · v{{ f.rule_version }}</p>
            </div>
            <div data-field="reference_document">
              <p class="eyebrow">Documento de referência</p>
              @if (f.reference_document; as doc) {
                <p class="wrap"><a [routerLink]="['/documentos', doc.id]">{{ doc.title }}</a> <span class="micro">· versão {{ doc.current_version }}</span></p>
              } @else {
                <p>— <span class="micro block">nenhum documento sustenta o valor esperado</span></p>
              }
            </div>
            <div data-field="data_source">
              <p class="eyebrow">Fonte do dado</p>
              <p class="wrap">{{ f.data_source || '—' }}</p>
            </div>
            <div data-field="confidence">
              <p class="eyebrow">Confiança</p>
              <p class="mono">{{ confidence(f.confidence) }}</p>
            </div>
            <div data-field="financial_impact">
              <p class="eyebrow">Impacto financeiro</p>
              <hx-money [value]="f.financial_impact" [currency]="f.currency" [scale]="6" absentReason="Impacto desconhecido: sem valor esperado não há impacto apurado" />
              @if (f.financial_impact === null) { <span class="micro block">desconhecido (não é zero)</span> }
            </div>
            <div data-field="requires_validation">
              <p class="eyebrow">Requer validação</p>
              <p>{{ f.requires_validation ? 'Sim: precisa de validação humana' : 'Não' }}</p>
            </div>
          </div>
          <div class="next" data-field="rationale">
            <p class="eyebrow">Fundamentação</p>
            <p class="text">{{ f.rationale || 'Nenhuma fundamentação registrada.' }}</p>
          </div>
          <div class="next" data-field="limitations">
            <p class="eyebrow">Limitações</p>
            <p class="text">{{ f.limitations || 'Nenhuma limitação registrada.' }}</p>
          </div>
        </hx-card>
      </hx-section>

      <hx-section label="Classificação e fonte do valor esperado">
        <hx-card>
          <div class="grid">
            <div data-test="classification">
              <p class="eyebrow">Classificação atual</p>
              <hx-badge [label]="classificationLabel(f.classification)" [state]="classificationTone(f.classification)" />
              <span class="micro block">dada por: {{ originLabel(f.classification_origin) }}</span>
            </div>
            <div data-test="engine-classification">
              <p class="eyebrow">Classificação do motor</p>
              <hx-badge [label]="classificationLabel(f.engine_classification)" [state]="classificationTone(f.engine_classification)" />
              <span class="micro block">o motor só constata; não conclui irregularidade</span>
            </div>
            <div>
              <p class="eyebrow">Estado</p>
              <hx-badge [label]="findingStatusLabel(f.status)" [state]="findingStatusTone(f.status)" />
            </div>
            <div data-test="expected-source">
              <p class="eyebrow">Fonte do valor esperado</p>
              <p>{{ expectedSourceLabel(f.expected_source) }}</p>
              @if (f.expected_source !== 'none') {
                <span class="micro block">{{ f.expected_source_validated ? 'fonte validada por uma pessoa' : 'fonte ainda NÃO validada por uma pessoa' }}</span>
              }
            </div>
          </div>
          @if (f.classification === 'no_documentary_basis_found') {
            <p class="alert cold next" role="note" data-test="no-basis-note">
              Sem base documental significa que nenhum documento foi encontrado para estabelecer o valor esperado.
              É ausência de informação: não afirma que a cobrança seja incorreta.
            </p>
          }
          @if (f.source_conflict) {
            <p class="alert warn next" role="status" data-test="source-conflict">
              <strong>Conflito de fontes.</strong> Mais de uma fonte estabelece o valor esperado com resultados diferentes; prevaleceu a de maior hierarquia. Veja os conflitos no cálculo.
            </p>
          }
          @if (f.charged_after_contract_end) {
            <p class="alert warn next" role="status" data-test="after-contract-end">
              <strong>Cobrança após o fim do contrato.</strong> A data da cobrança é posterior ao término do contrato com a contraparte.
            </p>
          }
          <hx-key-value class="next" [items]="facts()" [columns]="3" />
          @if (f.review_rationale) {
            <p class="eyebrow next">Fundamentação da revisão humana</p>
            <p class="text">{{ f.review_rationale }}</p>
          }
          <p class="cluster next">
            <a [routerLink]="['/transacoes', f.transaction_id]">Abrir a transação</a>
            @if (f.contract_id) { <a [routerLink]="['/contratos', f.contract_id]">Abrir o contrato</a> }
            @if (f.dispute_id && canReadDisputes) { <a [routerLink]="['/auditorias/contestacoes', f.dispute_id]">Abrir a contestação {{ f.dispute_code }}</a> }
          </p>
        </hx-card>
      </hx-section>

      <hx-section label="Cálculo explicado">
        <hx-card data-test="calculation">
          @if (!f.calculation) {
            <hx-empty label="Sem cálculo gravado" message="O motor não gravou a memória de cálculo deste achado." />
          } @else {
            <p class="micro wrap">
              Motor {{ f.calculation.engine_version || '—' }} · regras {{ f.calculation.ruleset_version || '—' }} · data do fato {{ date(f.calculation.fact_date) }} ·
              tolerância {{ f.calculation.tolerance ?? '—' }}@if (f.calculation.clause_outcome) { · busca de cláusula: {{ f.calculation.clause_outcome }} }
            </p>
            <p class="eyebrow next">Passos</p>
            @if (steps().length === 0) {
              <p class="micro">Nenhum passo registrado.</p>
            } @else {
              <div class="scroll">
                <table>
                  <caption class="sr-only">Passos do cálculo</caption>
                  <thead><tr><th scope="col">Passo</th><th scope="col">Fórmula</th><th scope="col" class="num">Valor</th><th scope="col">Observação</th></tr></thead>
                  <tbody>
                    @for (step of steps(); track step.key) {
                      <tr [attr.data-step]="step.key">
                        <td>{{ step.label }}</td>
                        <td class="mono wrap">{{ step.formula || '—' }}</td>
                        <td class="num mono">{{ step.value ?? '—' }}@if (step.value !== null && step.unit) { {{ step.unit }} }</td>
                        <td class="wrap">{{ step.note || '' }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </div>
            }
            <p class="eyebrow next">Cláusulas consideradas</p>
            @for (clause of clauses(); track clause.id) {
              <div class="entry" [attr.data-clause]="clause.id">
                <p class="wrap">
                  <strong>{{ clause.label }}</strong> · versão {{ clause.version }} · {{ expectedSourceLabel(clause.source) }}@if (clause.amendment_number !== null) { nº {{ clause.amendment_number }} }
                  · <a [routerLink]="['/contratos', clause.contract_id]">{{ clause.contract_title }}</a>
                </p>
                <p class="micro wrap">
                  @if (clause.rate !== null) { taxa {{ percent(clause.rate) }} · }
                  @if (clause.amount !== null) { valor {{ clause.currency }} {{ clause.amount }} · }
                  vigência {{ date(clause.valid_from) }} a {{ clause.valid_to ? date(clause.valid_to) : 'sem término' }} ·
                  {{ clause.validated ? 'validada por uma pessoa' : 'NÃO validada por uma pessoa' }}
                  @if (clause.document_id) { · <a [routerLink]="['/documentos', clause.document_id]">{{ clause.document_title || 'documento' }}</a>@if (clause.page_number !== null) {, página {{ clause.page_number }} } }
                </p>
                @if (clause.text_excerpt) { <p class="micro wrap">“{{ clause.text_excerpt }}”</p> }
              </div>
            } @empty {
              <p class="micro">Nenhuma cláusula foi considerada no cálculo.</p>
            }
            <p class="eyebrow next">Conflitos entre fontes</p>
            @for (conflict of conflicts(); track $index) {
              <div class="entry" data-conflict>
                <p class="wrap">{{ conflict.description }}</p>
                <p class="micro wrap">
                  Prevaleceu {{ expectedSourceLabel(conflict.prevailing_source) }} ({{ conflict.prevailing_value ?? '—' }}) sobre
                  {{ expectedSourceLabel(conflict.overridden_source) }} ({{ conflict.overridden_value ?? '—' }}).
                </p>
              </div>
            } @empty {
              <p class="micro">Nenhum conflito entre fontes.</p>
            }
          }
        </hx-card>
      </hx-section>

      <hx-section label="Evidências">
        <hx-card>
          <p class="micro">{{ f.documentary_evidence_count }} evidência(s) documental(is) vigente(s) de {{ f.evidence_count }} anexada(s).</p>
          @for (e of evidences(); track e.id) {
            <div class="entry" [class.revoked]="e.revoked_at !== null" [attr.data-evidence]="e.id">
              <p class="head">
                <span class="wrap struck">
                  <strong>{{ evidenceTypeLabel(e.evidence_type) }}</strong> · {{ e.documentary ? 'documental' : 'não documental' }} · {{ originLabel(e.origin) }}
                </span>
                @if (e.revoked_at === null && canClassify) {
                  <button type="button" class="ghost compact" data-action="revoke" (click)="open('revoke', e)">Revogar</button>
                }
              </p>
              <div class="struck">
                @if (e.document; as doc) {
                  <p class="micro wrap">
                    Documento <a [routerLink]="['/documentos', doc.id]">{{ doc.title }}</a>
                    @if (e.document_version !== null) { · versão {{ e.document_version }} }
                    @if (e.page_number !== null) { · página {{ e.page_number }} }
                  </p>
                }
                @if (e.excerpt) { <p class="micro wrap">Trecho: “{{ e.excerpt }}”</p> }
                @if (e.contract_clause_id) {
                  <p class="micro wrap">
                    Cláusula {{ e.clause_label || e.contract_clause_id }}@if (e.clause_version !== null) { · versão {{ e.clause_version }} }
                    @if (e.contract_id) { · <a [routerLink]="['/contratos', e.contract_id]">abrir o contrato</a> }
                  </p>
                }
                @if (e.tax_rule_id) { <p class="micro wrap">Regra tributária <a [routerLink]="['/tributacao/regras', e.tax_rule_id]">{{ e.tax_rule_title || e.tax_rule_id }}</a></p> }
                @if (e.transaction_id) { <p class="micro"><a [routerLink]="['/transacoes', e.transaction_id]">Transação</a></p> }
                @if (e.movement_id) { <p class="micro wrap">Movimentação <span class="mono">{{ e.movement_id }}</span></p> }
                @if (e.raw_record_id) { <p class="micro wrap">Registro bruto <hx-copy [value]="e.raw_record_id" [truncate]="17" /></p> }
                @if (e.reconciliation_item_id) { <p class="micro"><a [routerLink]="['/conciliacao/itens', e.reconciliation_item_id]">Resultado de conciliação</a></p> }
                @if (e.note) { <p class="micro wrap">Nota: {{ e.note }}</p> }
              </div>
              <p class="micro wrap">
                Anexada em {{ dateTime(e.added_at) }}@if (e.added_by) { por {{ e.added_by.full_name }} } · hash <hx-copy [value]="e.hash" [truncate]="17" />
              </p>
              @if (e.revoked_at !== null) {
                <p class="micro wrap" data-test="revoked">
                  <strong>Revogada</strong> em {{ dateTime(e.revoked_at) }}@if (e.revoked_by) { por {{ e.revoked_by.full_name }} }. Motivo: {{ e.revoke_reason || 'não registrado' }}
                </p>
              }
            </div>
          } @empty {
            <hx-empty label="Nenhuma evidência" message="Nenhuma evidência foi anexada a este achado. Sem evidência documental não há irregularidade confirmada." />
          }
        </hx-card>
      </hx-section>

      <hx-section label="Histórico">
        <hx-card>
          <hx-timeline [events]="history()" emptyLabel="Sem histórico" emptyMessage="Nenhum evento foi registrado para este achado." />
        </hx-card>
      </hx-section>

      @if (action(); as kind) {
        <hx-modal [title]="text(kind).title" (closed)="close()">
          <form class="stack" (submit)="submit($event)" novalidate>
            <p class="micro">{{ text(kind).explain }}</p>

            @if (kind === 'classify') {
              <hx-select label="Classificação" [required]="true" [options]="classifyOptions()" [(value)]="classification" [error]="shown('classification')"
                         [hint]="irregularAvailable() ? null : 'Irregularidade confirmada está indisponível: ' + irregularWhy()" />
              <hx-select label="Fundamento (opcional)" placeholder="Não declarado" [options]="basisOptions" [(value)]="basis" />
            }
            @if (kind === 'confirm_irregular') {
              <p class="wrap">Nova classificação: <strong>{{ classificationLabel('irregular_confirmed') }}</strong></p>
              <hx-select label="Fundamento (opcional)" placeholder="Não declarado" [options]="basisOptions" [(value)]="basis" />
            }
            @if (kind === 'evidence') {
              <hx-select label="Tipo de evidência" [required]="true" [options]="evidenceTypeOptions" [value]="evidenceType()" (valueChange)="pickEvidenceType($event)" [error]="shown('evidence_type')" />
              @if (targets().length > 1) {
                <hx-select label="Alvo" [required]="true" [allowEmpty]="false" [options]="targets()" [value]="target()" (valueChange)="pickTarget($event)" [error]="shown('target')" />
              }
              @if (targets().length > 0) {
                <hx-field [label]="'Identificador: ' + targetLabel()" [required]="true" [(value)]="targetId" [error]="shown('target_id')"
                          hint="Identificador (UUID) do registro, copiado da tela dele." />
              }
              @if (target() === 'document_id') {
                <div class="form-grid">
                  <hx-field label="Versão do documento (opcional)" inputmode="numeric" [(value)]="documentVersion" [error]="shown('document_version')" />
                  <hx-field label="Página (opcional)" inputmode="numeric" [(value)]="pageNumber" [error]="shown('page_number')" />
                </div>
                <hx-field label="Trecho (opcional)" [multiline]="true" [rows]="3" [maxlength]="8000" [(value)]="excerpt" />
              }
            }
            @if (kind === 'revoke' && revoking(); as e) {
              <p class="wrap"><strong>Evidência:</strong> {{ evidenceTypeLabel(e.evidence_type) }}@if (e.document) { · {{ e.document.title }} }</p>
            }

            <hx-field [label]="field(kind).label" [multiline]="true" [rows]="3" [required]="field(kind).required" [maxlength]="4000"
                      [hint]="field(kind).required ? 'Obrigatório, com ao menos ' + minText + ' caracteres. Fica gravado na trilha.' : null"
                      [(value)]="note" [error]="shown('text')" />

            @if (failure(); as message) {
              <div class="alert" role="alert">
                <p>{{ message }}</p>
                @if (stale()) {
                  <p><button type="button" class="ghost compact" (click)="reloadAfterConflict()">Recarregar o achado</button></p>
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
      <hx-empty label="Achado não encontrado" message="O achado não existe ou está fora do seu escopo.">
        <a class="btn ghost compact" routerLink="/auditorias">Voltar às auditorias</a>
      </hx-empty>
    }
  `,
  styleUrl: './audits.css',
})
export class FindingDetail {
  private readonly api = inject(AuditsApi);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  /** Parâmetro de rota `:id`. */
  readonly id = input.required<string>();

  protected readonly canRead = this.auth.can('audits.read');
  protected readonly canClassify = this.canRead && this.auth.can('audits.classify');
  protected readonly canApprove = this.canRead && this.auth.can('audits.approve');
  protected readonly canReadDisputes = this.auth.can('disputes.read');

  protected readonly minText = MIN_TEXT;
  protected readonly basisOptions = BASIS_OPTIONS;
  protected readonly evidenceTypeOptions = EVIDENCE_TYPE_OPTIONS;
  protected readonly classificationLabel = classificationLabel;
  protected readonly classificationTone = classificationTone;
  protected readonly findingStatusLabel = findingStatusLabel;
  protected readonly findingStatusTone = findingStatusTone;
  protected readonly expectedSourceLabel = expectedSourceLabel;
  protected readonly evidenceTypeLabel = evidenceTypeLabel;
  protected readonly originLabel = originLabel;
  protected readonly confidence = formatConfidence;
  protected readonly percent = formatPercent;
  protected readonly date = formatDate;
  protected readonly dateTime = formatDateTime;
  protected readonly reasons = lockReasons;

  protected readonly finding = apiResource<FindingDetailData, string>({
    params: () => (this.canRead ? this.id() : undefined),
    load: (id) => this.api.finding(id),
  });

  protected readonly steps = computed(() => this.finding.value()?.calculation?.steps ?? []);
  protected readonly clauses = computed(() => this.finding.value()?.calculation?.clauses ?? []);
  protected readonly conflicts = computed(() => this.finding.value()?.calculation?.conflicts ?? []);
  protected readonly evidences = computed(() => this.finding.value()?.evidences ?? []);
  protected readonly history = computed(() => historyTimeline(this.finding.value()?.history));
  /** Usos de cláusula desatualizados e ainda não resolvidos. */
  protected readonly staleUses = computed(() => (this.finding.value()?.stale_clause_uses ?? []).filter((use) => use.resolved_at === null));

  protected readonly lead = computed(() => {
    const f = this.finding.value();
    return f ? `${feeTypeLabel(f.fee_type)} · ${formatDate(f.occurred_on)} · ${f.client_name} · ${f.company_name}` : null;
  });

  protected readonly crumbs = computed<readonly HxCrumb[]>(() => {
    const f = this.finding.value();
    return [{ label: 'Auditorias', route: '/auditorias' }, { label: f ? `Achado · ${f.audit_code}` : 'Achado' }];
  });

  /**
   * Botões que a permissão concede; o estado (`locks`) só desabilita e explica. Confirmar
   * irregularidade só aparece para quem pode classificar E aprovar.
   */
  protected readonly buttons = computed<readonly ActionButton[]>(() => {
    const locks: Locks | undefined = this.finding.value()?.locks;
    if (!locks) {
      return [];
    }
    const list: ActionButton[] = [];
    if (this.canClassify) {
      list.push({ kind: 'classify', label: 'Classificar', lock: locks.classify, primary: true });
      if (this.canApprove) {
        list.push({ kind: 'confirm_irregular', label: 'Confirmar irregularidade', lock: locks.confirm_irregular, primary: false });
      }
    }
    if (this.canApprove) {
      list.push({ kind: 'approve', label: 'Aprovar', lock: locks.approve, primary: false });
      list.push({ kind: 'reject', label: 'Devolver ao revisor', lock: locks.reject, primary: false });
      list.push({ kind: 'reopen', label: 'Reabrir', lock: locks.reopen, primary: false });
    }
    if (this.canClassify) {
      list.push({ kind: 'evidence', label: 'Anexar evidência', lock: locks.add_evidence, primary: false });
    }
    return list;
  });
  protected readonly blocked = computed(() => this.buttons().filter((button) => !button.lock.allowed));

  /** Irregularidade confirmada só é oferecida com `audits.approve` e com a trava do estado liberada. */
  protected readonly irregularAvailable = computed(() => this.canApprove && this.finding.value()?.locks.confirm_irregular.allowed === true);
  protected readonly irregularWhy = computed(() =>
    this.canApprove
      ? lockReasons(this.finding.value()?.locks.confirm_irregular).join(' ')
      : 'exige também a permissão de aprovação (audits.approve).',
  );
  /** As nove classificações; a nona fica desabilitada enquanto não puder ser escolhida. */
  protected readonly classifyOptions = computed<readonly HxOption[]>(() =>
    CLASSIFICATION_OPTIONS.map((option) =>
      option.value === 'irregular_confirmed' && !this.irregularAvailable() ? { ...option, disabled: true } : option,
    ),
  );

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const f = this.finding.value();
    if (!f) {
      return [];
    }
    return [
      { label: 'Auditoria', value: `${f.audit_code} · ${auditStatusLabel(f.audit_status)}` },
      { label: 'Tipo de taxa', value: feeTypeLabel(f.fee_type) },
      { label: 'Data da cobrança', value: formatDate(f.occurred_on), mono: true },
      { label: 'Conta', value: f.financial_account_name },
      { label: 'Provedor', value: f.provider_key, mono: true },
      { label: 'Taxa cobrada', value: f.charged_rate === null ? null : formatPercent(f.charged_rate), mono: true, hint: f.charged_rate === null ? 'Desconhecida, não zero' : undefined },
      { label: 'Taxa esperada', value: f.expected_rate === null ? null : formatPercent(f.expected_rate), mono: true, hint: f.expected_rate === null ? 'Desconhecida, não zero' : undefined },
      { label: 'Revisado por', value: f.reviewed_by?.full_name, hint: f.reviewed_at ? formatDateTime(f.reviewed_at) : undefined },
      { label: 'Aprovado por', value: f.approved_by?.full_name, hint: f.approved_at ? `${formatDateTime(f.approved_at)}${f.approval_note ? ` · ${f.approval_note}` : ''}` : undefined },
      { label: 'Identificador', value: f.id, mono: true, copy: true },
      { label: 'Registro bruto', value: f.raw_record_id, mono: true, copy: true },
    ];
  });

  // Ação em andamento.
  protected readonly action = signal<ActionKind | null>(null);
  protected readonly revoking = signal<Evidence | null>(null);
  protected readonly note = signal('');
  protected readonly classification = signal('');
  protected readonly basis = signal('');
  protected readonly evidenceType = signal('');
  protected readonly target = signal('');
  protected readonly targetId = signal('');
  protected readonly documentVersion = signal('');
  protected readonly pageNumber = signal('');
  protected readonly excerpt = signal('');
  protected readonly submitted = signal(false);
  protected readonly saving = signal(false);
  protected readonly failure = signal<string | null>(null);
  protected readonly stale = signal(false);

  protected readonly targets = computed<readonly HxOption[]>(() => evidenceTargets(this.evidenceType()));
  protected readonly targetLabel = computed(() => this.targets().find((option) => option.value === this.target())?.label ?? 'alvo');

  private readonly evidenceForm = computed(() => ({
    evidence_type: this.evidenceType(),
    target: this.target(),
    target_id: this.targetId(),
    document_version: this.documentVersion(),
    page_number: this.pageNumber(),
    excerpt: this.excerpt(),
    note: this.note(),
  }));

  /** Erros de tela da ação aberta. `text` é o campo de texto comum (fundamentação, motivo, nota). */
  private readonly errors = computed<Errors>(() => {
    const kind = this.action();
    if (!kind) {
      return {};
    }
    const out: Record<string, string> = {};
    if (kind === 'classify') {
      const found = validateClassify(this.classification(), this.note());
      if (found['classification']) {
        out['classification'] = found['classification'];
      } else if (this.classification() === 'irregular_confirmed' && !this.irregularAvailable()) {
        out['classification'] = `Irregularidade confirmada está indisponível: ${this.irregularWhy()}`;
      }
      if (found['rationale']) {
        out['text'] = found['rationale'];
      }
      return out;
    }
    if (kind === 'evidence') {
      const found = validateEvidence(this.evidenceForm());
      for (const [key, message] of Object.entries(found)) {
        out[key === 'note' ? 'text' : key] = message;
      }
      return out;
    }
    if (TEXT_FIELD[kind].required) {
      const problem = requiredText(this.note(), TEXT_FIELD[kind].what);
      if (problem !== null) {
        out['text'] = problem;
      }
    }
    return out;
  });

  constructor() {
    // Outro achado na mesma tela: nada do anterior permanece.
    effect(() => {
      this.id();
      this.action.set(null);
    });
  }

  protected text(kind: ActionKind): ActionText {
    return ACTION_TEXT[kind];
  }

  protected field(kind: ActionKind): { label: string; required: boolean } {
    return TEXT_FIELD[kind];
  }

  protected shown(field: string): string | null {
    return this.submitted() ? (this.errors()[field] ?? null) : null;
  }

  protected open(kind: ActionKind, evidence: Evidence | null = null): void {
    this.note.set('');
    this.classification.set('');
    this.basis.set('');
    this.evidenceType.set('');
    this.target.set('');
    this.targetId.set('');
    this.documentVersion.set('');
    this.pageNumber.set('');
    this.excerpt.set('');
    this.revoking.set(evidence);
    this.submitted.set(false);
    this.failure.set(null);
    this.stale.set(false);
    this.action.set(kind);
  }

  protected close(): void {
    if (!this.saving()) {
      this.action.set(null);
    }
  }

  protected pickEvidenceType(type: string): void {
    this.evidenceType.set(type);
    this.pickTarget(evidenceTargets(type)[0]?.value ?? '');
  }

  /** Ao escolher o alvo, sugere o identificador que o próprio achado já referencia. */
  protected pickTarget(target: string): void {
    const f = this.finding.value();
    const known: Readonly<Record<string, string | null | undefined>> = {
      document_id: f?.reference_document?.id,
      contract_clause_id: f?.contract_clause_id,
      transaction_id: f?.transaction_id,
      raw_record_id: f?.raw_record_id,
    };
    this.target.set(target);
    this.targetId.set(known[target] ?? '');
  }

  protected submit(event: Event): void {
    event.preventDefault();
    const kind = this.action();
    const f = this.finding.value();
    if (!kind || !f || this.saving()) {
      return;
    }
    this.submitted.set(true);
    this.failure.set(null);
    // Fundamentação, motivo e alvo obrigatórios: sem eles nada é enviado.
    if (Object.keys(this.errors()).length > 0) {
      return;
    }
    const request = this.request(kind, f.id);
    if (!request) {
      return;
    }
    this.saving.set(true);
    request.subscribe({
      next: (detail) => {
        this.saving.set(false);
        this.action.set(null);
        this.toast.push(ACTION_TEXT[kind].done, 'ok');
        this.finding.set(detail);
      },
      error: (error: unknown) => {
        this.saving.set(false);
        const failure = failureOf(error);
        // 422 de regra (ex.: BR-041) e 409 trazem o `detail` do servidor, exibido como veio.
        this.failure.set(failure.message);
        this.stale.set(failure.stale);
      },
    });
  }

  protected reloadAfterConflict(): void {
    this.action.set(null);
    this.finding.reload();
  }

  private request(kind: ActionKind, id: string): Observable<FindingDetailData> | null {
    const text = this.note().trim();
    const basis = this.basis() === '' ? {} : { basis: this.basis() };
    switch (kind) {
      case 'classify':
        return this.api.classify(id, { classification: this.classification(), rationale: text, ...basis });
      case 'confirm_irregular':
        return this.api.classify(id, { classification: 'irregular_confirmed', rationale: text, ...basis });
      case 'approve':
        return this.api.approveFinding(id, text);
      case 'reject':
        return this.api.rejectFinding(id, text);
      case 'reopen':
        return this.api.reopenFinding(id, text);
      case 'resolve':
        return this.api.resolveReevaluation(id, text);
      case 'evidence':
        return this.api.addEvidence(id, buildEvidenceBody(this.evidenceForm()));
      case 'revoke': {
        const evidence = this.revoking();
        return evidence ? this.api.revokeEvidence(id, evidence.id, text) : null;
      }
    }
  }
}
