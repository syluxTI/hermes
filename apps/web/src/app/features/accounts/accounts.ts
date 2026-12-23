import { Component, computed, effect, inject, signal } from '@angular/core';
import { Router } from '@angular/router';

import { ApiService, Collection, cursorList } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { LEDGER_TABS } from '../../core/modules/modules.registry';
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
  HxTabs,
  routeFilters,
} from '../../ui';
import { clientLookup } from '../clients/client-lookup';
import { companyLookup } from '../companies/company-lookup';
import { ImportButton } from '../imports/import-button';
import { AccountForm } from './account-form';
import {
  ACCOUNT_KIND_OPTIONS,
  ACCOUNT_STATUS_OPTIONS,
  Account,
  accountKindLabel,
  accountStatusLabel,
  accountStatusState,
} from './account.models';

export const ACCOUNT_FILTER_DEFAULTS = { q: '', client_id: '', company_id: '', kind: '', status: '' };

/** Trocar o cliente invalida a empresa escolhida: o filtro de empresa depende do de cliente. */
export function clientFilterPatch(clientId: string): { client_id: string; company_id: string } {
  return { client_id: clientId, company_id: '' };
}

@Component({
  selector: 'app-accounts',
  imports: [
    HxPageHeader, HxTabs, HxCard, HxFilterBar, HxSearch, HxSelect, HxDataTable, HxCell, HxBadge, HxLoadMore,
    HxPermission, AccountForm, ImportButton,
  ],
  template: `
    <hx-page-header
      eyebrow="Dados"
      title="Contas financeiras"
      lead="Contas bancárias, gateways, adquirentes e carteiras de cada empresa. O número da conta é exibido sempre mascarado."
    >
      <app-import-button
        target="financial_accounts"
        returnTo="contas"
        label="Importar contas"
        [companyId]="filters.value().company_id"
        [blockedReason]="importBlocked()"
      />
      <button *hxPermission="'accounts.write'" type="button" class="primary compact" (click)="creating.set(true)">
        Nova conta
      </button>
    </hx-page-header>
    <hx-tabs [tabs]="tabs" aria-label="Dados financeiros" />

    <hx-card>
      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <hx-search
          [value]="filters.value().q"
          (valueChange)="filters.set({ q: $event })"
          placeholder="Buscar nome, instituição ou código"
          label="Buscar conta"
        />
        @if (canReadClients) {
          <hx-select
            label="Cliente"
            [options]="clients.options()"
            [loading]="clients.loading()"
            placeholder="Todos"
            [value]="filters.value().client_id"
            (valueChange)="filters.set(clientPatch($event))"
            [hint]="clients.hint()"
            emptyHint="Nenhum cliente visível no seu escopo."
          />
        }
        @if (canReadCompanies) {
          <hx-select
            label="Empresa"
            [options]="companies.options()"
            [loading]="companies.loading()"
            placeholder="Todas"
            [value]="filters.value().company_id"
            (valueChange)="filters.set({ company_id: $event })"
            [hint]="companies.hint()"
            [emptyHint]="filters.value().client_id ? 'Este cliente não tem empresa cadastrada.' : 'Nenhuma empresa visível no seu escopo.'"
          />
        }
        <hx-select label="Tipo" [options]="kinds" placeholder="Todos"
                   [value]="filters.value().kind" (valueChange)="filters.set({ kind: $event })" />
        <hx-select label="Situação" [options]="statuses" placeholder="Todas"
                   [value]="filters.value().status" (valueChange)="filters.set({ status: $event })" />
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
        emptyLabel="Nenhuma conta"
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
        noun="conta(s)"
        (more)="list.loadMore()"
      />
    </hx-card>

    @if (creating()) {
      <app-account-form
        [companyId]="filters.value().company_id || null"
        [companyName]="companies.names().get(filters.value().company_id) ?? null"
        (closed)="creating.set(false)"
        (saved)="onCreated($event)"
      />
    }
  `,
  styles: `
    hx-tabs {
      display: block;
      margin-bottom: var(--s-5);
    }

    .retry {
      display: flex;
      justify-content: center;
      margin-top: var(--s-4);
    }
  `,
})
export class Accounts {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);

  protected readonly tabs = LEDGER_TABS;
  protected readonly kinds = ACCOUNT_KIND_OPTIONS;
  protected readonly statuses = ACCOUNT_STATUS_OPTIONS;
  protected readonly canReadClients = this.auth.can('clients.read');
  protected readonly canReadCompanies = this.auth.can('companies.read');
  protected readonly creating = signal(false);

  protected readonly filters = routeFilters({ ...ACCOUNT_FILTER_DEFAULTS });
  protected readonly clients = clientLookup(() => this.canReadClients);
  // As empresas do seletor acompanham o cliente escolhido.
  protected readonly companies = companyLookup(() => (this.canReadCompanies ? this.filters.value().client_id : undefined));

  protected readonly list = cursorList<Account, Record<string, string>>((params, cursor) =>
    this.api.get<Collection<Account>>('/financial-accounts', { ...params, cursor, limit: 50 }),
  );

  protected readonly importBlocked = computed(() => {
    if (!this.canReadCompanies) {
      return '';
    }
    if (this.companies.loading()) {
      return 'Carregando as empresas do seu escopo…';
    }
    if (this.companies.error()) {
      return 'As empresas do seu escopo não puderam ser carregadas; tente de novo.';
    }
    if (this.companies.options().length === 0) {
      return 'Cadastre ao menos uma empresa antes de importar contas financeiras.';
    }
    return '';
  });

  protected readonly emptyMessage = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhuma conta corresponde aos filtros aplicados.'
      : 'Nenhuma conta financeira cadastrada no seu escopo. Cadastre a conta de uma empresa para poder importar extratos.',
  );

  protected readonly columns: readonly HxColumn<Account>[] = [
    { key: 'display_name', label: 'Nome', value: (a) => a.display_name },
    { key: 'institution_name', label: 'Instituição', value: (a) => a.institution_name },
    { key: 'kind', label: 'Tipo', value: (a) => accountKindLabel(a.kind) },
    { key: 'company_name', label: 'Empresa', value: (a) => a.company_name },
    { key: 'number', label: 'Número', mono: true, value: (a) => a.account_number_masked ?? '—' },
    { key: 'currency', label: 'Moeda', mono: true, value: (a) => a.currency },
    { key: 'status', label: 'Situação', value: (a) => accountStatusLabel(a.status) },
  ];

  protected readonly rowKey = (account: Account): string => account.id;
  protected readonly statusLabel = accountStatusLabel;
  protected readonly statusState = accountStatusState;
  protected readonly clientPatch = clientFilterPatch;

  constructor() {
    effect(() => this.list.reload(this.filters.params()));
  }

  protected reload(): void {
    this.list.reload(this.filters.params());
  }

  protected open(account: Account): void {
    void this.router.navigate(['/contas', account.id]);
  }

  protected onCreated(account: Account): void {
    this.creating.set(false);
    void this.router.navigate(['/contas', account.id]);
  }
}
