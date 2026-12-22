/**
 * Dashboard executivo (`services/api/internal/dashboard`): formatos da API e a leitura que a tela faz deles.
 *
 * Regras que estas funções garantem (BR-110 a BR-115): sem registro é vazio, nunca zero; `amount`
 * nulo com registros é desconhecido; `known_count < record_count` é soma parcial; indicador de fase
 * futura é indisponível com o motivo; moedas nunca se misturam; período sem registro é lacuna.
 */
import { BreakdownItem, ChartSeries, addCivilDays, formatCount, formatDate, formatMoney, formatMonth, isCivilDate } from '../../ui';
import { filtersToQuery } from '../ledger/ledger.filters';

export interface DashValue {
  currency: string;
  amount: string | null;
  record_count: number;
  known_count: number;
}

export interface Drilldown {
  resource: string;
  filters: Record<string, unknown>;
  amount_field: string;
}

export interface DashComponent {
  key: string;
  label: string;
  values: DashValue[];
  drilldown: Drilldown | null;
}

export interface Indicator {
  key: string;
  label: string;
  definition: string;
  available: boolean;
  values: DashValue[];
  reason: string | null;
  drilldown: Drilldown | null;
  components: DashComponent[];
}

export interface DashMeta {
  period: { from: string | null; to: string | null; date_field: string };
  filters: Record<string, unknown>;
  timezone: string;
  generated_at: string;
  last_data_at: string | null;
  data_completeness: { status: string; reasons: string[] };
}

export interface Summary {
  indicators: Indicator[];
  meta: DashMeta;
}

export interface Point {
  x: string | null;
  label: string | null;
  amount: string | null;
  record_count: number;
  known_count: number;
}

export interface Series {
  key: string;
  label: string;
  currency: string;
  points: Point[];
}

export interface Chart {
  key: string;
  label: string;
  definition: string;
  kind: string;
  available: boolean;
  reason: string | null;
  granularity: string | null;
  series: Series[];
  truncated: boolean;
  meta: DashMeta;
}

export const DASHBOARD_DEFAULTS = {
  client_id: '',
  company_id: '',
  financial_account_id: '',
  date_from: '',
  date_to: '',
  currency: '',
  granularity: '',
};
export type DashboardFilterState = typeof DASHBOARD_DEFAULTS;

/** Parâmetros de `GET /dashboard/summary` e dos gráficos: os filtros da tela, sem a granularidade. */
export function dashboardParams(state: DashboardFilterState): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [key, raw] of Object.entries(state)) {
    if (key !== 'granularity' && raw.trim() !== '') {
      out[key] = raw.trim();
    }
  }
  return out;
}

export type ValueKind = 'known' | 'partial' | 'unknown';

export interface ValueView {
  readonly currency: string;
  readonly kind: ValueKind;
  /** Texto do valor, com a moeda; `null` quando desconhecido (a tela mostra travessão e o motivo). */
  readonly text: string | null;
  readonly amount: string | null;
  readonly recordCount: number;
  readonly knownCount: number;
  /** De quantos registros o número é feito, e se a soma é parcial ou desconhecida. */
  readonly note: string;
}

function plural(count: number): string {
  return count === 1 ? '1 registro' : `${formatCount(count)} registros`;
}

/** Lê um valor de indicador: conhecido, soma parcial ou desconhecido — este último nunca vira zero. */
export function interpretValue(value: DashValue): ValueView {
  const base = { currency: value.currency, recordCount: value.record_count, knownCount: value.known_count };
  if (value.amount === null || value.known_count <= 0) {
    return {
      ...base,
      kind: 'unknown',
      text: null,
      amount: null,
      note: `valor desconhecido nos ${plural(value.record_count)}: a origem não o informou`,
    };
  }
  const text = `${value.currency} ${formatMoney(value.amount)}`;
  if (value.known_count < value.record_count) {
    return {
      ...base,
      kind: 'partial',
      text,
      amount: value.amount,
      note: `soma parcial: valor conhecido em ${formatCount(value.known_count)} de ${plural(value.record_count)}`,
    };
  }
  return { ...base, kind: 'known', text, amount: value.amount, note: plural(value.record_count) };
}

export interface DrillLink {
  readonly route: string;
  readonly queryParams: Record<string, string>;
}

const DRILL_ROUTES: Readonly<Record<string, string>> = {
  transactions: '/transacoes',
  financial_movements: '/movimentacoes',
};

/**
 * Link para os registros que compõem um número (BR-113). Com `currency`, o link leva só aos
 * registros daquela moeda — o total exibido na tela de destino reproduz o valor do cartão.
 */
export function drillLink(drilldown: Drilldown | null | undefined, currency?: string): DrillLink | null {
  const route = drilldown ? DRILL_ROUTES[drilldown.resource] : undefined;
  if (!drilldown || !route) {
    return null;
  }
  const queryParams = filtersToQuery(drilldown.filters);
  if (currency && !('currency' in queryParams)) {
    queryParams['currency'] = currency;
  }
  return { route, queryParams };
}

export interface ValueLine extends ValueView {
  readonly link: DrillLink | null;
}

export interface ComponentView {
  readonly key: string;
  readonly label: string;
  readonly values: readonly ValueLine[];
}

export type IndicatorKind = 'unavailable' | 'empty' | 'values';

export interface IndicatorView {
  readonly key: string;
  readonly label: string;
  readonly definition: string;
  readonly kind: IndicatorKind;
  /** Por que não há número: motivo da indisponibilidade ou do vazio. */
  readonly reason: string | null;
  readonly values: readonly ValueLine[];
  /** Parcelas de indicador composto (taxas, impostos): o drilldown é de cada parcela. */
  readonly components: readonly ComponentView[];
}

export const EMPTY_INDICATOR_REASON = 'nenhum registro compõe este indicador no recorte';

/** Lê um indicador: indisponível (com motivo) × vazio × com valores por moeda. */
export function interpretIndicator(indicator: Indicator): IndicatorView {
  const base = { key: indicator.key, label: indicator.label, definition: indicator.definition };
  if (!indicator.available) {
    return {
      ...base,
      kind: 'unavailable',
      reason: indicator.reason ?? 'Indisponível: a API não informou o motivo.',
      values: [],
      components: [],
    };
  }
  const values = indicator.values ?? [];
  if (values.length === 0) {
    return { ...base, kind: 'empty', reason: EMPTY_INDICATOR_REASON, values: [], components: [] };
  }
  const components = (indicator.components ?? [])
    .filter((part) => (part.values ?? []).length > 0)
    .map((part) => ({
      key: part.key,
      label: part.label,
      values: part.values.map((value) => ({ ...interpretValue(value), link: drillLink(part.drilldown, value.currency) })),
    }));
  return {
    ...base,
    kind: 'values',
    reason: null,
    values: values.map((value) => ({ ...interpretValue(value), link: drillLink(indicator.drilldown, value.currency) })),
    components,
  };
}

export type ShortcutKey = 'this_month' | 'last_month' | 'last_90' | 'this_year';

export const PERIOD_SHORTCUTS: readonly { key: ShortcutKey; label: string }[] = [
  { key: 'this_month', label: 'Mês atual' },
  { key: 'last_month', label: 'Mês anterior' },
  { key: 'last_90', label: 'Últimos 90 dias' },
  { key: 'this_year', label: 'Ano' },
];

function pad(value: number): string {
  return String(value).padStart(2, '0');
}

function monthRange(year: number, month: number): { date_from: string; date_to: string } {
  const last = new Date(Date.UTC(year, month, 0)).getUTCDate();
  return { date_from: `${year}-${pad(month)}-01`, date_to: `${year}-${pad(month)}-${pad(last)}` };
}

/** Período de um atalho, em datas civis inclusivas, a partir de "hoje" no fuso da instância. */
export function periodShortcut(key: ShortcutKey, today: string): { date_from: string; date_to: string } {
  const [year, month] = today.split('-').map(Number);
  switch (key) {
    case 'this_month':
      return monthRange(year, month);
    case 'last_month':
      return month === 1 ? monthRange(year - 1, 12) : monthRange(year, month - 1);
    case 'last_90':
      return { date_from: addCivilDays(today, -89) ?? today, date_to: today };
    case 'this_year':
      return { date_from: `${year}-01-01`, date_to: `${year}-12-31` };
  }
}

export function activeShortcut(from: string, to: string, today: string): ShortcutKey | null {
  for (const { key } of PERIOD_SHORTCUTS) {
    const range = periodShortcut(key, today);
    if (range.date_from === from && range.date_to === to) {
      return key;
    }
  }
  return null;
}

const MAX_BUCKETS = 500;

function nextBucket(current: string, granularity: string): string | null {
  if (granularity === 'month') {
    const [year, month] = current.split('-').map(Number);
    return month === 12 ? `${year + 1}-01-01` : `${year}-${pad(month + 1)}-01`;
  }
  return addCivilDays(current, granularity === 'week' ? 7 : 1);
}

/**
 * Todos os períodos entre o primeiro e o último ponto, inclusive os que a API não devolveu por não
 * terem registro. Eles entram no eixo para que a lacuna fique visível — sem valor, nunca com zero.
 */
export function timeBuckets(xs: readonly string[], granularity: string): string[] {
  const known = [...new Set(xs.filter((x) => isCivilDate(x)))].sort();
  if (known.length === 0) {
    return [];
  }
  const out: string[] = [];
  const last = known[known.length - 1];
  let cursor: string | null = known[0];
  while (cursor !== null && cursor <= last && out.length < MAX_BUCKETS) {
    out.push(cursor);
    cursor = nextBucket(cursor, granularity);
  }
  // Um ponto fora da grade esperada (granularidade desconhecida) não pode sumir do eixo.
  for (const x of known) {
    if (!out.includes(x)) {
      out.push(x);
    }
  }
  return out.sort();
}

export function bucketLabel(x: string, granularity: string): string {
  if (granularity === 'month') {
    return formatMonth(x);
  }
  const date = formatDate(x);
  return granularity === 'week' ? `sem. ${date.slice(0, 5)}/${date.slice(8)}` : date;
}

export interface ChartPanel {
  readonly currency: string;
  readonly categories: readonly string[];
  /** Uma série por medida; posição sem ponto é `null` (lacuna). */
  readonly series: readonly ChartSeries[];
  /** Composição, para gráfico de categoria com uma única série. */
  readonly breakdown: readonly BreakdownItem[];
  /** Avisos de leitura: lacunas e somas parciais. */
  readonly notes: readonly string[];
}

function currenciesOf(series: readonly Series[]): string[] {
  return [...new Set(series.map((s) => s.currency))].sort();
}

function partialNotes(series: readonly Series[]): string[] {
  const notes: string[] = [];
  for (const s of series) {
    const unknown = s.points.filter((p) => p.amount === null).length;
    const partial = s.points.filter((p) => p.amount !== null && p.known_count < p.record_count).length;
    if (partial > 0) {
      notes.push(`${s.label}: soma parcial em ${partial} ponto(s) — valor conhecido só em parte dos registros.`);
    }
    if (unknown > 0) {
      notes.push(`${s.label}: valor desconhecido em ${unknown} ponto(s) com registros — exibido como lacuna, não como zero.`);
    }
  }
  return notes;
}

/**
 * Série temporal → um painel por moeda (moedas nunca dividem o mesmo eixo). Período sem ponto fica
 * `null`: o gráfico mostra a falha na série em vez de um zero que a API nunca afirmou.
 */
export function timePanels(chart: Pick<Chart, 'series' | 'granularity'>): ChartPanel[] {
  const granularity = chart.granularity ?? 'day';
  return currenciesOf(chart.series).map((currency) => {
    const own = chart.series.filter((s) => s.currency === currency);
    const buckets = timeBuckets(own.flatMap((s) => s.points.map((p) => p.x ?? '')), granularity);
    const series = own.map((s) => {
      const byX = new Map(s.points.map((p) => [p.x ?? '', p.amount]));
      return { key: s.key, label: s.label, values: buckets.map((x) => byX.get(x) ?? null) };
    });
    const withData = new Set(own.flatMap((s) => s.points.map((p) => p.x ?? '')));
    const gaps = buckets.filter((x) => !withData.has(x)).length;
    const notes = partialNotes(own);
    if (gaps > 0) {
      notes.push(`${gaps} período(s) sem nenhum registro no intervalo: aparecem como lacuna, não como zero.`);
    }
    return { currency, categories: buckets.map((x) => bucketLabel(x, granularity)), series, breakdown: [], notes };
  });
}

const NO_CATEGORY = 'Sem categoria informada';

/** Série por categoria → um painel por moeda. Com uma série só, vira composição (`HxBreakdown`). */
export function categoryPanels(chart: Pick<Chart, 'series'>): ChartPanel[] {
  return currenciesOf(chart.series).map((currency) => {
    const own = chart.series.filter((s) => s.currency === currency);
    const keys: string[] = [];
    const labels = new Map<string, string>();
    for (const s of own) {
      for (const p of s.points) {
        const key = p.x ?? '';
        if (!labels.has(key)) {
          keys.push(key);
          labels.set(key, p.label ?? NO_CATEGORY);
        }
      }
    }
    const series = own.map((s) => {
      const byKey = new Map(s.points.map((p) => [p.x ?? '', p.amount]));
      return { key: s.key, label: s.label, values: keys.map((key) => byKey.get(key) ?? null) };
    });
    const breakdown =
      own.length === 1
        ? own[0].points.map((p) => ({
            label: p.label ?? NO_CATEGORY,
            value: p.amount,
            hint:
              p.amount !== null && p.known_count < p.record_count
                ? `soma parcial: conhecido em ${formatCount(p.known_count)} de ${plural(p.record_count)}`
                : plural(p.record_count),
          }))
        : [];
    return { currency, categories: keys.map((key) => labels.get(key) ?? NO_CATEGORY), series, breakdown, notes: partialNotes(own) };
  });
}

export const GRANULARITY_LABELS: Readonly<Record<string, string>> = {
  day: 'por dia',
  week: 'por semana',
  month: 'por mês',
};

/** Gráficos calculáveis nesta fase e a forma de desenhar cada um. */
export const CHARTS: readonly { key: string; draw: 'bar' | 'line' | 'category'; time: boolean }[] = [
  { key: 'cash_flow', draw: 'bar', time: true },
  { key: 'gross_vs_net', draw: 'line', time: true },
  { key: 'bank_movements', draw: 'bar', time: true },
  { key: 'fees_by_account', draw: 'category', time: false },
  { key: 'expenses_by_kind', draw: 'category', time: false },
  { key: 'by_client', draw: 'category', time: false },
  { key: 'by_company', draw: 'category', time: false },
];

/** Gráficos que dependem de fases futuras: a API os devolve indisponíveis, com o motivo. */
export const FUTURE_CHARTS: readonly string[] = ['divergences', 'audits', 'recovery', 'recurring_losses'];
