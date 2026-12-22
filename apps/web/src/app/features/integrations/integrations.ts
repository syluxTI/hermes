import { Component, computed, effect, inject, signal, untracked } from '@angular/core';
import { ActivatedRoute, Router } from '@angular/router';

import { apiResource, cursorList, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxCard,
  HxCell,
  HxColumn,
  HxDataTable,
  HxEmpty,
  HxError,
  HxFilterBar,
  HxLoadMore,
  HxOption,
  HxPageHeader,
  HxPermission,
  HxSection,
  HxSelect,
  HxSkeleton,
  HxStatus,
  ToastService,
  formatCount,
  formatDate,
  formatDateTime,
  routeFilters,
} from '../../ui';
import { IntegrationCapabilities } from './capabilities';
import { IntegrationConnectWizard } from './connect-wizard';
import { IntegrationsApi } from './integrations.api';
import {
  CONNECTION_STATUS_OPTIONS,
  OAuthReturn,
  authTypeLabel,
  companyLabel,
  implementationLabel,
  implementationState,
  isTransient,
  lastSyncLabel,
  oauthReturn,
  statusLabel,
  statusState,
} from './integrations.logic';
import { CatalogItem, Connection, ConnectionListParams } from './integrations.models';

@Component({
  selector: 'app-integrations',
  imports: [
    HxPageHeader, HxSection, HxCard, HxFilterBar, HxSelect, HxDataTable, HxCell, HxLoadMore, HxStatus, HxBadge, HxEmpty,
    HxError, HxSkeleton, HxPermission, IntegrationCapabilities, IntegrationConnectWizard,
  ],
  template: `
    <hx-page-header
      eyebrow="Integrações"
      title="Central de integrações"
      lead="Conexões com provedores externos. Uma conexão só aparece como conectada depois de uma comunicação real e bem-sucedida com o provedor."
    />

    @if (oauthBusy()) {
      <p class="alert cold" role="status">Concluindo a autorização com o provedor…</p>
    }
    @if (oauthError(); as message) {
      <p class="alert" role="alert">
        <strong>A autorização não foi concluída.</strong> {{ message }}
        <button type="button" class="ghost compact" (click)="oauthError.set(null)">Dispensar</button>
      </p>
    }

    <hx-section label="Conexões">
      <hx-card>
        <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
          <hx-select
            label="Provedor" [options]="providerOptions()" placeholder="Todos" [loading]="catalog.loading()"
            [value]="filters.value().provider_key" (valueChange)="filters.set({ provider_key: $event })"
          />
          <hx-select
            label="Estado" [options]="statusOptions" placeholder="Todos"
            [value]="filters.value().status" (valueChange)="filters.set({ status: $event })"
          />
          @if (!companies.error()) {
            <hx-select
              label="Empresa" [options]="companyOptions()" placeholder="Todas" [loading]="companies.loading()"
              [value]="filters.value().company_id" (valueChange)="filters.set({ company_id: $event })"
            />
          }
        </hx-filter-bar>

        <hx-data-table
          [columns]="columns" [rows]="list.items()" [rowKey]="rowKey" [serverSide]="true"
          [loading]="list.loading()" [error]="list.error()?.detail ?? null"
          [clickable]="true" (rowClick)="open($event)"
          emptyLabel="Nenhuma conexão" [emptyMessage]="emptyMessage()"
        >
          <ng-template hxCell="name" [hxCellOf]="list.items()" let-row>
            <span class="name">{{ row.display_name }}</span>
            <span class="micro">{{ row.provider_name }}</span>
          </ng-template>
          <ng-template hxCell="status" [hxCellOf]="list.items()" let-row>
            <hx-status [label]="status(row.status)" [state]="state(row.status)" [pulse]="transient(row.status)" />
            @if (row.status_reason) {
              <span class="micro reason">{{ row.status_reason }}</span>
            }
          </ng-template>
          <ng-template hxCell="last_error" [hxCellOf]="list.items()" let-row>
            @if (row.last_error) {
              <span class="error">{{ row.last_error }}</span>
              <span class="micro">{{ dateTime(row.last_error_at) }}</span>
            } @else {
              <span class="micro">nenhum</span>
            }
          </ng-template>
        </hx-data-table>

        <hx-load-more
          [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
          [error]="list.moreError()?.detail ?? null" noun="conexão(ões)" (more)="list.loadMore()"
        />
      </hx-card>
    </hx-section>

    <hx-section label="Catálogo de provedores">
      @if (catalog.loading()) {
        <hx-card><hx-skeleton [count]="6" /></hx-card>
      } @else if (catalog.error(); as problem) {
        <hx-error [title]="problem.title" [detail]="problem.detail">
          <button type="button" class="ghost compact" (click)="catalog.reload()">Tentar de novo</button>
        </hx-error>
      } @else if (providers().length === 0) {
        <hx-empty label="Catálogo vazio" message="Nenhum provedor está registrado nesta instância." />
      } @else {
        @if (!canConnect) {
          <p class="micro note">Seu papel não permite criar conexões; o catálogo é exibido só para consulta.</p>
        }
        <div class="catalog">
          @for (item of providers(); track item.key) {
            <hx-card>
              <article class="stack" [attr.data-provider]="item.key">
                <header>
                  <p class="eyebrow">{{ item.category }}</p>
                  <h3>{{ item.name }}</h3>
                </header>
                <p>{{ item.description }}</p>
                <div>
                  <hx-badge [label]="implementation(item)" [state]="implementationAccent(item.implementation)" />
                  <p class="micro impl">{{ item.implementation_note }}</p>
                </div>
                <p class="micro">
                  @if (item.connectable) {
                    Autenticação: {{ authLabel(item.auth_type) }}
                  }
                  @if (item.investigated_at) {
                    · Documentação consultada em {{ date(item.investigated_at) }}
                  }
                  @if (item.max_history_days > 0) {
                    · Histórico máximo declarado: {{ item.max_history_days }} dias
                  }
                </p>
                <details>
                  <summary>Capacidades</summary>
                  <app-integration-capabilities [capabilities]="item.capabilities" />
                </details>
                <div class="cluster">
                  @if (item.connectable) {
                    <button
                      *hxPermission="'integrations.connect'" type="button" class="primary compact" data-action="connect"
                      (click)="connecting.set(item)"
                    >
                      Conectar
                    </button>
                  } @else {
                    <span class="micro">Não é possível conectar: não há adaptador para este provedor.</span>
                  }
                  @if (item.docs_url) {
                    <a class="btn ghost compact" [href]="item.docs_url" target="_blank" rel="noopener noreferrer">Documentação</a>
                  }
                </div>
              </article>
            </hx-card>
          }
        </div>
      }
    </hx-section>

    @if (connecting(); as provider) {
      <app-integration-connect-wizard [provider]="provider" (closed)="connecting.set(null)" (created)="list.reload()" />
    }
  `,
  styles: `
    .catalog {
      display: grid;
      grid-template-columns: repeat(auto-fill, minmax(320px, 1fr));
      gap: var(--s-4);
      align-items: start;
    }

    h3 {
      font-size: 18px;
      margin-top: 4px;
    }

    .name,
    .error {
      display: block;
      color: var(--fg);
      overflow-wrap: anywhere;
    }

    .reason {
      display: block;
      max-width: 36ch;
    }

    .impl {
      margin-top: var(--s-2);
    }

    .note,
    p.alert {
      margin-bottom: var(--s-4);
    }

    summary {
      cursor: pointer;
      font-size: 12.5px;
      color: var(--fg-body);
      margin-bottom: var(--s-3);
    }
  `,
})
export class Integrations {
  private readonly api = inject(IntegrationsApi);
  private readonly auth = inject(AuthService);
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly toast = inject(ToastService);

  protected readonly filters = routeFilters({ provider_key: '', status: '', company_id: '', client_id: '' });

  protected readonly canConnect = this.auth.can('integrations.connect');

  protected readonly list = cursorList<Connection, ConnectionListParams>((params, cursor) => this.api.list(params, cursor));
  protected readonly catalog = apiResource({ params: () => true, load: () => this.api.catalog() });
  protected readonly companies = apiResource({ params: () => true, load: () => this.api.companies() });

  protected readonly providers = computed<readonly CatalogItem[]>(() => this.catalog.value()?.data ?? []);
  protected readonly providerOptions = computed<readonly HxOption[]>(() =>
    this.providers()
      .filter((item) => item.connectable)
      .map((item) => ({ value: item.key, label: item.name })),
  );
  protected readonly companyOptions = computed<readonly HxOption[]>(() =>
    (this.companies.value()?.data ?? []).map((company) => ({ value: company.id, label: companyLabel(company) })),
  );
  protected readonly statusOptions = CONNECTION_STATUS_OPTIONS;

  protected readonly connecting = signal<CatalogItem | null>(null);
  protected readonly oauthBusy = signal(false);
  protected readonly oauthError = signal<string | null>(null);

  protected readonly columns: readonly HxColumn<Connection>[] = [
    { key: 'name', label: 'Conexão', value: (c) => `${c.display_name} (${c.provider_name})` },
    { key: 'company', label: 'Empresa', value: (c) => c.company_name },
    { key: 'status', label: 'Estado', value: (c) => (c.status_reason ? `${statusLabel(c.status)}: ${c.status_reason}` : statusLabel(c.status)) },
    { key: 'last_sync_at', label: 'Última sincronização', value: (c) => lastSyncLabel(c.last_sync_at) },
    { key: 'record_count', label: 'Registros', align: 'right', value: (c) => formatCount(c.record_count) },
    { key: 'last_error', label: 'Último erro', value: (c) => c.last_error ?? 'nenhum' },
  ];

  protected readonly rowKey = (connection: Connection): string => connection.id;
  protected readonly status = statusLabel;
  protected readonly state = statusState;
  protected readonly transient = isTransient;
  protected readonly implementation = implementationLabel;
  protected readonly implementationAccent = implementationState;
  protected readonly authLabel = authTypeLabel;
  protected readonly date = (value: string | null | undefined): string => formatDate(value ?? null);
  protected readonly dateTime = (value: string | null): string => formatDateTime(value);

  protected readonly emptyMessage = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhuma conexão corresponde aos filtros aplicados.'
      : 'Nenhuma conexão foi criada ainda. Escolha um provedor conectável no catálogo abaixo para começar.',
  );

  constructor() {
    const back = oauthReturn((key) => this.route.snapshot.queryParamMap.get(key));
    if (back) {
      this.finishOAuth(back);
    }

    effect(() => {
      const params = this.filters.params();
      untracked(() => this.list.reload(params));
    });
  }

  protected open(connection: Connection): void {
    void this.router.navigate(['/integracoes', connection.id]);
  }

  /** Retorno do provedor: troca `code`+`state` pela autorização e segue para o detalhe da conexão. */
  private finishOAuth(back: OAuthReturn): void {
    // O código vale uma única vez: sai da URL antes da chamada para não ser reenviado ao recarregar.
    void this.router.navigate([], {
      relativeTo: this.route,
      queryParams: { code: null, state: null, error: null, error_description: null },
      queryParamsHandling: 'merge',
      replaceUrl: true,
    });
    if (back.code === null || back.state === null) {
      this.oauthError.set(`O provedor devolveu o erro "${back.error}" em vez do código de autorização. Inicie a autorização de novo pela conexão.`);
      return;
    }
    this.oauthBusy.set(true);
    this.api.completeOAuth(back.state, back.code).subscribe({
      next: (result) => {
        this.oauthBusy.set(false);
        if (!result.connection) {
          this.oauthError.set(result.message);
          return;
        }
        this.toast.push(result.message, result.ok ? 'ok' : 'warn', 8000);
        void this.router.navigate(['/integracoes', result.connection.id]);
      },
      error: (error: unknown) => {
        this.oauthBusy.set(false);
        this.oauthError.set(problemOf(error).detail);
      },
    });
  }
}
