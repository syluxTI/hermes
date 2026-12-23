import { ChangeDetectionStrategy, Component, computed, effect, inject, signal, untracked } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { Router, RouterLink } from '@angular/router';
import { Observable, interval } from 'rxjs';

import { ApiService, apiResource, cursorList } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxCard,
  HxCell,
  HxCheckbox,
  HxColumn,
  HxDataTable,
  HxDateRange,
  HxEmpty,
  HxError,
  HxField,
  HxFilterBar,
  HxKeyValue,
  HxKeyValueItem,
  HxLoadMore,
  HxModal,
  HxMoney,
  HxPageHeader,
  HxSection,
  HxSelect,
  HxSkeleton,
  ToastService,
  formatCount,
  formatDate,
  formatDateTime,
  formatMoney,
  routeFilters,
} from '../../ui';
import { clientOptions, companyOptions, filterOptionsResource } from '../ledger/filter-options';
import { AuditsApi } from './audits.api';
import {
  AUDIT_STATUS_OPTIONS,
  CATEGORY_OPTIONS,
  CLASSIFICATION_OPTIONS,
  DISPUTE_STATUS_OPTIONS,
  FEE_TYPE_OPTIONS,
  FINDING_FILTER_KEYS,
  FINDING_STATUS_OPTIONS,
  MIN_TEXT,
  POLL_INTERVAL_MS,
  YES_NO_OPTIONS,
  auditActions,
  auditStatusLabel,
  auditStatusTone,
  buildAuditBody,
  buildDisputeBody,
  categoryLabel,
  classificationLabel,
  classificationTone,
  disputeBlock,
  disputeStatusLabel,
  disputeStatusTone,
  disputesQuery,
  failureOf,
  feeTypeLabel,
  findingStatusLabel,
  findingStatusTone,
  findingsQuery,
  isAuditPending,
  lockReasons,
  periodText,
  pick,
  requiredText,
  runLabel,
  validateAuditForm,
  validateDisputeForm,
} from './audits.logic';
import { Audit, Dispute, Finding } from './audits.model';

const DEFAULTS = {
  client_id: '',
  status: '',
  category: '',
  audit_id: '',
  classification: '',
  finding_status: '',
  fee_type: '',
  has_impact: '',
  needs_reevaluation: '',
  dispute_status: '',
};

const LIST_KEYS = ['client_id', 'status', 'category'] as const;
const NO_FINDING_FILTERS = { classification: '', finding_status: '', fee_type: '', has_impact: '', needs_reevaluation: '' };

type AuditAction = 'run' | 'approve' | 'reject' | 'close';

interface ActionText {
  readonly title: string;
  readonly explain: string;
  readonly confirm: string;
  readonly done: string;
  /** Rótulo do campo de texto; `null` = a ação não pede texto. */
  readonly field: string | null;
  readonly required: boolean;
}

const ACTION_TEXT: Readonly<Record<AuditAction, ActionText>> = {
  run: {
    title: 'Executar a auditoria',
    explain: 'A execução entra na fila e usa o conjunto de regras com que a auditoria foi criada. Achados já decididos por uma pessoa são preservados.',
    confirm: 'Colocar na fila',
    done: 'Auditoria colocada na fila de execução.',
    field: null,
    required: false,
  },
  approve: {
    title: 'Aprovar a auditoria',
    explain: 'A aprovação exige zero achados pendentes ou devolvidos e não pode ser dada por quem revisou algum achado. Auditoria aprovada não é reexecutada.',
    confirm: 'Aprovar',
    done: 'Auditoria aprovada.',
    field: 'Nota da aprovação (opcional)',
    required: false,
  },
  reject: {
    title: 'Rejeitar a auditoria',
    explain: 'A rejeição devolve a auditoria: ela pode ser reexecutada ou encerrada depois.',
    confirm: 'Rejeitar',
    done: 'Auditoria rejeitada.',
    field: 'Motivo da rejeição',
    required: true,
  },
  close: {
    title: 'Encerrar a auditoria',
    explain: 'Auditoria encerrada não recebe mais decisões nem execuções.',
    confirm: 'Encerrar',
    done: 'Auditoria encerrada.',
    field: 'Motivo do encerramento (opcional)',
    required: false,
  },
};

/** Auditorias: lista, auditoria selecionada com seus achados, e as contestações. */
@Component({
  selector: 'app-audits',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    RouterLink, HxPageHeader, HxSection, HxCard, HxFilterBar, HxSelect, HxDateRange, HxDataTable, HxCell, HxBadge, HxMoney,
    HxLoadMore, HxSkeleton, HxError, HxEmpty, HxModal, HxField, HxCheckbox, HxKeyValue,
  ],
  template: `
    <hx-page-header eyebrow="Conferência" title="Auditorias"
                    lead="Cada cobrança é comparada com o valor esperado segundo contrato, tabela ou norma. O motor só constata; irregularidade só existe depois de evidência documental, revisão humana e aprovação por outra pessoa.">
      @if (canRun) {
        <button type="button" class="primary compact" data-action="new" (click)="openCreate()">Nova auditoria</button>
      }
    </hx-page-header>

    @if (!canRead) {
      <hx-empty label="Sem permissão" message="Seu papel não tem a permissão de ver auditorias (audits.read). Peça o acesso a quem administra os usuários." />
    } @else {
      <hx-card>
        <hx-filter-bar [activeCount]="listFilterCount()" [busy]="list.loading()" (cleared)="filters.set({ client_id: '', status: '', category: '' })">
          <hx-select label="Cliente" placeholder="Todos" [options]="clients()" [loading]="options.loading()"
                     [value]="filters.value().client_id" (valueChange)="filters.set({ client_id: $event })" />
          <hx-select label="Estado" placeholder="Todos" [options]="statusOptions"
                     [value]="filters.value().status" (valueChange)="filters.set({ status: $event })" />
          <hx-select label="Categoria" placeholder="Todas" [options]="categoryOptions"
                     [value]="filters.value().category" (valueChange)="filters.set({ category: $event })" />
        </hx-filter-bar>
      </hx-card>

      <hx-section label="Auditorias">
        <hx-card>
          <hx-data-table [columns]="columns" [rows]="list.items()" [rowKey]="auditKey" [serverSide]="true"
                         [loading]="list.loading()" [error]="list.error()?.detail ?? null"
                         [clickable]="true" (rowClick)="select($event)"
                         emptyLabel="Nenhuma auditoria" [emptyMessage]="listEmpty()">
            <ng-template hxCell="status" [hxCellOf]="list.items()" let-row>
              <hx-badge [label]="auditStatusLabel(row.status)" [state]="auditStatusTone(row.status)" />
              @if (row.status === 'failed' && row.failure_reason) {
                <span class="micro block wrap">{{ row.failure_reason }}</span>
              }
            </ng-template>
          </hx-data-table>
          <hx-load-more [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
                        [error]="list.moreError()?.detail ?? null" noun="auditoria(s)" (more)="list.loadMore()" />
          @if (hasPending()) {
            <p class="micro next" role="status">Há auditoria na fila ou em execução: o estado é atualizado sozinho. Totais só existem depois que a execução termina.</p>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Auditoria selecionada">
        @if (auditId() === '') {
          <hx-card>
            <hx-empty label="Nenhuma auditoria selecionada" message="Escolha uma auditoria na lista para ver estado, totais por moeda e achados." />
          </hx-card>
        } @else if (audit.loading() && !audit.value()) {
          <hx-card><hx-skeleton [count]="6" /></hx-card>
        } @else if (audit.error(); as problem) {
          <hx-card>
            @if (problem.status === 404) {
              <hx-empty label="Auditoria não encontrada" message="A auditoria não existe ou está fora do seu escopo.">
                <button type="button" class="ghost compact" (click)="clearSelection()">Voltar à lista</button>
              </hx-empty>
            } @else {
              <hx-error [title]="problem.title" [detail]="problem.detail">
                <button type="button" class="ghost compact" (click)="audit.reload()">Tentar de novo</button>
              </hx-error>
            }
          </hx-card>
        } @else if (audit.value(); as a) {
          <hx-card data-test="audit">
            <p class="head">
              <span>
                <span class="big">{{ a.code }}</span>
                <span class="micro wrap">{{ a.title || 'Sem título' }} · {{ a.client_name }}@if (a.company_name) { · {{ a.company_name }} }</span>
              </span>
              <span class="cluster">
                <hx-badge [label]="auditStatusLabel(a.status)" [state]="auditStatusTone(a.status)" />
                @if (canRun) {
                  <button type="button" class="ghost compact" data-action="run" [disabled]="!actions().run.allowed" (click)="openAction('run')">{{ runLabel(a) }}</button>
                }
                @if (canApprove) {
                  <button type="button" class="primary compact" data-action="approve" [disabled]="!actions().approve.allowed" (click)="openAction('approve')">Aprovar</button>
                  <button type="button" class="ghost compact" data-action="reject" [disabled]="!actions().reject.allowed" (click)="openAction('reject')">Rejeitar</button>
                  <button type="button" class="ghost compact" data-action="close" [disabled]="!actions().close.allowed" (click)="openAction('close')">Encerrar</button>
                }
              </span>
            </p>
            @if (blocked().length > 0) {
              <ul class="reasons" data-test="audit-blocked">
                @for (item of blocked(); track item.action) {
                  <li>{{ item.label }}: {{ item.reasons.join(' ') }}</li>
                }
              </ul>
            }
            @if (isPending(a.status)) {
              <p class="alert cold next" role="status">A auditoria está {{ a.status === 'queued' ? 'na fila' : 'em execução' }}. Esta tela relê o estado até ela terminar.</p>
            }
            @if (a.status === 'failed') {
              <p class="alert next" role="alert">A execução falhou: {{ a.failure_reason || 'o motivo não foi registrado.' }}</p>
            }

            <hx-key-value class="next" [items]="facts()" [columns]="3" />

            <p class="eyebrow next">Totais por moeda</p>
            @if ((a.totals ?? []).length === 0) {
              <hx-empty label="Sem totais" [message]="a.run_count === 0 ? 'A auditoria ainda não foi executada: não há achados nem valores.' : 'A execução não produziu achados vigentes.'" />
            } @else {
              <div class="scroll">
                <table>
                  <caption class="sr-only">Totais da auditoria, uma linha por moeda</caption>
                  <thead>
                    <tr>
                      <th scope="col">Moeda</th><th scope="col" class="num">Achados</th><th scope="col" class="num">Valor analisado</th>
                      <th scope="col" class="num">Comparados</th><th scope="col" class="num">Cobrado (comparados)</th>
                      <th scope="col" class="num">Esperado</th><th scope="col" class="num">Diferença</th><th scope="col" class="num">Impacto financeiro</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (t of a.totals ?? []; track t.currency) {
                      <tr [attr.data-currency]="t.currency">
                        <td class="mono">{{ t.currency }}</td>
                        <td class="num mono">{{ count(t.finding_count) }}</td>
                        <td class="num"><hx-money [value]="t.analyzed_amount" [currency]="t.currency" /></td>
                        <td class="num mono">{{ count(t.compared_count) }}</td>
                        <td class="num"><hx-money [value]="t.compared_charged_amount" [currency]="t.currency" absentReason="Nenhum achado com valor esperado conhecido nesta moeda" /></td>
                        <td class="num"><hx-money [value]="t.expected_amount" [currency]="t.currency" absentReason="Valor esperado desconhecido: nenhuma fonte encontrada" /></td>
                        <td class="num"><hx-money [value]="t.difference_amount" [currency]="t.currency" sign="always" absentReason="Sem valor esperado não há diferença apurada" /></td>
                        <td class="num"><hx-money [value]="t.financial_impact" [currency]="t.currency" absentReason="Impacto desconhecido" /></td>
                      </tr>
                    }
                  </tbody>
                </table>
              </div>
              <p class="micro next">
                Cada moeda tem a sua linha; os valores nunca são somados entre moedas. Esperado, cobrado comparado e diferença
                cobrem só os achados com valor esperado conhecido. Travessão é desconhecido, não zero.
              </p>
            }

            <div class="grid next">
              <div data-test="by-classification">
                <p class="eyebrow">Achados por classificação</p>
                @for (c of a.by_classification ?? []; track c.key) {
                  <p class="entry head"><hx-badge [label]="classificationLabel(c.key)" [state]="classificationTone(c.key)" /><span class="mono">{{ count(c.count) }}</span></p>
                } @empty {
                  <p class="micro">Nenhum achado vigente.</p>
                }
              </div>
              <div data-test="by-status">
                <p class="eyebrow">Achados por estado</p>
                @for (c of a.by_status ?? []; track c.key) {
                  <p class="entry head"><hx-badge [label]="findingStatusLabel(c.key)" [state]="findingStatusTone(c.key)" /><span class="mono">{{ count(c.count) }}</span></p>
                } @empty {
                  <p class="micro">Nenhum achado vigente.</p>
                }
              </div>
            </div>
          </hx-card>

          <hx-card>
            <p class="eyebrow">Achados desta auditoria</p>
            <hx-filter-bar [activeCount]="findingFilterCount()" [busy]="findings.loading()" (cleared)="clearFindingFilters()">
              <hx-select label="Classificação" placeholder="Todas" [options]="classificationOptions"
                         [value]="filters.value().classification" (valueChange)="filters.set({ classification: $event })" />
              <hx-select label="Estado do achado" placeholder="Todos" [options]="findingStatusOptions"
                         [value]="filters.value().finding_status" (valueChange)="filters.set({ finding_status: $event })" />
              <hx-select label="Tipo de taxa" placeholder="Todos" [options]="feeTypeOptions"
                         [value]="filters.value().fee_type" (valueChange)="filters.set({ fee_type: $event })" />
              <hx-select label="Com impacto" placeholder="Tanto faz" [options]="yesNo"
                         [value]="filters.value().has_impact" (valueChange)="filters.set({ has_impact: $event })" />
              <hx-select label="Precisa reavaliar" placeholder="Tanto faz" [options]="yesNo"
                         [value]="filters.value().needs_reevaluation" (valueChange)="filters.set({ needs_reevaluation: $event })" />
            </hx-filter-bar>

            @if (findings.loading()) {
              <hx-skeleton [count]="5" />
            } @else if (findings.error(); as problem) {
              <hx-error title="Achados indisponíveis" [detail]="problem.detail">
                <button type="button" class="ghost compact" (click)="findings.reload()">Tentar de novo</button>
              </hx-error>
            } @else if (findings.items().length === 0) {
              <hx-empty label="Nenhum achado" [message]="findingsEmpty()" />
            } @else {
              <div class="scroll">
                <table data-test="findings">
                  <caption class="sr-only">Achados da auditoria</caption>
                  <thead>
                    <tr>
                      @if (selecting()) { <th scope="col"><span class="sr-only">Selecionar</span></th> }
                      <th scope="col">Data</th><th scope="col">Tipo de taxa</th><th scope="col">Classificação</th><th scope="col">Estado</th>
                      <th scope="col" class="num">Cobrado</th><th scope="col" class="num">Esperado</th>
                      <th scope="col" class="num">Diferença</th><th scope="col" class="num">Impacto</th><th scope="col"><span class="sr-only">Abrir</span></th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (f of findings.items(); track f.id) {
                      <tr [attr.data-finding]="f.id">
                        @if (selecting()) {
                          <td>
                            <hx-checkbox [ariaLabel]="'Incluir o achado de ' + date(f.occurred_on) + ' na contestação'"
                                         [checked]="selected().includes(f.id)" [disabled]="block(f) !== null"
                                         (checkedChange)="toggle(f.id, $event)" />
                            @if (block(f); as reason) { <span class="micro block wrap">{{ reason }}</span> }
                          </td>
                        }
                        <td class="mono">{{ date(f.occurred_on) }}</td>
                        <td>{{ feeTypeLabel(f.fee_type) }}</td>
                        <td>
                          <hx-badge [label]="classificationLabel(f.classification)" [state]="classificationTone(f.classification)" />
                          @if (f.needs_reevaluation) { <span class="tag">reavaliar</span> }
                        </td>
                        <td>
                          <hx-badge [label]="findingStatusLabel(f.status)" [state]="findingStatusTone(f.status)" />
                          @if (f.dispute_id && canReadDisputes) {
                            <a class="micro block" [routerLink]="['/auditorias/contestacoes', f.dispute_id]">{{ f.dispute_code || 'Contestação' }}</a>
                          }
                        </td>
                        <td class="num"><hx-money [value]="f.charged_value" [currency]="f.currency" /></td>
                        <td class="num"><hx-money [value]="f.expected_value" [currency]="f.currency" absentReason="Valor esperado desconhecido: nenhuma fonte encontrada" /></td>
                        <td class="num"><hx-money [value]="f.difference_value" [currency]="f.currency" sign="always" absentReason="Sem valor esperado não há diferença apurada" /></td>
                        <td class="num"><hx-money [value]="f.financial_impact" [currency]="f.currency" absentReason="Impacto desconhecido" /></td>
                        <td><a [routerLink]="['/auditorias/achados', f.id]">Abrir</a></td>
                      </tr>
                    }
                  </tbody>
                </table>
              </div>
              <hx-load-more [count]="findings.items().length" [hasMore]="findings.hasMore()" [loading]="findings.loadingMore()"
                            [error]="findings.moreError()?.detail ?? null" noun="achado(s)" (more)="findings.loadMore()" />
            }

            @if (canPrepare) {
              @if (selecting()) {
                <p class="head next">
                  <span class="micro">{{ selected().length }} achado(s) selecionado(s). Só achados aprovados, com classificação conclusiva e fora de outra contestação podem ser incluídos.</span>
                  <button type="button" class="primary compact" data-action="prepare" [disabled]="selected().length === 0" (click)="openDispute()">Preparar contestação</button>
                </p>
              } @else {
                <p class="micro next" data-test="prepare-blocked">Contestação só pode ser preparada a partir de achados aprovados de uma auditoria aprovada.</p>
              }
            }
          </hx-card>
        }
      </hx-section>

      @if (canReadDisputes) {
        <hx-section label="Contestações">
          <hx-card>
            <p class="alert notice" role="note">O Hermes não envia contestações. O envio é feito por uma pessoa, fora do sistema, e apenas registrado aqui.</p>
            <hx-filter-bar [activeCount]="filters.value().dispute_status === '' ? 0 : 1" [busy]="disputes.loading()" (cleared)="filters.set({ dispute_status: '' })">
              <hx-select label="Estado da contestação" placeholder="Todos" [options]="disputeStatusOptions"
                         [value]="filters.value().dispute_status" (valueChange)="filters.set({ dispute_status: $event })" />
            </hx-filter-bar>
            <p class="micro">{{ auditId() === '' ? 'Contestações de todas as auditorias no recorte de cliente.' : 'Só as contestações da auditoria selecionada.' }}</p>
            <hx-data-table [columns]="disputeColumns" [rows]="disputes.items()" [rowKey]="disputeKey" [serverSide]="true"
                           [loading]="disputes.loading()" [error]="disputes.error()?.detail ?? null"
                           [clickable]="true" (rowClick)="openDisputeDetail($event)"
                           emptyLabel="Nenhuma contestação" emptyMessage="Nenhuma contestação foi preparada neste recorte.">
              <ng-template hxCell="status" [hxCellOf]="disputes.items()" let-row>
                <hx-badge [label]="disputeStatusLabel(row.status)" [state]="disputeStatusTone(row.status)" />
              </ng-template>
              <ng-template hxCell="code" [hxCellOf]="disputes.items()" let-row>
                <a [routerLink]="['/auditorias/contestacoes', row.id]">{{ row.code }}</a>
              </ng-template>
            </hx-data-table>
            <hx-load-more [count]="disputes.items().length" [hasMore]="disputes.hasMore()" [loading]="disputes.loadingMore()"
                          [error]="disputes.moreError()?.detail ?? null" noun="contestação(ões)" (more)="disputes.loadMore()" />
          </hx-card>
        </hx-section>
      }
    }

    @if (creating()) {
      <hx-modal title="Nova auditoria" (closed)="creating.set(false)">
        <form class="stack" data-form="audit" (submit)="submitCreate($event)" novalidate>
          <p class="micro">A auditoria congela o conjunto de regras vigente agora. Sem "executar agora", ela nasce como rascunho.</p>
          <hx-select label="Cliente" [required]="true" [options]="formClients()" [loading]="options.loading()"
                     [value]="newClient()" (valueChange)="pickClient($event)" [error]="createError('client_id')" />
          <hx-select label="Empresa (opcional)" placeholder="Todas as empresas do cliente" [options]="formCompanies()"
                     [value]="newCompany()" (valueChange)="newCompany.set($event)" />
          <hx-date-range label="Período" [(from)]="newStart" [(to)]="newEnd" [error]="createError('period_start') ?? createError('period_end')" />
          <hx-select label="Categoria" placeholder="Todas as cobranças" [options]="categoryOptions" [(value)]="newCategory" />
          <hx-field label="Título (opcional)" [maxlength]="200" [(value)]="newTitle" [error]="createError('title')" />
          <hx-checkbox label="Executar agora (coloca a auditoria na fila)" [(checked)]="newRun" />
          @if (createFailure(); as message) {
            <p class="alert" role="alert">{{ message }}</p>
          }
          <div class="cluster">
            <button type="button" class="ghost" (click)="creating.set(false)">Cancelar</button>
            <button type="submit" class="primary" [disabled]="saving()">{{ saving() ? 'Salvando…' : 'Criar auditoria' }}</button>
          </div>
        </form>
      </hx-modal>
    }

    @if (action(); as kind) {
      <hx-modal [title]="text(kind).title" (closed)="closeAction()">
        <form class="stack" data-form="action" (submit)="submitAction($event)" novalidate>
          <p class="micro">{{ text(kind).explain }}</p>
          @if (text(kind).field; as label) {
            <hx-field [label]="label" [multiline]="true" [rows]="3" [required]="text(kind).required" [maxlength]="4000"
                      [hint]="text(kind).required ? 'Obrigatório, com ao menos ' + minText + ' caracteres.' : null"
                      [(value)]="actionText" [error]="actionSubmitted() ? actionTextError() : null" />
          }
          @if (actionFailure(); as message) {
            <p class="alert" role="alert">{{ message }}</p>
          }
          <div class="cluster">
            <button type="button" class="ghost" (click)="closeAction()">Cancelar</button>
            <button type="submit" class="primary" [disabled]="saving()">{{ saving() ? 'Salvando…' : text(kind).confirm }}</button>
          </div>
        </form>
      </hx-modal>
    }

    @if (preparing()) {
      <hx-modal title="Preparar contestação" (closed)="preparing.set(false)">
        <form class="stack" data-form="dispute" (submit)="submitDispute($event)" novalidate>
          <p class="alert notice" role="note">
            A contestação nasce como rascunho com {{ selected().length }} achado(s). O Hermes não envia nada à contraparte:
            depois da autorização, uma pessoa envia por fora do sistema e registra o envio.
          </p>
          <hx-field label="Contraparte" [required]="true" [maxlength]="200" [(value)]="counterparty" [error]="disputeError('counterparty')" />
          <hx-field label="Fundamentação" [multiline]="true" [rows]="4" [maxlength]="4000"
                    hint="Pode ser completada depois; é exigida para pedir a autorização." [(value)]="grounds" />
          <hx-field label="Prazo (opcional)" type="date" [(value)]="deadline" [error]="disputeError('deadline')" />
          @if (disputeFailure(); as message) {
            <p class="alert" role="alert">{{ message }}</p>
          }
          <div class="cluster">
            <button type="button" class="ghost" (click)="preparing.set(false)">Cancelar</button>
            <button type="submit" class="primary" [disabled]="saving()">{{ saving() ? 'Salvando…' : 'Criar rascunho da contestação' }}</button>
          </div>
        </form>
      </hx-modal>
    }
  `,
  styleUrl: './audits.css',
})
export class Audits {
  private readonly api = inject(AuditsApi);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly toast = inject(ToastService);

  protected readonly canRead = this.auth.can('audits.read');
  protected readonly canRun = this.canRead && this.auth.can('audits.run');
  protected readonly canApprove = this.canRead && this.auth.can('audits.approve');
  protected readonly canReadDisputes = this.canRead && this.auth.can('disputes.read');
  protected readonly canPrepare = this.canRead && this.auth.can('disputes.prepare');

  protected readonly statusOptions = AUDIT_STATUS_OPTIONS;
  protected readonly categoryOptions = CATEGORY_OPTIONS;
  protected readonly classificationOptions = CLASSIFICATION_OPTIONS;
  protected readonly findingStatusOptions = FINDING_STATUS_OPTIONS;
  protected readonly feeTypeOptions = FEE_TYPE_OPTIONS;
  protected readonly disputeStatusOptions = DISPUTE_STATUS_OPTIONS;
  protected readonly yesNo = YES_NO_OPTIONS;
  protected readonly minText = MIN_TEXT;
  protected readonly auditStatusLabel = auditStatusLabel;
  protected readonly auditStatusTone = auditStatusTone;
  protected readonly classificationLabel = classificationLabel;
  protected readonly classificationTone = classificationTone;
  protected readonly findingStatusLabel = findingStatusLabel;
  protected readonly findingStatusTone = findingStatusTone;
  protected readonly disputeStatusLabel = disputeStatusLabel;
  protected readonly disputeStatusTone = disputeStatusTone;
  protected readonly feeTypeLabel = feeTypeLabel;
  protected readonly runLabel = runLabel;
  protected readonly isPending = isAuditPending;
  protected readonly block = disputeBlock;
  protected readonly count = formatCount;
  protected readonly date = formatDate;

  protected readonly filters = routeFilters(DEFAULTS);
  protected readonly options = filterOptionsResource(inject(ApiService), () => this.canRead);
  protected readonly clients = computed(() => clientOptions(this.options.value(), this.filters.value().client_id));

  protected readonly auditId = computed(() => this.filters.value().audit_id);

  // Cada bloco recarrega só quando os filtros que o afetam mudam.
  private readonly listQuery = computed(() => JSON.stringify(pick(this.filters.value(), LIST_KEYS)));
  private readonly findingQuery = computed(() => JSON.stringify(findingsQuery(this.filters.value())));
  private readonly disputeQuery = computed(() => JSON.stringify(disputesQuery(this.filters.value())));

  protected readonly list = cursorList<Audit, Record<string, string>>((params, cursor) => this.api.audits(params, cursor));
  protected readonly audit = apiResource<Audit, string>({
    params: () => (this.canRead && this.auditId() !== '' ? this.auditId() : undefined),
    load: (id) => this.api.audit(id),
  });
  /** Só depois que a auditoria carregou: fora de escopo é 404 e nada mais é pedido. */
  private readonly loadedAuditId = computed(() => this.audit.value()?.id ?? '');
  protected readonly findings = cursorList<Finding, Record<string, string>>((params, cursor) =>
    this.api.auditFindings(this.loadedAuditId(), params, cursor),
  );
  protected readonly disputes = cursorList<Dispute, Record<string, string>>((params, cursor) => this.api.disputes(params, cursor));

  protected readonly hasPending = computed(() => this.list.items().some((a) => isAuditPending(a.status)));
  protected readonly listFilterCount = computed(() => Object.keys(pick(this.filters.value(), LIST_KEYS)).length);
  protected readonly findingFilterCount = computed(() => Object.keys(pick(this.filters.value(), FINDING_FILTER_KEYS)).length);
  protected readonly listEmpty = computed(() =>
    this.listFilterCount() > 0
      ? 'Nenhuma auditoria corresponde aos filtros aplicados.'
      : this.canRun
        ? 'Nenhuma auditoria foi criada ainda. Use "Nova auditoria".'
        : 'Nenhuma auditoria foi criada ainda.',
  );
  protected readonly findingsEmpty = computed(() =>
    this.findingFilterCount() > 0
      ? 'Nenhum achado desta auditoria corresponde aos filtros aplicados.'
      : this.audit.value()?.run_count === 0
        ? 'A auditoria ainda não foi executada.'
        : 'A execução não produziu achados vigentes.',
  );

  protected readonly actions = computed(() => auditActions(this.audit.value() ?? { status: '', pending_review_count: 0 }));
  /** Ações que a pessoa tem permissão de fazer mas o estado bloqueia, com o motivo. */
  protected readonly blocked = computed(() => {
    const actions = this.actions();
    const audit = this.audit.value();
    const rows: { action: AuditAction; label: string; show: boolean }[] = [
      { action: 'run', label: audit ? runLabel(audit) : 'Executar', show: this.canRun },
      { action: 'approve', label: 'Aprovar', show: this.canApprove },
      { action: 'reject', label: 'Rejeitar', show: this.canApprove },
      { action: 'close', label: 'Encerrar', show: this.canApprove },
    ];
    return rows
      .filter((row) => row.show && !actions[row.action].allowed)
      .map((row) => ({ action: row.action, label: row.label, reasons: lockReasons(actions[row.action]) }));
  });

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const a = this.audit.value();
    if (!a) {
      return [];
    }
    return [
      { label: 'Período', value: periodText(a.period_start, a.period_end), mono: true },
      { label: 'Categoria', value: categoryLabel(a.category) },
      { label: 'Versão do motor', value: a.engine_version, mono: true },
      { label: 'Versão do conjunto de regras', value: a.ruleset_version, mono: true },
      { label: 'Execuções', value: formatCount(a.run_count), mono: true, hint: a.finished_at ? `última concluída em ${formatDateTime(a.finished_at)}` : undefined },
      { label: 'Pendentes de revisão', value: formatCount(a.pending_review_count), mono: true },
      { label: 'Criada por', value: a.created_by?.full_name, hint: formatDateTime(a.created_at) },
      { label: 'Aprovada por', value: a.approved_by?.full_name, hint: a.approved_at ? `${formatDateTime(a.approved_at)}${a.approval_note ? ` · ${a.approval_note}` : ''}` : undefined },
      { label: 'Rejeitada por', value: a.rejected_by?.full_name, hint: a.rejection_reason ?? undefined },
      { label: 'Hash do resultado', value: a.result_hash, mono: true, copy: a.result_hash !== null },
    ];
  });

  protected readonly columns: readonly HxColumn<Audit>[] = [
    { key: 'code', label: 'Código', mono: true, value: (a) => a.code },
    { key: 'status', label: 'Estado', value: (a) => auditStatusLabel(a.status) },
    { key: 'title', label: 'Título', value: (a) => a.title || '—' },
    { key: 'client', label: 'Cliente', value: (a) => a.client_name },
    { key: 'company', label: 'Empresa', value: (a) => a.company_name ?? 'Todas' },
    { key: 'category', label: 'Categoria', value: (a) => categoryLabel(a.category) },
    { key: 'period', label: 'Período', mono: true, value: (a) => periodText(a.period_start, a.period_end) },
    { key: 'pending', label: 'Pendentes', align: 'right', mono: true, value: (a) => (a.run_count === 0 ? '—' : formatCount(a.pending_review_count)) },
    { key: 'created_at', label: 'Criada em', mono: true, value: (a) => formatDateTime(a.created_at) },
  ];

  protected readonly disputeColumns: readonly HxColumn<Dispute>[] = [
    { key: 'code', label: 'Código', mono: true, value: (d) => d.code },
    { key: 'status', label: 'Estado', value: (d) => disputeStatusLabel(d.status) },
    { key: 'counterparty', label: 'Contraparte', value: (d) => d.counterparty },
    { key: 'audit', label: 'Auditoria', mono: true, value: (d) => d.audit_code },
    { key: 'claimed', label: 'Valor reclamado', align: 'right', mono: true, value: (d) => formatMoney(d.claimed_amount, { currency: d.currency }) },
    { key: 'recovered', label: 'Valor recuperado', align: 'right', mono: true, value: (d) => formatMoney(d.recovered_amount, { currency: d.currency }) },
    { key: 'deadline', label: 'Prazo', mono: true, value: (d) => formatDate(d.deadline) },
    { key: 'findings', label: 'Achados', align: 'right', mono: true, value: (d) => formatCount(d.finding_count) },
  ];

  protected readonly auditKey = (audit: Audit): string => audit.id;
  protected readonly disputeKey = (dispute: Dispute): string => dispute.id;

  // Seleção de achados para contestação: só com auditoria aprovada e permissão de preparar.
  protected readonly selected = signal<readonly string[]>([]);
  protected readonly selecting = computed(() => this.canPrepare && this.audit.value()?.status === 'approved');

  protected readonly saving = signal(false);

  // Formulário "Nova auditoria".
  protected readonly creating = signal(false);
  protected readonly createSubmitted = signal(false);
  protected readonly createFailure = signal<string | null>(null);
  protected readonly newClient = signal('');
  protected readonly newCompany = signal('');
  protected readonly newStart = signal('');
  protected readonly newEnd = signal('');
  protected readonly newCategory = signal('');
  protected readonly newTitle = signal('');
  protected readonly newRun = signal(false);
  private readonly createForm = computed(() => ({
    client_id: this.newClient(),
    company_id: this.newCompany(),
    title: this.newTitle(),
    category: this.newCategory(),
    period_start: this.newStart(),
    period_end: this.newEnd(),
    run: this.newRun(),
  }));
  private readonly createErrors = computed(() => validateAuditForm(this.createForm()));
  protected readonly formClients = computed(() => clientOptions(this.options.value()));
  protected readonly formCompanies = computed(() => (this.newClient() === '' ? [] : companyOptions(this.options.value(), this.newClient())));

  // Ação sobre a auditoria selecionada.
  protected readonly action = signal<AuditAction | null>(null);
  protected readonly actionText = signal('');
  protected readonly actionSubmitted = signal(false);
  protected readonly actionFailure = signal<string | null>(null);
  protected readonly actionTextError = computed(() => {
    const kind = this.action();
    return kind && ACTION_TEXT[kind].required ? requiredText(this.actionText(), 'o motivo') : null;
  });

  // Formulário "Preparar contestação".
  protected readonly preparing = signal(false);
  protected readonly disputeSubmitted = signal(false);
  protected readonly disputeFailure = signal<string | null>(null);
  protected readonly counterparty = signal('');
  protected readonly grounds = signal('');
  protected readonly deadline = signal('');
  private readonly disputeForm = computed(() => ({ counterparty: this.counterparty(), grounds: this.grounds(), deadline: this.deadline() }));
  private readonly disputeErrors = computed(() => validateDisputeForm(this.disputeForm(), this.selected()));

  constructor() {
    if (!this.canRead) {
      return;
    }
    effect(() => this.list.reload(JSON.parse(this.listQuery()) as Record<string, string>));
    effect(() => {
      const id = this.loadedAuditId();
      const query = JSON.parse(this.findingQuery()) as Record<string, string>;
      untracked(() => {
        this.selected.set([]);
        if (id === '') {
          this.findings.cancel();
        } else {
          this.findings.reload(query);
        }
      });
    });
    if (this.canReadDisputes) {
      effect(() => this.disputes.reload(JSON.parse(this.disputeQuery()) as Record<string, string>));
    }
    // Enquanto houver auditoria na fila ou em execução, ela é relida até mudar de estado.
    interval(POLL_INTERVAL_MS)
      .pipe(takeUntilDestroyed())
      .subscribe(() => {
        const ids = new Set(this.list.items().filter((a) => isAuditPending(a.status)).map((a) => a.id));
        const current = this.audit.value();
        if (current && isAuditPending(current.status)) {
          ids.add(current.id);
        }
        ids.forEach((id) => this.refresh(id));
      });
  }

  protected text(kind: AuditAction): ActionText {
    return ACTION_TEXT[kind];
  }

  protected select(audit: Audit): void {
    this.filters.set({ audit_id: audit.id, ...NO_FINDING_FILTERS });
  }

  protected clearSelection(): void {
    this.filters.set({ audit_id: '', ...NO_FINDING_FILTERS });
  }

  protected clearFindingFilters(): void {
    this.filters.set(NO_FINDING_FILTERS);
  }

  protected toggle(id: string, checked: boolean): void {
    this.selected.update((list) => (checked ? [...list.filter((other) => other !== id), id] : list.filter((other) => other !== id)));
  }

  protected openDisputeDetail(dispute: Dispute): void {
    void this.router.navigate(['/auditorias/contestacoes', dispute.id]);
  }

  /* ------------------------------------------------------------ nova auditoria */

  protected createError(field: string): string | null {
    return this.createSubmitted() ? (this.createErrors()[field] ?? null) : null;
  }

  protected openCreate(): void {
    this.newClient.set(this.filters.value().client_id);
    this.newCompany.set('');
    this.newStart.set('');
    this.newEnd.set('');
    this.newCategory.set(this.filters.value().category);
    this.newTitle.set('');
    this.newRun.set(false);
    this.createSubmitted.set(false);
    this.createFailure.set(null);
    this.creating.set(true);
  }

  protected pickClient(id: string): void {
    this.newClient.set(id);
    this.newCompany.set('');
  }

  protected submitCreate(event: Event): void {
    event.preventDefault();
    this.createSubmitted.set(true);
    if (Object.keys(this.createErrors()).length > 0 || this.saving()) {
      return;
    }
    this.saving.set(true);
    this.createFailure.set(null);
    this.api.createAudit(buildAuditBody(this.createForm())).subscribe({
      next: (audit) => {
        this.saving.set(false);
        this.creating.set(false);
        this.toast.push(audit.status === 'draft' ? 'Auditoria criada como rascunho.' : 'Auditoria criada e colocada na fila.', 'ok');
        this.list.reload();
        this.select(audit);
      },
      error: (error: unknown) => {
        this.saving.set(false);
        this.createFailure.set(failureOf(error).message);
      },
    });
  }

  /* -------------------------------------------------------- ações da auditoria */

  protected openAction(kind: AuditAction): void {
    this.actionText.set('');
    this.actionSubmitted.set(false);
    this.actionFailure.set(null);
    this.action.set(kind);
  }

  protected closeAction(): void {
    if (!this.saving()) {
      this.action.set(null);
    }
  }

  protected submitAction(event: Event): void {
    event.preventDefault();
    const kind = this.action();
    const audit = this.audit.value();
    if (!kind || !audit || this.saving()) {
      return;
    }
    this.actionSubmitted.set(true);
    if (this.actionTextError() !== null) {
      return;
    }
    this.saving.set(true);
    this.actionFailure.set(null);
    this.request(kind, audit.id, this.actionText().trim()).subscribe({
      next: (fresh) => {
        this.saving.set(false);
        this.action.set(null);
        this.toast.push(ACTION_TEXT[kind].done, 'ok');
        this.apply(fresh);
        if (kind !== 'run') {
          // O estado da auditoria muda o que cada achado permite.
          this.findings.reload();
        }
      },
      error: (error: unknown) => {
        this.saving.set(false);
        this.actionFailure.set(failureOf(error).message);
      },
    });
  }

  private request(kind: AuditAction, id: string, text: string): Observable<Audit> {
    switch (kind) {
      case 'run':
        return this.api.runAudit(id);
      case 'approve':
        return this.api.approveAudit(id, text);
      case 'reject':
        return this.api.rejectAudit(id, text);
      case 'close':
        return this.api.closeAudit(id, text);
    }
  }

  /* ------------------------------------------------------ preparar contestação */

  protected disputeError(field: string): string | null {
    return this.disputeSubmitted() ? (this.disputeErrors()[field] ?? null) : null;
  }

  protected openDispute(): void {
    this.counterparty.set('');
    this.grounds.set('');
    this.deadline.set('');
    this.disputeSubmitted.set(false);
    this.disputeFailure.set(null);
    this.preparing.set(true);
  }

  protected submitDispute(event: Event): void {
    event.preventDefault();
    const audit = this.audit.value();
    this.disputeSubmitted.set(true);
    if (!audit || Object.keys(this.disputeErrors()).length > 0 || this.saving()) {
      return;
    }
    this.saving.set(true);
    this.disputeFailure.set(null);
    this.api.createDispute(buildDisputeBody(audit.id, this.selected(), this.disputeForm())).subscribe({
      next: (dispute) => {
        this.saving.set(false);
        this.preparing.set(false);
        this.toast.push('Rascunho da contestação criado.', 'ok');
        void this.router.navigate(['/auditorias/contestacoes', dispute.id]);
      },
      error: (error: unknown) => {
        this.saving.set(false);
        this.disputeFailure.set(failureOf(error).message);
      },
    });
  }

  /* ------------------------------------------------------------------ sondagem */

  private apply(fresh: Audit): void {
    this.list.replace(fresh);
    if (fresh.id === this.auditId()) {
      this.audit.set(fresh);
    }
  }

  private refresh(id: string): void {
    this.api.audit(id, true).subscribe({
      next: (fresh) => {
        this.apply(fresh);
        if (fresh.id === this.auditId() && !isAuditPending(fresh.status)) {
          // A execução terminou: os achados mudaram.
          this.findings.reload();
        }
      },
      error: () => undefined,
    });
  }
}
