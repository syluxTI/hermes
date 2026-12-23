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
  formatDate,
  formatTaxId,
  routeFilters,
} from '../../ui';
import { ImportButton } from '../imports/import-button';
import { ClientForm } from './client-form';
import { CLIENT_STATUS_OPTIONS, Client, clientStatusLabel, clientStatusState } from './client.models';

export const CLIENT_FILTER_DEFAULTS = { q: '', status: '' };

/** Nota de escopo: deixa claro se a lista é a carteira inteira ou só a parte visível a quem consulta. */
export function scopeNote(unrestricted: boolean): string {
  return unrestricted
    ? 'Listagem completa: seu papel não possui restrição de carteira.'
    : 'Listagem restrita pela política de isolamento do banco à sua carteira. Clientes fora dela não aparecem.';
}

export function clientsEmptyMessage(filtered: boolean, unrestricted: boolean): string {
  if (filtered) {
    return 'Nenhum cliente corresponde aos filtros aplicados.';
  }
  return unrestricted
    ? 'Nenhum cliente foi cadastrado nesta instância ainda.'
    : 'Nenhum cliente está visível na sua carteira. Peça a um administrador a inclusão dos clientes que você atende.';
}

@Component({
  selector: 'app-clients',
  imports: [
    HxPageHeader, HxCard, HxFilterBar, HxSearch, HxSelect, HxDataTable, HxCell, HxBadge, HxLoadMore, HxPermission,
    ClientForm, ImportButton,
  ],
  template: `
    <hx-page-header eyebrow="Clientes" title="Carteira" [lead]="note">
      <app-import-button target="clients" returnTo="clientes" label="Importar clientes" />
      <button *hxPermission="'clients.write'" type="button" class="primary compact" (click)="creating.set(true)">
        Novo cliente
      </button>
    </hx-page-header>

    <hx-card>
      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <hx-search
          [value]="filters.value().q"
          (valueChange)="filters.set({ q: $event })"
          placeholder="Buscar razão social, nome fantasia ou CNPJ"
          label="Buscar cliente"
        />
        <hx-select
          label="Situação"
          [options]="statuses"
          placeholder="Todas"
          [value]="filters.value().status"
          (valueChange)="filters.set({ status: $event })"
        />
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
        emptyLabel="Nenhum cliente"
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
        noun="cliente(s)"
        (more)="list.loadMore()"
      />
    </hx-card>

    @if (creating()) {
      <app-client-form (closed)="creating.set(false)" (saved)="onCreated($event)" />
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
export class Clients {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);

  private readonly unrestricted = this.auth.principal()?.unrestricted_scope ?? false;
  protected readonly note = scopeNote(this.unrestricted);
  protected readonly statuses = CLIENT_STATUS_OPTIONS;
  protected readonly creating = signal(false);

  protected readonly filters = routeFilters({ ...CLIENT_FILTER_DEFAULTS });

  protected readonly list = cursorList<Client, Record<string, string>>((params, cursor) =>
    this.api.get<Collection<Client>>('/clients', { ...params, cursor, limit: 50 }),
  );

  protected readonly emptyMessage = computed(() =>
    clientsEmptyMessage(this.filters.activeCount() > 0, this.unrestricted),
  );

  protected readonly columns: readonly HxColumn<Client>[] = [
    { key: 'legal_name', label: 'Razão social', value: (c) => c.legal_name },
    { key: 'trade_name', label: 'Nome fantasia', value: (c) => c.trade_name ?? '—' },
    { key: 'tax_id', label: 'CNPJ', mono: true, value: (c) => formatTaxId(c.tax_id) },
    { key: 'status', label: 'Situação', value: (c) => clientStatusLabel(c.status) },
    { key: 'created_at', label: 'Cadastro', mono: true, value: (c) => formatDate(c.created_at) },
  ];

  protected readonly rowKey = (client: Client): string => client.id;
  protected readonly statusLabel = clientStatusLabel;
  protected readonly statusState = clientStatusState;

  constructor() {
    effect(() => this.list.reload(this.filters.params()));
  }

  protected reload(): void {
    this.list.reload(this.filters.params());
  }

  protected open(client: Client): void {
    void this.router.navigate(['/clientes', client.id]);
  }

  protected onCreated(client: Client): void {
    this.creating.set(false);
    void this.router.navigate(['/clientes', client.id]);
  }
}
