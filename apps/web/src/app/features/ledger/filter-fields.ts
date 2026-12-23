import { ChangeDetectionStrategy, Component, DestroyRef, computed, inject, input, output } from '@angular/core';

import { HxDateRange, HxMoneyInput, HxOption, HxSearch, HxSelect } from '../../ui';
import { FilterOptions, accountOptions, clientOptions, companyOptions, currencyOptions, withCurrent } from './filter-options';
import {
  DATE_FIELD_LABELS,
  DIRECTION_LABELS,
  FEE_TYPE_LABELS,
  KIND_LABELS,
  RECONCILIATION_LABELS,
  SOURCE_KIND_LABELS,
  STATUS_LABELS,
  optionsOf,
} from './ledger.models';
import { MultiSelect } from './multi-select';

const VALIDATION_OPTIONS: readonly HxOption[] = [
  { value: 'pending', label: 'Pendente' },
  { value: 'valid', label: 'Válida' },
  { value: 'warning', label: 'Com aviso' },
  { value: 'invalid', label: 'Inválida' },
  { value: 'duplicate', label: 'Duplicada' },
];

/**
 * Controles de filtro, na ordem pedida em `keys`. O estado é um mapa chave → texto, o mesmo que vai
 * para a query string; cada mudança sai em `patch`. Serve dentro de `<hx-filter-bar>` (o host não
 * cria caixa) e no assistente de exportação. `date_from` desenha o período inteiro; `date_to` não desenha nada.
 */
@Component({
  selector: 'app-filter-fields',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxSearch, HxSelect, HxDateRange, HxMoneyInput, MultiSelect],
  host: { style: 'display: contents' },
  template: `
    @for (key of keys(); track key) {
      @switch (key) {
        @case ('q') {
          <hx-search [value]="v('q')" (valueChange)="set('q', $event)" [placeholder]="searchPlaceholder()" [label]="searchPlaceholder()" />
        }
        @case ('client_id') {
          <hx-select label="Cliente" placeholder="Todos" [options]="clients()" [loading]="loading()"
                     [value]="v(key)" (valueChange)="setClient($event)" [error]="errors()[key]" />
        }
        @case ('company_id') {
          <hx-select label="Empresa" placeholder="Todas" [options]="companies()" [loading]="loading()"
                     [value]="v(key)" (valueChange)="setCompany($event)" [error]="errors()[key]" />
        }
        @case ('financial_account_id') {
          <hx-select label="Conta" placeholder="Todas" [options]="accounts()" [loading]="loading()"
                     [value]="v(key)" (valueChange)="set(key, $event)" [error]="errors()[key]" />
        }
        @case ('ingestion_id') {
          <hx-select label="Importação" placeholder="Todas" [options]="ingestionsWithCurrent()" emptyHint="Nenhuma importação listada."
                     [value]="v(key)" (valueChange)="set(key, $event)" [error]="errors()[key]" />
        }
        @case ('bank_statement_id') {
          <hx-select label="Extrato" placeholder="Todos" [options]="statementsWithCurrent()" emptyHint="Nenhum extrato listado."
                     [value]="v(key)" (valueChange)="set(key, $event)" [error]="errors()[key]" />
        }
        @case ('date_field') {
          <hx-select label="Campo de data" [options]="dateFields" [allowEmpty]="false"
                     [value]="v(key) || 'occurred_at'" (valueChange)="set(key, $event)" [error]="errors()[key]" />
        }
        @case ('date_from') {
          <hx-date-range [from]="v('date_from')" [to]="v('date_to')" [error]="errors()['date_from'] || errors()['date_to']"
                         (fromChange)="set('date_from', $event)" (toChange)="set('date_to', $event)" />
        }
        @case ('direction') {
          <app-multi-select label="Sentido" [options]="directions" [value]="v(key)" (valueChange)="set(key, $event)" />
        }
        @case ('kind') {
          <app-multi-select label="Tipo" [options]="kinds" [value]="v(key)" (valueChange)="set(key, $event)" />
        }
        @case ('status') {
          <app-multi-select label="Situação" placeholder="Todas" [options]="statuses" [value]="v(key)" (valueChange)="set(key, $event)" />
        }
        @case ('reconciliation_status') {
          <app-multi-select label="Conciliação" placeholder="Todas" [options]="reconciliations" [value]="v(key)" (valueChange)="set(key, $event)" />
        }
        @case ('source_kind') {
          <app-multi-select label="Origem" placeholder="Todas" [options]="sourceKinds" [value]="v(key)" (valueChange)="set(key, $event)" />
        }
        @case ('fee_type') {
          <app-multi-select label="Tipo de taxa" [options]="feeTypes" [value]="v(key)" (valueChange)="set(key, $event)" />
        }
        @case ('validation_status') {
          <app-multi-select label="Situação de validação" placeholder="Todas" [options]="validations" [value]="v(key)" (valueChange)="set(key, $event)" />
        }
        @case ('currency') {
          <hx-select label="Moeda" placeholder="Todas" [options]="currencies()" [loading]="loading()"
                     [value]="v(key)" (valueChange)="set(key, $event)" [error]="errors()[key]" />
        }
        @case ('min_amount') {
          <hx-money-input label="Valor mínimo" [currency]="v('currency') || ''" [value]="v(key) || null"
                          (valueChange)="setLater(key, $event ?? '')" [error]="errors()[key]" />
        }
        @case ('max_amount') {
          <hx-money-input label="Valor máximo" [currency]="v('currency') || ''" [value]="v(key) || null"
                          (valueChange)="setLater(key, $event ?? '')" [error]="errors()[key]" />
        }
        @case ('has_fee') {
          <hx-select label="Taxa" placeholder="Com ou sem" [options]="hasFee" [value]="v(key)" (valueChange)="set(key, $event)" />
        }
        @case ('linked') {
          <hx-select label="Vínculo com transação" placeholder="Todas" [options]="linked" [value]="v(key)" (valueChange)="set(key, $event)" />
        }
      }
    }
  `,
})
export class FilterFields {
  readonly keys = input.required<readonly string[]>();
  readonly value = input.required<Readonly<Record<string, string>>>();
  readonly options = input<FilterOptions | undefined>(undefined);
  readonly loading = input(false);
  readonly ingestions = input<readonly HxOption[]>([]);
  readonly statements = input<readonly HxOption[]>([]);
  readonly errors = input<Readonly<Record<string, string>>>({});
  readonly searchPlaceholder = input('Buscar');
  readonly patch = output<Record<string, string>>();

  private readonly timers = new Map<string, ReturnType<typeof setTimeout>>();

  protected readonly dateFields = optionsOf(DATE_FIELD_LABELS);
  protected readonly directions = optionsOf(DIRECTION_LABELS);
  protected readonly kinds = optionsOf(KIND_LABELS);
  protected readonly statuses = optionsOf(STATUS_LABELS);
  protected readonly reconciliations = optionsOf(RECONCILIATION_LABELS);
  protected readonly sourceKinds = optionsOf(SOURCE_KIND_LABELS);
  protected readonly feeTypes = optionsOf(FEE_TYPE_LABELS);
  protected readonly validations = VALIDATION_OPTIONS;
  protected readonly hasFee: readonly HxOption[] = [
    { value: 'true', label: 'Com taxa informada' },
    { value: 'false', label: 'Sem taxa informada' },
  ];
  protected readonly linked: readonly HxOption[] = [
    { value: 'true', label: 'Vinculada a transação' },
    { value: 'false', label: 'Sem transação vinculada' },
  ];

  protected readonly clients = computed(() => clientOptions(this.options(), this.v('client_id')));
  protected readonly companies = computed(() => companyOptions(this.options(), this.v('client_id'), this.v('company_id')));
  protected readonly accounts = computed(() =>
    accountOptions(this.options(), this.v('client_id'), this.v('company_id'), this.v('financial_account_id')),
  );
  protected readonly currencies = computed(() => currencyOptions(this.options(), this.v('currency')));
  protected readonly ingestionsWithCurrent = computed(() => withCurrent(this.ingestions(), this.v('ingestion_id')));
  protected readonly statementsWithCurrent = computed(() => withCurrent(this.statements(), this.v('bank_statement_id')));

  constructor() {
    inject(DestroyRef).onDestroy(() => this.timers.forEach((timer) => clearTimeout(timer)));
  }

  protected v(key: string): string {
    return this.value()[key] ?? '';
  }

  protected set(key: string, value: string): void {
    this.patch.emit({ [key]: value });
  }

  /** Valor digitado: espera a pausa antes de recarregar a lista. */
  protected setLater(key: string, value: string): void {
    clearTimeout(this.timers.get(key));
    this.timers.set(
      key,
      setTimeout(() => this.set(key, value), 400),
    );
  }

  /** Trocar o cliente invalida empresa e conta de outro cliente. */
  protected setClient(clientId: string): void {
    const patch: Record<string, string> = { client_id: clientId };
    const options = this.options();
    const company = options?.companies.find((c) => c.id === this.v('company_id'));
    if (clientId !== '' && company && company.client_id !== clientId) {
      patch['company_id'] = '';
    }
    const account = options?.accounts.find((a) => a.id === this.v('financial_account_id'));
    if (clientId !== '' && account && account.client_id !== clientId) {
      patch['financial_account_id'] = '';
    }
    this.patch.emit(this.only(patch));
  }

  protected setCompany(companyId: string): void {
    const patch: Record<string, string> = { company_id: companyId };
    const account = this.options()?.accounts.find((a) => a.id === this.v('financial_account_id'));
    if (companyId !== '' && account && account.company_id !== companyId) {
      patch['financial_account_id'] = '';
    }
    this.patch.emit(this.only(patch));
  }

  private only(patch: Record<string, string>): Record<string, string> {
    const keys = this.keys();
    return Object.fromEntries(Object.entries(patch).filter(([key]) => keys.includes(key)));
  }
}
