import { ChangeDetectionStrategy, Component, computed, effect, inject, input, output, signal, untracked } from '@angular/core';

import { ApiProblem, problemOf } from '../../core/api';
import { HxBadge, HxEmpty, HxField, HxOption, HxSelect, formatCount, formatRatio } from '../../ui';
import { ImportsApi, issuesOf } from './imports.api';
import {
  ACCOUNT_KINDS,
  AMOUNT_MODE_HELP,
  GridRow,
  MappingDraft,
  TRANSACTION_KINDS,
  isCadastralTarget,
  ambiguityNotes,
  columnCount,
  columnHeaders,
  columnName,
  confidenceAccent,
  draftFromMapping,
  draftFromSuggestion,
  emptyDraft,
  fieldLabeler,
  fieldRelevant,
  fieldsByColumn,
  mappingFromDraft,
  mappingSignature,
  problemsByField,
  pruneDraft,
  requiredFields,
  setColumn,
  tableRows,
  toggleSkipRow,
  validateMapping,
} from './imports.logic';
import { AmountMode, DateFormat, DecimalStyle, FieldInfo, Ingestion, Preview, PreviewTable } from './imports.models';

@Component({
  selector: 'app-import-mapping',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxSelect, HxField, HxBadge, HxEmpty],
  template: `
    @if (tables().length === 0) {
      <hx-empty
        label="Nenhuma tabela encontrada"
        message="O leitor não encontrou nenhuma tabela neste arquivo, então não há colunas para mapear. Reprocesse o arquivo ou descarte a importação."
      />
    } @else if (table(); as t) {
      <div class="stack">
        @if (suggestion(); as s) {
          <div class="alert" [class.ok]="s.complete" [class.warn]="!s.complete">
            <p class="cluster">
              <strong>Sugestão automática</strong>
              <hx-badge [label]="'confiança ' + ratio(s.confidence)" [state]="confidence(s.confidence)" />
              @if (origin() === 'suggestion') {
                <span class="micro">aplicada como ponto de partida — confira cada campo</span>
              } @else if (canSave()) {
                <button type="button" class="ghost compact" (click)="applySuggestion()">Aplicar a sugestão</button>
              }
            </p>
            @if (missing().length > 0) {
              <p>Falta indicar a coluna de: {{ missing().join(', ') }}.</p>
            } @else if (s.complete) {
              <p>Todos os campos obrigatórios foram reconhecidos.</p>
            }
            @if (s.reasons?.['skip_rows']; as why) {
              <p>{{ why }}</p>
            }
          </div>
        } @else if (origin() === 'blank') {
          <p class="alert warn">Não há sugestão automática para este arquivo: indique as colunas manualmente.</p>
        }

        <div class="form-grid">
          @if (tables().length > 1) {
            <hx-select
              label="Tabela ou planilha"
              [options]="tableOptions()"
              [allowEmpty]="false"
              [disabled]="!canSave()"
              [value]="'' + draft().table"
              (valueChange)="pickTable($event)"
            />
          }
          <hx-select
            label="Linha de cabeçalho"
            [options]="headerOptions()"
            [allowEmpty]="false"
            [disabled]="!canSave()"
            [value]="'' + draft().headerRow"
            (valueChange)="patch({ headerRow: toInt($event, -1) })"
            hint="As linhas de dados são as que vêm depois do cabeçalho."
          />
        </div>

        <section aria-label="Amostra do arquivo">
          <p class="micro">
            Amostra de {{ count(rows().length) }} de {{ count(t.total_rows) }} linhas{{ t.page > 0 ? ' · página ' + t.page : '' }}.
            Marque as linhas que não são lançamentos (totais, saldos, rodapés) para ignorá-las.
          </p>
          <div class="scroll" tabindex="0" role="region" aria-label="Amostra do arquivo, rolável">
            <table>
              <thead>
                <tr>
                  <th scope="col">Linha</th>
                  <th scope="col">Ignorar</th>
                  @for (header of headers(); track $index) {
                    <th scope="col">
                      <span class="mono">{{ $index + 1 }}</span> {{ header }}
                      @for (field of mappedAt($index); track field) {
                        <span class="tag grid">{{ label()(field) }}</span>
                      }
                    </th>
                  }
                </tr>
              </thead>
              <tbody>
                @for (row of rows(); track row.index) {
                  <tr [class.header]="row.index === draft().headerRow" [class.off]="ignored(row)">
                    <td class="mono">{{ row.rowNumber }}</td>
                    <td>
                      @if (row.index === draft().headerRow) {
                        <span class="micro">cabeçalho</span>
                      } @else if (row.index < draft().headerRow) {
                        <span class="micro">antes do cabeçalho</span>
                      } @else {
                        <input
                          type="checkbox"
                          [checked]="draft().skipRows.includes(row.index)"
                          [disabled]="!canSave()"
                          [attr.aria-label]="'Ignorar a linha ' + row.rowNumber"
                          (change)="toggleSkip(row)"
                        />
                      }
                    </td>
                    @for (header of headers(); track $index) {
                      <td>{{ row.cells[$index] ?? '' }}</td>
                    }
                  </tr>
                }
              </tbody>
            </table>
          </div>
          @if (hiddenSkips() > 0) {
            <p class="micro">
              {{ hiddenSkips() }} linha(s) fora da amostra também serão ignoradas (propostas pela sugestão ou salvas antes).
              @if (canSave()) {
                <button type="button" class="ghost compact" (click)="clearHiddenSkips()">Não ignorar essas linhas</button>
              }
            </p>
          }
        </section>

        <section class="stack" aria-label="Como ler os valores">
          <p class="eyebrow">{{ cadastral() ? 'Como ler data e número' : 'Como ler valor, data e número' }}</p>
          <div class="form-grid">
            @if (!cadastral()) {
              <hx-select
                label="Valor e sentido"
                [options]="modeOptions()"
                [allowEmpty]="false"
                [disabled]="!canSave()"
                [value]="draft().amountMode"
                (valueChange)="setMode($event)"
                [hint]="modeHelp()"
              />
            }
            @if (ingestion().target === 'financial_accounts') {
              <hx-select
                label="Tipo padrão de conta"
                [options]="accountKinds"
                [disabled]="!canSave()"
                [value]="draft().defaultKind"
                (valueChange)="patch({ defaultKind: $event })"
                [required]="!('account_kind' in draft().columns)"
                [error]="fieldErrors()['default_kind']"
                hint="Vale para as linhas sem coluna de tipo. O sistema nunca presume o tipo da conta."
              />
            }
            <hx-select
              label="Formato de data"
              [options]="dateOptions"
              placeholder="Detectar automaticamente"
              [disabled]="!canSave()"
              [value]="draft().dateFormat"
              (valueChange)="setDate($event)"
              [required]="notes().date !== null"
              [error]="fieldErrors()['date_format']"
            />
            <hx-select
              label="Separador decimal"
              [options]="decimalOptions"
              placeholder="Detectar automaticamente"
              [disabled]="!canSave()"
              [value]="draft().decimalStyle"
              (valueChange)="setDecimal($event)"
              [required]="notes().decimal !== null"
              [error]="fieldErrors()['decimal_style']"
            />
            @if (!cadastral() || ingestion().target === 'financial_accounts') {
              <hx-field
                label="Moeda padrão"
                [maxlength]="3"
                [disabled]="!canSave()"
                [value]="draft().defaultCurrency"
                (valueChange)="patch({ defaultCurrency: $event.toUpperCase() })"
                [error]="fieldErrors()['default_currency']"
                hint="Usada nas linhas sem coluna de moeda. Em branco vale BRL."
              />
            }
            @if (ingestion().target === 'transactions') {
              <hx-select
                label="Tipo padrão"
                [options]="kinds"
                placeholder="Outro"
                [disabled]="!canSave()"
                [value]="draft().defaultKind"
                (valueChange)="patch({ defaultKind: $event })"
                [error]="fieldErrors()['default_kind']"
                hint="Usado nas linhas sem coluna de tipo."
              />
            }
          </div>
          @if (dateAmbiguous()) {
            <p class="alert warn">{{ notes().date }} Sem essa escolha as linhas ficariam inválidas por data ambígua e o arquivo seria rejeitado.</p>
          }
          @if (decimalAmbiguous()) {
            <p class="alert warn">{{ notes().decimal }} Sem essa escolha as linhas ficariam inválidas por valor ambíguo e o arquivo seria rejeitado.</p>
          }
        </section>

        <section class="stack" aria-label="Coluna de cada campo">
          <p class="eyebrow">Coluna de cada campo · * obrigatório</p>
          <div class="form-grid">
            @for (field of visibleFields(); track field.key) {
              <hx-select
                [label]="field.label"
                [options]="columnOptions()"
                placeholder="Não importar"
                [required]="required().has(field.key)"
                [disabled]="!canSave()"
                [value]="columnValue(field.key)"
                (valueChange)="setField(field.key, $event)"
                [error]="fieldErrors()[field.key]"
                [hint]="hint(field)"
              />
            }
          </div>
        </section>

        @if (general().length > 0) {
          <ul class="alert" role="alert">
            @for (message of general(); track message) {
              <li>{{ message }}</li>
            }
          </ul>
        }
        @if (problem(); as p) {
          <div class="alert" role="alert">
            <p>{{ p.detail }}</p>
            @if (apiIssues().length > 0) {
              <ul>
                @for (issue of apiIssues(); track $index) {
                  <li>{{ issue }}</li>
                }
              </ul>
            }
          </div>
        }

        @if (canSave()) {
          <div class="cluster">
            <button type="button" class="primary" [disabled]="busy() || problems().length > 0" (click)="validate()">
              {{ busy() === 'validate' ? 'Enviando para validação…' : dirty() ? 'Salvar e validar as linhas' : 'Validar as linhas' }}
            </button>
            <button type="button" class="ghost" [disabled]="busy() !== null || !dirty()" (click)="save()">
              {{ busy() === 'save' ? 'Salvando…' : 'Salvar mapeamento' }}
            </button>
            <ng-content />
            <span class="micro" aria-live="polite">
              @if (problems().length > 0) {
                {{ problems().length }} pendência(s) no mapeamento.
              } @else if (dirty()) {
                Há alterações não salvas.
              } @else {
                Mapeamento salvo.
              }
            </span>
          </div>
        } @else {
          <p class="micro">Seu papel não tem permissão para alterar o mapeamento (ingestion.import).</p>
        }
      </div>
    }
  `,
  styles: `
    :host {
      display: block;
    }

    .scroll {
      position: relative;
      overflow: auto;
      max-height: 380px;
      margin-top: var(--s-2);
      border: 1px solid var(--line);
      border-radius: var(--r-grid);
    }

    table {
      border-collapse: collapse;
      font-size: 12.5px;
      min-width: 100%;
    }

    th,
    td {
      padding: 7px 10px;
      text-align: left;
      white-space: nowrap;
      border-bottom: 1px solid var(--line);
      color: var(--fg-body);
      max-width: 280px;
      overflow: hidden;
      text-overflow: ellipsis;
    }

    th {
      position: sticky;
      top: 0;
      background: var(--bg);
      color: var(--fg);
      font-weight: 500;
      vertical-align: top;
    }

    th .tag {
      display: flex;
      width: fit-content;
      margin-top: 4px;
      color: var(--fg-body);
    }

    tr.header td {
      color: var(--fg);
      font-weight: 600;
    }

    tr.off td {
      color: var(--fg-label);
      text-decoration: line-through;
    }

    tr.off td:nth-child(-n + 2) {
      text-decoration: none;
    }

    ul.alert {
      padding-left: 30px;
    }

    .alert ul {
      margin: var(--s-2) 0 0;
      padding-left: var(--s-4);
    }
  `,
})
export class ImportMapping {
  private readonly api = inject(ImportsApi);

  readonly ingestion = input.required<Ingestion>();
  readonly preview = input.required<Preview>();
  /** `ingestion.import` e estado que aceita `PUT /mapping`. */
  readonly canSave = input(false);

  readonly saved = output<Ingestion>();
  readonly validated = output<Ingestion>();
  /** 409: outro operador (ou o processamento) mudou a situação antes desta ação. */
  readonly conflict = output<ApiProblem>();

  protected readonly draft = signal<MappingDraft>(emptyDraft({ index: 0, header_row: -1 }));
  protected readonly origin = signal<'saved' | 'suggestion' | 'blank'>('blank');
  protected readonly busy = signal<'save' | 'validate' | null>(null);
  protected readonly problem = signal<ApiProblem | null>(null);
  private readonly savedSignature = signal<string | null>(null);

  protected readonly kinds: readonly HxOption[] = TRANSACTION_KINDS;
  protected readonly accountKinds: readonly HxOption[] = ACCOUNT_KINDS;
  protected readonly cadastral = computed(() => isCadastralTarget(this.ingestion().target));
  protected readonly dateOptions: readonly HxOption[] = [
    { value: 'dmy', label: 'Dia/mês/ano (31/12/2026)' },
    { value: 'mdy', label: 'Mês/dia/ano (12/31/2026)' },
    { value: 'ymd', label: 'Ano-mês-dia (2026-12-31)' },
  ];
  protected readonly decimalOptions: readonly HxOption[] = [
    { value: 'br', label: 'Vírgula decimal (1.234,56)' },
    { value: 'us', label: 'Ponto decimal (1,234.56)' },
  ];

  protected readonly tables = computed<readonly PreviewTable[]>(() => this.preview().tables ?? []);
  protected readonly fields = computed<readonly FieldInfo[]>(() => this.preview().fields ?? []);
  protected readonly suggestion = computed(() => this.preview().suggestion ?? null);
  protected readonly label = computed(() => fieldLabeler(this.fields()));

  protected readonly table = computed<PreviewTable | null>(
    () => this.tables().find((t) => t.index === this.draft().table) ?? this.tables()[0] ?? null,
  );
  protected readonly rows = computed<readonly GridRow[]>(() => {
    const table = this.table();
    return table ? tableRows(table) : [];
  });
  protected readonly headers = computed<readonly string[]>(() => {
    const table = this.table();
    return table ? columnHeaders(table, this.draft().headerRow) : [];
  });
  private readonly byColumn = computed(() => fieldsByColumn(this.draft()));

  protected readonly tableOptions = computed<readonly HxOption[]>(() =>
    this.tables().map((t) => ({
      value: String(t.index),
      label: `${t.name || 'Tabela ' + (t.index + 1)}${t.page > 0 ? ' · página ' + t.page : ''} · ${formatCount(t.total_rows)} linhas`,
    })),
  );

  protected readonly headerOptions = computed<readonly HxOption[]>(() => {
    const table = this.table();
    const rows = this.rows();
    const options: HxOption[] = [{ value: '-1', label: 'O arquivo não tem linha de cabeçalho' }];
    const known = new Set(rows.map((row) => row.index));
    for (const row of rows) {
      const text = row.cells.filter((cell) => cell.trim() !== '').slice(0, 3).join(' | ');
      const detected = table !== null && row.index === table.header_row ? ' (detectada)' : '';
      options.push({ value: String(row.index), label: `Linha ${row.rowNumber}${detected}: ${text}` });
    }
    if (table && table.header_row >= 0 && !known.has(table.header_row)) {
      options.splice(1, 0, { value: String(table.header_row), label: 'Cabeçalho detectado pelo leitor' });
      known.add(table.header_row);
    }
    const current = this.draft().headerRow;
    if (current >= 0 && !known.has(current)) {
      options.push({ value: String(current), label: 'Linha salva no mapeamento, fora da amostra' });
    }
    return options;
  });

  protected readonly columnOptions = computed<readonly HxOption[]>(() =>
    this.headers().map((header, index) => ({ value: String(index), label: columnName(index, header) })),
  );

  protected readonly modeOptions = computed<readonly HxOption[]>(() =>
    (this.preview().amount_modes ?? []).map((mode) => ({ value: mode.key, label: mode.label })),
  );
  protected readonly modeHelp = computed(() => AMOUNT_MODE_HELP[this.draft().amountMode] ?? null);

  protected readonly notes = computed(() => ambiguityNotes(this.suggestion()));

  private readonly context = computed(() => {
    const table = this.table();
    return {
      target: this.ingestion().target,
      fields: this.fields(),
      columnCount: table ? columnCount(table) : 0,
      ambiguousDate: this.notes().date !== null,
      ambiguousDecimal: this.notes().decimal !== null,
    };
  });

  protected readonly problems = computed(() => validateMapping(this.draft(), this.context()));
  protected readonly fieldErrors = computed(() => problemsByField(this.problems()));
  protected readonly general = computed(() => {
    const shown = new Set([...this.visibleFields().map((field) => field.key), 'default_currency', 'default_kind', 'date_format', 'decimal_style']);
    return this.problems()
      .filter((p) => p.field === null || !shown.has(p.field))
      .map((p) => p.message);
  });

  protected readonly required = computed(() => requiredFields(this.draft(), this.context()));
  protected readonly visibleFields = computed(() => this.fields().filter((field) => fieldRelevant(field.key, this.draft())));
  protected readonly missing = computed(() => (this.suggestion()?.missing ?? []).map((field) => this.label()(field)));
  protected readonly dateAmbiguous = computed(() => this.notes().date !== null && this.draft().dateFormat === '');
  protected readonly decimalAmbiguous = computed(() => this.notes().decimal !== null && this.draft().decimalStyle === '');

  protected readonly hiddenSkips = computed(() => {
    const visible = new Set(this.rows().map((row) => row.index));
    return this.draft().skipRows.filter((index) => !visible.has(index)).length;
  });

  protected readonly dirty = computed(() => this.savedSignature() !== mappingSignature(this.draft()));
  protected readonly apiIssues = signal<readonly string[]>([]);

  constructor() {
    // O formulário parte do mapeamento salvo; sem ele, da sugestão; sem ela, em branco. Só é
    // refeito quando a pré-visualização muda (outra ingestão ou nova leitura), nunca a cada tecla.
    effect(() => {
      const preview = this.preview();
      untracked(() => this.start(preview));
    });
  }

  private start(preview: Preview): void {
    const fields = preview.fields ?? [];
    this.problem.set(null);
    if (preview.mapping) {
      const draft = pruneDraft(draftFromMapping(preview.mapping), fields);
      this.draft.set(draft);
      this.savedSignature.set(mappingSignature(draft));
      this.origin.set('saved');
    } else if (preview.suggestion) {
      this.draft.set(pruneDraft(draftFromSuggestion(preview.suggestion), fields));
      this.savedSignature.set(null);
      this.origin.set('suggestion');
    } else {
      const first = (preview.tables ?? [])[0];
      this.draft.set(emptyDraft(first ?? { index: 0, header_row: -1 }));
      this.savedSignature.set(null);
      this.origin.set('blank');
    }
  }

  protected ratio(value: number): string {
    return formatRatio(value, 0);
  }

  protected confidence(value: number): ReturnType<typeof confidenceAccent> {
    return confidenceAccent(value);
  }

  protected count(value: number): string {
    return formatCount(value);
  }

  protected toInt(text: string, fallback: number): number {
    const value = Number.parseInt(text, 10);
    return Number.isInteger(value) ? value : fallback;
  }

  protected patch(change: Partial<MappingDraft>): void {
    this.draft.update((draft) => ({ ...draft, ...change }));
  }

  protected setMode(value: string): void {
    this.patch({ amountMode: value as AmountMode });
  }

  protected setDate(value: string): void {
    this.patch({ dateFormat: value as DateFormat });
  }

  protected setDecimal(value: string): void {
    this.patch({ decimalStyle: value as DecimalStyle });
  }

  protected columnValue(field: string): string {
    const index = this.draft().columns[field];
    return index === undefined ? '' : String(index);
  }

  protected setField(field: string, value: string): void {
    this.draft.update((draft) => setColumn(draft, field, value === '' ? null : this.toInt(value, -1)));
  }

  protected mappedAt(column: number): readonly string[] {
    return this.byColumn().get(column) ?? [];
  }

  protected ignored(row: GridRow): boolean {
    const draft = this.draft();
    return row.index < draft.headerRow || draft.skipRows.includes(row.index);
  }

  protected toggleSkip(row: GridRow): void {
    this.draft.update((draft) => toggleSkipRow(draft, row.index));
  }

  protected clearHiddenSkips(): void {
    const visible = new Set(this.rows().map((row) => row.index));
    this.patch({ skipRows: this.draft().skipRows.filter((index) => visible.has(index)) });
  }

  protected hint(field: FieldInfo): string | null {
    const reason = this.origin() === 'suggestion' || field.key in this.draft().columns ? this.suggestion()?.reasons?.[field.key] : null;
    return reason?.trim() || field.description || null;
  }

  protected pickTable(value: string): void {
    const index = this.toInt(value, 0);
    const table = this.tables().find((t) => t.index === index);
    if (!table || index === this.draft().table) {
      return;
    }
    const suggestion = this.suggestion();
    const saved = this.preview().mapping;
    if (saved && saved.table === index) {
      this.draft.set(pruneDraft(draftFromMapping(saved), this.fields()));
      this.origin.set('saved');
    } else if (suggestion && suggestion.mapping.table === index) {
      this.draft.set(pruneDraft(draftFromSuggestion(suggestion), this.fields()));
      this.origin.set('suggestion');
    } else {
      // A sugestão vale só para a tabela em que foi calculada: outra tabela começa em branco.
      this.draft.set({ ...emptyDraft(table), amountMode: this.draft().amountMode });
      this.origin.set('blank');
    }
  }

  protected applySuggestion(): void {
    const suggestion = this.suggestion();
    if (suggestion) {
      this.draft.set(pruneDraft(draftFromSuggestion(suggestion), this.fields()));
      this.origin.set('suggestion');
    }
  }

  protected save(): void {
    this.persist(false);
  }

  /** Valida as linhas; se houver alteração não salva, salva antes (a validação usa o mapeamento salvo). */
  protected validate(): void {
    if (this.dirty()) {
      this.persist(true);
    } else {
      this.runValidate();
    }
  }

  private persist(thenValidate: boolean): void {
    if (this.busy() !== null || this.problems().length > 0) {
      return;
    }
    const draft = this.draft();
    this.busy.set(thenValidate ? 'validate' : 'save');
    this.problem.set(null);
    this.apiIssues.set([]);
    this.api.saveMapping(this.ingestion().id, mappingFromDraft(draft)).subscribe({
      next: (ingestion) => {
        this.savedSignature.set(mappingSignature(draft));
        this.origin.set('saved');
        this.busy.set(null);
        this.saved.emit(ingestion);
        if (thenValidate) {
          this.runValidate();
        }
      },
      error: (error: unknown) => this.fail(error),
    });
  }

  private runValidate(): void {
    if (this.busy() !== null) {
      return;
    }
    this.busy.set('validate');
    this.problem.set(null);
    this.apiIssues.set([]);
    this.api.validate(this.ingestion().id).subscribe({
      next: (ingestion) => {
        this.busy.set(null);
        this.validated.emit(ingestion);
      },
      error: (error: unknown) => this.fail(error),
    });
  }

  private fail(error: unknown): void {
    const problem = problemOf(error);
    const label = this.label();
    this.busy.set(null);
    this.problem.set(problem);
    // Mensagem do backend por campo; quando ela só repete o detalhe geral, não é listada de novo.
    this.apiIssues.set(
      issuesOf(error)
        .filter((issue) => issue.message !== '' && issue.message !== problem.detail)
        .map((issue) => (issue.field ? `${label(issue.field)}: ${issue.message}` : issue.message)),
    );
    if (problem.status === 409) {
      this.conflict.emit(problem);
    }
  }
}
