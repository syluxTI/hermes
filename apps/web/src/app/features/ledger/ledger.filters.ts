/**
 * Filtros das telas do razão: estado da tela ↔ query string ↔ parâmetros da API ↔ corpo de exportação.
 *
 * Tudo aqui é função pura. A listagem, o resumo e a exportação partem do mesmo mapa de parâmetros,
 * de modo que o arquivo exportado e os totais exibidos cobrem exatamente o recorte da tela.
 */
import { HxSort, absDecimal, formatDate } from '../../ui';
import {
  CurrencyTotals,
  DATE_FIELD_LABELS,
  DIRECTION_LABELS,
  Direction,
  DirectionTotals,
  FEE_TYPE_LABELS,
  KIND_LABELS,
  MovementSummary,
  RECONCILIATION_LABELS,
  SOURCE_KIND_LABELS,
  STATUS_LABELS,
  TransactionSummary,
} from './ledger.models';

/** Filtros de transações, espelhando `internal/ledger/txfilter` (mais `sort`, que é só da listagem). */
export const TX_FILTER_DEFAULTS = {
  client_id: '',
  company_id: '',
  financial_account_id: '',
  ingestion_id: '',
  date_field: 'occurred_at',
  date_from: '',
  date_to: '',
  direction: '',
  kind: '',
  status: '',
  reconciliation_status: '',
  source_kind: '',
  currency: '',
  min_amount: '',
  max_amount: '',
  q: '',
  has_fee: '',
  sort: '-occurred_at',
};
export type TxFilterState = typeof TX_FILTER_DEFAULTS;

/** Ordenações aceitas por `GET /transactions`. */
export const TX_SORTS = [
  '-occurred_at',
  'occurred_at',
  '-gross_amount',
  'gross_amount',
  '-competence_date',
  'competence_date',
] as const;

/**
 * Filtros de movimentações (`MovementFilterFromQuery`). `currency` e `source_kind` não são lidos
 * pela listagem; ficam no estado porque chegam no drilldown do dashboard, e a tela avisa quando a
 * API não os aplicou em vez de fingir que o recorte é o mesmo.
 */
export const MOVEMENT_FILTER_DEFAULTS = {
  client_id: '',
  company_id: '',
  financial_account_id: '',
  bank_statement_id: '',
  ingestion_id: '',
  direction: '',
  date_from: '',
  date_to: '',
  min_amount: '',
  max_amount: '',
  q: '',
  linked: '',
  currency: '',
  source_kind: '',
};
export type MovementFilterState = typeof MOVEMENT_FILTER_DEFAULTS;

export const STATEMENT_FILTER_DEFAULTS = {
  client_id: '',
  company_id: '',
  financial_account_id: '',
  date_from: '',
  date_to: '',
};
export type StatementFilterState = typeof STATEMENT_FILTER_DEFAULTS;

export type ExportType = 'transactions' | 'financial_movements' | 'payment_fees' | 'staging_records';

/** Chaves que cada tipo de relatório aceita — cópia de `allowedFilterKeys` em `reports/filters.go`. */
export const EXPORT_FILTER_KEYS: Readonly<Record<ExportType, readonly string[]>> = {
  transactions: [
    'client_id',
    'company_id',
    'financial_account_id',
    'ingestion_id',
    'date_field',
    'date_from',
    'date_to',
    'direction',
    'kind',
    'status',
    'reconciliation_status',
    'source_kind',
    'currency',
    'min_amount',
    'max_amount',
    'q',
    'has_fee',
  ],
  financial_movements: [
    'client_id',
    'company_id',
    'financial_account_id',
    'ingestion_id',
    'date_from',
    'date_to',
    'direction',
    'source_kind',
    'currency',
  ],
  payment_fees: [
    'client_id',
    'company_id',
    'financial_account_id',
    'ingestion_id',
    'date_from',
    'date_to',
    'direction',
    'currency',
    'fee_type',
  ],
  staging_records: ['client_id', 'company_id', 'ingestion_id', 'validation_status'],
};

/** Filtros que aceitam lista (na query string, separados por vírgula). */
const LIST_KEYS: readonly string[] = [
  'direction',
  'kind',
  'status',
  'reconciliation_status',
  'source_kind',
  'fee_type',
  'validation_status',
];
const BOOLEAN_KEYS: readonly string[] = ['has_fee', 'linked'];

export type FilterValue = string | boolean | readonly string[];
export type FilterMap = Readonly<Record<string, FilterValue>>;

export function splitList(value: string | null | undefined): string[] {
  const out: string[] = [];
  for (const part of (value ?? '').split(',')) {
    const item = part.trim();
    if (item !== '' && !out.includes(item)) {
      out.push(item);
    }
  }
  return out;
}

export function joinList(values: readonly string[]): string {
  return splitList(values.join(',')).join(',');
}

function nonEmpty(state: Readonly<Record<string, string>>, skip: readonly string[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [key, raw] of Object.entries(state)) {
    const text = raw.trim();
    if (text !== '' && !skip.includes(key)) {
      out[key] = text;
    }
  }
  return out;
}

/**
 * Filtros efetivos de transações, sem ordenação: é o que vai para o resumo e para a exportação.
 * `date_field` só entra quando há período, como no `Canonical` do backend — sem data ele não filtra nada.
 */
export function txFilterParams(state: TxFilterState): Record<string, string> {
  const out = nonEmpty(state, ['sort']);
  if (!('date_from' in out) && !('date_to' in out)) {
    delete out['date_field'];
  }
  return out;
}

/** Parâmetros de `GET /transactions`: os filtros efetivos mais a ordenação. */
export function txListParams(state: TxFilterState): Record<string, string> {
  const sort = (TX_SORTS as readonly string[]).includes(state.sort) ? state.sort : TX_FILTER_DEFAULTS.sort;
  return { ...txFilterParams(state), sort };
}

export function movementFilterParams(state: MovementFilterState): Record<string, string> {
  return nonEmpty(state, []);
}

export function statementFilterParams(state: StatementFilterState): Record<string, string> {
  return nonEmpty(state, []);
}

export function parseSort(raw: string): HxSort | null {
  return raw === '' ? null : { key: raw.replace(/^-/, ''), dir: raw.startsWith('-') ? 'desc' : 'asc' };
}

export function formatSort(sort: HxSort | null, fallback: string): string {
  return sort ? `${sort.dir === 'desc' ? '-' : ''}${sort.key}` : fallback;
}

export interface ExportPlan {
  /** Corpo `filters` de `POST /exports`. */
  readonly filters: Record<string, FilterValue>;
  /** Filtros ativos na tela que o tipo de relatório não aceita. Com algum aqui, não se exporta. */
  readonly unsupported: readonly string[];
}

/**
 * Converte os parâmetros da listagem no `filters` de `POST /exports`, sem acrescentar nem retirar
 * nada: listas viram array, booleanos viram booleano, o resto segue como texto. Filtro que o tipo
 * não aceita é devolvido em `unsupported` — nunca descartado em silêncio.
 */
export function exportPlan(type: ExportType, params: Readonly<Record<string, string>>): ExportPlan {
  const allowed = EXPORT_FILTER_KEYS[type];
  const filters: Record<string, FilterValue> = {};
  const unsupported: string[] = [];
  for (const key of Object.keys(params).sort()) {
    const text = params[key].trim();
    if (text === '') {
      continue;
    }
    if (!allowed.includes(key)) {
      unsupported.push(key);
      continue;
    }
    if (LIST_KEYS.includes(key)) {
      filters[key] = splitList(text);
    } else if (BOOLEAN_KEYS.includes(key) && (text === 'true' || text === 'false')) {
      filters[key] = text === 'true';
    } else {
      filters[key] = text;
    }
  }
  return { filters, unsupported };
}

/**
 * Filtros de um drilldown do dashboard (ou de `reports.filters`) → query params da tela de destino.
 * É o inverso de `exportPlan`: `exportPlan(tipo, filtersToQuery(f)).filters` devolve `f`.
 */
export function filtersToQuery(filters: Readonly<Record<string, unknown>> | null | undefined): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [key, value] of Object.entries(filters ?? {})) {
    if (Array.isArray(value)) {
      const joined = joinList(value.map(String));
      if (joined !== '') {
        out[key] = joined;
      }
    } else if (typeof value === 'boolean') {
      out[key] = value ? 'true' : 'false';
    } else if (typeof value === 'string' || typeof value === 'number') {
      const text = String(value).trim();
      if (text !== '') {
        out[key] = text;
      }
    }
  }
  return out;
}

/** Chaves enviadas que a API não devolveu em `meta.filters`: filtros que ela não aplicou. */
export function unappliedFilters(
  sent: Readonly<Record<string, string>>,
  applied: Readonly<Record<string, unknown>> | null | undefined,
): string[] {
  if (!applied) {
    return [];
  }
  return Object.keys(sent)
    .filter((key) => !(key in applied))
    .sort();
}

export const FILTER_LABELS: Readonly<Record<string, string>> = {
  client_id: 'Cliente',
  company_id: 'Empresa',
  financial_account_id: 'Conta',
  ingestion_id: 'Importação',
  bank_statement_id: 'Extrato',
  date_field: 'Campo de data',
  date_from: 'De',
  date_to: 'Até',
  direction: 'Sentido',
  kind: 'Tipo',
  status: 'Situação',
  reconciliation_status: 'Conciliação',
  source_kind: 'Origem',
  currency: 'Moeda',
  min_amount: 'Valor mínimo',
  max_amount: 'Valor máximo',
  q: 'Busca',
  has_fee: 'Taxa',
  linked: 'Vínculo com transação',
  fee_type: 'Tipo de taxa',
  validation_status: 'Situação de validação',
};

const VALUE_LABELS: Readonly<Record<string, Readonly<Record<string, string>>>> = {
  direction: DIRECTION_LABELS,
  kind: KIND_LABELS,
  status: STATUS_LABELS,
  reconciliation_status: RECONCILIATION_LABELS,
  source_kind: SOURCE_KIND_LABELS,
  date_field: DATE_FIELD_LABELS,
  fee_type: FEE_TYPE_LABELS,
  validation_status: {
    pending: 'Pendente',
    valid: 'Válida',
    warning: 'Com aviso',
    invalid: 'Inválida',
    duplicate: 'Duplicada',
  },
};

const FILTER_ORDER = Object.keys(FILTER_LABELS);

export interface FilterLine {
  readonly key: string;
  readonly label: string;
  readonly value: string;
}

/** Nomes de exibição por identificador (cliente, empresa, conta…), quando a tela os conhece. */
export type NameLookup = (key: string, id: string) => string | null;

function shortId(id: string): string {
  return id.length > 13 ? `${id.slice(0, 8)}…` : id;
}

/**
 * Filtros em forma legível, para o resumo da exportação e para o histórico de relatórios.
 * Aceita tanto a forma de query string quanto a canônica do backend (arrays e booleanos).
 */
export function describeFilters(
  filters: Readonly<Record<string, unknown>> | null | undefined,
  lookup: NameLookup = () => null,
): FilterLine[] {
  const query = filtersToQuery(filters);
  const keys = Object.keys(query).sort((a, b) => {
    const [ia, ib] = [FILTER_ORDER.indexOf(a), FILTER_ORDER.indexOf(b)];
    return (ia === -1 ? FILTER_ORDER.length : ia) - (ib === -1 ? FILTER_ORDER.length : ib) || a.localeCompare(b);
  });
  return keys.map((key) => {
    const raw = query[key];
    let value = raw;
    if (key.endsWith('_id')) {
      value = lookup(key, raw) ?? shortId(raw);
    } else if (key in VALUE_LABELS) {
      value = splitList(raw)
        .map((item) => VALUE_LABELS[key][item] ?? item)
        .join(', ');
    } else if (key === 'has_fee') {
      value = raw === 'true' ? 'Com taxa informada' : 'Sem taxa informada';
    } else if (key === 'linked') {
      value = raw === 'true' ? 'Vinculada a transação' : 'Sem transação vinculada';
    } else if (key === 'date_from' || key === 'date_to') {
      value = formatDate(raw, raw);
    }
    return { key, label: FILTER_LABELS[key] ?? key, value };
  });
}

export type KnownState = 'known' | 'partial' | 'unknown';

/**
 * Situação de uma soma anulável: sem nenhum valor conhecido é desconhecida (nunca zero);
 * conhecida em parte dos registros é parcial.
 */
export function knownState(amount: string | null | undefined, knownCount: number, count: number): KnownState {
  if (amount === null || amount === undefined || knownCount <= 0) {
    return 'unknown';
  }
  return knownCount < count ? 'partial' : 'known';
}

export interface TotalsComponent {
  readonly key: 'net' | 'fee' | 'tax' | 'discount';
  readonly label: string;
  readonly amount: string | null;
  readonly knownCount: number;
  readonly count: number;
  readonly state: KnownState;
  /** Texto que acompanha o valor: de quantos registros a soma é conhecida. */
  readonly note: string;
}

export interface TotalsRow {
  readonly currency: string;
  readonly direction: Direction;
  readonly label: string;
  readonly count: number;
  readonly gross: string;
  readonly components: readonly TotalsComponent[];
}

function component(
  key: TotalsComponent['key'],
  label: string,
  amount: string | null,
  knownCount: number,
  count: number,
): TotalsComponent {
  const state = knownState(amount, knownCount, count);
  const note =
    state === 'unknown'
      ? `desconhecido nos ${count} registro(s)`
      : state === 'partial'
        ? `soma parcial: conhecido em ${knownCount} de ${count}`
        : `conhecido nos ${count} registro(s)`;
  return { key, label, amount: state === 'unknown' ? null : amount, knownCount, count, state, note };
}

function totalsRow(currency: string, direction: Direction, totals: DirectionTotals): TotalsRow {
  return {
    currency,
    direction,
    label: direction === 'inflow' ? 'Entradas' : 'Saídas',
    count: totals.count,
    gross: totals.gross_amount,
    components: [
      component('net', 'Líquido', totals.net_amount, totals.net_amount_known_count, totals.count),
      component('fee', 'Taxas', totals.fee_amount, totals.fee_amount_known_count, totals.count),
      component('tax', 'Impostos', totals.tax_amount, totals.tax_amount_known_count, totals.count),
      component('discount', 'Descontos', totals.discount_amount, totals.discount_amount_known_count, totals.count),
    ],
  };
}

/**
 * Linhas da faixa de totais de `GET /transactions/summary`: uma por moeda e sentido existente.
 * Nada é somado aqui — nem entre moedas, nem entre sentidos, nem a partir da página carregada.
 */
export function transactionTotals(summary: TransactionSummary | null | undefined): TotalsRow[] {
  const rows: TotalsRow[] = [];
  for (const entry of summary?.totals ?? ([] as CurrencyTotals[])) {
    if (entry.inflow) {
      rows.push(totalsRow(entry.currency, 'inflow', entry.inflow));
    }
    if (entry.outflow) {
      rows.push(totalsRow(entry.currency, 'outflow', entry.outflow));
    }
  }
  return rows;
}

export interface MovementTotalsRow {
  readonly currency: string;
  readonly direction: Direction;
  readonly label: string;
  readonly count: number;
  readonly amount: string;
}

export function movementTotals(summary: MovementSummary | null | undefined): MovementTotalsRow[] {
  const rows: MovementTotalsRow[] = [];
  for (const entry of summary?.totals ?? []) {
    if (entry.inflow) {
      rows.push({ currency: entry.currency, direction: 'inflow', label: 'Entradas', ...entry.inflow });
    }
    if (entry.outflow) {
      rows.push({ currency: entry.currency, direction: 'outflow', label: 'Saídas', ...entry.outflow });
    }
  }
  return rows;
}

export interface SealView {
  readonly state: 'ok' | 'hot' | 'warn';
  readonly label: string;
  readonly detail: string;
  /** `true` quando o hash gravado não fecha com o conteúdo armazenado: alerta crítico. */
  readonly critical: boolean;
}

const INTEGRITY_METHODS: Readonly<Record<string, string>> = {
  canonical_json: 'JSON canônico (chaves ordenadas)',
  canonical_json_unescaped: 'JSON canônico sem escape de HTML',
  stored_text: 'texto armazenado',
};

/** Selo de integridade da prova de origem (`Source.integrity`). Valor desconhecido nunca vira "íntegro". */
export function integritySeal(integrity: string | null | undefined, method?: string | null): SealView {
  if (integrity === 'verified') {
    const how = method ? ` Conferido sobre: ${INTEGRITY_METHODS[method] ?? method}.` : '';
    return {
      state: 'ok',
      label: 'Integridade verificada',
      detail: `O SHA-256 recalculado do registro bruto armazenado coincide com o hash gravado na importação.${how}`,
      critical: false,
    };
  }
  if (integrity === 'mismatch') {
    return {
      state: 'hot',
      label: 'Integridade violada',
      detail:
        'O SHA-256 recalculado do registro bruto NÃO coincide com o hash gravado na importação. ' +
        'O conteúdo armazenado difere do que foi importado: trate este registro como não confiável e acione a administração.',
      critical: true,
    };
  }
  return {
    state: 'warn',
    label: 'Integridade não informada',
    detail: 'A API não informou o resultado da conferência de hash deste registro.',
    critical: false,
  };
}

export interface BalanceView {
  readonly state: 'ok' | 'hot' | 'neutral';
  readonly label: string;
  readonly detail: string;
  /** Diferença com sinal (informado − esperado), só quando divergente. */
  readonly difference: string | null;
  readonly differenceMagnitude: string | null;
}

/** Conferência de saldo do extrato (`balance_check`). Sem saldo informado não há conferência: nada é presumido. */
export function balanceView(check: {
  status: string;
  difference: string | null;
  reason: string | null;
} | null | undefined): BalanceView {
  if (check?.status === 'consistent') {
    return {
      state: 'ok',
      label: 'Saldo conferido',
      detail: 'O saldo final informado é igual a saldo inicial + entradas − saídas das movimentações importadas.',
      difference: null,
      differenceMagnitude: null,
    };
  }
  if (check?.status === 'divergent') {
    return {
      state: 'hot',
      label: 'Saldo divergente',
      detail:
        check.reason ??
        'O saldo final informado difere de saldo inicial + entradas − saídas das movimentações importadas.',
      difference: check.difference,
      differenceMagnitude: absDecimal(check.difference),
    };
  }
  return {
    state: 'neutral',
    label: 'Conferência indisponível',
    detail: check?.reason ?? 'A API não informou por que a conferência de saldo não pôde ser feita.',
    difference: null,
    differenceMagnitude: null,
  };
}
