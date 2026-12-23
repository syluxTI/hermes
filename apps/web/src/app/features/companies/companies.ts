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
  formatTaxId,
  routeFilters,
} from '../../ui';
import { clientLookup } from '../clients/client-lookup';
import { ImportButton } from '../imports/import-button';
import { CompanyForm } from './company-form';
import {
  COMPANY_STATUS_OPTIONS,
  Company,
  companyStatusLabel,
  companyStatusState,
  taxRegimeLabel,
} from './company.models';

export const COMPANY_FILTER_DEFAULTS = { q: '', client_id: '', status: '' };

@Component({
  selector: 'app-companies',
  imports: [
    HxPageHeader, HxCard, HxFilterBar, HxSearch, HxSelect, HxDataTable, HxCell, HxBadge, HxLoadMore, HxPermission,
    CompanyForm, ImportButton,
  ],
  template: `
    <hx-page-header eyebrow="Cadastro" title="Empresas" [lead]="lead">
      <app-import-button target="companies" returnTo="empresas" label="Importar empresas" />
      <button *hxPermission="'companies.write'" type="button" class="primary compact" (click)="creating.set(true)">
        Nova empresa
      </button>
    </hx-page-header>

    <hx-card>
      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <hx-search
          [value]="filters.value().q"
          (valueChange)="filters.set({ q: $event })"
          placeholder="Buscar razão social, nome fantasia ou CNPJ"
          label="Buscar empresa"
        />
        @if (canReadClients) {
          <hx-select
            label="Cliente"
            [options]="clients.options()"
            [loading]="clients.loading()"
            placeholder="Todos"
            [value]="filters.value().client_id"
            (valueChange)="filters.set({ client_id: $event })"
            [hint]="clients.hint()"
            emptyHint="Nenhum cliente visível no seu escopo."
          />
        }
        <hx-select
          label="Situação"
          [options]="statuses"
          placeholder="Todas"
          [value]="filters.value().status"
          (valueChange)="filters.set({ status: $event })"
        />
      </hx-filter-bar>

      <hx-data-table
        [columns]="columns()"
        [rows]="list.items()"
        [rowKey]="rowKey"
        [serverSide]="true"
        [loading]="list.loading()"
        [error]="list.error()?.detail ?? null"
        [clickable]="true"
        (rowClick)="open($event)"
        emptyLabel="Nenhuma empresa"
        [emptyMessage]="emptyMessage()"
      >
        <ng-template hxCell="status" [hxCellOf]="list.items()" let-row>
          <hx-badge [label]="statusLabel(row.status)" [state]="statusState(row.status)" />
        </ng-template>
      </hx-data-table>

      @if (list.error()) {
        <div class="retry">
          <button type="button" class="ghost compact" (click)="reload()">Tentar de novo</button>
        </div>
      }

      <hx-load-more
        [count]="list.items().length"
        [hasMore]="list.hasMore()"
        [loading]="list.loadingMore()"
        [error]="list.moreError()?.detail ?? null"
        noun="empresa(s)"
        (more)="list.loadMore()"
      />
    </hx-card>

    @if (creating()) {
      <app-company-form
        [clientId]="filters.value().client_id || null"
        [clientName]="clients.names().get(filters.value().client_id) ?? null"
        (closed)="creating.set(false)"
        (saved)="onCreated($event)"
      />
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
export class Companies {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);

  protected readonly lead =
    'Empresas dos clientes visíveis no seu escopo. O regime tributário nunca é presumido: toda empresa nasce "Não definido".';
  protected readonly statuses = COMPANY_STATUS_OPTIONS;
  protected readonly canReadClients = this.auth.can('clients.read');
  protected readonly creating = signal(false);

  protected readonly filters = routeFilters({ ...COMPANY_FILTER_DEFAULTS });
  protected readonly clients = clientLookup(() => this.canReadClients);

  protected readonly list = cursorList<Company, Record<string, string>>((params, cursor) =>
    this.api.get<Collection<Company>>('/companies', { ...params, cursor, limit: 50 }),
  );

  protected readonly emptyMessage = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhuma empresa corresponde aos filtros aplicados.'
      : 'Nenhuma empresa cadastrada no seu escopo. Toda empresa pertence a um cliente: cadastre o cliente e depois a empresa.',
  );

  protected readonly columns = computed<readonly HxColumn<Company>[]>(() => {
    const names = this.clients.names();
    return [
      { key: 'legal_name', label: 'Razão social', value: (c) => c.legal_name },
      { key: 'trade_name', label: 'Nome fantasia', value: (c) => c.trade_name ?? '—' },
      { key: 'tax_id', label: 'CNPJ', mono: true, value: (c) => formatTaxId(c.tax_id) },
      { key: 'client', label: 'Cliente', value: (c) => names.get(c.client_id) ?? '—' },
      { key: 'tax_regime', label: 'Regime tributário', value: (c) => taxRegimeLabel(c.tax_regime) },
      { key: 'status', label: 'Situação', value: (c) => companyStatusLabel(c.status) },
    ];
  });

  protected readonly rowKey = (company: Company): string => company.id;
  protected readonly statusLabel = companyStatusLabel;
  protected readonly statusState = companyStatusState;

  constructor() {
    effect(() => this.list.reload(this.filters.params()));
  }

  protected reload(): void {
    this.list.reload(this.filters.params());
  }

  protected open(company: Company): void {
    void this.router.navigate(['/empresas', company.id]);
  }

  protected onCreated(company: Company): void {
    this.creating.set(false);
    void this.router.navigate(['/empresas', company.id]);
  }
}
