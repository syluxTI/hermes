import { ChangeDetectionStrategy, Component, computed, inject } from '@angular/core';
import { RouterLink } from '@angular/router';

import { ApiService, apiResource } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxCard,
  HxDateRange,
  HxEmpty,
  HxError,
  HxFilterBar,
  HxMoney,
  HxPageHeader,
  HxSearch,
  HxSection,
  HxSegmented,
  HxSelect,
  HxSkeleton,
  formatCount,
  formatDate,
  formatDateTime,
  routeFilters,
} from '../../ui';
import { accountOptions, clientOptions, companyOptions, filterOptionsResource } from '../ledger/filter-options';
import { FeesApi } from './fees.api';
import {
  FEE_TYPE_OPTIONS,
  FILTER_DEFAULTS,
  GROUP_LABELS,
  GROUP_OPTIONS,
  analysisQuery,
  currenciesOf,
  definitionRows,
  feeRows,
  groupingOf,
} from './fees.logic';
import { FeeAnalysis } from './fees.model';

/**
 * Análise de taxas: taxa efetiva × contratada por grupo e moeda, só com dados reais.
 *
 * A tela apenas exibe o que `GET /fees/analysis` devolve: não calcula percentuais, não soma linhas
 * e não tem linha de total (o servidor não manda subtotal, e moedas diferentes nunca se somam).
 */
@Component({
  selector: 'app-fees',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    RouterLink, HxPageHeader, HxSection, HxCard, HxFilterBar, HxSelect, HxSearch, HxSegmented, HxDateRange, HxBadge,
    HxMoney, HxSkeleton, HxError, HxEmpty,
  ],
  template: `
    <hx-page-header eyebrow="Auditoria" title="Taxas"
                    lead="Taxa efetiva contra a taxa contratada, por grupo e por moeda. A comparação é sempre de igual para igual: só as cobranças com cláusula contratual validada entram nela." />

    @if (!canRead) {
      <hx-empty label="Sem permissão" message="Seu papel não tem a permissão de ver a análise de taxas (fees.read). Peça o acesso a quem administra os usuários." />
    } @else {
      <hx-card>
        <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="analysis.loading()" (cleared)="filters.reset()">
          <hx-select label="Cliente" placeholder="Todos" [options]="clients()" [loading]="options.loading()"
                     [value]="filters.value().client_id" (valueChange)="filters.set({ client_id: $event, company_id: '', financial_account_id: '' })" />
          <hx-select label="Empresa" placeholder="Todas" [options]="companies()" [loading]="options.loading()"
                     [value]="filters.value().company_id" (valueChange)="filters.set({ company_id: $event, financial_account_id: '' })" />
          <hx-select label="Conta" placeholder="Todas" [options]="accounts()" [loading]="options.loading()"
                     [value]="filters.value().financial_account_id" (valueChange)="filters.set({ financial_account_id: $event })" />
          <hx-search label="Provedor" placeholder="Chave do provedor"
                     [value]="filters.value().provider_key" (valueChange)="filters.set({ provider_key: $event })" />
          <hx-select label="Tipo de taxa" placeholder="Todos" [options]="feeTypeOptions"
                     [value]="filters.value().fee_type" (valueChange)="filters.set({ fee_type: $event })" />
          <hx-date-range label="Período" [from]="filters.value().date_from" [to]="filters.value().date_to"
                         (fromChange)="filters.set({ date_from: $event })" (toChange)="filters.set({ date_to: $event })" />
        </hx-filter-bar>
        <div class="cluster next">
          <span class="eyebrow">Agrupar por</span>
          <hx-segmented label="Agrupar por" [options]="groupOptions" [value]="groupBy()" (valueChange)="filters.set({ group_by: $event })" />
        </div>
      </hx-card>

      <hx-section [label]="'Taxa efetiva × contratada por ' + groupName().toLowerCase()">
        <hx-card>
          @if (analysis.loading() && !analysis.value()) {
            <hx-skeleton [count]="6" />
          } @else if (analysis.error(); as problem) {
            <hx-error [title]="problem.title" [detail]="problem.detail">
              <button type="button" class="ghost compact" (click)="analysis.reload()">Tentar de novo</button>
            </hx-error>
          } @else if (analysis.value(); as result) {
            @if (result.meta.truncated) {
              <p class="alert" role="alert" data-test="truncated">
                O resultado foi truncado pelo servidor: há mais grupos do que os exibidos. Restrinja os filtros (cliente, período ou tipo de taxa) para ver todos.
              </p>
            }
            @if (rows().length === 0) {
              <hx-empty label="Nenhuma cobrança de taxa" [message]="emptyMessage()" />
            } @else {
              <div class="scroll">
                <table>
                  <caption class="sr-only">Taxa efetiva e taxa contratada por {{ groupName().toLowerCase() }} e moeda</caption>
                  <thead>
                    <tr class="bands">
                      <th scope="colgroup" colspan="6">Todas as cobranças do grupo</th>
                      <th scope="colgroup" colspan="5">Subconjunto com taxa contratada validada</th>
                      <th scope="colgroup" colspan="2">Fora da comparação</th>
                    </tr>
                    <tr>
                      <th scope="col">{{ groupName() }}</th>
                      <th scope="col">Moeda</th>
                      <th scope="col" class="num">Cobranças</th>
                      <th scope="col" class="num">Valor cobrado</th>
                      <th scope="col" class="num">Valor-base</th>
                      <th scope="col" class="num">Taxa efetiva</th>
                      <th scope="col" class="num">Taxa efetiva (contratado)</th>
                      <th scope="col" class="num">Taxa contratada</th>
                      <th scope="col" class="num">Diferença em valor</th>
                      <th scope="col" class="num">Impacto</th>
                      <th scope="col">Situação da comparação</th>
                      <th scope="col" class="num" title="Falta localizar a base: não são cobranças indevidas">Sem base documental</th>
                      <th scope="col" class="num">Não auditadas</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (view of rows(); track view.key) {
                      <tr [attr.data-row]="view.key" [attr.data-currency]="view.row.currency" [attr.data-status]="view.row.contracted_status">
                        <th scope="row">
                          <span class="block" data-cell="group">{{ view.label }}</span>
                          @if (canSeeAudits) {
                            @if (view.auditQuery; as query) {
                              <a class="micro" [routerLink]="['/auditorias']" [queryParams]="query" data-test="audit-link">Ver achados de auditoria</a>
                            }
                          }
                        </th>
                        <td class="mono" data-cell="currency">{{ view.row.currency }}</td>
                        <td class="num mono" data-cell="fee_count">{{ count(view.row.fee_count) }}</td>
                        <td class="num" data-cell="charged_amount">
                          <hx-money [value]="view.row.charged_amount" [currency]="view.row.currency" [showCurrency]="false" />
                        </td>
                        <td class="num" data-cell="base_amount">
                          <hx-money [value]="view.row.base_amount" [currency]="view.row.currency" [showCurrency]="false"
                                    absentReason="Nenhuma cobrança do grupo tem valor-base conhecido na mesma moeda" />
                          <span class="micro block">{{ count(view.row.base_count) }} com base</span>
                        </td>
                        <td class="num mono" data-cell="effective_rate">
                          @if (view.effectiveRateReason; as reason) {
                            <span class="absent" [attr.title]="reason" [attr.aria-label]="reason">—</span>
                          } @else {
                            {{ view.effectiveRate }}
                          }
                        </td>
                        <td class="num mono" data-cell="contracted_effective_rate">
                          @if (view.row.contracted_effective_rate === null) {
                            <span class="absent" [attr.title]="view.contractedReason" [attr.aria-label]="view.contractedReason">—</span>
                          } @else {
                            {{ view.contractedEffectiveRate }}
                          }
                        </td>
                        <td class="num mono" data-cell="contracted_rate">
                          @if (view.row.contracted_rate === null) {
                            <span class="absent" [attr.title]="view.contractedReason" [attr.aria-label]="view.contractedReason">—</span>
                          } @else {
                            {{ view.contractedRate }}
                          }
                        </td>
                        <td class="num" data-cell="contracted_difference_amount">
                          <hx-money [value]="view.row.contracted_difference_amount" [currency]="view.row.currency" [showCurrency]="false" sign="always"
                                    [absentReason]="view.contractedReason ?? 'Diferença não apurada para este grupo'" />
                          <span class="micro block">{{ count(view.row.contracted_count) }} comparada(s)</span>
                        </td>
                        <td class="num" data-cell="financial_impact">
                          <hx-money [value]="view.row.financial_impact" [currency]="view.row.currency" [showCurrency]="false"
                                    absentReason="Nenhuma cobrança do grupo tem impacto financeiro apurado por auditoria" />
                          <span class="micro block">{{ count(view.row.divergence_count) }} com impacto</span>
                        </td>
                        <td data-cell="contracted_status">
                          <hx-badge [label]="view.statusLabel" [state]="view.statusState" />
                          @if (view.statusReason) {
                            <span class="micro reason">{{ view.statusReason }}</span>
                          }
                        </td>
                        <td class="num" data-cell="no_basis">
                          <span class="mono block">{{ count(view.row.no_basis_count) }}</span>
                          <hx-money [value]="view.row.no_basis_charged_amount" [currency]="view.row.currency" [showCurrency]="false"
                                    absentReason="Nenhuma cobrança do grupo está sem base documental" />
                        </td>
                        <td class="num" data-cell="not_audited">
                          <span class="mono block">{{ count(view.row.not_audited_count) }}</span>
                          <hx-money [value]="view.row.not_audited_charged_amount" [currency]="view.row.currency" [showCurrency]="false"
                                    absentReason="Todas as cobranças do grupo já passaram por auditoria" />
                        </td>
                      </tr>
                    }
                  </tbody>
                </table>
              </div>
              <p class="micro next" data-test="no-total">
                Cada linha é um grupo em uma moeda. Não há linha de total: valores de moedas diferentes nunca são somados
                @if (currencies().length > 1) {
                  (moedas neste recorte: {{ currencies().join(', ') }})
                }
                e o servidor não devolve subtotal.
              </p>
              <p class="micro">
                Travessão é valor desconhecido — nunca zero; passe o cursor sobre ele para ver o motivo. “Sem base documental” significa que
                falta localizar o contrato ou a tabela de taxas: não é cobrança indevida nem taxa contratada zero.
              </p>
            }
            <p class="micro next">
              Gerado em {{ dateTime(result.meta.generated_at) }} · fuso {{ result.meta.timezone || 'não informado' }} · período
              {{ periodText() }}
            </p>
          }
        </hx-card>
      </hx-section>

      @if (definitions().length > 0) {
        <hx-section label="Como ler">
          <hx-card>
            <dl class="legend" data-test="definitions">
              @for (item of definitions(); track item.key) {
                <div>
                  <dt>{{ item.label }}</dt>
                  <dd>{{ item.text }}</dd>
                </div>
              }
            </dl>
          </hx-card>
        </hx-section>
      }
    }
  `,
  styleUrl: './fees.css',
})
export class Fees {
  private readonly api = inject(FeesApi);
  private readonly auth = inject(AuthService);

  protected readonly canRead = this.auth.can('fees.read');
  protected readonly canSeeAudits = this.auth.can('audits.read');

  protected readonly groupOptions = GROUP_OPTIONS;
  protected readonly feeTypeOptions = FEE_TYPE_OPTIONS;
  protected readonly count = formatCount;
  protected readonly dateTime = formatDateTime;

  protected readonly filters = routeFilters(FILTER_DEFAULTS, { ignoreInCount: ['group_by'] });
  protected readonly options = filterOptionsResource(inject(ApiService), () => this.canRead);

  protected readonly clients = computed(() => clientOptions(this.options.value(), this.filters.value().client_id));
  protected readonly companies = computed(() =>
    companyOptions(this.options.value(), this.filters.value().client_id, this.filters.value().company_id),
  );
  protected readonly accounts = computed(() =>
    accountOptions(this.options.value(), this.filters.value().client_id, this.filters.value().company_id, this.filters.value().financial_account_id),
  );

  /** Agrupamento pedido (URL); valor desconhecido na URL cai no padrão do servidor. */
  protected readonly groupBy = computed(() => groupingOf(this.filters.value().group_by));

  private readonly query = computed(() => JSON.stringify(analysisQuery(this.filters.value())));

  protected readonly analysis = apiResource<FeeAnalysis, string>({
    params: () => (this.canRead ? this.query() : undefined),
    load: (query) => this.api.analysis(JSON.parse(query) as Record<string, string>),
  });

  /** Agrupamento que o servidor de fato usou na resposta exibida. */
  private readonly shownGroup = computed(() => groupingOf(this.analysis.value()?.meta?.group_by ?? this.groupBy()));
  protected readonly groupName = computed(() => GROUP_LABELS[this.shownGroup()]);

  protected readonly rows = computed(() => feeRows(this.analysis.value()?.data, this.shownGroup(), this.filters.value()));
  protected readonly currencies = computed(() => currenciesOf(this.analysis.value()?.data));
  protected readonly definitions = computed(() => definitionRows(this.analysis.value()?.meta?.definitions));

  protected readonly emptyMessage = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhuma cobrança de taxa corresponde aos filtros aplicados. Ajuste o recorte.'
      : 'Nenhuma cobrança de taxa foi registrada ainda. Importe ou sincronize transações com taxas para que a análise exista.',
  );

  protected readonly periodText = computed(() => {
    const meta = this.analysis.value()?.meta;
    if (!meta?.date_from && !meta?.date_to) {
      return 'sem recorte de datas';
    }
    return `${meta.date_from ? formatDate(meta.date_from) : 'início'} a ${meta.date_to ? formatDate(meta.date_to) : 'hoje'}`;
  });
}
