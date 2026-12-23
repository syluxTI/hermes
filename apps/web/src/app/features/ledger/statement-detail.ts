import { ChangeDetectionStrategy, Component, computed, inject, input } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiService, apiResource } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBreadcrumb,
  HxCard,
  HxCrumb,
  HxEmpty,
  HxError,
  HxKeyValue,
  HxKeyValueItem,
  HxKeyValueRow,
  HxMoney,
  HxPageHeader,
  HxSection,
  HxSkeleton,
  HxStatus,
  formatCount,
  formatDate,
  formatDateTime,
} from '../../ui';
import { balanceView } from './ledger.filters';
import { BankStatementDetail, SOURCE_KIND_LABELS, STATEMENT_STATUS_LABELS, labelOf } from './ledger.models';
import { statementPeriod } from './statements';

@Component({
  selector: 'app-statement-detail',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    RouterLink, HxBreadcrumb, HxPageHeader, HxSection, HxCard, HxKeyValue, HxKeyValueRow, HxMoney, HxStatus,
    HxSkeleton, HxError, HxEmpty,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (statement.loading() && !statement.value()) {
      <hx-skeleton [count]="6" />
    } @else if (statement.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail">
        <button type="button" class="ghost compact" (click)="statement.reload()">Tentar de novo</button>
        <a class="btn ghost compact" routerLink="/extratos">Voltar aos extratos</a>
      </hx-error>
    } @else if (statement.value(); as s) {
      <hx-page-header eyebrow="Extrato" [title]="s.financial_account?.display_name ?? 'Conta não identificada'" [lead]="period()">
        <a class="btn ghost compact" routerLink="/movimentacoes" [queryParams]="{ bank_statement_id: s.id }">Ver movimentações do extrato</a>
        @if (s.ingestion_id && canOpenIngestion) {
          <a class="btn ghost compact" [routerLink]="['/importacao', s.ingestion_id]">Importação de origem</a>
        }
      </hx-page-header>

      <hx-section label="Conferência de saldo">
        <hx-card>
          <div class="stack">
            @if (balance().state === 'hot') {
              <div class="alert critical" role="alert">
                <p><strong>{{ balance().label }}.</strong> {{ balance().detail }}</p>
                <p>
                  Diferença (informado − esperado):
                  <span class="big"><hx-money [value]="balance().difference" [currency]="s.currency" sign="always" /></span>
                </p>
              </div>
            } @else {
              <div>
                <hx-status [label]="balance().label" [state]="balance().state" />
                <p class="micro">{{ balance().detail }}</p>
              </div>
            }

            <div class="balance">
              <div>
                <p class="eyebrow">Saldo inicial informado</p>
                <p class="big"><hx-money [value]="s.opening_balance" [currency]="s.currency" sign="always" absentReason="O extrato não informa saldo inicial" /></p>
              </div>
              <div>
                <p class="eyebrow">+ Entradas ({{ count(s.movements.inflow_count) }})</p>
                <p class="big"><hx-money [value]="s.movements.inflow_amount" [currency]="s.currency" absentReason="Nenhuma entrada vinculada ao extrato" /></p>
              </div>
              <div>
                <p class="eyebrow">− Saídas ({{ count(s.movements.outflow_count) }})</p>
                <p class="big"><hx-money [value]="s.movements.outflow_amount" [currency]="s.currency" absentReason="Nenhuma saída vinculada ao extrato" /></p>
              </div>
              <div>
                <p class="eyebrow">= Saldo final esperado</p>
                <p class="big"><hx-money [value]="s.balance_check.expected_closing" [currency]="s.currency" sign="always" absentReason="Não calculado: a conferência está indisponível" /></p>
              </div>
              <div>
                <p class="eyebrow">Saldo final informado</p>
                <p class="big"><hx-money [value]="s.balance_check.informed_closing" [currency]="s.currency" sign="always" absentReason="O extrato não informa saldo final" /></p>
              </div>
            </div>
            <p class="micro">
              Saldo ausente não é presumido: sem saldo inicial ou final informado pelo arquivo, a conferência fica
              indisponível em vez de assumir zero.
            </p>

            @if (!s.movements.matches_declared_count) {
              <p class="alert warn" role="alert">
                O extrato declara {{ count(s.movement_count) }} movimentação(ões), mas {{ count(s.movements.count) }} estão
                vinculadas a ele no núcleo financeiro.
              </p>
            }
            @if (s.movements.other_currency_count > 0) {
              <p class="alert warn" role="alert">
                {{ count(s.movements.other_currency_count) }} movimentação(ões) estão em moeda diferente de {{ s.currency }}
                e não entram nas somas acima.
              </p>
            }
          </div>
        </hx-card>
      </hx-section>

      <hx-section label="Dados do extrato">
        <hx-card>
          <hx-key-value [items]="facts()" [columns]="3">
            @if (s.ingestion_id) {
              <hx-kv label="Importação de origem">
                @if (canOpenIngestion) {
                  <a [routerLink]="['/importacao', s.ingestion_id]">abrir importação</a>
                } @else {
                  <span class="mono">{{ s.ingestion_id }}</span>
                }
              </hx-kv>
            }
          </hx-key-value>
        </hx-card>
      </hx-section>
    } @else {
      <hx-empty label="Extrato não encontrado" message="O extrato não existe ou está fora do seu escopo.">
        <a class="btn ghost compact" routerLink="/extratos">Voltar aos extratos</a>
      </hx-empty>
    }
  `,
  styleUrl: './ledger.css',
})
export class StatementDetail {
  private readonly api = inject(ApiService);

  /** Parâmetro de rota `:id`. */
  readonly id = input.required<string>();

  protected readonly canOpenIngestion = inject(AuthService).can('ingestion.read');

  protected readonly statement = apiResource({
    params: () => this.id(),
    load: (id) => this.api.get<BankStatementDetail>(`/bank-statements/${id}`),
  });

  protected readonly balance = computed(() => balanceView(this.statement.value()?.balance_check));
  protected readonly period = computed(() => {
    const s = this.statement.value();
    return s ? `${statementPeriod(s)} · ${s.company?.legal_name ?? ''}` : null;
  });

  protected readonly crumbs = computed<readonly HxCrumb[]>(() => [
    { label: 'Extratos', route: '/extratos' },
    { label: this.statement.value()?.financial_account?.display_name ?? 'Detalhe' },
  ]);

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const s = this.statement.value();
    return s
      ? [
          { label: 'Identificador', value: s.id, mono: true, copy: true },
          { label: 'Empresa', value: s.company?.legal_name },
          { label: 'Conta', value: s.financial_account?.display_name },
          { label: 'Início do período', value: s.period_start ? formatDate(s.period_start) : null },
          { label: 'Fim do período', value: s.period_end ? formatDate(s.period_end) : null },
          { label: 'Moeda', value: s.currency, mono: true },
          { label: 'Movimentações declaradas', value: formatCount(s.movement_count), mono: true },
          { label: 'Movimentações vinculadas', value: formatCount(s.movements.count), mono: true },
          { label: 'Origem', value: labelOf(SOURCE_KIND_LABELS, s.source_kind) },
          { label: 'Situação', value: labelOf(STATEMENT_STATUS_LABELS, s.status) },
          { label: 'Checksum do extrato', value: s.checksum, mono: true, copy: true },
          { label: 'Importado em', value: formatDateTime(s.created_at) },
        ]
      : [];
  });

  protected readonly count = formatCount;
}
