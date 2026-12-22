/**
 * Lógica pura da análise de taxas: rótulos, formatação, query da API e linhas de exibição.
 *
 * Percentuais e valores chegam como `string` decimal e só são **formatados**: nenhuma função deste
 * arquivo usa `Number()`/`parseFloat` para fazer conta, e nada aqui soma linhas — muito menos de
 * moedas diferentes. `null` é desconhecido e vira travessão com explicação, nunca zero.
 */
import { AccentState, HxOption, formatMonth } from '../../ui';
import { FEE_TYPE_LABELS } from '../ledger/ledger.models';
import { FEE_GROUPINGS, FEE_TYPES, FeeAnalysisRow, FeeGrouping } from './fees.model';

export const UNKNOWN = '—';

type Labels = Readonly<Record<string, string>>;

/* ------------------------------------------------------------------ rótulos */

export const GROUP_LABELS: Readonly<Record<FeeGrouping, string>> = {
  account: 'Conta',
  provider: 'Provedor',
  fee_type: 'Tipo de taxa',
  modality: 'Modalidade',
  month: 'Mês',
};

export const GROUP_OPTIONS: readonly HxOption[] = FEE_GROUPINGS.map((value) => ({ value, label: GROUP_LABELS[value] }));

export const FEE_TYPE_OPTIONS: readonly HxOption[] = FEE_TYPES.map((value) => ({ value, label: FEE_TYPE_LABELS[value] ?? value }));

/**
 * Rótulos de `contracted_status`. "Sem base documental" é exatamente isso: falta localizar a base.
 * Não é cobrança indevida nem taxa contratada zero — por isso o estado visual é neutro.
 */
export const CONTRACTED_STATUS_LABELS: Labels = {
  complete: 'Comparação completa',
  partial: 'Comparação parcial',
  not_audited: 'Não auditado',
  no_documentary_basis: 'Sem base documental',
  unavailable: 'Comparação indisponível',
};

const CONTRACTED_STATUS_STATES: Readonly<Record<string, AccentState>> = {
  complete: 'ok',
  partial: 'cold',
  not_audited: 'neutral',
  no_documentary_basis: 'neutral',
  unavailable: 'neutral',
};

export function contractedStatusLabel(status: string | null | undefined): string {
  if (status === null || status === undefined || status === '') {
    return UNKNOWN;
  }
  return CONTRACTED_STATUS_LABELS[status] ?? status;
}

export const contractedStatusState = (status: string): AccentState => CONTRACTED_STATUS_STATES[status] ?? 'neutral';

/** Rótulos das definições que o servidor manda em `meta.definitions`. */
export const DEFINITION_LABELS: Labels = {
  effective_rate: 'Taxa efetiva',
  contracted_effective_rate: 'Taxa efetiva do subconjunto contratado',
  contracted_rate: 'Taxa contratada',
  no_basis: 'Sem base documental',
  not_audited: 'Não auditadas',
};

const DEFINITION_ORDER = ['effective_rate', 'contracted_effective_rate', 'contracted_rate', 'no_basis', 'not_audited'];

export interface DefinitionRow {
  readonly key: string;
  readonly label: string;
  readonly text: string;
}

/** Legenda a partir de `meta.definitions`: o texto é o do servidor; chave desconhecida aparece como veio. */
export function definitionRows(definitions: Readonly<Record<string, string>> | null | undefined): DefinitionRow[] {
  const entries = Object.entries(definitions ?? {}).filter(([, text]) => typeof text === 'string' && text.trim() !== '');
  const order = (key: string): number => {
    const index = DEFINITION_ORDER.indexOf(key);
    return index === -1 ? DEFINITION_ORDER.length : index;
  };
  return entries
    .sort(([a], [b]) => order(a) - order(b) || a.localeCompare(b))
    .map(([key, text]) => ({ key, label: DEFINITION_LABELS[key] ?? key, text }));
}

/* --------------------------------------------------------------- formatação */

function groupThousands(whole: string): string {
  return whole.replace(/\B(?=(\d{3})+(?!\d))/g, '.');
}

/**
 * Percentual em pontos percentuais (`"2.49000000"`) → `"2,49%"`. Trabalha no próprio texto, com
 * inteiros (`BigInt`), sem ponto flutuante: arredonda meio para cima em `scale` casas só para
 * exibir e mantém ao menos duas casas. `null`, vazio ou texto que não é decimal → travessão; nunca
 * `0%`.
 */
export function formatRate(raw: string | null | undefined, scale = 4): string {
  if (raw === null || raw === undefined) {
    return UNKNOWN;
  }
  const text = raw.trim();
  if (!/^-?\d+(\.\d+)?$/.test(text)) {
    return UNKNOWN;
  }
  const negative = text.startsWith('-');
  const [whole, fraction = ''] = text.replace('-', '').split('.');
  const padded = fraction.padEnd(scale + 1, '0');
  let units = BigInt(whole + padded.slice(0, scale));
  if (padded.charAt(scale) >= '5') {
    units += 1n;
  }
  const digits = units.toString().padStart(scale + 1, '0');
  const integer = digits.slice(0, digits.length - scale);
  let decimals = digits.slice(digits.length - scale);
  while (decimals.length > 2 && decimals.endsWith('0')) {
    decimals = decimals.slice(0, -1);
  }
  const sign = negative && units !== 0n ? '-' : '';
  return `${sign}${groupThousands(integer)}${decimals === '' ? '' : `,${decimals}`}%`;
}

/** Rótulo do grupo conforme o agrupamento. Chave ausente é "não informado", nunca um nome inventado. */
export function groupLabel(row: Pick<FeeAnalysisRow, 'group_key' | 'group_label'>, groupBy: string): string {
  const key = row.group_key?.trim() ?? '';
  const label = row.group_label?.trim() ?? '';
  if (key === '') {
    switch (groupBy) {
      case 'account':
        return 'Conta não informada';
      case 'provider':
        return 'Provedor não informado';
      case 'modality':
        return 'Modalidade não informada';
      case 'month':
        return 'Mês não informado';
      default:
        return 'Não informado';
    }
  }
  if (groupBy === 'fee_type') {
    return FEE_TYPE_LABELS[key] ?? key;
  }
  if (groupBy === 'month') {
    return formatMonth(key.slice(0, 7), key);
  }
  if (groupBy === 'account') {
    return label !== '' ? label : 'Conta sem nome';
  }
  return label !== '' ? label : key;
}

/* ---------------------------------------------------------------- consultas */

export const FILTER_DEFAULTS = {
  client_id: '',
  company_id: '',
  financial_account_id: '',
  provider_key: '',
  fee_type: '',
  date_from: '',
  date_to: '',
  group_by: 'provider',
};

export type FeeFilters = typeof FILTER_DEFAULTS;

const QUERY_KEYS = ['client_id', 'company_id', 'financial_account_id', 'provider_key', 'fee_type', 'date_from', 'date_to'] as const;

export function groupingOf(raw: string): FeeGrouping {
  return (FEE_GROUPINGS as readonly string[]).includes(raw) ? (raw as FeeGrouping) : 'provider';
}

/** Query de `GET /fees/analysis`: só filtros preenchidos e sempre um `group_by` válido. */
export function analysisQuery(filters: Readonly<Record<string, string>>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const key of QUERY_KEYS) {
    const text = (filters[key] ?? '').trim();
    if (text !== '') {
      out[key] = text;
    }
  }
  out['group_by'] = groupingOf(filters['group_by'] ?? '');
  return out;
}

/** Primeiro e último dia civil do mês de uma chave `AAAA-MM-DD` (conta de calendário, não de dinheiro). */
export function monthRange(key: string): { from: string; to: string } | null {
  const match = /^(\d{4})-(\d{2})/.exec(key);
  if (!match) {
    return null;
  }
  const year = parseInt(match[1], 10);
  const month = parseInt(match[2], 10);
  if (month < 1 || month > 12) {
    return null;
  }
  const last = new Date(Date.UTC(year, month, 0)).getUTCDate();
  return { from: `${match[1]}-${match[2]}-01`, to: `${match[1]}-${match[2]}-${String(last).padStart(2, '0')}` };
}

/**
 * Query params do link da linha para os achados de auditoria (`/auditorias`).
 *
 * Só existe link quando os filtros de `GET /findings` conseguem reproduzir **exatamente** o recorte
 * da linha: agrupamento por tipo de taxa (`fee_type`) ou por mês (`date_from`/`date_to`). A lista de
 * achados não filtra por conta, provedor nem modalidade — nesses agrupamentos, e em grupo sem chave,
 * não há link (ele mostraria um conjunto maior que o da linha). O mesmo vale quando a análise está
 * filtrada por conta ou provedor.
 */
export function auditQuery(
  row: Pick<FeeAnalysisRow, 'group_key'>,
  groupBy: string,
  filters: Readonly<Record<string, string>>,
): Record<string, string> | null {
  const key = row.group_key?.trim() ?? '';
  if (key === '' || (filters['financial_account_id'] ?? '') !== '' || (filters['provider_key'] ?? '').trim() !== '') {
    return null;
  }
  const out: Record<string, string> = {};
  for (const name of ['client_id', 'company_id', 'fee_type', 'date_from', 'date_to']) {
    const text = (filters[name] ?? '').trim();
    if (text !== '') {
      out[name] = text;
    }
  }
  if (groupBy === 'fee_type') {
    out['fee_type'] = key;
    return out;
  }
  if (groupBy === 'month') {
    const range = monthRange(key);
    if (!range) {
      return null;
    }
    // O recorte do mês nunca alarga o período já filtrado (datas civis comparam como texto).
    out['date_from'] = out['date_from'] && out['date_from'] > range.from ? out['date_from'] : range.from;
    out['date_to'] = out['date_to'] && out['date_to'] < range.to ? out['date_to'] : range.to;
    return out;
  }
  return null;
}

/* ------------------------------------------------------------------- linhas */

export interface FeeRowView {
  readonly key: string;
  readonly label: string;
  readonly row: FeeAnalysisRow;
  readonly effectiveRate: string;
  readonly effectiveRateReason: string | null;
  readonly contractedEffectiveRate: string;
  readonly contractedRate: string;
  /** Por que a comparação com o contratado não existe; `null` quando existe. */
  readonly contractedReason: string | null;
  readonly statusLabel: string;
  readonly statusState: AccentState;
  readonly statusReason: string;
  readonly auditQuery: Record<string, string> | null;
}

const NO_BASE_REASON = 'Nenhuma cobrança do grupo tem valor-base conhecido na mesma moeda: a taxa efetiva não pode ser calculada.';

function contractedAbsence(row: FeeAnalysisRow): string {
  const reason = row.contracted_status_reason?.trim() ?? '';
  if (reason !== '') {
    return reason;
  }
  return row.contracted_count > 0
    ? 'O subconjunto com taxa contratada validada não tem valor-base conhecido: não há taxa a comparar.'
    : 'Nenhuma cobrança do grupo tem taxa contratada validada.';
}

/**
 * Uma linha de exibição por linha da API (grupo × moeda), na ordem em que o servidor mandou. Não há
 * linha de total: o servidor não devolve subtotal e a tela não soma nada.
 */
export function feeRows(
  rows: readonly FeeAnalysisRow[] | null | undefined,
  groupBy: string,
  filters: Readonly<Record<string, string>>,
): FeeRowView[] {
  return (rows ?? []).map((row, index) => {
    const comparable = row.contracted_rate !== null && row.contracted_effective_rate !== null;
    return {
      key: `${row.group_key ?? ''}|${row.currency}|${index}`,
      label: groupLabel(row, groupBy),
      row,
      effectiveRate: formatRate(row.effective_rate),
      effectiveRateReason: row.effective_rate === null ? NO_BASE_REASON : null,
      contractedEffectiveRate: formatRate(row.contracted_effective_rate),
      contractedRate: formatRate(row.contracted_rate),
      contractedReason: comparable ? null : contractedAbsence(row),
      statusLabel: contractedStatusLabel(row.contracted_status),
      statusState: contractedStatusState(row.contracted_status),
      statusReason: row.contracted_status_reason?.trim() ?? '',
      auditQuery: auditQuery(row, groupBy, filters),
    };
  });
}

/** Moedas distintas presentes nas linhas, em ordem alfabética (para o aviso de multi-moeda). */
export function currenciesOf(rows: readonly FeeAnalysisRow[] | null | undefined): string[] {
  return [...new Set((rows ?? []).map((row) => row.currency))].sort((a, b) => a.localeCompare(b));
}
