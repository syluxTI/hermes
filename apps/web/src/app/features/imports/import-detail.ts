import { Component, DestroyRef, computed, effect, inject, input, signal, untracked } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { Subscription } from 'rxjs';

import { ApiProblem, apiResource, problemOf } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxBreadcrumb,
  HxCard,
  HxCheckbox,
  HxConfirm,
  HxCopy,
  HxCrumb,
  HxEmpty,
  HxError,
  HxKeyValue,
  HxKeyValueItem,
  HxKeyValueRow,
  HxMoney,
  HxPageHeader,
  HxSkeleton,
  HxStatus,
  HxStepper,
  ToastService,
  formatBytes,
  formatCount,
  formatDate,
  formatDateTime,
  formatRatio,
} from '../../ui';
import { ImportMapping } from './import-mapping';
import { ImportStaging } from './import-staging';
import { ImportsApi } from './imports.api';
import {
  CommitAttempt,
  CommitAttempts,
  PollingHandle,
  ResultLink,
  commitBlocker,
  commitBody,
  commitMessage,
  commitPlan,
  exportSettled,
  flowOf,
  formatLabel,
  isTransient,
  resultLinks,
  startPolling,
  statusAccent,
  statusLabel,
  summaryFromIngestion,
  targetLabel,
} from './imports.logic';
import {
  CommitResult,
  ExportFormat,
  ExportReport,
  Ingestion,
  PreviewStatement,
  StagingSummary,
} from './imports.models';

type PendingAction = 'commit' | 'reprocess' | 'discard';

interface ExportState {
  readonly format: ExportFormat;
  readonly report: ExportReport | null;
  readonly error: string | null;
  readonly downloaded: boolean;
}

/** Estados em que a pré-visualização (tabelas, extratos, mapeamento) existe e interessa. */
const WITH_PREVIEW: readonly string[] = ['awaiting_mapping', 'staged', 'rejected', 'imported'];

@Component({
  selector: 'app-import-detail',
  imports: [
    RouterLink, HxBreadcrumb, HxPageHeader, HxCard, HxStepper, HxStatus, HxKeyValue, HxKeyValueRow, HxCopy, HxMoney,
    HxSkeleton, HxError, HxEmpty, HxConfirm, HxCheckbox, ImportMapping, ImportStaging,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (resource.value(); as ing) {
      <hx-page-header eyebrow="Importação" [title]="ing.file_name" />

      <div class="stack">
        <div class="cluster">
          <hx-status [label]="status()" [state]="accent()" [pulse]="flow().polling" />
          @if (flow().stage !== 'discarded') {
            <hx-stepper [steps]="flow().steps" [current]="flow().step" />
          }
        </div>

        @if (flow().actions.exportStaging || flow().actions.reprocess || flow().actions.discard) {
          <div class="cluster" role="group" aria-label="Ações da importação">
            @if (flow().actions.exportStaging) {
              <button type="button" class="ghost compact" [disabled]="exportBusy()" (click)="export('csv')">Exportar linhas (CSV)</button>
              <button type="button" class="ghost compact" [disabled]="exportBusy()" (click)="export('xlsx')">Exportar linhas (XLSX)</button>
            }
            @if (flow().actions.reprocess) {
              <button type="button" class="ghost compact" [disabled]="acting()" (click)="pending.set('reprocess')">Reprocessar</button>
            }
            @if (flow().actions.discard) {
              <button type="button" class="ghost compact" [disabled]="acting()" (click)="pending.set('discard')">Descartar</button>
            }
          </div>
        }

        @if (notice(); as text) {
          <p class="alert warn" role="alert">
            {{ text }}
            <button type="button" class="ghost compact" (click)="notice.set(null)">Entendi</button>
          </p>
        }

        @if (exportState(); as ex) {
          <p class="alert" [class.cold]="!ex.error && ex.report?.status !== 'failed'" aria-live="polite">
            @if (ex.error) {
              Exportação não concluída: {{ ex.error }}
            } @else if (!ex.report) {
              Pedindo a exportação…
            } @else if (ex.report.status === 'ready') {
              Exportação pronta{{ ex.report.row_count !== null ? ' · ' + count(ex.report.row_count) + ' linha(s)' : '' }}{{ exportScope() }}.
              <button type="button" class="ghost compact" (click)="download(ex.report)">Baixar {{ ex.downloaded ? 'de novo' : '' }}</button>
            } @else if (ex.report.status === 'failed' || ex.report.status === 'expired') {
              A exportação falhou: {{ ex.report.failure_reason || 'o servidor não informou o motivo' }}.
            } @else {
              Gerando o arquivo {{ ex.format.toUpperCase() }} com as linhas em conferência{{ exportScope() }}…
            }
            <button type="button" class="ghost compact" (click)="closeExport()">Fechar</button>
          </p>
        }

        <hx-card>
          <hx-key-value [items]="facts()" [columns]="3">
            <hx-kv label="Arquivo original (SHA-256)"><hx-copy [value]="ing.checksum_sha256" [truncate]="17" /></hx-kv>
            @if (ing.reprocessed_from_id; as origin) {
              <hx-kv label="Reprocessamento de"><a [routerLink]="['/importacao', origin]">importação anterior</a></hx-kv>
            }
          </hx-key-value>
        </hx-card>

        @if ((ing.warnings ?? []).length > 0) {
          <div class="alert warn">
            <p><strong>Avisos do leitor</strong> — perdas e suposições feitas ao ler o arquivo:</p>
            <ul>
              @for (warning of ing.warnings; track $index) {
                <li>{{ warning }}</li>
              }
            </ul>
          </div>
        }

        @if (ing.ocr_applied) {
          <div class="alert warn" role="note">
            <p>
              <strong>Documento lido por OCR</strong> · confiança média {{ ratio(ing.ocr_confidence) }}.
              Valor obtido por OCR nunca é promovido automaticamente (BR-014): os números abaixo foram reconhecidos a partir
              de imagem e podem conter erro de leitura. Confira cada valor contra o documento original antes de importar.
            </p>
            @if (ing.ocr_confirmed_at) {
              <p class="micro">Conferência registrada em {{ dateTime(ing.ocr_confirmed_at) }}.</p>
            }
          </div>
        }

        @switch (flow().stage) {
          @case ('reading') {
            <hx-card>
              <div class="stack" aria-live="polite">
                <hx-status [label]="status()" [pulse]="true" />
                <p>O arquivo original já está guardado. O leitor está identificando o formato e extraindo as linhas; esta tela se atualiza sozinha.</p>
                <hx-skeleton [count]="3" />
              </div>
            </hx-card>
          }
          @case ('failed') {
            <hx-card>
              <div class="stack">
                <p class="alert" role="alert">
                  <strong>O arquivo não pôde ser lido.</strong>
                  {{ ing.failure_reason || 'O leitor não informou o motivo.' }}
                </p>
                <p>Nada deste arquivo entrou na base. Você pode reprocessar (o arquivo guardado é lido de novo) ou descartar a importação.</p>
                <div class="cluster">
                  @if (flow().actions.reprocess) {
                    <button type="button" class="primary" [disabled]="acting()" (click)="pending.set('reprocess')">Reprocessar</button>
                  }
                  @if (flow().actions.discard) {
                    <button type="button" class="ghost" [disabled]="acting()" (click)="pending.set('discard')">Descartar</button>
                  }
                </div>
              </div>
            </hx-card>
          }
          @case ('discarded') {
            <hx-empty
              label="Importação descartada"
              message="As linhas em conferência deste arquivo foram descartadas e nada foi promovido para a base. O arquivo original continua guardado; para importá-lo, envie-o de novo."
            >
              <a class="btn ghost compact" routerLink="/importacao">Voltar ao histórico</a>
            </hx-empty>
          }
          @default {
            @if (flow().stage === 'rejected') {
              <p class="alert" role="alert">
                <strong>Arquivo rejeitado.</strong>
                {{ ing.failure_reason || 'Depois da validação não sobrou nenhuma linha que possa ser promovida.' }}
                Nada foi promovido para a base. Veja abaixo o motivo de cada linha. Para corrigir o mapeamento, use "Reprocessar":
                o arquivo é lido de novo nesta mesma importação, com o mapeamento preservado para você ajustar. Ou descarte a importação.
              </p>
            }
            @if (flow().stage === 'imported') {
              <hx-card>
                <div class="stack">
                  <p class="eyebrow">Importação concluída{{ ing.imported_at ? ' · ' + dateTime(ing.imported_at) : '' }}</p>
                  @if (commitResult(); as r) {
                    <hx-key-value [items]="resultFacts(r)" [columns]="3" />
                  } @else {
                    <p>{{ count(ing.promoted_count) }} linha(s) promovida(s) para a base. As demais continuam abaixo, no staging, com o motivo.</p>
                  }
                  <div class="cluster">
                    @for (link of links(); track link.label) {
                      <a class="btn ghost compact" [routerLink]="link.route" [queryParams]="link.query">{{ link.label }}</a>
                    }
                  </div>
                  @if (flow().actions.reprocess) {
                    <p class="micro">
                      Reprocessar cria uma nova importação vinculada a esta, relendo o mesmo arquivo. As linhas já promovidas são
                      reconhecidas pela identidade de cada registro e não são duplicadas.
                    </p>
                  }
                </div>
              </hx-card>
            }

            @if (flow().polling) {
              <hx-card>
                <div class="stack" aria-live="polite">
                  <hx-status label="Validando as linhas" [pulse]="true" />
                  <p>Cada linha está sendo normalizada, validada e comparada com o que já existe na base. Esta tela se atualiza sozinha.</p>
                  <hx-skeleton [count]="4" />
                </div>
              </hx-card>
            } @else {
              @if (preview.loading() && showMapping()) {
                <hx-card><hx-skeleton [count]="6" /></hx-card>
              } @else if (preview.error(); as problem) {
                @if (showMapping()) {
                  <hx-error [title]="problem.title" [detail]="problem.detail">
                    <button type="button" class="ghost compact" (click)="preview.reload()">Tentar de novo</button>
                  </hx-error>
                }
              } @else if (preview.value(); as pv) {
                @if ((pv.statements ?? []).length > 0) {
                  <hx-card>
                    <div class="stack">
                      <p class="eyebrow">Extratos lidos do OFX · sem mapeamento de colunas</p>
                      @for (statement of pv.statements; track $index) {
                        <hx-key-value [items]="statementFacts(statement)" [columns]="3">
                          <hx-kv label="Saldo informado">
                            <hx-money [value]="statement.ledger_balance || null" [currency]="statement.currency || 'BRL'" sign="always"
                                      absentReason="O arquivo não informa saldo" />
                          </hx-kv>
                        </hx-key-value>
                      }
                    </div>
                  </hx-card>
                }
                @if (showMapping()) {
                  <hx-card>
                    <div class="stack">
                      <p class="eyebrow">Mapeamento de colunas</p>
                      @if (ing.status === 'staged') {
                        <p class="alert warn">
                          Salvar um novo mapeamento descarta a conferência atual: as linhas voltam a ser validadas do zero
                          antes de poderem ser importadas.
                        </p>
                      }
                      <app-import-mapping
                        [ingestion]="ing"
                        [preview]="pv"
                        [canSave]="flow().actions.saveMapping"
                        (saved)="onMappingSaved($event)"
                        (validated)="onValidated($event)"
                        (conflict)="onConflict($event)"
                      >
                        @if (ing.status === 'staged') {
                          <button type="button" class="ghost" (click)="editingMapping.set(false)">Voltar à conferência</button>
                        }
                      </app-import-mapping>
                    </div>
                  </hx-card>
                }
              }

              @if (flow().actions.viewStaging && !showMapping()) {
                <hx-card>
                  <div class="stack">
                    <div class="cluster between">
                      <p class="eyebrow">Conferência das linhas</p>
                      @if (flow().actions.editMapping) {
                        <button type="button" class="ghost compact" (click)="editingMapping.set(true)">Rever o mapeamento</button>
                      }
                    </div>
                    <app-import-staging
                      [ingestion]="ing"
                      [fields]="preview.value()?.fields ?? []"
                      [(filter)]="stagingFilter"
                      (summaryChange)="summary.set($event)"
                    />
                  </div>
                </hx-card>
              }

              @if (ing.status === 'staged' && !showMapping()) {
                <hx-card>
                  <div class="stack">
                    <p class="eyebrow">Importação</p>
                    @if (flow().actions.commit) {
                      <p>{{ planText() }}</p>
                      <hx-checkbox [(checked)]="includeWarnings" [disabled]="committing() || retryOpen()" label="Incluir as linhas com aviso" />
                      @if (ing.ocr_applied) {
                        <hx-checkbox [(checked)]="ocrChecked" [disabled]="committing() || retryOpen()"
                                     label="Conferi os valores contra o documento original" />
                      }
                      @if (commitProblem(); as p) {
                        <div class="alert" role="alert">
                          <p>{{ p.detail }}</p>
                          @if (retryOpen()) {
                            <p>
                              Não foi possível saber se o servidor recebeu a confirmação. Reenviar é seguro: é a mesma operação,
                              identificada pela mesma chave, e o servidor não promove duas vezes.
                            </p>
                            <div class="cluster">
                              <button type="button" class="primary" [disabled]="committing()" (click)="retryCommit()">
                                {{ committing() ? 'Reenviando…' : 'Reenviar a mesma confirmação' }}
                              </button>
                              <button type="button" class="ghost" [disabled]="committing()" (click)="abandonCommit()">Desistir desta tentativa</button>
                            </div>
                          }
                        </div>
                      }
                      @if (!retryOpen()) {
                        <div class="cluster">
                          <button type="button" class="primary" [disabled]="blocker() !== null || committing()" (click)="pending.set('commit')">
                            {{ committing() ? 'Importando…' : 'Importar ' + count(plan().promote) + ' linha(s)' }}
                          </button>
                          @if (blocker(); as reason) {
                            <span class="micro">{{ reason }}</span>
                          }
                        </div>
                      }
                    } @else {
                      <p class="micro">A conferência está pronta, mas seu papel não tem permissão para promover dados para a base (ingestion.commit).</p>
                    }
                  </div>
                </hx-card>
              }
            }
          }
        }
      </div>

      @switch (pending()) {
        @case ('commit') {
          <hx-confirm
            title="Confirmar importação"
            [message]="planText()"
            confirmLabel="Importar"
            (confirmed)="confirmCommit()"
            (cancelled)="pending.set(null)"
          />
        }
        @case ('reprocess') {
          <hx-confirm
            title="Reprocessar"
            [message]="reprocessMessage()"
            confirmLabel="Reprocessar"
            (confirmed)="reprocess()"
            (cancelled)="pending.set(null)"
          />
        }
        @case ('discard') {
          <hx-confirm
            title="Descartar importação"
            message="As linhas em conferência deste arquivo serão descartadas e a importação ficará encerrada. O arquivo original continua guardado e nada do que já está na base é afetado."
            confirmLabel="Descartar"
            [irreversible]="true"
            (confirmed)="discard()"
            (cancelled)="pending.set(null)"
          />
        }
      }
    } @else if (resource.loading()) {
      <hx-skeleton [count]="6" />
    } @else if (resource.error(); as problem) {
      @if (problem.status === 404) {
        <hx-empty label="Importação não encontrada" message="Esta importação não existe ou está fora do seu escopo de clientes.">
          <a class="btn ghost compact" routerLink="/importacao">Voltar ao histórico</a>
        </hx-empty>
      } @else {
        <hx-error [title]="problem.title" [detail]="problem.detail">
          <button type="button" class="ghost compact" (click)="resource.reload()">Tentar de novo</button>
        </hx-error>
      }
    }
  `,
  styles: `
    .between {
      justify-content: space-between;
    }

    .alert ul {
      margin: var(--s-2) 0 0;
      padding-left: var(--s-4);
    }

    .alert button {
      margin-left: var(--s-3);
    }

    .alert .cluster {
      margin-top: var(--s-3);
    }

    .alert .cluster button {
      margin-left: 0;
    }
  `,
})
export class ImportDetail {
  private readonly api = inject(ImportsApi);
  private readonly auth = inject(AuthService);
  private readonly router = inject(Router);
  private readonly toast = inject(ToastService);
  private readonly destroyRef = inject(DestroyRef);

  /** Parâmetro de rota `:id`. */
  readonly id = input.required<string>();

  protected readonly resource = apiResource({ params: () => this.id(), load: (id) => this.api.get(id) });

  private readonly can = (permission: string): boolean => this.auth.can(permission);

  protected readonly pending = signal<PendingAction | null>(null);
  protected readonly acting = signal(false);
  protected readonly committing = signal(false);
  protected readonly retryOpen = signal(false);
  protected readonly commitProblem = signal<ApiProblem | null>(null);
  protected readonly commitResult = signal<CommitResult | null>(null);
  protected readonly notice = signal<string | null>(null);
  protected readonly editingMapping = signal(false);
  protected readonly includeWarnings = signal(true);
  protected readonly ocrChecked = signal(false);
  protected readonly stagingFilter = signal('');
  protected readonly summary = signal<StagingSummary | null>(null);
  protected readonly exportState = signal<ExportState | null>(null);

  private readonly attempts = new CommitAttempts();
  private poller: PollingHandle | null = null;
  private exportPoller: PollingHandle | null = null;
  private refreshing: Subscription | null = null;
  private exportRequest: Subscription | null = null;

  protected readonly flow = computed(() => {
    const ingestion = this.resource.value();
    void this.auth.principal();
    return flowOf(ingestion ?? { status: 'discarded', detected_format: 'unknown' }, this.can, {
      confirming: this.pending() === 'commit' || this.committing() || this.retryOpen(),
    });
  });

  protected readonly status = computed(() => statusLabel(this.resource.value()?.status ?? ''));
  protected readonly accent = computed(() => statusAccent(this.resource.value()?.status ?? ''));

  /** O mapeamento aparece enquanto é exigido, ou quando o operador pede para revê-lo antes de importar. */
  protected readonly showMapping = computed(() => {
    const status = this.resource.value()?.status;
    return status === 'awaiting_mapping' || (status === 'staged' && this.editingMapping() && this.flow().tabular);
  });

  private readonly previewKey = computed(() => {
    const ingestion = this.resource.value();
    return ingestion && WITH_PREVIEW.includes(ingestion.status) ? `${ingestion.id}|${ingestion.attempt}` : undefined;
  });

  protected readonly preview = apiResource({
    params: () => this.previewKey(),
    load: (key) => this.api.preview(key.split('|')[0]),
  });

  private readonly company = apiResource({
    params: () => this.resource.value()?.company_id,
    load: (id) => this.api.company(id),
  });
  private readonly account = apiResource({
    params: () => this.resource.value()?.financial_account_id ?? undefined,
    load: (id) => this.api.account(id),
  });

  protected readonly crumbs = computed<readonly HxCrumb[]>(() => [
    { label: 'Importação', route: '/importacao' },
    { label: this.resource.value()?.file_name ?? 'Detalhe' },
  ]);

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const i = this.resource.value();
    if (!i) {
      return [];
    }
    const company = this.company.value();
    const account = this.account.value();
    const items: HxKeyValueItem[] = [
      { label: 'Destino', value: targetLabel(i.target) },
      { label: 'Formato detectado', value: formatLabel(i.detected_format) },
      { label: 'Tamanho', value: formatBytes(i.file_size) },
      { label: 'Empresa', value: company ? company.trade_name?.trim() || company.legal_name : i.company_id, mono: !company },
    ];
    if (i.financial_account_id) {
      items.push({
        label: 'Conta financeira',
        value: account ? `${account.display_name} · ${account.institution_name}` : i.financial_account_id,
        mono: !account,
      });
    }
    items.push(
      { label: 'Enviado por', value: i.uploaded_by?.full_name ?? null },
      { label: 'Enviado em', value: formatDateTime(i.created_at) },
      { label: 'Leitura', value: i.attempt > 1 ? `${i.attempt}ª tentativa` : '1ª tentativa' },
    );
    // O que o leitor decidiu (codificação, delimitador…), como a API informa.
    const meta = Object.entries(i.meta ?? {}).filter(([, value]) => value !== '');
    if (meta.length > 0) {
      items.push({ label: 'Decisões do leitor', value: meta.map(([key, value]) => `${key}: ${value}`).join(' · '), mono: true });
    }
    return items;
  });

  protected readonly plan = computed(() => {
    const ingestion = this.resource.value();
    const summary = this.summary() ?? (ingestion ? summaryFromIngestion(ingestion) : null);
    return commitPlan(summary ?? { valid: 0, warning: 0, invalid: 0, duplicate: 0, pending: 0, total: 0 }, this.includeWarnings());
  });

  protected readonly planText = computed(() => commitMessage(this.plan(), this.resource.value()?.target ?? 'transactions'));

  protected readonly blocker = computed(() => {
    const ingestion = this.resource.value();
    return commitBlocker({
      status: ingestion?.status ?? '',
      ocrApplied: ingestion?.ocr_applied ?? false,
      ocrChecked: this.ocrChecked(),
      canCommit: this.flow().actions.commit,
      plan: this.plan(),
    });
  });

  protected readonly links = computed<readonly ResultLink[]>(() => {
    const ingestion = this.resource.value();
    return ingestion ? resultLinks(ingestion, this.commitResult()?.bank_statement_id ?? null) : [];
  });

  protected readonly reprocessMessage = computed(() =>
    this.resource.value()?.status === 'imported'
      ? 'Esta importação já foi promovida. Reprocessar cria uma NOVA importação vinculada a esta, relendo o mesmo arquivo guardado com o mesmo mapeamento. As linhas já promovidas são reconhecidas pela identidade de cada registro e aparecem como duplicatas: nada é gravado duas vezes.'
      : 'O arquivo guardado será lido de novo nesta mesma importação e as linhas em conferência serão refeitas. O mapeamento salvo é preservado e a importação volta à etapa de mapeamento. Nada foi promovido ainda, então a base não é afetada.',
  );

  protected readonly exportBusy = computed(() => {
    const state = this.exportState();
    return state !== null && state.error === null && (state.report === null || !exportSettled(state.report.status));
  });

  protected readonly exportScope = computed(() => (this.stagingFilter() === '' ? '' : ' (só a situação filtrada)'));

  constructor() {
    // Outra ingestão na mesma tela: nada do estado da anterior pode vazar para esta.
    effect(() => {
      void this.id();
      untracked(() => this.resetLocal());
    });

    // Sonda enquanto o backend estiver lendo ou validando; para sozinha ao sair do estado transitório.
    effect(() => {
      if (this.flow().polling && !(this.poller?.running() ?? false)) {
        this.poller = startPolling({
          active: () => isTransient(this.resource.value()?.status ?? ''),
          tick: () => this.refresh(),
        });
      }
    });

    this.destroyRef.onDestroy(() => {
      this.poller?.stop();
      this.exportPoller?.stop();
      this.refreshing?.unsubscribe();
      this.exportRequest?.unsubscribe();
    });
  }

  private resetLocal(): void {
    this.pending.set(null);
    this.committing.set(false);
    this.retryOpen.set(false);
    this.commitProblem.set(null);
    this.commitResult.set(null);
    this.notice.set(null);
    this.editingMapping.set(false);
    this.includeWarnings.set(true);
    this.ocrChecked.set(false);
    this.stagingFilter.set('');
    this.summary.set(null);
    this.attempts.abandon();
    this.closeExport();
  }

  protected count(value: number): string {
    return formatCount(value);
  }

  protected ratio(value: string | null): string {
    return formatRatio(value);
  }

  protected dateTime(value: string): string {
    return formatDateTime(value);
  }

  protected statementFacts(statement: PreviewStatement): HxKeyValueItem[] {
    const account = statement.account_id ?? '';
    return [
      { label: 'Banco', value: statement.bank_id, mono: true },
      { label: 'Agência', value: statement.branch_id, mono: true },
      // A API já entrega o número da conta mascarado.
      { label: 'Conta', value: account, mono: true },
      { label: 'Tipo', value: statement.account_type },
      { label: 'Moeda', value: statement.currency, mono: true },
      {
        label: 'Período',
        value:
          statement.period_start || statement.period_end
            ? `${formatDate(statement.period_start)} a ${formatDate(statement.period_end)}`
            : null,
      },
      { label: 'Lançamentos', value: formatCount(statement.entry_count), mono: true },
    ];
  }

  protected resultFacts(result: CommitResult): HxKeyValueItem[] {
    return [
      { label: 'Promovidas', value: formatCount(result.promoted), mono: true },
      { label: 'Ignoradas por duplicata', value: formatCount(result.skipped_duplicates), mono: true },
      { label: 'Ignoradas por serem inválidas', value: formatCount(result.skipped_invalid), mono: true },
      { label: 'Ignoradas por aviso', value: formatCount(result.skipped_warnings), mono: true },
    ];
  }

  /** Relê a ingestão sem desmontar a tela (o formulário de mapeamento não pode ser perdido). */
  private refresh(): void {
    if (this.refreshing && !this.refreshing.closed) {
      return;
    }
    const id = this.id();
    this.refreshing = this.api.get(id, { silent: true }).subscribe({
      next: (ingestion) => {
        if (id === this.id()) {
          this.apply(ingestion);
        }
      },
      error: () => undefined,
    });
  }

  private apply(ingestion: Ingestion): void {
    const before = this.resource.value();
    this.resource.set(ingestion);
    if (before && before.status !== ingestion.status) {
      this.summary.set(null);
      if (ingestion.status !== 'staged') {
        this.editingMapping.set(false);
      }
    }
  }

  protected onMappingSaved(ingestion: Ingestion): void {
    this.apply(ingestion);
    this.toast.push('Mapeamento salvo.', 'ok');
  }

  protected onValidated(ingestion: Ingestion): void {
    this.editingMapping.set(false);
    this.stagingFilter.set('');
    this.apply(ingestion);
  }

  /** 409: a situação mudou antes da ação (outro operador, ou o próprio processamento). */
  protected onConflict(problem: ApiProblem): void {
    this.notice.set(
      `A API recusou a ação no estado atual desta importação: ${problem.detail.replace(/\.$/, '')}. A tela foi atualizada; se outro operador ou o processamento agiu antes de você, é o estado deixado por ele que aparece agora.`,
    );
    this.refresh();
  }

  protected confirmCommit(): void {
    const ingestion = this.resource.value();
    this.pending.set(null);
    if (!ingestion || this.blocker() !== null || this.committing()) {
      return;
    }
    // Nova confirmação do operador: é o único ponto em que nasce uma chave de idempotência.
    this.sendCommit(this.attempts.begin(commitBody(ingestion, this.ocrChecked(), this.includeWarnings())));
  }

  protected retryCommit(): void {
    const attempt = this.attempts.retry();
    if (attempt && !this.committing()) {
      this.sendCommit(attempt);
    }
  }

  protected abandonCommit(): void {
    this.attempts.abandon();
    this.retryOpen.set(false);
    this.commitProblem.set(null);
    // Sem resposta do servidor, a promoção pode ter acontecido: o estado real vem da API.
    this.refresh();
  }

  private sendCommit(attempt: CommitAttempt): void {
    const id = this.id();
    this.committing.set(true);
    this.commitProblem.set(null);
    this.api.commit(id, attempt.body, attempt.key).subscribe({
      next: (result) => {
        this.attempts.settle(200);
        this.committing.set(false);
        this.retryOpen.set(false);
        if (id !== this.id()) {
          return;
        }
        this.commitResult.set(result);
        this.apply(result.ingestion);
        this.toast.push(`${formatCount(result.promoted)} linha(s) promovida(s) para a base.`, 'ok');
      },
      error: (error: unknown) => {
        const problem = problemOf(error);
        this.committing.set(false);
        this.retryOpen.set(this.attempts.settle(problem.status));
        if (problem.status === 409) {
          this.onConflict(problem);
          return;
        }
        this.commitProblem.set(
          problem.codes.includes('ocr_unconfirmed')
            ? { ...problem, detail: 'O servidor exige a conferência do OCR: marque que conferiu os valores contra o documento original e confirme de novo.' }
            : problem,
        );
      },
    });
  }

  protected reprocess(): void {
    const id = this.id();
    this.pending.set(null);
    this.acting.set(true);
    this.api.reprocess(id).subscribe({
      next: (ingestion) => {
        this.acting.set(false);
        if (ingestion.id !== id) {
          this.toast.push('Nova importação criada a partir do mesmo arquivo.', 'ok');
          void this.router.navigate(['/importacao', ingestion.id]);
          return;
        }
        this.resetLocal();
        this.apply(ingestion);
        this.toast.push('Arquivo enviado para nova leitura.', 'ok');
      },
      error: (error: unknown) => this.actionFailed(error),
    });
  }

  protected discard(): void {
    const id = this.id();
    this.pending.set(null);
    this.acting.set(true);
    this.api.discard(id).subscribe({
      next: () => {
        this.acting.set(false);
        this.toast.push('Importação descartada.', 'ok');
        this.refresh();
      },
      error: (error: unknown) => {
        const problem = problemOf(error);
        if (problem.status === 409) {
          this.acting.set(false);
          this.notice.set(
            `${problem.detail} Uma importação já promovida não pode ser descartada: dado promovido nunca é apagado. A tela foi atualizada com o estado atual.`,
          );
          this.refresh();
          return;
        }
        this.actionFailed(error);
      },
    });
  }

  private actionFailed(error: unknown): void {
    const problem = problemOf(error);
    this.acting.set(false);
    if (problem.status === 409) {
      this.onConflict(problem);
    } else if (problem.status !== 403) {
      // 403 já gera o aviso global.
      this.toast.push(problem.detail, 'hot');
    }
  }

  /** Exporta o staging com o mesmo recorte que está na tela (BR-113: a exportação reflete o filtro). */
  protected export(format: ExportFormat): void {
    if (this.exportBusy()) {
      return;
    }
    const id = this.id();
    this.closeExport();
    this.exportState.set({ format, report: null, error: null, downloaded: false });
    this.exportRequest = this.api.exportStaging(id, format, this.stagingFilter() || null).subscribe({
      next: (report) => this.onExportReport(report),
      error: (error: unknown) => this.exportFailed(error),
    });
  }

  private onExportReport(report: ExportReport): void {
    const state = this.exportState();
    if (!state) {
      return;
    }
    this.exportState.set({ ...state, report });
    if (report.status === 'ready') {
      this.exportPoller?.stop();
      if (!state.downloaded) {
        this.download(report);
      }
      return;
    }
    if (exportSettled(report.status)) {
      this.exportPoller?.stop();
      return;
    }
    if (!(this.exportPoller?.running() ?? false)) {
      this.exportPoller = startPolling({
        intervalMs: 2000,
        active: () => {
          const current = this.exportState()?.report;
          return !!current && !exportSettled(current.status);
        },
        tick: () => {
          if (this.exportRequest && !this.exportRequest.closed) {
            return;
          }
          this.exportRequest = this.api.exportStatus(report.id).subscribe({
            next: (next) => this.onExportReport(next),
            error: (error: unknown) => this.exportFailed(error),
          });
        },
      });
    }
  }

  private exportFailed(error: unknown): void {
    this.exportPoller?.stop();
    const state = this.exportState();
    if (state) {
      this.exportState.set({ ...state, error: problemOf(error).detail });
    }
  }

  protected download(report: ExportReport): void {
    const state = this.exportState();
    const fallback = report.file_name ?? `conferencia-${this.id()}.${report.format}`;
    this.api.downloadExport(report.id, fallback).subscribe({
      next: () => {
        if (state) {
          this.exportState.set({ ...state, report, downloaded: true });
        }
      },
      error: (error: unknown) => this.exportFailed(error),
    });
  }

  protected closeExport(): void {
    this.exportPoller?.stop();
    this.exportRequest?.unsubscribe();
    this.exportRequest = null;
    this.exportState.set(null);
  }
}
