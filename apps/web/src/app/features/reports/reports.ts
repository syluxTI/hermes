import { ChangeDetectionStrategy, Component, computed, effect, inject, signal } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { interval } from 'rxjs';

import { ApiService, Collection, cursorList, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBadge,
  HxCard,
  HxCell,
  HxColumn,
  HxConfirm,
  HxCopy,
  HxDataTable,
  HxDrawer,
  HxFilterBar,
  HxKeyValue,
  HxKeyValueItem,
  HxKeyValueRow,
  HxLoadMore,
  HxMenu,
  HxMenuItem,
  HxOption,
  HxPageHeader,
  HxPermission,
  HxRowActions,
  HxSelect,
  HxToggle,
  ToastService,
  formatBytes,
  formatCount,
  formatDateTime,
  formatRelative,
  routeFilters,
} from '../../ui';
import { clientOptions, filterOptionsResource, nameLookup } from '../ledger/filter-options';
import { FilterLine, describeFilters } from '../ledger/ledger.filters';
import { ExportWizard } from './export-wizard';
import {
  POLL_INTERVAL_MS,
  REPORT_FORMAT_LABELS,
  REPORT_STATUS_LABELS,
  REPORT_TYPE_LABELS,
  Report,
  canDelete,
  canDownload,
  deleteFailure,
  downloadFailure,
  isExpired,
  isPending,
  reportPeriod,
  reportStatusState,
} from './reports.logic';

const DEFAULTS = { status: '', report_type: '', format: '', client_id: '', mine: '' };

function optionsOf(labels: Readonly<Record<string, string>>): readonly HxOption[] {
  return Object.entries(labels).map(([value, label]) => ({ value, label }));
}

@Component({
  selector: 'app-reports',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    HxPageHeader, HxCard, HxFilterBar, HxSelect, HxToggle, HxDataTable, HxCell, HxRowActions, HxMenu, HxBadge,
    HxLoadMore, HxPermission, HxDrawer, HxKeyValue, HxKeyValueRow, HxCopy, HxConfirm, ExportWizard,
  ],
  template: `
    <hx-page-header eyebrow="Fundamentação" title="Relatórios"
                    lead="Histórico das exportações. Cada relatório guarda filtros, fontes, metodologia, limitações e quem pediu.">
      <button *hxPermission="'reports.export'" type="button" class="primary compact" (click)="creating.set(true)">Nova exportação</button>
    </hx-page-header>

    <hx-card>
      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <hx-select label="Situação" placeholder="Todas" [options]="statusOptions"
                   [value]="filters.value().status" (valueChange)="filters.set({ status: $event })" />
        <hx-select label="Tipo" placeholder="Todos" [options]="typeOptions"
                   [value]="filters.value().report_type" (valueChange)="filters.set({ report_type: $event })" />
        <hx-select label="Formato" placeholder="Todos" [options]="formatOptions"
                   [value]="filters.value().format" (valueChange)="filters.set({ format: $event })" />
        <hx-select label="Cliente" placeholder="Todos" [options]="clients()" [loading]="options.loading()"
                   [value]="filters.value().client_id" (valueChange)="filters.set({ client_id: $event })" />
        <hx-toggle label="Só os meus" [checked]="filters.value().mine === 'true'"
                   (checkedChange)="filters.set({ mine: $event ? 'true' : '' })" />
      </hx-filter-bar>

      <hx-data-table
        [columns]="columns" [rows]="list.items()" [rowKey]="rowKey" [serverSide]="true"
        [loading]="list.loading()" [error]="list.error()?.detail ?? null"
        [clickable]="true" (rowClick)="select($event)"
        emptyLabel="Nenhum relatório" [emptyMessage]="emptyMessage()"
      >
        <ng-template hxCell="filters" [hxCellOf]="list.items()" let-row>
          @for (line of lines(row); track line.key) {
            <span class="line"><span class="micro">{{ line.label }}:</span> {{ line.value }}</span>
          } @empty {
            <span class="micro">sem filtros (todo o escopo)</span>
          }
        </ng-template>
        <ng-template hxCell="status" [hxCellOf]="list.items()" let-row>
          <hx-badge [label]="statusLabel(row)" [state]="statusState(row)" />
          @if (row.status === 'failed' && row.failure_reason) {
            <span class="micro line">{{ row.failure_reason }}</span>
          }
        </ng-template>
        <ng-template hxRowActions [hxRowActionsOf]="list.items()" let-row>
          <hx-menu [items]="actions().get(row.id) ?? []" (picked)="onAction($event, row)" />
        </ng-template>
      </hx-data-table>

      <hx-load-more [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
                    [error]="list.moreError()?.detail ?? null" noun="relatório(s)" (more)="list.loadMore()" />
    </hx-card>

    @if (current(); as r) {
      <hx-drawer title="Relatório" (closed)="select(null)">
        <div class="stack">
          <hx-key-value [items]="facts()" [columns]="2">
            <hx-kv label="Situação"><hx-badge [label]="statusLabel(r)" [state]="statusState(r)" /></hx-kv>
            @if (r.checksum_sha256) {
              <hx-kv label="SHA-256 do arquivo"><hx-copy [value]="r.checksum_sha256" [truncate]="24" label="Copiar checksum" /></hx-kv>
            }
          </hx-key-value>

          @if (r.status === 'failed') {
            <p class="alert" role="alert">{{ r.failure_reason ?? 'A geração falhou e a API não informou o motivo.' }}</p>
          }

          <div>
            <p class="eyebrow">Filtros aplicados</p>
            @for (line of lines(r); track line.key) {
              <p class="row"><span class="micro">{{ line.label }}</span> {{ line.value }}</p>
            } @empty {
              <p class="micro">Nenhum filtro: todos os registros do tipo no escopo de quem solicitou.</p>
            }
          </div>

          <div>
            <p class="eyebrow">Fontes</p>
            @for (source of r.sources; track source.table) {
              <p class="row">
                <span class="mono">{{ source.table }}</span> {{ source.description }}
                <span class="micro block">{{ sourceCounts(source) }}</span>
              </p>
            } @empty {
              <p class="micro">A API não listou fontes para este relatório.</p>
            }
          </div>

          <div>
            <p class="eyebrow">Metodologia</p>
            <p class="text">{{ r.methodology || 'Não informada.' }}</p>
          </div>
          <div>
            <p class="eyebrow">Limitações</p>
            <p class="text">{{ r.limitations || 'Não informadas.' }}</p>
          </div>
          <div>
            <p class="eyebrow">Observações de quem solicitou</p>
            <p class="text">{{ r.notes ?? 'Nenhuma observação registrada.' }}</p>
          </div>

          @if (downloadError(); as message) {
            <p class="alert" role="alert">{{ message }}</p>
          }
          <div class="cluster">
            @if (downloadable(r) && canExport) {
              <button type="button" class="primary compact" [disabled]="downloading() === r.id" (click)="download(r)">
                {{ downloading() === r.id ? 'Baixando…' : 'Baixar arquivo' }}
              </button>
            } @else if (r.status === 'ready' || r.status === 'expired') {
              <span class="micro">{{ unavailableReason(r) }}</span>
            }
          </div>
        </div>
      </hx-drawer>
    }

    @if (deleting(); as r) {
      <hx-confirm title="Excluir relatório" confirmLabel="Excluir" [irreversible]="true"
                  [message]="'Excluir o relatório de ' + typeLabel(r.report_type) + ' solicitado em ' + dateTime(r.requested_at) + '? O arquivo gerado também é removido.'"
                  (confirmed)="confirmDelete()" (cancelled)="deleting.set(null)" />
    }

    @if (creating()) {
      <app-export-wizard (closed)="creating.set(false)" (requested)="list.reload()" />
    }
  `,
  styles: `
    .line,
    .block {
      display: block;
    }

    .line {
      max-width: 280px;
      white-space: normal;
    }

    .row {
      padding: 6px 0;
      border-bottom: 1px solid var(--line);
      font-size: 13px;
    }

    .row .micro {
      margin-right: var(--s-2);
    }

    .text {
      font-size: 13px;
      line-height: 1.6;
      color: var(--fg-body);
      white-space: pre-line;
    }

    .eyebrow {
      margin-bottom: var(--s-2);
    }
  `,
})
export class Reports {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  protected readonly canExport = this.auth.can('reports.export');
  protected readonly statusOptions = optionsOf(REPORT_STATUS_LABELS);
  protected readonly typeOptions = optionsOf(REPORT_TYPE_LABELS);
  protected readonly formatOptions = optionsOf(REPORT_FORMAT_LABELS);

  protected readonly filters = routeFilters(DEFAULTS);
  protected readonly options = filterOptionsResource(this.api);
  protected readonly clients = computed(() => clientOptions(this.options.value(), this.filters.value().client_id));
  private readonly lookup = computed(() => nameLookup(this.options.value()));

  protected readonly list = cursorList<Report, Record<string, string>>((params, cursor) =>
    this.api.get<Collection<Report>>('/reports', { ...params, cursor, limit: 50 }),
  );

  protected readonly selectedId = signal<string | null>(null);
  /** O relatório aberto acompanha a linha da lista, que é atualizada enquanto a geração corre. */
  protected readonly current = computed(() => this.list.items().find((r) => r.id === this.selectedId()) ?? null);

  protected readonly creating = signal(false);
  protected readonly deleting = signal<Report | null>(null);
  protected readonly downloading = signal<string | null>(null);
  protected readonly downloadError = signal<string | null>(null);

  protected readonly emptyMessage = computed(() =>
    this.filters.activeCount() > 0
      ? 'Nenhum relatório corresponde aos filtros aplicados.'
      : 'Nenhuma exportação foi solicitada ainda. Use "Nova exportação" ou o botão Exportar das telas de transações e movimentações.',
  );

  protected readonly columns: readonly HxColumn<Report>[] = [
    { key: 'report_type', label: 'Tipo', value: (r) => this.typeLabel(r.report_type) },
    { key: 'format', label: 'Formato', mono: true, value: (r) => REPORT_FORMAT_LABELS[r.format] ?? r.format },
    { key: 'filters', label: 'Filtros aplicados', value: (r) => this.lines(r).map((l) => `${l.label}: ${l.value}`).join('; ') || 'sem filtros' },
    { key: 'period', label: 'Período', mono: true, value: (r) => reportPeriod(r) },
    { key: 'row_count', label: 'Linhas', align: 'right', value: (r) => formatCount(r.row_count) },
    { key: 'file_size', label: 'Tamanho', align: 'right', value: (r) => formatBytes(r.file_size) },
    { key: 'requested_by', label: 'Solicitante', value: (r) => r.requested_by?.full_name ?? '—' },
    { key: 'requested_at', label: 'Quando', mono: true, value: (r) => formatDateTime(r.requested_at) },
    { key: 'expires_at', label: 'Validade', mono: true, value: (r) => (r.expires_at ? formatDateTime(r.expires_at) : '—') },
    { key: 'status', label: 'Situação', value: (r) => this.statusLabel(r) },
  ];

  protected readonly actions = computed(() => {
    const principal = this.auth.principal();
    const map = new Map<string, readonly HxMenuItem[]>();
    for (const report of this.list.items()) {
      map.set(report.id, [
        { key: 'details', label: 'Ver detalhes' },
        { key: 'download', label: 'Baixar', permission: 'reports.export', disabled: !canDownload(report) },
        { key: 'delete', label: 'Excluir', danger: true, permission: 'reports.export', disabled: !canDelete(report, principal) },
      ]);
    }
    return map;
  });

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const r = this.current();
    return r
      ? [
          { label: 'Identificador', value: r.id, mono: true, copy: true },
          { label: 'Tipo', value: this.typeLabel(r.report_type) },
          { label: 'Formato', value: REPORT_FORMAT_LABELS[r.format] ?? r.format },
          { label: 'Período', value: reportPeriod(r) },
          { label: 'Cliente', value: r.client_id ? (this.lookup()('client_id', r.client_id) ?? r.client_id) : null, hint: r.client_id ? undefined : 'Sem recorte de cliente' },
          { label: 'Empresa', value: r.company_id ? (this.lookup()('company_id', r.company_id) ?? r.company_id) : null },
          { label: 'Solicitante', value: r.requested_by?.full_name },
          { label: 'Solicitado em', value: formatDateTime(r.requested_at) },
          { label: 'Gerado em', value: r.generated_at ? formatDateTime(r.generated_at) : null },
          { label: 'Válido até', value: r.expires_at ? formatDateTime(r.expires_at) : null },
          { label: 'Linhas', value: r.row_count === null ? null : formatCount(r.row_count), mono: true },
          { label: 'Tamanho', value: r.file_size === null ? null : formatBytes(r.file_size), mono: true },
          { label: 'Arquivo', value: r.file_name, mono: true },
        ]
      : [];
  });

  protected readonly rowKey = (r: Report): string => r.id;
  protected readonly dateTime = formatDateTime;
  protected readonly downloadable = canDownload;

  constructor() {
    effect(() => this.list.reload(this.filters.params()));
    // Enquanto houver relatório na fila ou em geração, a linha é relida até mudar de situação.
    interval(POLL_INTERVAL_MS)
      .pipe(takeUntilDestroyed())
      .subscribe(() => {
        for (const report of this.list.items().filter((r) => isPending(r.status))) {
          this.refresh(report.id);
        }
      });
  }

  protected typeLabel(type: string): string {
    return (REPORT_TYPE_LABELS as Readonly<Record<string, string>>)[type] ?? type;
  }

  protected statusLabel(report: Report): string {
    const status = report.status === 'ready' && isExpired(report) ? 'expired' : report.status;
    return REPORT_STATUS_LABELS[status] ?? status;
  }

  protected statusState(report: Report): ReturnType<typeof reportStatusState> {
    return reportStatusState(report.status === 'ready' && isExpired(report) ? 'expired' : report.status);
  }

  protected lines(report: Report): FilterLine[] {
    return describeFilters(report.filters, this.lookup());
  }

  protected sourceCounts(source: Report['sources'][number]): string {
    if (source.records === null) {
      return 'Contagens apuradas na geração do arquivo.';
    }
    const parts = [`${formatCount(source.records)} registro(s)`];
    const add = (count: number | null, label: string): void => {
      if (count !== null && count > 0) {
        parts.push(`${formatCount(count)} ${label}`);
      }
    };
    add(source.file_records, 'de arquivo');
    add(source.manual_records, 'manuais');
    add(source.integration_records, 'de integração');
    add(source.ingestion_count, 'importação(ões)');
    return parts.join(' · ');
  }

  protected unavailableReason(report: Report): string {
    if (isExpired(report)) {
      return `Expirado ${report.expires_at ? formatRelative(report.expires_at) : ''}: o arquivo foi removido. Solicite a exportação novamente.`;
    }
    if (!this.canExport) {
      return 'Baixar exige a permissão de exportar dados (reports.export).';
    }
    return 'O arquivo deste relatório não está mais disponível. Solicite a exportação novamente.';
  }

  protected select(report: Report | null): void {
    this.downloadError.set(null);
    this.selectedId.set(report?.id ?? null);
  }

  protected onAction(action: string, report: Report): void {
    if (action === 'details') {
      this.select(report);
    } else if (action === 'download') {
      this.download(report);
    } else if (action === 'delete') {
      this.deleting.set(report);
    }
  }

  protected download(report: Report): void {
    if (this.downloading() !== null) {
      return;
    }
    this.downloading.set(report.id);
    this.downloadError.set(null);
    const fallback = report.file_name ?? `hermes-relatorio-${report.id.slice(0, 8)}.${report.format}`;
    this.api.downloadAndSave(`/reports/${report.id}/download`, undefined, fallback, { silent: true }).subscribe({
      next: () => {
        this.downloading.set(null);
        this.toast.push('Arquivo baixado.', 'ok');
      },
      error: (error: unknown) => {
        this.downloading.set(null);
        const message = downloadFailure(problemOf(error));
        this.downloadError.set(message);
        this.toast.push(message, 'hot', 9000);
        // 410: a linha passa a mostrar a situação real (expirado).
        this.refresh(report.id);
      },
    });
  }

  protected confirmDelete(): void {
    const report = this.deleting();
    if (!report) {
      return;
    }
    this.deleting.set(null);
    this.api.delete(`/reports/${report.id}`, { silent: true }).subscribe({
      next: () => {
        if (this.selectedId() === report.id) {
          this.selectedId.set(null);
        }
        this.list.remove(report.id);
        this.toast.push('Relatório excluído.', 'ok');
      },
      error: (error: unknown) => this.toast.push(deleteFailure(problemOf(error)), 'hot', 9000),
    });
  }

  private refresh(id: string): void {
    this.api.get<Report>(`/reports/${id}`, undefined, { silent: true }).subscribe({
      next: (fresh) => this.list.replace(fresh),
      error: () => undefined,
    });
  }
}
