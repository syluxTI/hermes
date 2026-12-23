import { ChangeDetectionStrategy, Component, computed, effect, inject, input, model, output, signal, untracked } from '@angular/core';
import { RouterLink } from '@angular/router';

import { cursorList } from '../../core/api';
import {
  HxBadge,
  HxCopy,
  HxEmpty,
  HxError,
  HxJsonView,
  HxKeyValue,
  HxKeyValueItem,
  HxLoadMore,
  HxMoney,
  HxSkeleton,
  formatCount,
  formatDateTime,
} from '../../ui';
import { ImportsApi } from './imports.api';
import {
  Accent,
  DIRECTION_LABELS,
  DuplicateView,
  EntitySummary,
  IssueView,
  describeDuplicate,
  entityFacts,
  entityLabel,
  entityRoute,
  entitySummary,
  explainIssue,
  fieldLabeler,
  isCadastralTarget,
  isEntityRecord,
  normalizedFacts,
  signedAmount,
  summaryFromIngestion,
  validationAccent,
  validationLabel,
} from './imports.logic';
import { EntityRecord, FieldInfo, Ingestion, Normalized, StagingPage, StagingRecord, StagingSummary } from './imports.models';

interface SummaryCard {
  readonly key: string;
  readonly label: string;
  readonly count: number;
  readonly accent: Accent;
  readonly help: string;
}

@Component({
  selector: 'app-import-staging',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, HxBadge, HxMoney, HxJsonView, HxKeyValue, HxCopy, HxLoadMore, HxSkeleton, HxEmpty, HxError],
  template: `
    <div class="cards" role="group" aria-label="Filtrar linhas por situação">
      @for (card of cards(); track card.key) {
        <button
          type="button"
          class="card"
          [class.on]="filter() === card.key"
          [attr.aria-pressed]="filter() === card.key"
          [attr.title]="card.help"
          (click)="filter.set(card.key)"
        >
          <span class="eyebrow"><i class="dot" [class]="card.accent" aria-hidden="true"></i> {{ card.label }}</span>
          <strong class="mono">{{ count(card.count) }}</strong>
        </button>
      }
    </div>

    @if (list.loading()) {
      <hx-skeleton [count]="6" />
    } @else if (list.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail">
        <button type="button" class="ghost compact" (click)="list.reload()">Tentar de novo</button>
      </hx-error>
    } @else if (list.items().length === 0) {
      <hx-empty label="Nenhuma linha" [message]="emptyMessage()">
        @if (filter() !== '') {
          <button type="button" class="ghost compact" (click)="filter.set('')">Ver todas as linhas</button>
        }
      </hx-empty>
    } @else {
      <div class="scroll">
        <table>
          <caption class="sr-only">Linhas do arquivo em conferência</caption>
          <thead>
            <tr>
              <th scope="col">Linha</th>
              <th scope="col">Situação</th>
              @if (cadastral()) {
                <th scope="col" colspan="3">Cadastro</th>
              } @else {
                <th scope="col">Data</th>
                <th scope="col">Descrição</th>
                <th scope="col" class="right">Valor</th>
              }
              <th scope="col">Problemas</th>
              <th scope="col"><span class="sr-only">Detalhe</span></th>
            </tr>
          </thead>
          <tbody>
            @for (row of list.items(); track row.id) {
              <tr [class.open]="opened() === row.id">
                <td class="mono" title="Número da linha no arquivo de origem">{{ row.row_number }}</td>
                <td><hx-badge [label]="status(row)" [state]="accent(row)" /></td>
                @if (financial(row); as n) {
                  <td class="mono nowrap">{{ date(n.occurred_at) }}</td>
                  <td class="desc">{{ n.description || '—' }}</td>
                  <td class="right">
                    <hx-money [value]="signed(row)" [currency]="n.currency" sign="always" />
                    <span class="micro block">{{ direction(n.direction) }}</span>
                  </td>
                } @else if (cadastro(row); as resumo) {
                  <td class="desc" colspan="3">
                    <span class="block">{{ resumo.title }}</span>
                    <span class="micro block mono">{{ resumo.detail }}</span>
                  </td>
                } @else {
                  <td colspan="3" class="micro">A linha não pôde ser normalizada; veja os problemas e o dado original.</td>
                }
                <td class="issues">
                  @for (issue of issues(row); track $index) {
                    <p>
                      <i class="dot" [class]="issue.accent" aria-hidden="true"></i>
                      <span class="sr-only">{{ issue.severityLabel }}: </span>
                      @if (issue.fieldLabel) {
                        <span class="tag">{{ issue.fieldLabel }}</span>
                      }
                      {{ issue.title }}
                    </p>
                  }
                  @if (row.duplicate_of; as dup) {
                    <p><i class="dot cold" aria-hidden="true"></i> {{ duplicate(row)?.text }}</p>
                  }
                  @if (row.promoted) {
                    <p><i class="dot ok" aria-hidden="true"></i> Promovida para a base</p>
                  }
                </td>
                <td>
                  <button
                    type="button"
                    class="ghost compact"
                    [attr.aria-expanded]="opened() === row.id"
                    [attr.aria-controls]="'stg-' + row.id"
                    (click)="toggle(row)"
                  >
                    {{ opened() === row.id ? 'Fechar' : 'Origem' }}
                  </button>
                </td>
              </tr>
              @if (opened() === row.id) {
                <tr class="detail" [id]="'stg-' + row.id">
                  <td colspan="7">
                    <div class="stack">
                      @if (issues(row).length > 0) {
                        <ul class="issue-list">
                          @for (issue of issues(row); track $index) {
                            <li>
                              <hx-badge [label]="issue.severityLabel" [state]="issue.accent" />
                              <span>
                                <strong>{{ issue.title }}</strong>
                                @if (issue.fieldLabel) {
                                  <span> · campo {{ issue.fieldLabel }}</span>
                                }
                                @if (issue.message) {
                                  <span class="block">{{ issue.message }}</span>
                                }
                                <span class="micro mono block">{{ issue.code }}</span>
                              </span>
                            </li>
                          }
                        </ul>
                      }
                      @if (duplicate(row); as dup) {
                        <p class="alert cold">
                          {{ dup.text }}
                          @if (dup.route) {
                            <a class="btn ghost compact" [routerLink]="dup.route">Abrir o registro existente</a>
                          } @else if (dup.id) {
                            <hx-copy [value]="dup.id" [truncate]="13" label="Copiar identificador" />
                          }
                        </p>
                      }
                      @if (row.promoted; as promoted) {
                        <p class="alert ok">
                          Esta linha foi promovida para a base.
                          @if (entityDetail(promoted.kind, promoted.id); as route) {
                            <a class="btn ghost compact" [routerLink]="route">Abrir {{ entityName(promoted.kind) }} criada</a>
                            <hx-copy [value]="promoted.id" [truncate]="13" label="Copiar identificador" />
                          } @else if (promoted.kind === 'transaction') {
                            <a class="btn ghost compact" [routerLink]="['/transacoes', promoted.id]">Abrir a transação criada</a>
                          } @else {
                            <a class="btn ghost compact" routerLink="/movimentacoes" [queryParams]="{ ingestion_id: ingestion().id }">
                              Ver as movimentações desta importação
                            </a>
                            <hx-copy [value]="promoted.id" [truncate]="13" label="Copiar identificador" />
                          }
                        </p>
                      }
                      <div class="sides">
                        <section>
                          <p class="eyebrow">Como veio no arquivo · linha {{ row.row_number }}</p>
                          <hx-json-view [value]="row.raw" label="dado original" [expandDepth]="3" [maxHeight]="320" />
                        </section>
                        <section>
                          <p class="eyebrow">Como foi interpretado</p>
                          @if (row.normalized) {
                            <hx-key-value [items]="facts(row)" [columns]="2" />
                          } @else {
                            <p class="micro">Sem registro normalizado: a linha não pôde ser interpretada.</p>
                          }
                        </section>
                      </div>
                    </div>
                  </td>
                </tr>
              }
            }
          </tbody>
        </table>
      </div>
      <hx-load-more
        [count]="list.items().length"
        [hasMore]="list.hasMore()"
        [loading]="list.loadingMore()"
        [error]="list.moreError()?.detail ?? null"
        noun="linha(s)"
        (more)="list.loadMore()"
      />
    }
  `,
  styles: `
    :host {
      display: block;
    }

    .cards {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(128px, 1fr));
      gap: var(--s-3);
      margin-bottom: var(--s-5);
    }

    .card {
      display: flex;
      flex-direction: column;
      align-items: flex-start;
      gap: var(--s-2);
      height: auto;
      padding: var(--s-3) var(--s-4);
      border: 1px solid var(--line);
      border-radius: var(--r-input);
      background: transparent;
      text-align: left;
    }

    .card.on {
      border-color: var(--fg);
      background: color-mix(in srgb, var(--fg) 6%, transparent);
    }

    .card strong {
      font-size: 22px;
      font-weight: 400;
      color: var(--fg);
    }

    .scroll {
      /* Contém os rótulos .sr-only (absolutos) da tabela: sem isto eles alargam a página no celular. */
      position: relative;
      overflow-x: auto;
    }

    table {
      width: 100%;
      min-width: 760px;
      border-collapse: collapse;
      font-size: 13px;
    }

    th {
      text-align: left;
      padding: 10px 12px;
      font-family: 'Chakra Petch', 'Inter', sans-serif;
      font-size: 9.5px;
      font-weight: 500;
      letter-spacing: 0.2em;
      text-transform: uppercase;
      color: var(--fg-label);
      border-bottom: 1px solid var(--line);
    }

    td {
      padding: 10px 12px;
      vertical-align: top;
      border-bottom: 1px solid var(--line);
      color: var(--fg-body);
    }

    tr.open td {
      border-bottom-color: transparent;
    }

    .right {
      text-align: right;
    }

    .nowrap {
      white-space: nowrap;
    }

    .desc {
      color: var(--fg);
      max-width: 34ch;
      overflow-wrap: anywhere;
    }

    .block {
      display: block;
    }

    .issues p {
      margin: 0 0 4px;
      font-size: 12.5px;
    }

    .issue-list {
      list-style: none;
      margin: 0;
      padding: 0;
      display: flex;
      flex-direction: column;
      gap: var(--s-3);
    }

    .issue-list li {
      display: flex;
      gap: var(--s-3);
      align-items: flex-start;
    }

    .issue-list strong {
      color: var(--fg);
      font-weight: 500;
    }

    .sides {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(300px, 1fr));
      gap: var(--s-5);
    }

    .sides .eyebrow {
      margin-bottom: var(--s-3);
    }

    .alert .btn,
    .alert hx-copy {
      margin-left: var(--s-3);
    }
  `,
})
export class ImportStaging {
  private readonly api = inject(ImportsApi);

  readonly ingestion = input.required<Ingestion>();
  /** Campos canônicos do destino (da pré-visualização), para rotular os problemas. */
  readonly fields = input<readonly FieldInfo[]>([]);
  /** Filtro por situação de validação (`''` = todas). O pai lê para exportar o mesmo recorte. */
  readonly filter = model('');
  /** Resumo por situação devolvido pela API. */
  readonly summaryChange = output<StagingSummary>();

  protected readonly opened = signal<string | null>(null);

  protected readonly list = cursorList<StagingRecord, { id: string; validation_status: string }>((params, cursor) =>
    this.api.staging(params.id, { validation_status: params.validation_status }, cursor),
  );

  private readonly apiSummary = signal<StagingSummary | null>(null);

  protected readonly summary = computed(() => this.apiSummary() ?? summaryFromIngestion(this.ingestion()));

  protected readonly cards = computed<readonly SummaryCard[]>(() => {
    const s = this.summary();
    const cards: SummaryCard[] = [
      { key: '', label: 'Todas', count: s.total, accent: 'neutral', help: 'Todas as linhas lidas do arquivo.' },
      { key: 'valid', label: 'Válidas', count: s.valid, accent: 'ok', help: 'Linhas prontas para promoção.' },
      { key: 'warning', label: 'Com aviso', count: s.warning, accent: 'warn', help: 'Podem ser promovidas, mas pedem atenção.' },
      { key: 'invalid', label: 'Inválidas', count: s.invalid, accent: 'hot', help: 'Não serão promovidas; ficam no staging com o motivo.' },
      { key: 'duplicate', label: 'Duplicadas', count: s.duplicate, accent: 'cold', help: 'Já existem na base ou se repetem no arquivo; não são promovidas de novo.' },
    ];
    if (s.pending > 0) {
      cards.push({ key: 'pending', label: 'Pendentes', count: s.pending, accent: 'neutral', help: 'Linhas ainda sem validação.' });
    }
    return cards;
  });

  private readonly label = computed(() => fieldLabeler(this.fields()));

  protected readonly emptyMessage = computed(() =>
    this.filter() === ''
      ? 'O arquivo não gerou nenhuma linha em conferência.'
      : `Nenhuma linha na situação "${validationLabel(this.filter()).toLowerCase()}".`,
  );

  constructor() {
    // Recarrega quando muda a ingestão, o filtro, ou quando o backend a alterou (validação, promoção).
    effect(() => {
      const ingestion = this.ingestion();
      const params = { id: ingestion.id, validation_status: this.filter() };
      void ingestion.status;
      void ingestion.attempt;
      void ingestion.updated_at;
      untracked(() => {
        this.opened.set(null);
        this.list.reload(params);
      });
    });
    effect(() => {
      const summary = (this.list.envelope() as StagingPage | null)?.summary;
      if (summary) {
        untracked(() => {
          this.apiSummary.set(summary);
          this.summaryChange.emit(summary);
        });
      }
    });
  }

  protected toggle(row: StagingRecord): void {
    this.opened.update((current) => (current === row.id ? null : row.id));
  }

  protected count(value: number): string {
    return formatCount(value);
  }

  protected status(row: StagingRecord): string {
    return validationLabel(row.validation_status);
  }

  protected accent(row: StagingRecord): Accent {
    return validationAccent(row.validation_status);
  }

  protected date(value: string): string {
    return formatDateTime(value);
  }

  protected direction(value: string): string {
    return DIRECTION_LABELS[value] ?? value;
  }

  protected readonly cadastral = computed(() => isCadastralTarget(this.ingestion().target));

  protected financial(row: StagingRecord): Normalized | null {
    const record = row.normalized;
    return record && !isEntityRecord(record) ? record : null;
  }

  protected entityOf(row: StagingRecord): EntityRecord | null {
    const record = row.normalized;
    return record && isEntityRecord(record) ? record : null;
  }

  protected cadastro(row: StagingRecord): EntitySummary | null {
    const record = this.entityOf(row);
    return record ? entitySummary(record) : null;
  }

  protected entityDetail(kind: string, id: string): readonly string[] | null {
    return entityRoute(kind, id);
  }

  protected entityName(kind: string): string {
    return entityLabel(kind);
  }

  protected signed(row: StagingRecord): string | null {
    const record = this.financial(row);
    return record ? signedAmount(record) : null;
  }

  protected issues(row: StagingRecord): IssueView[] {
    const label = this.label();
    return (row.issues ?? []).map((issue) => explainIssue(issue, label));
  }

  protected duplicate(row: StagingRecord): DuplicateView | null {
    return row.duplicate_of ? describeDuplicate(row.duplicate_of) : null;
  }

  protected facts(row: StagingRecord): HxKeyValueItem[] {
    const cadastro = this.entityOf(row);
    if (cadastro) {
      return entityFacts(cadastro, this.label());
    }
    const record = this.financial(row);
    return record ? normalizedFacts(record) : [];
  }
}
