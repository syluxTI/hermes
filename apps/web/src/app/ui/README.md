# Biblioteca `ui/` · guia de uso

Guia prático para montar telas do Hermes. A autoridade visual é `DESIGN_SYSTEM.md`; a revisão visual de
tudo o que está aqui fica em `/catalogo` (os dois temas, todos os estados).

Os exemplos de código abaixo foram compilados com `ngc` contra a biblioteca antes de entrar neste
arquivo. Os caminhos de import supõem um arquivo em `src/app/features/<tela>/`. Nomes de campo dos
tipos de exemplo (`Transaction`, `ActivityLog`, `Company`) são ilustrativos: confirme com o contrato
da rota que você consome.

## Regras que valem para toda tela

1. **Importe tudo de `'../../ui'`** (componentes, diretivas e também os utilitários de `core/format`,
   reexportados) e a camada de API de `'../../core/api'`. Exceção: código do bundle inicial
   (`app.ts`, interceptors) importa arquivo a arquivo para não arrastar a biblioteca inteira.
2. **Dinheiro é `string`.** Nunca `Number()`, `parseFloat` ou `+valor` para somar, comparar ou
   exibir. Use `addDecimal`, `subDecimal`, `sumDecimals`, `compareDecimal`, `isZeroDecimal`,
   `formatMoney` e `<hx-money>`. `toChartNumber` existe só para geometria de gráfico.
3. **Desconhecido é `null`, nunca zero.** `<hx-money [value]="null">` e `formatMoney(null)` mostram
   travessão; a aritmética propaga o desconhecido. Sem dado → `<hx-empty>` com o motivo.
4. **Nenhuma cor literal.** Só tokens (`var(--fg)`, `var(--line)`, `color-mix(in srgb, var(--fg) 10%, transparent)`).
   Acentos (`--ok`, `--warn`, `--hot`, `--cold`) só em pontos pequenos de estado.
5. **Toda tela tem carregando, vazio, erro, desabilitado e foco por teclado.** `HxDataTable`,
   `HxTimeline` e os gráficos já trazem esses estados: basta ligar `loading` e `error`.
6. **Erro de API** passa por `problemOf(error)` (`core/api`): `detail` pronto em português e
   `fields` por campo. 403 já gera toast global; 401 irrecuperável já volta ao login. Não repita.
7. Estilo de componente tem orçamento de 4 kB: prefira as classes globais (`.stack`, `.cluster`,
   `.form-grid`, `.field`, `.alert`, `.tag`, `.mono`, `.micro`, `.eyebrow`, `.sr-only`, `a.btn`).
8. Movimento só por `MotionService`; a cortina de página (`hx-curtain`) e o cursor (`hx-cursor`) já são do shell.

## Tela de lista: filtros + tabela + cursor

`routeFilters` guarda os filtros na URL; `cursorList` pagina por cursor, cancela a requisição
anterior e nunca duplica linha; `HxDataTable` em `serverSide` só exibe (busca, ordenação e paginação
ficam com o servidor); `HxLoadMore` é o rodapé.

```ts
import { Component, computed, effect, inject } from '@angular/core';
import { Router } from '@angular/router';

import { ApiService, Collection, cursorList, problemMessage } from '../../core/api';
import { LEDGER_TABS } from '../../core/modules/modules.registry';
import {
  HxBadge,
  HxCard,
  HxCell,
  HxColumn,
  HxDataTable,
  HxDateRange,
  HxFilterBar,
  HxLoadMore,
  HxMenu,
  HxMenuItem,
  HxMoney,
  HxOption,
  HxPageHeader,
  HxPermission,
  HxRowActions,
  HxSearch,
  HxSelect,
  HxSort,
  HxTabs,
  ToastService,
  formatDate,
  formatMoney,
  routeFilters,
} from '../../ui';

interface Transaction {
  id: string;
  occurred_at: string;
  description: string;
  direction: 'inflow' | 'outflow';
  gross_amount: string;
  net_amount: string | null; // null = desconhecido
  currency: string;
  status: string;
}

@Component({
  selector: 'app-transactions',
  imports: [
    HxPageHeader, HxTabs, HxCard, HxFilterBar, HxSearch, HxSelect, HxDateRange, HxDataTable, HxCell,
    HxRowActions, HxMenu, HxMoney, HxBadge, HxLoadMore, HxPermission,
  ],
  template: `
    <hx-page-header eyebrow="Dados" title="Transações">
      <button *hxPermission="'reports.export'" type="button" class="ghost compact" (click)="export()">Exportar CSV</button>
    </hx-page-header>
    <hx-tabs [tabs]="tabs" aria-label="Dados financeiros" />

    <hx-card>
      <hx-filter-bar [activeCount]="filters.activeCount()" [busy]="list.loading()" (cleared)="filters.reset()">
        <hx-search [value]="filters.value().q" (valueChange)="filters.set({ q: $event })" placeholder="Buscar descrição" />
        <hx-select label="Sentido" [options]="directions" placeholder="Todos"
                   [value]="filters.value().direction" (valueChange)="filters.set({ direction: $event })" />
        <hx-date-range #range [from]="filters.value().date_from" [to]="filters.value().date_to"
                       (fromChange)="filters.set({ date_from: $event })" (toChange)="filters.set({ date_to: $event })" />
      </hx-filter-bar>

      <hx-data-table
        [columns]="columns" [rows]="list.items()" [rowKey]="rowKey"
        [serverSide]="true" [sort]="sort()" (sortChange)="onSort($event)"
        [loading]="list.loading()" [error]="list.error()?.detail ?? null"
        [clickable]="true" (rowClick)="open($event)"
        emptyLabel="Nenhuma transação" emptyMessage="Nenhuma transação corresponde aos filtros aplicados."
      >
        <ng-template hxCell="gross_amount" [hxCellOf]="list.items()" let-row>
          <hx-money [value]="row.gross_amount" [currency]="row.currency" />
        </ng-template>
        <ng-template hxCell="net_amount" [hxCellOf]="list.items()" let-row>
          <hx-money [value]="row.net_amount" [currency]="row.currency" absentReason="Líquido não informado pela origem" />
        </ng-template>
        <ng-template hxCell="status" [hxCellOf]="list.items()" let-row>
          <hx-badge [label]="row.status" />
        </ng-template>
        <ng-template hxRowActions [hxRowActionsOf]="list.items()" let-row>
          <hx-menu [items]="rowActions" (picked)="onAction($event, row)" />
        </ng-template>
      </hx-data-table>

      <hx-load-more
        [count]="list.items().length" [hasMore]="list.hasMore()" [loading]="list.loadingMore()"
        [error]="list.moreError()?.detail ?? null" noun="transação(ões)" (more)="list.loadMore()"
      />
    </hx-card>
  `,
})
export class TransactionsExample {
  private readonly api = inject(ApiService);
  private readonly router = inject(Router);
  private readonly toast = inject(ToastService);

  protected readonly tabs = LEDGER_TABS;

  // Filtros vivem na URL (?q=…&direction=…): recarregar ou compartilhar o link preserva a consulta.
  protected readonly filters = routeFilters({ q: '', direction: '', date_from: '', date_to: '', sort: '-occurred_at' });

  protected readonly list = cursorList<Transaction, Record<string, string>>((params, cursor) =>
    this.api.get<Collection<Transaction>>('/transactions', { ...params, cursor, limit: 50 }),
  );

  protected readonly sort = computed<HxSort | null>(() => {
    const raw = this.filters.value().sort;
    return raw === '' ? null : { key: raw.replace(/^-/, ''), dir: raw.startsWith('-') ? 'desc' : 'asc' };
  });

  protected readonly directions: readonly HxOption[] = [
    { value: 'inflow', label: 'Entradas' },
    { value: 'outflow', label: 'Saídas' },
  ];

  protected readonly columns: readonly HxColumn<Transaction>[] = [
    { key: 'occurred_at', label: 'Data', sortable: true, mono: true, value: (t) => formatDate(t.occurred_at) },
    { key: 'description', label: 'Descrição', value: (t) => t.description },
    { key: 'gross_amount', label: 'Bruto', align: 'right', sortable: true, value: (t) => formatMoney(t.gross_amount) },
    { key: 'net_amount', label: 'Líquido', align: 'right', value: (t) => formatMoney(t.net_amount) },
    { key: 'status', label: 'Situação', value: (t) => t.status },
  ];

  protected readonly rowActions: readonly HxMenuItem[] = [
    { key: 'source', label: 'Ver origem' },
    { key: 'edit', label: 'Editar', permission: 'transactions.write' },
  ];

  protected readonly rowKey = (t: Transaction): string => t.id;

  constructor() {
    // Toda mudança de filtro (inclusive voltar/avançar do navegador) recarrega do início e cancela a anterior.
    effect(() => this.list.reload(this.filters.params()));
  }

  protected onSort(sort: HxSort | null): void {
    this.filters.set({ sort: sort ? `${sort.dir === 'desc' ? '-' : ''}${sort.key}` : '' });
  }

  protected open(row: Transaction): void {
    void this.router.navigate(['/transacoes', row.id]);
  }

  protected onAction(action: string, row: Transaction): void {
    void this.router.navigate(['/transacoes', row.id], { queryParams: { aba: action } });
  }

  protected export(): void {
    // A exportação recebe exatamente os mesmos parâmetros da listagem.
    this.api.downloadAndSave('/transactions/export', { ...this.filters.params(), format: 'csv' }, 'transacoes.csv').subscribe({
      next: () => this.toast.push('Exportação concluída.', 'ok'),
      error: (error: unknown) => this.toast.push(problemMessage(error), 'hot'),
    });
  }
}
```

Notas:

- `filters.params()` devolve só os filtros não vazios, prontos para a API. `ApiService` ainda descarta
  `null`/`undefined`/`''` e junta arrays por vírgula.
- `list.error()` é falha da primeira página (a tabela mostra o erro); `list.moreError()` é falha do
  "carregar mais" (os itens ficam). `list.isEmpty()` distingue "vazio" de "ainda não carregou".
- `list.envelope()` dá acesso a chaves irmãs de `data` (ex.: `summary` do staging); `list.meta()`, ao `meta`.
- Célula rica precisa de `[hxCellOf]="linhas"` só para tipar `let-row`. A coluna continua exigindo
  `value` (texto), usado por leitor de tela e pelo modo local.
- Sem `serverSide`, a tabela filtra, ordena e pagina localmente (uso da tela de usuários).

## Tela de detalhe

`apiResource` embrulha o `rxResource` do Angular: recarrega quando o parâmetro muda e cancela a
requisição anterior.

```ts
import { Component, computed, inject, input } from '@angular/core';

import { ApiService, Collection, apiResource } from '../../core/api';
import {
  HxBreadcrumb,
  HxCard,
  HxCrumb,
  HxEmpty,
  HxError,
  HxJsonView,
  HxKeyValue,
  HxKeyValueItem,
  HxKeyValueRow,
  HxMoney,
  HxPageHeader,
  HxSkeleton,
  HxTimeline,
  HxTimelineEvent,
  formatDateTime,
} from '../../ui';

interface Transaction {
  id: string;
  description: string;
  occurred_at: string;
  gross_amount: string;
  fee_amount: string | null;
  currency: string;
  raw_record_id: string;
}

interface ActivityLog {
  id: string;
  created_at: string;
  actor_name: string | null;
  action: string;
  before: unknown;
  after: unknown;
}

@Component({
  selector: 'app-transaction-detail',
  imports: [
    HxBreadcrumb, HxPageHeader, HxCard, HxKeyValue, HxKeyValueRow, HxMoney, HxTimeline, HxJsonView,
    HxSkeleton, HxError, HxEmpty,
  ],
  template: `
    <hx-breadcrumb [items]="crumbs()" />

    @if (tx.loading()) {
      <hx-skeleton [count]="5" />
    } @else if (tx.error(); as problem) {
      <hx-error [title]="problem.title" [detail]="problem.detail">
        <button type="button" class="ghost compact" (click)="tx.reload()">Tentar de novo</button>
      </hx-error>
    } @else if (tx.value(); as t) {
      <hx-page-header eyebrow="Transação" [title]="t.description" />
      <hx-card>
        <hx-key-value [items]="facts()" [columns]="3">
          <hx-kv label="Bruto"><hx-money [value]="t.gross_amount" [currency]="t.currency" /></hx-kv>
          <hx-kv label="Taxa"><hx-money [value]="t.fee_amount" [currency]="t.currency" absentReason="Taxa não informada pela origem" /></hx-kv>
        </hx-key-value>
      </hx-card>

      <hx-card>
        @if (source.value(); as raw) {
          <hx-json-view [value]="raw" label="raw_record · payload de origem" [expandDepth]="2" />
        } @else if (source.error(); as problem) {
          <hx-error [detail]="problem.detail" />
        } @else {
          <hx-skeleton [count]="3" />
        }
      </hx-card>

      <hx-card>
        <hx-timeline [events]="events()" [loading]="timeline.loading()" [error]="timeline.error()?.detail ?? null"
                     emptyMessage="Nenhuma alteração registrada para esta transação." />
      </hx-card>
    } @else {
      <hx-empty label="Transação não encontrada" message="O registro não existe ou está fora do seu escopo." />
    }
  `,
})
export class TransactionDetailExample {
  private readonly api = inject(ApiService);

  /** Vem do parâmetro de rota `:id` (withComponentInputBinding já está ligado). */
  readonly id = input.required<string>();

  protected readonly tx = apiResource({
    params: () => this.id(),
    load: (id) => this.api.get<Transaction>(`/transactions/${id}`),
  });

  protected readonly source = apiResource({
    params: () => this.id(),
    load: (id) => this.api.get<unknown>(`/transactions/${id}/source`),
  });

  protected readonly timeline = apiResource({
    params: () => this.id(),
    load: (id) => this.api.get<Collection<ActivityLog>>(`/transactions/${id}/timeline`),
  });

  protected readonly crumbs = computed<readonly HxCrumb[]>(() => [
    { label: 'Transações', route: '/transacoes' },
    { label: this.tx.value()?.description ?? 'Detalhe' },
  ]);

  protected readonly facts = computed<readonly HxKeyValueItem[]>(() => {
    const t = this.tx.value();
    return t
      ? [
          { label: 'Identificador', value: t.id, mono: true, copy: true },
          { label: 'Ocorrida em', value: formatDateTime(t.occurred_at) },
          { label: 'Registro de origem', value: t.raw_record_id, mono: true, copy: true },
        ]
      : [];
  });

  protected readonly events = computed<readonly HxTimelineEvent[]>(() =>
    (this.timeline.value()?.data ?? []).map((log) => ({
      id: log.id,
      at: log.created_at,
      actor: log.actor_name,
      action: log.action,
      data: { before: log.before, after: log.after },
    })),
  );
}
```

## Formulário com validação e erro de API por campo

O padrão é **Signals**: cada controle expõe `[(value)]` (`model()`), recebe `error` como texto
pronto e não usa `ControlValueAccessor`/`FormsModule`. Validação de tela é `computed`; erro de API
vem de `problemOf(error).fields`.

```ts
import { Component, computed, inject, output, signal } from '@angular/core';

import { ApiProblem, ApiService, newIdempotencyKey, problemOf } from '../../core/api';
import {
  HxField,
  HxModal,
  HxMoneyInput,
  HxOption,
  HxSelect,
  HxTaxIdInput,
  ToastService,
  isValidTaxId,
} from '../../ui';

interface Company {
  id: string;
  legal_name: string;
}

@Component({
  selector: 'app-company-form',
  imports: [HxModal, HxField, HxTaxIdInput, HxSelect, HxMoneyInput],
  template: `
    <hx-modal title="Nova empresa" (closed)="closed.emit()">
      <form class="stack" (submit)="save($event)" novalidate>
        <hx-field label="Razão social" [(value)]="legalName" [required]="true" [maxlength]="200"
                  [error]="shown('legal_name', legalNameError())" />
        <hx-tax-id-input #tax label="CNPJ" kind="cnpj" [(value)]="taxId" [required]="true" [error]="apiError('tax_id')" />
        <hx-select label="Regime tributário" [options]="regimes" [(value)]="regime" placeholder="Não informado"
                   [error]="apiError('tax_regime')" />
        <hx-money-input #capital label="Capital social" [(value)]="shareCapital" [error]="apiError('share_capital')"
                        hint="Deixe em branco se não souber: vazio é desconhecido, não zero." />

        @if (problem(); as p) {
          @if (!hasFieldErrors()) {
            <p class="alert" role="alert">{{ p.detail }}</p>
          }
        }

        <div class="cluster">
          <button type="button" class="ghost" (click)="closed.emit()">Cancelar</button>
          <button type="submit" class="primary" [disabled]="saving() || tax.invalid() || capital.invalid()">
            {{ saving() ? 'Salvando…' : 'Salvar' }}
          </button>
        </div>
      </form>
    </hx-modal>
  `,
})
export class CompanyFormExample {
  private readonly api = inject(ApiService);
  private readonly toast = inject(ToastService);

  readonly closed = output<void>();
  readonly saved = output<Company>();

  protected readonly legalName = signal('');
  protected readonly taxId = signal(''); // sem máscara
  protected readonly regime = signal('');
  protected readonly shareCapital = signal<string | null>(null); // "1234.560000" ou null

  protected readonly saving = signal(false);
  protected readonly submitted = signal(false);
  protected readonly problem = signal<ApiProblem | null>(null);
  // A mesma chave em todas as tentativas deste formulário: reenviar após falha de rede não duplica.
  private readonly idempotencyKey = newIdempotencyKey();

  protected readonly regimes: readonly HxOption[] = [
    { value: 'simples', label: 'Simples Nacional' },
    { value: 'presumido', label: 'Lucro presumido' },
    { value: 'real', label: 'Lucro real' },
  ];

  // Validação de tela = computed sobre os signals.
  protected readonly legalNameError = computed(() => (this.legalName().trim() === '' ? 'Informe a razão social.' : null));
  protected readonly valid = computed(() => this.legalNameError() === null && isValidTaxId(this.taxId()));
  protected readonly hasFieldErrors = computed(() => Object.keys(this.problem()?.fields ?? {}).length > 0);

  /** Erro de API do campo; some assim que o formulário é reenviado. */
  protected apiError(field: string): string | null {
    return this.problem()?.fields[field] ?? null;
  }

  /** Erro local só depois da primeira tentativa de envio; erro de API tem precedência. */
  protected shown(field: string, local: string | null): string | null {
    return this.apiError(field) ?? (this.submitted() ? local : null);
  }

  protected save(event: Event): void {
    event.preventDefault();
    this.submitted.set(true);
    if (!this.valid() || this.saving()) {
      return;
    }
    this.saving.set(true);
    this.problem.set(null);
    this.api
      .post<Company>(
        '/companies',
        {
          legal_name: this.legalName().trim(),
          tax_id: this.taxId(),
          tax_regime: this.regime() || null,
          share_capital: this.shareCapital(), // string decimal ou null — nunca number
        },
        { idempotencyKey: this.idempotencyKey },
      )
      .subscribe({
        next: (company) => {
          this.saving.set(false);
          this.toast.push('Empresa criada.', 'ok');
          this.saved.emit(company);
        },
        error: (error: unknown) => {
          this.saving.set(false);
          this.problem.set(problemOf(error)); // 422 → fields['tax_id'] = 'CNPJ inválido.' etc.
        },
      });
  }
}
```

Controles disponíveis: `hx-field` (texto, e-mail, senha, número, data, `multiline`), `hx-select`,
`hx-date-range`, `hx-money-input`, `hx-tax-id-input`, `hx-search`, `hx-segmented`, `hx-checkbox`,
`hx-toggle`. `HxMoneyInput`, `HxTaxIdInput` e `HxDateRange` expõem `invalid()` — leia por referência de
template (`#capital`, `capital.invalid()`).

## Dinheiro, datas, documentos, gráficos, permissões e envio de arquivo

```ts
import { Component, computed, inject, signal } from '@angular/core';

import { ApiService, UploadEvent, problemMessage } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import {
  BreakdownItem,
  ChartSeries,
  HxBarChart,
  HxBreakdown,
  HxDropzone,
  HxKpi,
  HxLineChart,
  HxMoney,
  HxPermission,
  HxProgress,
  addDecimal,
  compareDecimal,
  formatBytes,
  formatDate,
  formatDateTime,
  formatMoney,
  formatMonth,
  formatRelative,
  formatTaxId,
  isZeroDecimal,
  subDecimal,
  sumDecimals,
  todayCivil,
} from '../../ui';

interface MonthlyPoint {
  month: string; // "2026-11"
  gross: string | null;
  net: string | null;
}

@Component({
  selector: 'app-misc-example',
  imports: [HxMoney, HxKpi, HxBarChart, HxLineChart, HxBreakdown, HxDropzone, HxProgress, HxPermission],
  template: `
    <!-- Dinheiro: sempre string; null/undefined vira travessão com explicação, nunca 0,00 -->
    <hx-money [value]="gross()" currency="BRL" />
    <hx-money [value]="fee()" absentReason="Taxa não informada pela adquirente" />
    <hx-money [value]="gross()" [scale]="6" />
    <span class="mono">{{ netLabel() }}</span>

    <!-- KPI: value é texto já formatado; null mostra o motivo da ausência -->
    <hx-kpi label="Receita bruta" [value]="grossKpi()" caption="competência nov/2026" absentReason="nenhuma transação no período" />

    <!-- Gráficos: uma moeda por instância; sem série → vazio embutido, nunca eixo com zeros -->
    <hx-bar-chart title="Bruto × líquido" [series]="series()" [categories]="categories()" currency="BRL"
                  mode="grouped" [loading]="loading()" [error]="error()" />
    <hx-line-chart title="Evolução" [series]="series()" [categories]="categories()" [area]="true" />
    <hx-breakdown title="Taxas por instituição" [items]="fees()" sort="desc"
                  emptyMessage="Nenhuma taxa registrada no período filtrado." />

    <!-- Permissão: esconde o que o papel não pode fazer (o backend continua sendo a autoridade) -->
    <ng-container *hxPermission="'ingestion.import'">
      <hx-dropzone (picked)="upload($event)" [disabled]="progress() !== null" />
    </ng-container>
    @if (progress() !== null) {
      <hx-progress [value]="progress() ?? 0" label="Enviando" />
    }
  `,
})
export class MiscExample {
  private readonly api = inject(ApiService);
  private readonly auth = inject(AuthService);

  protected readonly gross = signal<string | null>('1234.565000');
  protected readonly fee = signal<string | null>(null);
  protected readonly points = signal<readonly MonthlyPoint[]>([]);
  protected readonly fees = signal<readonly BreakdownItem[]>([]);
  protected readonly loading = signal(false);
  protected readonly error = signal<string | null>(null);
  protected readonly progress = signal<number | null>(null);

  // Aritmética exata em string; desconhecido se propaga (bruto − taxa desconhecida = desconhecido).
  protected readonly net = computed(() => subDecimal(this.gross(), this.fee()));
  protected readonly netLabel = computed(() => formatMoney(this.net(), { currency: 'BRL' })); // "—" enquanto a taxa for null
  protected readonly grossKpi = computed(() => (this.gross() === null ? null : formatMoney(this.gross(), { currency: 'BRL' })));

  protected readonly total = computed(() => sumDecimals(this.points().map((p) => p.gross))); // null se lista vazia ou parcela desconhecida
  protected readonly grew = computed(() => compareDecimal(this.total(), '0') === 1);
  protected readonly nothing = computed(() => isZeroDecimal(this.total())); // false para desconhecido
  protected readonly doubled = computed(() => addDecimal(this.gross(), this.gross()));

  protected readonly categories = computed(() => this.points().map((p) => formatMonth(p.month)));
  protected readonly series = computed<readonly ChartSeries[]>(() => [
    { key: 'gross', label: 'Bruto', values: this.points().map((p) => p.gross) },
    { key: 'net', label: 'Líquido', values: this.points().map((p) => p.net) },
  ]);

  protected readonly canCommit = computed(() => this.auth.principal()?.permissions.includes('ingestion.commit') ?? false);

  // Datas e documentos
  protected readonly samples = [
    formatDate('2026-12-01'), // 01/12/2026 (data civil: sem fuso)
    formatDateTime('2026-12-02T01:30:00Z'), // 01/12/2026 22:30 (America/Sao_Paulo)
    formatRelative('2026-12-22T11:57:00Z'), // há 3 min
    todayCivil(), // AAAA-MM-DD para enviar à API
    formatTaxId('12ABC34501DE35'), // 12.ABC.345/01DE-35
    formatBytes(1536), // 1,5 KB
  ];

  protected upload(files: readonly File[]): void {
    const form = new FormData();
    form.set('company_id', 'uuid-da-empresa');
    form.set('target', 'transactions');
    files.forEach((file) => form.append('files', file));
    this.progress.set(0);
    this.api.upload<{ data: unknown[] }>('/ingestions', form).subscribe({
      next: (event: UploadEvent<{ data: unknown[] }>) => {
        if (event.kind === 'progress') {
          this.progress.set(event.percent ?? 0);
        } else {
          this.progress.set(null);
        }
      },
      error: (error: unknown) => {
        this.progress.set(null);
        this.error.set(problemMessage(error));
      },
    });
  }
}
```

Permissões: `*hxPermission="'x.y'"` no template; `inject(AuthService).can('x.y')` no código; itens de
`HxMenu` e abas de `HxTabs` aceitam `permission` e somem sozinhos. Rota protegida é assunto de
`app.routes.ts` (`data: { permission }`), ligado pelo coordenador.

Abas do núcleo financeiro: `<hx-tabs [tabs]="LEDGER_TABS" />` (`core/modules/modules.registry`) em
Contas, Transações, Movimentações e Extratos — a nav trata as quatro rotas como o módulo "Contas".

## Estados, superfícies e avisos

| Preciso de… | Use |
|---|---|
| Carregando | `<hx-skeleton [count]="4" />`, ou `loading` do componente |
| Vazio com motivo | `<hx-empty label="…" message="…">` (aceita um botão projetado) |
| Erro com ação | `<hx-error [title] [detail]><button …>Tentar de novo</button></hx-error>` |
| Confirmação | `<hx-confirm message="…" [irreversible]="true" (confirmed) (cancelled) />` |
| Modal / painel lateral | `<hx-modal title>` (ações em `<div slot="actions">`) · `<hx-drawer title>` |
| Aviso passageiro | `inject(ToastService).push('texto', 'ok' | 'warn' | 'hot' | 'cold' | 'neutral')` |
| Estado textual | `<hx-badge label state>` (chip) · `<hx-status label state>` (ponto + rótulo) |
| Copiar hash/id | `<hx-copy [value]="sha" [truncate]="17" />` |
| Passos de um fluxo | `<hx-stepper [steps] [current]>` |
| Cursor com rótulo | atributo `data-cursor-label="abrir"` no elemento interativo |
| Transição de página | nada a fazer na tela: `<hx-curtain>` do shell toca a cortina de cinco faixas a cada troca de caminho |

## Referência rápida de formatação (`core/format`, reexportado por `ui`)

| Função | Resultado |
|---|---|
| `formatMoney('1234.565')` | `1.234,57` (meio para cima, só na exibição) · opções `{ scale, currency, sign, unknown }` |
| `formatMoneyFull(v, 'BRL')` | `BRL 1.234,565000` (6 casas armazenadas) |
| `parseMoneyInput('1.234,56')` | `'1234.560000'` · vazio → `null` · inválido → `undefined` |
| `percentOf(parte, total)` | `'32,5%'` exato, ou `null` sem total |
| `formatDate` · `formatDateTime` · `formatTime` · `formatRelative` · `formatMonth` | pt-BR, fuso `America/Sao_Paulo` |
| `todayCivil()` · `toCivilDate(date)` · `addCivilDays` · `isCivilDate` | datas civis `AAAA-MM-DD` para envio |
| `formatTaxId` · `isValidCpf` · `isValidCnpj` · `isValidTaxId` · `maskTaxId` · `cleanTaxId` | CPF e CNPJ, inclusive alfanumérico |
| `formatBytes` · `formatCount` · `formatRatio` | `1,5 MB` · `12.345` · `93,1%` |
