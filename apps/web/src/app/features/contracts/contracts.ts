import { Component, computed, effect, inject, signal } from '@angular/core';
import { Router } from '@angular/router';

import { ApiService, Collection, cursorList } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxCard,
  HxCell,
  HxColumn,
  HxDataTable,
  HxFilterBar,
  HxLoadMore,
  HxPageHeader,
  HxPermission,
  HxSearch,
  HxSelect,
  formatCount,
  formatTaxId,
  routeFilters,
} from '../../ui';
import { clientLookup } from '../clients/client-lookup';
import { companyLookup } from '../companies/company-lookup';
import { ContractForm } from './contract-form';
import {
  CONTRACT_FILTER_DEFAULTS,
  CONTRACT_STATUS_OPTIONS,
  COUNTERPARTY_KIND_OPTIONS,
  Contract,
  clientFilterPatch,
  contractStatusLabel,
  contractStatusState,
  counterpartyKindLabel,
  periodLabel,
} from './contract.models';

/** Pendências do contrato na lista: cláusulas sem validação e dependentes desatualizados. */
export function pendingLabel(contract: Pick<Contract, 'pending_clause_count' | 'stale_dependent_count'>): string {
  const parts: string[] = [];
  if (contract.pending_clause_count > 0) {
    parts.push(`${formatCount(contract.pending_clause_count)} cláusula(s) sem validação`);
  }
  if (contract.stale_dependent_count > 0) {
    parts.push(`${formatCount(contract.stale_dependent_count)} dependente(s) desatualizado(s)`);
  }
  return parts.join(' · ');
}

@Component({
  selector: 'app-contracts',
  imports: [
    HxPageHeader, HxCard, HxFilterBar, HxSearch, HxSelect, HxDataTable, HxCell, HxBadge, HxLoadMore, HxPermission,
    ContractForm,
  ],
  template: `
    <hx-page-header
      eyebrow="Documentos"
      title="Contratos"
      lead="Contratos com bancos, adquirentes, gateways e fornecedores. Cada cláusula guarda a vigência, a fonte no documento e quem a validou."
    >
      <button *hxPermission="'contracts.write'" type="button" class="primary compact" (click)="creating.set(true)">
        Novo contrato
      </button>
    </hx-page-header>

    <hx-card>
      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <hx-search [value]="filters.value().q" (valueChange)="filters.set({ q: $event })"
                   placeholder="Buscar título, contraparte ou CNPJ" label="Buscar contrato" />
        @if (canReadClients) {
          <hx-select label="Cliente" [options]="clients.options()" [loading]="clients.loading()" placeholder="Todos"
                     [value]="filters.value().client_id" (valueChange)="filters.set(clientPatch($event))"
                     [hint]="clients.hint()" emptyHint="Nenhum cliente visível no seu escopo." />
        }
        @if (canReadCompanies) {
          <hx-select label="Empresa" [options]="companies.options()" [loading]="companies.loading()" placeholder="Todas"
                     [value]="filters.value().company_id" (valueChange)="filters.set({ company_id: $event })"
                     [hint]="companies.hint()" emptyHint="Nenhuma empresa visível." />
        }
        <hx-select label="Situação" [options]="statuses" placeholder="Todas"
                   [value]="filters.value().status" (valueChange)="filters.set({ status: $event })" />
        <hx-select label="Contraparte" [options]="kinds" placeholder="Todos os tipos"
                   [value]="filters.value().counterparty_kind" (valueChange)="filters.set({ counterparty_kind: $event })" />
      </hx-filter-bar>

      <hx-data-table
        [columns]="columns"
        [rows]="list.items()"
        [rowKey]="rowKey"
        [serverSide]="true"
        [loading]="list.loading()"
        [error]="list.error()?.detail ?? null"
        [clickable]="true"
        (rowClick)="open($event)"
        emptyLabel="Nenhum contrato"
        [emptyMessage]="emptyMessage()"
      >
        <ng-template hxCell="status" [hxCellOf]="list.items()" let-row>
          <hx-badge [label]="statusLabel(row.status)" [state]="statusState(row.status)" />
        </ng-template>
        <ng-template hxCell="pending" [hxCellOf]="list.items()" let-row>
          @if (pending(row); as text) {
            <hx-badge [label]="text" state="warn" />
          } @else {
            <span class="micro">—</span>
          }
        </ng-template>
      </hx-data-table>

      @if (list.error()) {
        <div class="retry">
          <button type="button" class="ghost compact" (click)="reload()">Tentar de novo</button>
        </div>
      }

      <hx-load-more [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
                    [error]="list.moreError()?.detail ?? null" noun="contrato(s)" (more)="list.loadMore()" />
    </hx-card>

    @if (creating()) {
      <app-contract-form [companyId]="filters.value().company_id || null" (closed)="creating.set(false)" (saved)="open($event)" />
    }
  `,
  styles: `
    .retry {
      display: flex;
      justify-content: center;
      margin-top: var(--s-4);
    }
  `,
})
export class Contracts {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);

  protected readonly statuses = CONTRACT_STATUS_OPTIONS;
  protected readonly kinds = COUNTERPARTY_KIND_OPTIONS;
  protected readonly canReadClients = this.auth.can('clients.read');
  protected readonly canReadCompanies = this.auth.can('companies.read');
  protected readonly creating = signal(false);

  protected readonly filters = routeFilters({ ...CONTRACT_FILTER_DEFAULTS });
  protected readonly clients = clientLookup(() => this.canReadClients);
  protected readonly companies = companyLookup(() => (this.canReadCompanies ? this.filters.value().client_id : undefined));

  protected readonly list = cursorList<Contract, Record<string, string>>((params, cursor) =>
    this.api.get<Collection<Contract>>('/contracts', { ...params, cursor, limit: 50 }),
  );

  protected readonly emptyMessage = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhum contrato corresponde aos filtros aplicados.'
      : 'Nenhum contrato cadastrado no seu escopo. Cadastre o contrato para registrar as cláusulas e suas vigências.',
  );

  protected readonly columns: readonly HxColumn<Contract>[] = [
    { key: 'title', label: 'Contrato', value: (c) => c.title },
    {
      key: 'counterparty',
      label: 'Contraparte',
      value: (c) => (c.counterparty_tax_id ? `${c.counterparty_name} · ${formatTaxId(c.counterparty_tax_id)}` : c.counterparty_name),
    },
    { key: 'kind', label: 'Tipo', value: (c) => counterpartyKindLabel(c.counterparty_kind) },
    { key: 'company_name', label: 'Empresa', value: (c) => c.company_name ?? '—' },
    { key: 'period', label: 'Vigência', value: (c) => periodLabel(c.effective_from, c.effective_to) },
    { key: 'clauses', label: 'Cláusulas', mono: true, value: (c) => formatCount(c.clause_count) },
    { key: 'pending', label: 'Pendências', value: (c) => pendingLabel(c) },
    { key: 'status', label: 'Situação', value: (c) => contractStatusLabel(c.status) },
  ];

  protected readonly rowKey = (contract: Contract): string => contract.id;
  protected readonly statusLabel = contractStatusLabel;
  protected readonly statusState = contractStatusState;
  protected readonly clientPatch = clientFilterPatch;
  protected readonly pending = pendingLabel;

  constructor() {
    effect(() => this.list.reload(this.filters.params()));
  }

  protected reload(): void {
    this.list.reload(this.filters.params());
  }

  protected open(contract: Contract): void {
    this.creating.set(false);
    void this.router.navigate(['/contratos', contract.id]);
  }
}
