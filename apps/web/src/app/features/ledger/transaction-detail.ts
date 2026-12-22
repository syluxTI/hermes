import { ChangeDetectionStrategy, Component, computed, inject, input, signal } from '@angular/core';
import { Router, RouterLink } from '@angular/router';

import { ApiService, Collection, apiResource, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxBreadcrumb,
  HxCard,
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
  HxPageHeader,
  HxSection,
  HxSkeleton,
  HxTimeline,
  HxTimelineEvent,
  ToastService,
  formatDate,
  formatDateTime,
  formatTaxId,
} from '../../ui';
import {
  DIRECTION_LABELS,
  EXPECTED_SOURCE_LABELS,
  FEE_TYPE_LABELS,
  KIND_LABELS,
  PaymentFee,
  RECONCILIATION_LABELS,
  SOURCE_KIND_LABELS,
  STATUS_LABELS,
  Source,
  TimelineEvent,
  Transaction,
  labelOf,
  reconciliationState,
  statusState,
} from './ledger.models';
import { SourceProof } from './source-proof';
import { TransactionEdit } from './transaction-edit';

const ACTION_LABELS: Readonly<Record<string, string>> = {
  'ingestion.imported': 'Importada de arquivo',
  'transactions.created': 'Lançamento manual criado',
  'transactions.updated': 'Classificação alterada',
  'transactions.deleted': 'Excluída (exclusão lógica)',
};

/** Eventos da API → eventos do `HxTimeline`, com antes e depois para expandir. */
export function timelineEvents(events: readonly TimelineEvent[]): HxTimelineEvent[] {
  return events.map((event, index) => ({
    id: event.id ?? `${event.source}-${index}`,
    at: event.occurred_at,
    actor: event.actor?.full_name ?? (event.actor_type === 'system' ? 'Sistema' : null),
    action: ACTION_LABELS[event.action] ?? event.action,
    detail: event.request_id ? `Requisição ${event.request_id}` : null,
    state: event.action === 'transactions.deleted' ? 'hot' : 'neutral',
    data: { antes: event.before, depois: event.after },
  }));
}

@Component({
  selector: 'app-transaction-detail',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    RouterLink, HxBreadcrumb, HxPageHeader, HxSection, HxCard, HxKeyValue, HxKeyValueRow, HxMoney, HxBadge, HxTimeline,
    HxJsonView, HxSkeleton, HxError, HxEmpty, HxModal, HxField, SourceProof, TransactionEdit,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (tx.loading() && !tx.value()) {
      <hx-skeleton [count]="6" />
    } @else if (tx.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail">
        <button type="button" class="ghost compact" (click)="tx.reload()">Tentar de novo</button>
        <a class="btn ghost compact" routerLink="/transacoes">Voltar às transações</a>
      </hx-error>
    } @else if (tx.value(); as t) {
      <hx-page-header eyebrow="Transação" [title]="t.description || 'Sem descrição'" [lead]="lead()">
        @if (canWrite) {
          <button type="button" class="ghost compact" (click)="editing.set(true)">Editar classificação</button>
          @if (t.source_kind === 'manual') {
            <button type="button" class="ghost compact" (click)="askDelete()">Excluir lançamento</button>
          }
        }
      </hx-page-header>

      @if (source.value()?.integrity === 'mismatch') {
        <div class="alert critical" role="alert">
          <p><strong>Integridade violada.</strong> O registro bruto que originou esta transação não confere com o hash gravado na importação. Veja a prova de origem abaixo.</p>
        </div>
      }

      <hx-section label="Dados da transação">
        <hx-card>
          <hx-key-value [items]="facts()" [columns]="3">
            <hx-kv label="Situação"><hx-badge [label]="label(statusLabels, t.status)" [state]="statusState(t.status)" /></hx-kv>
            <hx-kv label="Conciliação">
              <hx-badge [label]="label(reconciliationLabels, t.reconciliation_status)" [state]="reconciliationState(t.reconciliation_status)" />
            </hx-kv>
            <hx-kv label="Valor bruto"><hx-money [value]="t.gross_amount" [currency]="t.currency" [scale]="6" /></hx-kv>
            <hx-kv label="Valor líquido">
              <hx-money [value]="t.net_amount" [currency]="t.currency" [scale]="6" absentReason="Líquido não informado pela origem: desconhecido, não zero" />
            </hx-kv>
            <hx-kv label="Taxa">
              <hx-money [value]="t.fee_amount" [currency]="t.currency" [scale]="6" absentReason="Taxa não informada pela origem: desconhecida, não zero" />
            </hx-kv>
            <hx-kv label="Imposto">
              <hx-money [value]="t.tax_amount" [currency]="t.currency" [scale]="6" absentReason="Imposto não informado pela origem: desconhecido, não zero" />
            </hx-kv>
            <hx-kv label="Desconto">
              <hx-money [value]="t.discount_amount" [currency]="t.currency" [scale]="6" absentReason="Desconto não informado pela origem: desconhecido, não zero" />
            </hx-kv>
            @if (t.ingestion; as ing) {
              <hx-kv label="Importação de origem">
                @if (canOpenIngestion) {
                  <a [routerLink]="['/importacao', ing.id]">{{ ing.file_name }}</a>
                } @else {
                  {{ ing.file_name }}
                }
              </hx-kv>
            }
          </hx-key-value>
          <p class="micro next">
            Valores são magnitudes com seis casas; o sentido diz se é entrada ou saída. Travessão significa valor
            desconhecido na origem, nunca zero.
          </p>
          @if (hasMetadata()) {
            <hx-json-view [value]="t.metadata" label="Metadados" [expandDepth]="1" />
          }
        </hx-card>
      </hx-section>

      <hx-section label="Prova de origem">
        <hx-card>
          <app-source-proof [source]="source.value()" [loading]="source.loading()" [error]="source.error()?.detail ?? null">
            <button type="button" class="ghost compact" (click)="source.reload()">Tentar de novo</button>
          </app-source-proof>
        </hx-card>
      </hx-section>

      <hx-section label="Taxas">
        <hx-card>
          @if (fees.loading()) {
            <hx-skeleton [count]="2" />
          } @else if (fees.error(); as problem) {
            <hx-error title="Taxas indisponíveis" [detail]="problem.detail">
              <button type="button" class="ghost compact" (click)="fees.reload()">Tentar de novo</button>
            </hx-error>
          } @else if (feeRows().length === 0) {
            <hx-empty label="Nenhuma taxa detalhada"
                      [message]="t.fee_amount === null
                        ? 'A origem não informou taxa para esta transação. Taxa ausente é desconhecida, não zero.'
                        : 'A transação informa o total de taxa, mas a origem não detalhou a composição.'" />
          } @else {
            <div class="scroll">
              <table>
                <caption class="sr-only">Taxas cobradas sobre a transação</caption>
                <thead>
                  <tr>
                    <th scope="col">Tipo</th><th scope="col">Provedor</th><th scope="col" class="num">Cobrado</th>
                    <th scope="col" class="num">Alíquota (como informada)</th><th scope="col">Base de comparação</th>
                    <th scope="col" class="num">Esperado</th><th scope="col" class="num">Diferença</th>
                  </tr>
                </thead>
                <tbody>
                  @for (fee of feeRows(); track fee.id) {
                    <tr>
                      <td>{{ label(feeTypeLabels, fee.fee_type) }}</td>
                      <td class="mono">{{ fee.provider_key }}</td>
                      <td class="num"><hx-money [value]="fee.charged_amount" [currency]="fee.currency" /></td>
                      <td class="num mono">{{ fee.charged_rate ?? '—' }}</td>
                      @if (fee.expected_source === 'none') {
                        <td colspan="3">
                          <span class="tag">sem base documental localizada</span>
                          <span class="micro note">Não há contrato, tabela ou documentação registrada para comparar: nenhum valor esperado é presumido.</span>
                        </td>
                      } @else {
                        <td>{{ label(expectedSourceLabels, fee.expected_source) }}</td>
                        <td class="num"><hx-money [value]="fee.expected_amount" [currency]="fee.currency" absentReason="Valor esperado não registrado" /></td>
                        <td class="num"><hx-money [value]="fee.difference_amount" [currency]="fee.currency" sign="always" absentReason="Diferença não calculada" /></td>
                      }
                    </tr>
                  }
                </tbody>
              </table>
            </div>
          }
        </hx-card>
      </hx-section>

      <hx-section label="Linha do tempo">
        <hx-card>
          <hx-timeline [events]="events()" [loading]="timeline.loading()" [error]="timeline.error()?.detail ?? null"
                       emptyMessage="Nenhum evento registrado para esta transação." />
        </hx-card>
      </hx-section>

      @if (editing()) {
        <app-transaction-edit [transaction]="t" (closed)="editing.set(false)" (saved)="onEdited()" />
      }

      @if (deleting()) {
        <hx-modal title="Excluir lançamento manual" (closed)="deleting.set(false)">
          <form class="stack" (submit)="confirmDelete($event)" novalidate>
            <p class="alert">
              A exclusão é lógica: o registro deixa de aparecer nas listas, nos totais e nas exportações, mas permanece
              guardado com a trilha de auditoria. Só lançamentos manuais podem ser excluídos; dado importado nunca é apagado.
            </p>
            <hx-field label="Motivo da exclusão" [multiline]="true" [rows]="3" [required]="true" [maxlength]="1000"
                      [value]="reason()" (valueChange)="reason.set($event)" [error]="deleteError()" />
            <div class="cluster">
              <button type="button" class="ghost" (click)="deleting.set(false)">Cancelar</button>
              <button type="submit" class="primary" [disabled]="removing()">{{ removing() ? 'Excluindo…' : 'Excluir lançamento' }}</button>
            </div>
          </form>
        </hx-modal>
      }
    } @else {
      <hx-empty label="Transação não encontrada" message="O registro não existe, foi excluído ou está fora do seu escopo.">
        <a class="btn ghost compact" routerLink="/transacoes">Voltar às transações</a>
      </hx-empty>
    }
  `,
  styleUrl: './ledger.css',
})
export class TransactionDetail {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly toast = inject(ToastService);

  /** Parâmetro de rota `:id`. */
  readonly id = input.required<string>();

  protected readonly canWrite = this.auth.can('transactions.write');
  protected readonly canOpenIngestion = this.auth.can('ingestion.read');

  protected readonly tx = apiResource({
    params: () => this.id(),
    load: (id) => this.api.get<Transaction>(`/transactions/${id}`),
  });
  protected readonly source = apiResource({
    params: () => this.id(),
    load: (id) => this.api.get<Source>(`/transactions/${id}/source`),
  });
  protected readonly fees = apiResource({
    params: () => this.id(),
    load: (id) => this.api.get<Collection<PaymentFee>>(`/transactions/${id}/fees`),
  });
  protected readonly timeline = apiResource({
    params: () => this.id(),
    load: (id) => this.api.get<Collection<TimelineEvent>>(`/transactions/${id}/timeline`),
  });

  protected readonly editing = signal(false);
  protected readonly deleting = signal(false);
  protected readonly removing = signal(false);
  protected readonly reason = signal('');
  protected readonly deleteError = signal<string | null>(null);

  protected readonly statusLabels = STATUS_LABELS;
  protected readonly reconciliationLabels = RECONCILIATION_LABELS;
  protected readonly feeTypeLabels = FEE_TYPE_LABELS;
  protected readonly expectedSourceLabels = EXPECTED_SOURCE_LABELS;
  protected readonly label = labelOf;
  protected readonly statusState = statusState;
  protected readonly reconciliationState = reconciliationState;

  protected readonly crumbs = computed<readonly HxCrumb[]>(() => [
    { label: 'Transações', route: '/transacoes' },
    { label: this.tx.value()?.description || 'Detalhe' },
  ]);

  protected readonly lead = computed(() => {
    const t = this.tx.value();
    return t
      ? `${labelOf(DIRECTION_LABELS, t.direction)} · ${labelOf(KIND_LABELS, t.kind)} · ${formatDateTime(t.occurred_at)}`
      : null;
  });

  protected readonly feeRows = computed(() => this.fees.value()?.data ?? []);
  protected readonly events = computed(() => timelineEvents(this.timeline.value()?.data ?? []));

  protected readonly hasMetadata = computed(() => {
    const metadata = this.tx.value()?.metadata;
    return typeof metadata === 'object' && metadata !== null && Object.keys(metadata).length > 0;
  });

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const t = this.tx.value();
    if (!t) {
      return [];
    }
    const installment =
      t.installment_number === null
        ? null
        : t.installment_total === null
          ? String(t.installment_number)
          : `${t.installment_number} de ${t.installment_total}`;
    return [
      { label: 'Identificador', value: t.id, mono: true, copy: true },
      { label: 'Empresa', value: t.company?.legal_name },
      { label: 'Conta financeira', value: t.financial_account?.display_name, hint: t.financial_account ? undefined : 'Sem conta vinculada' },
      { label: 'Sentido', value: labelOf(DIRECTION_LABELS, t.direction) },
      { label: 'Tipo', value: labelOf(KIND_LABELS, t.kind) },
      { label: 'Moeda', value: t.currency, mono: true },
      { label: 'Ocorrida em', value: formatDateTime(t.occurred_at) },
      { label: 'Liquidada em', value: t.settled_at ? formatDateTime(t.settled_at) : null },
      { label: 'Competência', value: formatDate(t.competence_date) },
      { label: 'Contraparte', value: t.counterparty_name },
      { label: 'CNPJ/CPF da contraparte', value: t.counterparty_tax_id ? formatTaxId(t.counterparty_tax_id) : null, mono: true },
      { label: 'Parcela', value: installment },
      { label: 'Referência externa', value: t.external_reference, mono: true },
      { label: 'Origem', value: labelOf(SOURCE_KIND_LABELS, t.source_kind) },
      { label: 'Sistema de origem', value: t.source_system, mono: true },
      { label: 'Identificador na origem', value: t.source_record_id, mono: true, copy: true },
      { label: 'Registro bruto', value: t.raw_record_id, mono: true, copy: true },
      { label: 'Justificativa', value: t.justification, hint: t.source_kind === 'manual' ? 'Informada no lançamento manual' : undefined },
      { label: 'Criada em', value: formatDateTime(t.created_at) },
      { label: 'Atualizada em', value: formatDateTime(t.updated_at) },
    ];
  });

  protected onEdited(): void {
    this.editing.set(false);
    this.tx.reload();
    this.timeline.reload();
  }

  protected askDelete(): void {
    this.reason.set('');
    this.deleteError.set(null);
    this.deleting.set(true);
  }

  protected confirmDelete(event: Event): void {
    event.preventDefault();
    const reason = this.reason().trim();
    if (reason === '') {
      this.deleteError.set('Informe o motivo da exclusão.');
      return;
    }
    if (this.removing()) {
      return;
    }
    this.removing.set(true);
    this.deleteError.set(null);
    this.api.delete(`/transactions/${this.id()}`, { query: { reason } }).subscribe({
      next: () => {
        this.removing.set(false);
        this.toast.push('Lançamento manual excluído.', 'ok');
        void this.router.navigate(['/transacoes']);
      },
      error: (error: unknown) => {
        this.removing.set(false);
        this.deleteError.set(problemOf(error).detail);
      },
    });
  }
}
