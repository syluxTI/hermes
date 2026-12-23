import { Component, computed, effect, inject, signal } from '@angular/core';
import { Router } from '@angular/router';

import { ApiService, Collection, cursorList } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge, HxCard, HxCell, HxCheckbox, HxColumn, HxDataTable, HxField, HxFilterBar, HxLoadMore, HxPermission, HxSearch, HxSelect,
  formatDate, routeFilters,
} from '../../ui';
import { TaxRuleForm } from './tax-rule-form';
import {
  EMPTY_RULES_MESSAGE, RULE_FILTER_DEFAULTS, SCOPE_OPTIONS, SOURCE_LABELS, TAX_TYPE_LABELS, TAX_TYPE_OPTIONS, TaxRule,
  VERIFICATION_LABELS, VERIFICATION_OPTIONS, formatRate, labelOf, ruleQuery, scopeLabel, validityLabel, verificationState,
} from './tax.models';

@Component({
  selector: 'app-tax-rules-tab',
  imports: [HxCard, HxFilterBar, HxSearch, HxSelect, HxField, HxCheckbox, HxDataTable, HxCell, HxLoadMore, HxBadge, HxPermission, TaxRuleForm],
  template: `
    <hx-card>
      <div class="head">
        <p class="micro">{{ note }}</p>
        <button *hxPermission="'tax.write'" type="button" class="primary compact" (click)="creating.set(true)">Nova regra</button>
      </div>

      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <hx-search [value]="filters.value().q" (valueChange)="filters.set({ q: $event })" placeholder="Título, dispositivo ou identificador" />
        <hx-select label="Tributo" [options]="taxTypes" [value]="filters.value().tax_type" (valueChange)="filters.set({ tax_type: $event })" placeholder="Todos" />
        <hx-select label="Abrangência" [options]="scopes" [value]="filters.value().scope" (valueChange)="filters.set({ scope: $event })" placeholder="Todas" />
        <hx-field label="UF ou município (IBGE)" [value]="filters.value().scope_code" (valueChange)="filters.set({ scope_code: $event })" [maxlength]="7" />
        <hx-select label="Verificação" [options]="statuses" [value]="filters.value().status" (valueChange)="filters.set({ status: $event })" placeholder="Todas" />
        <hx-field label="Vigente em" type="date" [value]="filters.value().valid_on" (valueChange)="filters.set({ valid_on: $event })" />
        <hx-checkbox label="Incluir versões substituídas por correção" [checked]="filters.value().include_replaced === 'true'"
                     (checkedChange)="filters.set({ include_replaced: $event ? 'true' : '' })" />
      </hx-filter-bar>

      <hx-data-table [columns]="columns" [rows]="list.items()" [rowKey]="rowKey" [serverSide]="true" [loading]="list.loading()"
                     [error]="list.error()?.detail ?? null" [clickable]="true" (rowClick)="open($event)"
                     [emptyLabel]="filters.activeCount() ? 'Nenhuma regra com estes filtros' : 'Nenhuma regra cadastrada'"
                     [emptyMessage]="emptyMessage()">
        <ng-template hxCell="status" [hxCellOf]="list.items()" let-row>
          <hx-badge [label]="statusLabel(row)" [state]="statusState(row)" />
        </ng-template>
        <ng-template hxCell="source" [hxCellOf]="list.items()" let-row>
          <a [href]="row.official_url" target="_blank" rel="noopener noreferrer" (click)="$event.stopPropagation()">{{ sourceLabel(row.source) }} ↗</a>
        </ng-template>
      </hx-data-table>

      @if (list.error()) {
        <button type="button" class="ghost compact" (click)="list.reload()">Tentar de novo</button>
      }
      <hx-load-more [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
                    [error]="list.moreError()?.detail ?? null" noun="regra(s)" (more)="list.loadMore()" />
    </hx-card>

    @if (creating()) {
      <app-tax-rule-form mode="create" (closed)="creating.set(false)" (saved)="onCreated($event)" />
    }
  `,
  styles: `
    .head {
      display: flex;
      flex-wrap: wrap;
      align-items: flex-start;
      justify-content: space-between;
      gap: var(--s-3);
      margin-bottom: var(--s-3);
    }
    .head p {
      max-width: 72ch;
      margin: 0;
    }
  `,
})
export class TaxRulesTab {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);

  protected readonly note = EMPTY_RULES_MESSAGE;
  protected readonly taxTypes = TAX_TYPE_OPTIONS;
  protected readonly scopes = SCOPE_OPTIONS;
  protected readonly statuses = VERIFICATION_OPTIONS;
  protected readonly creating = signal(false);

  protected readonly filters = routeFilters(RULE_FILTER_DEFAULTS);

  protected readonly list = cursorList<TaxRule, Record<string, string>>((params, cursor) =>
    this.api.get<Collection<TaxRule>>('/tax/rules', { ...params, cursor, limit: 50 }),
  );

  protected readonly columns: readonly HxColumn<TaxRule>[] = [
    { key: 'title', label: 'Regra', value: (r) => `${r.title} (v${r.version})` },
    { key: 'citation', label: 'Dispositivo legal', value: (r) => r.legal_citation },
    { key: 'tax', label: 'Tributo', value: (r) => labelOf(TAX_TYPE_LABELS, r.tax_type) },
    { key: 'scope', label: 'Abrangência', value: (r) => scopeLabel(r) },
    { key: 'published', label: 'Publicação', value: (r) => formatDate(r.published_at) },
    { key: 'validity', label: 'Vigência', value: (r) => validityLabel(r.valid_from, r.valid_to) },
    { key: 'rate', label: 'Alíquota', align: 'right', value: (r) => formatRate(r.rate) ?? '—' },
    { key: 'source', label: 'Fonte', value: (r) => labelOf(SOURCE_LABELS, r.source) },
    { key: 'verified', label: 'Verificada em', value: (r) => formatDate(r.verified_at) },
    { key: 'status', label: 'Validação', value: (r) => this.statusLabel(r) },
  ];

  protected readonly rowKey = (rule: TaxRule): string => rule.id;

  protected readonly emptyMessage = computed(() => {
    if (this.filters.activeCount()) {
      return 'Nenhuma regra cadastrada corresponde aos filtros. Limpe os filtros para ver toda a base.';
    }
    return this.auth.can('tax.write')
      ? `${EMPTY_RULES_MESSAGE} Use "Nova regra" para cadastrar a primeira.`
      : `${EMPTY_RULES_MESSAGE} Seu papel só consulta: peça o cadastro a quem tem permissão de escrita em tributação.`;
  });

  constructor() {
    effect(() => this.list.reload(ruleQuery(this.filters.value())));
  }

  protected statusLabel(rule: TaxRule): string {
    return rule.replaced_at ? 'Substituída por correção' : labelOf(VERIFICATION_LABELS, rule.verification_status);
  }

  protected statusState(rule: TaxRule) {
    return rule.replaced_at ? 'neutral' : verificationState(rule.verification_status);
  }

  protected sourceLabel(source: string): string {
    return labelOf(SOURCE_LABELS, source);
  }

  protected open(rule: TaxRule): void {
    void this.router.navigate(['/tributacao/regras', rule.id]);
  }

  protected onCreated(rule: TaxRule): void {
    this.creating.set(false);
    this.open(rule);
  }
}
