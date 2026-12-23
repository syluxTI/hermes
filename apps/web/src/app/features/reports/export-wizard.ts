import { ChangeDetectionStrategy, Component, DestroyRef, computed, inject, input, output, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { Subscription } from 'rxjs';

import { ApiProblem, ApiService, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxField,
  HxModal,
  HxOption,
  HxSegmented,
  HxSelect,
  HxStatus,
  HxStepper,
  ToastService,
  formatBytes,
  formatCount,
  formatDateTime,
} from '../../ui';
import { FilterFields } from '../ledger/filter-fields';
import { FilterOptions, filterOptionsResource, ingestionOptionsResource, nameLookup } from '../ledger/filter-options';
import { EXPORT_FILTER_KEYS, ExportType, FILTER_LABELS, describeFilters, exportPlan } from '../ledger/ledger.filters';
import {
  NOTES_MAX_LENGTH,
  PDF_MAX_ROWS,
  REPORT_FORMAT_LABELS,
  REPORT_STATUS_LABELS,
  REPORT_TYPE_LABELS,
  Report,
  canDownload,
  downloadFailure,
  exportFieldErrors,
  isPending,
  pollReport,
  reportStatusState,
} from './reports.logic';

export interface ExportPreset {
  readonly type: ExportType;
  /** Filtros ativos da tela, na forma de query string — os mesmos enviados à listagem. */
  readonly params: Readonly<Record<string, string>>;
}

type Step = 'type' | 'filters' | 'format' | 'track';

const TYPE_HELP: Readonly<Record<ExportType, string>> = {
  transactions: 'Transações do núcleo financeiro, com os mesmos filtros da tela de transações.',
  financial_movements: 'Lançamentos de extrato das contas financeiras.',
  payment_fees: 'Taxas registradas por transação, com valor esperado só onde há base documental.',
  staging_records: 'Linhas de uma importação na área de staging, com a situação de validação. Exige escolher a importação.',
};

/**
 * Pedido de exportação (`POST /exports`) com acompanhamento até o arquivo ficar pronto.
 *
 * Com `preset`, os filtros são os da tela que abriu o assistente e não podem ser editados aqui: o
 * arquivo cobre exatamente o recorte exibido. Sem `preset`, o assistente guia tipo → filtros → formato.
 */
@Component({
  selector: 'app-export-wizard',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, HxModal, HxStepper, HxSelect, HxSegmented, HxField, HxStatus, FilterFields],
  template: `
    <hx-modal [title]="preset() ? 'Exportar o que está filtrado' : 'Nova exportação'" (closed)="closed.emit()">
      <div class="stack">
        <hx-stepper [steps]="stepLabels()" [current]="stepIndex()" />

        @switch (step()) {
          @case ('type') {
            <hx-select label="O que exportar" [options]="typeOptions" [allowEmpty]="false" [value]="type()" (valueChange)="pickType($event)" />
            <p class="micro">{{ typeHelp() }}</p>
            <div class="cluster">
              <button type="button" class="ghost" (click)="closed.emit()">Cancelar</button>
              <button type="button" class="primary" (click)="go('filters')">Continuar</button>
            </div>
          }

          @case ('filters') {
            @if (preset()) {
              <p class="eyebrow">Filtros que serão aplicados ao arquivo</p>
            } @else {
              <p class="eyebrow">Filtros de {{ typeLabel() }}</p>
              <div class="form-grid">
                <app-filter-fields [keys]="fieldKeys()" [value]="params()" [options]="options.value()" [loading]="options.loading()"
                                   [ingestions]="ingestions.value() ?? []" [errors]="fieldErrors()" (patch)="patch($event)" />
              </div>
              @if (needsIngestion()) {
                <p class="alert warn" role="alert">Escolha a importação: este relatório é sempre de uma importação específica.</p>
              }
            }

            @if (lines().length === 0) {
              <p class="alert cold">
                Nenhum filtro ativo: o arquivo trará <strong>todos</strong> os registros de {{ typeLabel() }} do seu escopo de clientes.
              </p>
            } @else {
              <dl class="lines">
                @for (line of lines(); track line.key) {
                  <div><dt>{{ line.label }}</dt><dd>{{ line.value }}</dd></div>
                }
              </dl>
            }

            @if (unsupported().length > 0) {
              <div class="alert" role="alert">
                <p>
                  A tela está filtrando por <strong>{{ unsupportedLabels() }}</strong>, que a exportação de {{ typeLabel() }} não aceita.
                  Exportar assim geraria um arquivo com registros diferentes dos exibidos, então a exportação está bloqueada.
                </p>
                <p class="cluster">
                  <button type="button" class="ghost compact" (click)="dropUnsupported.emit(unsupported())">
                    Remover {{ unsupported().length === 1 ? 'esse filtro' : 'esses filtros' }} da tela
                  </button>
                  <span class="micro">A lista e os totais serão recarregados sem {{ unsupported().length === 1 ? 'ele' : 'eles' }}.</span>
                </p>
              </div>
            }

            <div class="cluster">
              @if (preset()) {
                <button type="button" class="ghost" (click)="closed.emit()">Cancelar</button>
              } @else {
                <button type="button" class="ghost" (click)="go('type')">Voltar</button>
              }
              <button type="button" class="primary" [disabled]="blocked()" (click)="go('format')">Continuar</button>
            </div>
          }

          @case ('format') {
            <hx-segmented label="Formato" [options]="formatOptions" [value]="format()" (valueChange)="format.set($event)" />
            @if (format() === 'pdf') {
              <p class="alert warn">
                PDF aceita até {{ pdfMaxRows }} linhas. Se o recorte tiver mais que isso, a geração falha e nada é truncado:
                reduza o recorte ou use CSV ou XLSX.
              </p>
            } @else {
              <p class="micro">CSV e XLSX não têm limite de linhas. Valores saem com seis casas decimais, sem arredondamento.</p>
            }
            <hx-field label="Observações (entram no relatório)" [multiline]="true" [rows]="3" [maxlength]="notesMax"
                      [value]="notes()" (valueChange)="notes.set($event)" [error]="fieldErrors()['notes']"
                      hint="Opcional. Fica registrado junto com filtros, fontes, metodologia e limitações." />

            <p class="micro">
              {{ typeLabel() }} ·
              {{ lines().length === 0 ? 'sem filtros (todo o escopo)' : lines().length + ' filtro(s) aplicado(s)' }}
            </p>

            @if (problem(); as p) {
              <div class="alert" role="alert">
                <p>{{ p.detail }}</p>
                @for (item of problemLines(); track item) {
                  <p class="micro">{{ item }}</p>
                }
              </div>
            }

            <div class="cluster">
              <button type="button" class="ghost" [disabled]="sending()" (click)="go('filters')">Voltar</button>
              <button type="button" class="primary" [disabled]="sending() || blocked()" (click)="submit()">
                {{ sending() ? 'Solicitando…' : 'Solicitar exportação' }}
              </button>
            </div>
          }

          @case ('track') {
            @if (report(); as r) {
              <hx-status [label]="statusLabel(r.status)" [state]="statusState(r.status)" [pulse]="pending()" />
              @if (pending()) {
                <p class="micro" aria-live="polite">
                  O arquivo está sendo gerado em segundo plano. Você pode fechar esta janela: o relatório fica no histórico de relatórios.
                </p>
              } @else if (r.status === 'ready') {
                <dl class="lines">
                  <div><dt>Arquivo</dt><dd class="mono">{{ r.file_name ?? '—' }}</dd></div>
                  <div><dt>Linhas</dt><dd class="mono">{{ count(r.row_count) }}</dd></div>
                  <div><dt>Tamanho</dt><dd class="mono">{{ bytes(r.file_size) }}</dd></div>
                  <div><dt>Disponível até</dt><dd>{{ dateTime(r.expires_at) }}</dd></div>
                </dl>
              } @else if (r.status === 'failed') {
                <p class="alert" role="alert">{{ r.failure_reason ?? 'A geração falhou e a API não informou o motivo.' }}</p>
              } @else {
                <p class="alert warn" role="alert">O relatório expirou antes do download. Solicite a exportação novamente.</p>
              }
            }
            @if (trackError(); as message) {
              <div class="alert" role="alert">
                <p>{{ message }}</p>
                @if (report() && pending()) {
                  <button type="button" class="ghost compact" (click)="track()">Voltar a acompanhar</button>
                }
              </div>
            }
            <div class="cluster">
              <a class="btn ghost" routerLink="/relatorios" (click)="closed.emit()">Ver histórico</a>
              @if (downloadable()) {
                <button type="button" class="primary" [disabled]="downloading()" (click)="download()">
                  {{ downloading() ? 'Baixando…' : 'Baixar arquivo' }}
                </button>
              } @else {
                <button type="button" class="ghost" (click)="closed.emit()">Fechar</button>
              }
            </div>
          }
        }
      </div>
    </hx-modal>
  `,
  styles: `
    .lines {
      margin: 0;
      display: grid;
      gap: var(--s-2);
    }

    .lines div {
      display: grid;
      grid-template-columns: minmax(120px, 34%) 1fr;
      gap: var(--s-3);
      padding-bottom: var(--s-2);
      border-bottom: 1px solid var(--line);
      font-size: 13px;
    }

    dt {
      color: var(--fg-label);
    }

    dd {
      margin: 0;
      color: var(--fg);
      overflow-wrap: anywhere;
    }

    .alert p + p {
      margin-top: var(--s-3);
    }
  `,
})
export class ExportWizard {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  /** Recorte vindo de uma tela de lista. Ausente: assistente completo, a partir da escolha do tipo. */
  readonly preset = input<ExportPreset | null>(null);
  /** Nomes de exibição que a tela de origem já conhece (extratos, importações). */
  readonly names = input<Readonly<Record<string, readonly HxOption[]>>>({});
  readonly closed = output<void>();
  /** A pessoa pediu para retirar da tela os filtros que a exportação não suporta. */
  readonly dropUnsupported = output<readonly string[]>();
  /** Um relatório foi solicitado (o histórico deve recarregar). */
  readonly requested = output<Report>();

  protected readonly pdfMaxRows = formatCount(PDF_MAX_ROWS);
  protected readonly notesMax = NOTES_MAX_LENGTH;
  protected readonly typeOptions: readonly HxOption[] = Object.entries(REPORT_TYPE_LABELS).map(([value, label]) => ({ value, label }));
  protected readonly formatOptions: readonly HxOption[] = Object.entries(REPORT_FORMAT_LABELS).map(([value, label]) => ({ value, label }));

  protected readonly options = filterOptionsResource(this.api);
  protected readonly ingestions = ingestionOptionsResource(this.api, () => this.auth.can('ingestion.read'));

  private readonly chosenStep = signal<Step | null>(null);
  private readonly chosenType = signal<ExportType>('transactions');
  private readonly ownParams = signal<Readonly<Record<string, string>>>({});

  protected readonly format = signal('csv');
  protected readonly notes = signal('');
  protected readonly sending = signal(false);
  protected readonly problem = signal<ApiProblem | null>(null);
  protected readonly report = signal<Report | null>(null);
  protected readonly trackError = signal<string | null>(null);
  protected readonly downloading = signal(false);
  private polling: Subscription | null = null;

  protected readonly step = computed<Step>(() => this.chosenStep() ?? (this.preset() ? 'filters' : 'type'));
  protected readonly type = computed<ExportType>(() => this.preset()?.type ?? this.chosenType());
  protected readonly params = computed(() => this.preset()?.params ?? this.ownParams());
  protected readonly plan = computed(() => exportPlan(this.type(), this.params()));
  protected readonly unsupported = computed(() => this.plan().unsupported);
  protected readonly lines = computed(() =>
    describeFilters(this.plan().filters, nameLookup(this.options.value() as FilterOptions | undefined, {
      ingestion_id: this.ingestions.value() ?? [],
      ...this.names(),
    })),
  );
  protected readonly needsIngestion = computed(() => this.type() === 'staging_records' && !this.params()['ingestion_id']);
  protected readonly blocked = computed(() => this.unsupported().length > 0 || this.needsIngestion());
  protected readonly typeLabel = computed(() => REPORT_TYPE_LABELS[this.type()]);
  protected readonly typeHelp = computed(() => TYPE_HELP[this.type()]);
  protected readonly unsupportedLabels = computed(() =>
    this.unsupported()
      .map((key) => FILTER_LABELS[key] ?? key)
      .join(', '),
  );
  /** `date_to` é desenhado junto de `date_from`. */
  protected readonly fieldKeys = computed(() => EXPORT_FILTER_KEYS[this.type()].filter((key) => key !== 'date_to'));
  protected readonly fieldErrors = computed(() => exportFieldErrors(this.problem()?.fields ?? {}));
  protected readonly problemLines = computed(() =>
    Object.entries(this.fieldErrors()).map(([key, message]) => `${FILTER_LABELS[key] ?? key}: ${message}`),
  );

  protected readonly stepLabels = computed(() =>
    this.preset() ? ['Filtros da tela', 'Formato', 'Geração'] : ['Tipo', 'Filtros', 'Formato', 'Geração'],
  );
  protected readonly stepIndex = computed(() => {
    const order: readonly Step[] = this.preset() ? ['filters', 'format', 'track'] : ['type', 'filters', 'format', 'track'];
    return order.indexOf(this.step());
  });

  protected readonly pending = computed(() => isPending(this.report()?.status ?? ''));
  protected readonly downloadable = computed(() => {
    const report = this.report();
    return report !== null && canDownload(report);
  });

  constructor() {
    inject(DestroyRef).onDestroy(() => this.polling?.unsubscribe());
  }

  protected go(step: Step): void {
    this.chosenStep.set(step);
  }

  protected pickType(value: string): void {
    if (value in REPORT_TYPE_LABELS && value !== this.chosenType()) {
      this.chosenType.set(value as ExportType);
      // Filtros de um tipo não valem para outro: recomeça do zero em vez de arrastar chave não suportada.
      this.ownParams.set({});
      this.problem.set(null);
    }
  }

  protected patch(change: Record<string, string>): void {
    const next: Record<string, string> = { ...this.ownParams() };
    for (const [key, value] of Object.entries(change)) {
      if (value.trim() === '') {
        delete next[key];
      } else {
        next[key] = value;
      }
    }
    if (!next['date_from'] && !next['date_to']) {
      delete next['date_field'];
    }
    this.ownParams.set(next);
  }

  protected submit(): void {
    if (this.sending() || this.blocked()) {
      return;
    }
    this.sending.set(true);
    this.problem.set(null);
    this.api
      .post<Report>('/exports', {
        type: this.type(),
        format: this.format(),
        filters: this.plan().filters,
        notes: this.notes().trim(),
      })
      .subscribe({
        next: (report) => {
          this.sending.set(false);
          this.report.set(report);
          this.requested.emit(report);
          this.go('track');
          this.track();
        },
        error: (error: unknown) => {
          this.sending.set(false);
          this.problem.set(problemOf(error));
        },
      });
  }

  protected track(): void {
    const id = this.report()?.id;
    if (!id) {
      return;
    }
    this.polling?.unsubscribe();
    this.trackError.set(null);
    this.polling = pollReport(() => this.api.get<Report>(`/exports/${id}`, undefined, { silent: true })).subscribe({
      next: (report) => this.report.set(report),
      error: (error: unknown) =>
        this.trackError.set(`Não foi possível consultar a situação do relatório: ${problemOf(error).detail}`),
    });
  }

  protected download(): void {
    const report = this.report();
    if (!report || this.downloading()) {
      return;
    }
    this.downloading.set(true);
    this.trackError.set(null);
    const fallback = report.file_name ?? `hermes-relatorio-${report.id.slice(0, 8)}.${report.format}`;
    this.api.downloadAndSave(`/exports/${report.id}/download`, undefined, fallback, { silent: true }).subscribe({
      next: () => {
        this.downloading.set(false);
        this.toast.push('Arquivo baixado.', 'ok');
      },
      error: (error: unknown) => {
        this.downloading.set(false);
        this.trackError.set(downloadFailure(problemOf(error)));
      },
    });
  }

  protected statusLabel(status: string): string {
    return REPORT_STATUS_LABELS[status] ?? status;
  }

  protected readonly statusState = reportStatusState;
  protected readonly count = formatCount;
  protected readonly bytes = formatBytes;
  protected readonly dateTime = formatDateTime;
}
