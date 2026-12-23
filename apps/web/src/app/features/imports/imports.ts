import { Component, DestroyRef, computed, effect, inject, signal, untracked } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { Router, RouterLink } from '@angular/router';
import { forkJoin, of } from 'rxjs';
import { catchError } from 'rxjs/operators';

import { apiResource, cursorList } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxCard,
  HxCell,
  HxColumn,
  HxDataTable,
  HxFilterBar,
  HxLoadMore,
  HxOption,
  HxPageHeader,
  HxPermission,
  HxSearch,
  HxSelect,
  HxStatus,
  formatBytes,
  formatCount,
  formatDateTime,
  formatRatio,
  formatRelative,
  routeFilters,
} from '../../ui';
import { ImportUpload } from './import-upload';
import { ImportsApi } from './imports.api';
import {
  INGESTION_STATUSES,
  PollingHandle,
  formatLabel,
  isTransient,
  shouldPoll,
  startPolling,
  statusAccent,
  statusLabel,
  INGESTION_TARGETS,
  targetLabel,
} from './imports.logic';
import { Ingestion, IngestionListParams } from './imports.models';

/** Estados em que as linhas já foram validadas e os contadores têm significado. */
const COUNTED: readonly string[] = ['staged', 'imported', 'rejected'];

@Component({
  selector: 'app-imports',
  imports: [
    HxPageHeader, HxCard, HxFilterBar, HxSearch, HxSelect, HxDataTable, HxCell, HxLoadMore, HxStatus, HxBadge,
    HxPermission, ImportUpload, RouterLink,
  ],
  template: `
    <hx-page-header
      eyebrow="Dados"
      title="Importação"
      lead="Todo arquivo enviado é guardado como veio, lido, conferido linha a linha e só então promovido para a base."
    >
      @if (returnTo(); as destino) {
        <a class="btn ghost compact" [routerLink]="[destino]">Voltar para {{ returnLabel() }}</a>
      }
      <ng-container *hxPermission="'ingestion.import'">
        @if (!uploadOpen()) {
          <button type="button" class="primary" (click)="uploadOpen.set(true)">Importar arquivos</button>
        }
      </ng-container>
    </hx-page-header>

    @if (uploadOpen() && canImport()) {
      <app-import-upload
        [presetCompanyId]="filters.value().company_id"
        [presetAccountId]="filters.value().financial_account_id"
        [presetTarget]="filters.value().target"
        [clientId]="filters.value().client_id"
        (closed)="closeUpload()"
        (uploaded)="list.reload()"
      />
    }

    <hx-card>
      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <hx-search
          [value]="filters.value().q"
          (valueChange)="filters.set({ q: $event })"
          placeholder="Buscar pelo nome do arquivo"
          label="Buscar arquivo"
        />
        @if (!clients.error()) {
          <hx-select
            label="Cliente"
            [options]="clientOptions()"
            placeholder="Todos"
            [loading]="clients.loading()"
            [value]="filters.value().client_id"
            (valueChange)="filters.set({ client_id: $event, company_id: '' })"
          />
        }
        @if (!companies.error()) {
          <hx-select
            label="Empresa"
            [options]="companyOptions()"
            placeholder="Todas"
            [loading]="companies.loading()"
            [value]="filters.value().company_id"
            (valueChange)="filters.set({ company_id: $event })"
          />
        }
        <hx-select
          label="Situação"
          [options]="statusOptions"
          placeholder="Todas"
          [value]="filters.value().status"
          (valueChange)="filters.set({ status: $event })"
        />
        <hx-select
          label="Destino"
          [options]="targetOptions"
          placeholder="Todos"
          [value]="filters.value().target"
          (valueChange)="filters.set({ target: $event })"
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
        emptyLabel="Nenhuma importação"
        [emptyMessage]="emptyMessage()"
      >
        <ng-template hxCell="file_name" [hxCellOf]="list.items()" let-row>
          <span class="file">{{ row.file_name }}</span>
          <span class="micro">{{ size(row) }}</span>
        </ng-template>
        <ng-template hxCell="status" [hxCellOf]="list.items()" let-row>
          <hx-status [label]="status(row)" [state]="accent(row)" [pulse]="transient(row)" />
        </ng-template>
        <ng-template hxCell="rows" [hxCellOf]="list.items()" let-row>
          @if (counted(row)) {
            <span class="mono counts" [attr.title]="countsTitle(row)">{{ counts(row) }}</span>
          } @else {
            <span class="micro" title="As linhas ainda não foram validadas">—</span>
          }
        </ng-template>
        <ng-template hxCell="ocr" [hxCellOf]="list.items()" let-row>
          @if (row.ocr_applied) {
            <hx-badge [label]="'OCR ' + ratio(row.ocr_confidence)" state="warn" />
          } @else {
            <span class="micro">não</span>
          }
        </ng-template>
      </hx-data-table>

      @if (list.items().length > 0) {
        <p class="micro legend">
          Linhas: válidas · com aviso · inválidas · duplicadas · promovidas. Travessão indica que a validação ainda não rodou.
          @if (polling()) {
            <span> Atualizando automaticamente enquanto houver arquivo em processamento.</span>
          }
        </p>
      }

      <hx-load-more
        [count]="list.items().length"
        [hasMore]="list.hasMore()"
        [loading]="list.loadingMore()"
        [error]="list.moreError()?.detail ?? null"
        noun="importação(ões)"
        (more)="list.loadMore()"
      />
    </hx-card>
  `,
  styles: `
    .file {
      display: block;
      color: var(--fg);
      word-break: break-word;
      min-width: 120px;
    }

    .counts {
      font-size: 12px;
      white-space: nowrap;
    }

    .legend {
      margin-top: var(--s-3);
    }
  `,
})
export class Imports {
  private readonly api = inject(ImportsApi);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly destroyRef = inject(DestroyRef);

  // `financial_account_id` não filtra a lista (a API não tem esse filtro): só pré-preenche o envio.
  protected readonly filters = routeFilters(
    { q: '', client_id: '', company_id: '', status: '', target: '', financial_account_id: '', abrir: '', voltar: '' },
    { ignoreInCount: ['financial_account_id', 'abrir', 'voltar'] },
  );

  protected readonly canImport = computed(() => this.auth.can('ingestion.import'));
  protected readonly uploadOpen = signal(false);

  protected readonly list = cursorList<Ingestion, IngestionListParams>((params, cursor) => this.api.list(params, cursor));

  protected readonly clients = apiResource({ params: () => true, load: () => this.api.clients() });
  protected readonly companies = apiResource({
    params: () => ({ client_id: this.filters.value().client_id }),
    load: (params) => this.api.companies(params.client_id ? { client_id: params.client_id } : {}),
  });
  private readonly accounts = apiResource({ params: () => true, load: () => this.api.accounts() });

  protected readonly clientOptions = computed<readonly HxOption[]>(() =>
    (this.clients.value()?.data ?? []).map((client) => ({
      value: client.id,
      label: client.trade_name?.trim() || client.legal_name,
    })),
  );
  protected readonly companyOptions = computed<readonly HxOption[]>(() =>
    (this.companies.value()?.data ?? []).map((company) => ({
      value: company.id,
      label: company.trade_name?.trim() || company.legal_name,
    })),
  );

  private readonly companyNames = computed(
    () => new Map((this.companies.value()?.data ?? []).map((c) => [c.id, c.trade_name?.trim() || c.legal_name])),
  );
  private readonly accountNames = computed(
    () => new Map((this.accounts.value()?.data ?? []).map((a) => [a.id, a.display_name])),
  );

  protected readonly statusOptions: readonly HxOption[] = INGESTION_STATUSES.map((status) => ({
    value: status,
    label: statusLabel(status),
  }));
  protected readonly targetOptions: readonly HxOption[] = INGESTION_TARGETS.map((target) => ({
    value: target,
    label: targetLabel(target),
  }));

  protected readonly columns: readonly HxColumn<Ingestion>[] = [
    { key: 'file_name', label: 'Arquivo', value: (i) => i.file_name },
    { key: 'detected_format', label: 'Formato', mono: true, value: (i) => formatLabel(i.detected_format) },
    { key: 'target', label: 'Destino', value: (i) => targetLabel(i.target) },
    { key: 'owner', label: 'Empresa / conta', value: (i) => this.owner(i) },
    { key: 'status', label: 'Situação', value: (i) => statusLabel(i.status) },
    { key: 'rows', label: 'Linhas', value: (i) => (this.counted(i) ? this.countsTitle(i) : 'ainda não validadas') },
    { key: 'ocr', label: 'OCR', value: (i) => (i.ocr_applied ? `OCR ${formatRatio(i.ocr_confidence)}` : 'não') },
    { key: 'uploaded_by', label: 'Enviado por', value: (i) => i.uploaded_by?.full_name ?? '—' },
    { key: 'created_at', label: 'Quando', align: 'right', value: (i) => `${formatRelative(i.created_at)} · ${formatDateTime(i.created_at)}` },
  ];

  protected readonly rowKey = (ingestion: Ingestion): string => ingestion.id;

  protected readonly polling = computed(() => shouldPoll(this.list.items().map((item) => item.status)));

  protected readonly emptyMessage = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhuma importação corresponde aos filtros aplicados.'
      : this.canImport()
        ? 'Nenhum arquivo foi enviado ainda. Use "Importar arquivos" para enviar o primeiro extrato ou relatório.'
        : 'Nenhum arquivo foi enviado ainda.',
  );

  private poller: PollingHandle | null = null;
  private refreshing = false;

  constructor() {
    if (this.filters.value().financial_account_id !== '' || this.filters.value().abrir === '1') {
      this.uploadOpen.set(true);
    }

    effect(() => {
      const params = this.listParams();
      untracked(() => this.list.reload(params));
    });

    // Sonda só enquanto houver ingestão em andamento; a própria sondagem se encerra quando acaba.
    effect(() => {
      if (this.polling() && !(this.poller?.running() ?? false)) {
        this.poller = startPolling({ active: () => this.polling(), tick: () => this.refresh() });
      }
    });
    this.destroyRef.onDestroy(() => this.poller?.stop());
  }

  protected readonly returnTo = computed(() => RETURN_PATHS[this.filters.value().voltar] ?? '');

  protected readonly returnLabel = computed(() => RETURN_LABELS[this.filters.value().voltar] ?? 'a tela anterior');

  protected closeUpload(): void {
    this.uploadOpen.set(false);
    const destino = this.returnTo();
    if (destino !== '') {
      void this.router.navigate([destino]);
    }
  }

  protected open(ingestion: Ingestion): void {
    void this.router.navigate(['/importacao', ingestion.id]);
  }

  protected status(ingestion: Ingestion): string {
    return statusLabel(ingestion.status);
  }

  protected accent(ingestion: Ingestion): ReturnType<typeof statusAccent> {
    return statusAccent(ingestion.status);
  }

  protected transient(ingestion: Ingestion): boolean {
    return isTransient(ingestion.status);
  }

  protected size(ingestion: Ingestion): string {
    return formatBytes(ingestion.file_size);
  }

  protected ratio(value: string | null): string {
    return formatRatio(value);
  }

  protected counted(ingestion: Ingestion): boolean {
    return COUNTED.includes(ingestion.status);
  }

  protected counts(i: Ingestion): string {
    return [i.valid_count, i.warning_count, i.error_count, i.duplicate_count, i.promoted_count].map((n) => formatCount(n)).join(' · ');
  }

  protected countsTitle(i: Ingestion): string {
    return `${formatCount(i.valid_count)} válidas, ${formatCount(i.warning_count)} com aviso, ${formatCount(i.error_count)} inválidas, ${formatCount(i.duplicate_count)} duplicadas, ${formatCount(i.promoted_count)} promovidas (de ${formatCount(i.row_count)} linhas)`;
  }

  private owner(ingestion: Ingestion): string {
    // A ingestão só traz os identificadores; o nome vem do cadastro já carregado, quando está nele.
    const company = this.companyNames().get(ingestion.company_id) ?? `empresa ${ingestion.company_id.slice(0, 8)}`;
    if (!ingestion.financial_account_id) {
      return company;
    }
    const account = this.accountNames().get(ingestion.financial_account_id) ?? `conta ${ingestion.financial_account_id.slice(0, 8)}`;
    return `${company} · ${account}`;
  }

  private listParams(): IngestionListParams {
    const { financial_account_id: _account, abrir: _abrir, voltar: _voltar, ...params } = this.filters.params();
    return params;
  }

  /** Atualização silenciosa: troca só as linhas que mudaram, sem recarregar nem perder a paginação. */
  private refresh(): void {
    if (this.refreshing || this.list.loading() || this.list.loadingMore()) {
      return;
    }
    const params = this.listParams();
    this.refreshing = true;
    this.api
      .list(params, null, { silent: true })
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe({
        next: (page) => {
          const fresh = new Map((page.data ?? []).map((item) => [item.id, item]));
          const missing: string[] = [];
          for (const current of this.list.items()) {
            const next = fresh.get(current.id);
            if (next) {
              if (next.updated_at !== current.updated_at || next.status !== current.status) {
                this.list.replace(next);
              }
            } else if (isTransient(current.status)) {
              missing.push(current.id);
            }
          }
          this.refreshRest(missing.slice(0, 10));
        },
        error: () => {
          this.refreshing = false;
        },
      });
  }

  /** Ingestões em andamento que ficaram fora da primeira página são consultadas uma a uma. */
  private refreshRest(ids: readonly string[]): void {
    if (ids.length === 0) {
      this.refreshing = false;
      return;
    }
    forkJoin(ids.map((id) => this.api.get(id, { silent: true }).pipe(catchError(() => of(null)))))
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe({
        next: (items) => {
          for (const item of items) {
            if (item) {
              this.list.replace(item);
            }
          }
          this.refreshing = false;
        },
        error: () => {
          this.refreshing = false;
        },
      });
  }
}

const RETURN_PATHS: Readonly<Record<string, string>> = {
  clientes: '/clientes',
  empresas: '/empresas',
  contas: '/contas',
};

const RETURN_LABELS: Readonly<Record<string, string>> = {
  clientes: 'Clientes',
  empresas: 'Empresas',
  contas: 'Contas financeiras',
};
