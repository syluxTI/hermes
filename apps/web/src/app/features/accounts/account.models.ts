import { AccentState, ChartSeries, HxOption, compareDecimal, formatDate, isCivilDate } from '../../ui';
import { charCount, directionLabel, optionalText } from '../clients/shared';

/** Contratos de `services/api/internal/accounts` e de `ledger/balance.go`, `movements.go`, `transactions.go`. */

export interface Account {
  id: string;
  client_id: string;
  company_id: string;
  company_name: string;
  kind: string;
  display_name: string;
  institution_name: string;
  institution_code: string | null;
  branch: string | null;
  /** A API só devolve o número mascarado; o número em claro nunca volta. */
  account_number_masked: string | null;
  currency: string;
  opening_balance: string | null;
  opening_balance_date: string | null;
  status: string;
  integration_id: string | null;
  created_at: string;
  updated_at: string;
}

const ACCOUNT_KIND: Readonly<Record<string, string>> = {
  bank_account: 'Conta bancária',
  payment_gateway: 'Gateway de pagamento',
  acquirer: 'Adquirente',
  wallet: 'Carteira digital',
  internal: 'Conta interna',
};

export const ACCOUNT_KIND_OPTIONS: readonly HxOption[] = Object.entries(ACCOUNT_KIND).map(([value, label]) => ({
  value,
  label,
}));

export function accountKindLabel(kind: string): string {
  return ACCOUNT_KIND[kind] ?? kind;
}

const ACCOUNT_STATUS: Readonly<Record<string, { label: string; state: AccentState }>> = {
  active: { label: 'Ativa', state: 'ok' },
  inactive: { label: 'Inativa', state: 'warn' },
  closed: { label: 'Encerrada', state: 'neutral' },
};

export const ACCOUNT_STATUS_OPTIONS: readonly HxOption[] = Object.entries(ACCOUNT_STATUS).map(([value, item]) => ({
  value,
  label: item.label,
}));

export function accountStatusLabel(status: string): string {
  return ACCOUNT_STATUS[status]?.label ?? status;
}

export function accountStatusState(status: string): AccentState {
  return ACCOUNT_STATUS[status]?.state ?? 'neutral';
}

export const OPENING_BALANCE_NOTE =
  'O saldo inicial é opcional. Sem ele, nenhum saldo é presumido: a conta só exibe saldos informados por extratos e ' +
  'movimentações. Se informar, indique também a data a que o saldo se refere.';

/* ---------- Formulário ---------- */

/** O que fazer com o número da conta na edição. Na criação vale sempre `replace` (com campo opcional). */
export type NumberMode = 'keep' | 'replace' | 'remove';

export interface AccountDraft {
  companyId: string;
  kind: string;
  displayName: string;
  institutionName: string;
  institutionCode: string;
  branch: string;
  numberMode: NumberMode;
  /** Digitado agora; nunca é preenchido a partir da API. */
  accountNumber: string;
  currency: string;
  /** String decimal canônica do `HxMoneyInput`, ou `null` (não informado). */
  openingBalance: string | null;
  openingBalanceDate: string;
  status: string;
}

export function accountDraftOf(account: Account): AccountDraft {
  return {
    companyId: account.company_id,
    kind: account.kind,
    displayName: account.display_name,
    institutionName: account.institution_name,
    institutionCode: account.institution_code ?? '',
    branch: account.branch ?? '',
    numberMode: 'keep',
    accountNumber: '',
    currency: account.currency,
    openingBalance: account.opening_balance,
    openingBalanceDate: account.opening_balance_date ?? '',
    status: account.status,
  };
}

const SHORT_CODE = /^[0-9A-Za-z .\-/]{1,20}$/;
const ACCOUNT_NUMBER = /^[0-9A-Za-z][0-9A-Za-z .\-/]{0,33}$/;
const SHORT_CODE_MESSAGE = 'Até 20 caracteres entre letras, dígitos, espaço, ponto, hífen e barra.';

/** Validação de tela com as chaves de campo da API. `original` presente = edição. */
export function accountDraftErrors(draft: AccountDraft, original: Account | null): Record<string, string> {
  const errors: Record<string, string> = {};
  if (draft.companyId === '') {
    errors['company_id'] = 'Escolha a empresa titular da conta.';
  }
  if (draft.kind === '') {
    errors['kind'] = 'Escolha o tipo da conta.';
  }
  const required: readonly [string, string, string][] = [
    ['display_name', draft.displayName, 'Informe o nome de exibição.'],
    ['institution_name', draft.institutionName, 'Informe a instituição.'],
  ];
  for (const [field, value, message] of required) {
    const text = value.trim();
    if (text === '') {
      errors[field] = message;
    } else if (charCount(text) > 200) {
      errors[field] = 'Aceita até 200 caracteres.';
    }
  }
  const institutionCode = draft.institutionCode.trim();
  if (institutionCode !== '' && !SHORT_CODE.test(institutionCode)) {
    errors['institution_code'] = SHORT_CODE_MESSAGE;
  }
  const branch = draft.branch.trim();
  if (branch !== '' && !SHORT_CODE.test(branch)) {
    errors['branch'] = SHORT_CODE_MESSAGE;
  }
  const number = draft.accountNumber.trim();
  const typing = original === null || draft.numberMode === 'replace';
  if (typing) {
    if (original !== null && number === '') {
      errors['account_number'] = 'Informe o novo número ou escolha manter o atual.';
    } else if (number !== '' && !ACCOUNT_NUMBER.test(number)) {
      errors['account_number'] = 'Até 34 caracteres entre letras, dígitos, espaço, ponto, hífen e barra.';
    }
  }
  if (!/^[A-Za-z]{3}$/.test(draft.currency.trim())) {
    errors['currency'] = 'Informe o código ISO 4217 de três letras (ex.: BRL).';
  }
  const date = draft.openingBalanceDate.trim();
  if (date !== '' && !isCivilDate(date)) {
    errors['opening_balance_date'] = 'Data inválida.';
  }
  // Os dois andam juntos: saldo sem data não tem ponto de partida; data sem saldo não informa nada.
  if (draft.openingBalance !== null && date === '') {
    errors['opening_balance_date'] = 'Informe a data a que o saldo inicial se refere.';
  } else if (draft.openingBalance === null && date !== '') {
    errors['opening_balance'] = 'Informe o saldo inicial ou apague a data.';
  }
  if (draft.status === '') {
    errors['status'] = 'Escolha a situação.';
  }
  return errors;
}

export interface AccountCreateBody {
  company_id: string;
  kind: string;
  display_name: string;
  institution_name: string;
  institution_code: string | null;
  branch: string | null;
  account_number: string | null;
  currency: string;
  opening_balance: string | null;
  opening_balance_date: string | null;
  status: string;
}

export function accountCreateBody(draft: AccountDraft): AccountCreateBody {
  return {
    company_id: draft.companyId,
    kind: draft.kind,
    display_name: draft.displayName.trim(),
    institution_name: draft.institutionName.trim(),
    institution_code: optionalText(draft.institutionCode),
    branch: optionalText(draft.branch),
    account_number: optionalText(draft.accountNumber),
    currency: draft.currency.trim().toUpperCase(),
    opening_balance: draft.openingBalance,
    opening_balance_date: optionalText(draft.openingBalanceDate),
    status: draft.status,
  };
}

export type AccountPatchBody = Partial<AccountCreateBody>;

function sameDecimal(a: string | null, b: string | null): boolean {
  return a === null || b === null ? a === b : compareDecimal(a, b) === 0;
}

/**
 * Corpo do PATCH: só o que mudou; opcional esvaziado vai como `null`.
 * Número da conta: `keep` omite a chave (o servidor preserva o cifrado), `replace` envia o novo
 * número e `remove` envia `null` (o servidor apaga o número e a máscara).
 */
export function accountPatchBody(original: Account, draft: AccountDraft): AccountPatchBody {
  const next = accountCreateBody(draft);
  const patch: AccountPatchBody = {};
  if (next.company_id !== original.company_id) {
    patch.company_id = next.company_id;
  }
  if (next.kind !== original.kind) {
    patch.kind = next.kind;
  }
  if (next.display_name !== original.display_name) {
    patch.display_name = next.display_name;
  }
  if (next.institution_name !== original.institution_name) {
    patch.institution_name = next.institution_name;
  }
  if (next.institution_code !== original.institution_code) {
    patch.institution_code = next.institution_code;
  }
  if (next.branch !== original.branch) {
    patch.branch = next.branch;
  }
  if (next.currency !== original.currency) {
    patch.currency = next.currency;
  }
  if (!sameDecimal(next.opening_balance, original.opening_balance)) {
    patch.opening_balance = next.opening_balance;
  }
  if (next.opening_balance_date !== original.opening_balance_date) {
    patch.opening_balance_date = next.opening_balance_date;
  }
  if (next.status !== original.status) {
    patch.status = next.status;
  }
  if (draft.numberMode === 'replace') {
    patch.account_number = next.account_number;
  } else if (draft.numberMode === 'remove') {
    patch.account_number = null;
  }
  return patch;
}

/* ---------- Histórico de saldo ---------- */

export interface BalancePoint {
  date: string;
  balance: string;
  currency: string;
  source: string;
  as_of: string | null;
}

export interface BalanceHistory {
  data: BalancePoint[];
  meta: {
    financial_account_id: string;
    currency: string;
    granularity: string;
    date_from: string | null;
    date_to: string | null;
    timezone: string;
    unreliable_dates?: string[];
    data_completeness: { status: 'informed' | 'computed' | 'unavailable' | string; reason: string | null };
  };
}

const BALANCE_SOURCE: Readonly<Record<string, string>> = {
  movement: 'Saldo informado na movimentação',
  statement_closing: 'Saldo final de extrato',
  statement_opening: 'Saldo inicial de extrato',
  computed: 'Calculado (saldo inicial + movimentações)',
};

export function balanceSourceLabel(source: string): string {
  return BALANCE_SOURCE[source] ?? source;
}

export const BALANCE_FILTER_DEFAULTS = { date_from: '', date_to: '', granularity: 'day' };

export const GRANULARITY_OPTIONS: readonly HxOption[] = [
  { value: 'day', label: 'Dia' },
  { value: 'month', label: 'Mês' },
];

export interface BalanceChart {
  readonly categories: readonly string[];
  readonly series: readonly ChartSeries[];
}

/** Um ponto por saldo devolvido, na ordem da API. Dia sem saldo não vira ponto (nem zero). */
export function balanceChart(history: BalanceHistory | undefined): BalanceChart {
  const points = history?.data ?? [];
  return {
    categories: points.map((p) => formatDate(p.date)),
    series: points.length > 0 ? [{ key: 'balance', label: 'Saldo ao fim do dia', values: points.map((p) => p.balance) }] : [],
  };
}

export type BalanceView = 'unavailable' | 'computed' | 'informed';

export function balanceView(history: BalanceHistory): BalanceView {
  const status = history.meta.data_completeness.status;
  if (status === 'unavailable' || history.data.length === 0) {
    return 'unavailable';
  }
  return status === 'computed' ? 'computed' : 'informed';
}

/* ---------- Resumos por moeda e sentido ---------- */

interface DirectionAmount {
  count: number;
  amount: string;
}

export interface MovementSummary {
  count: number;
  totals: { currency: string; count: number; inflow: DirectionAmount | null; outflow: DirectionAmount | null }[];
}

interface DirectionGross {
  count: number;
  gross_amount: string;
}

export interface TransactionSummary {
  count: number;
  totals: { currency: string; count: number; inflow: DirectionGross | null; outflow: DirectionGross | null }[];
}

export interface SummaryRow {
  readonly key: string;
  readonly currency: string;
  readonly direction: string;
  readonly directionLabel: string;
  readonly count: number;
  readonly amount: string;
}

function summaryRows<D>(
  totals: readonly { currency: string; inflow: D | null; outflow: D | null }[],
  read: (item: D) => { count: number; amount: string },
): SummaryRow[] {
  const rows: SummaryRow[] = [];
  for (const total of totals) {
    for (const direction of ['inflow', 'outflow'] as const) {
      const item = total[direction];
      // Sentido ausente = nenhum lançamento naquele sentido: a linha não existe (não é zero inventado).
      if (item) {
        rows.push({
          key: `${total.currency}|${direction}`,
          currency: total.currency,
          direction,
          directionLabel: directionLabel(direction),
          ...read(item),
        });
      }
    }
  }
  return rows;
}

/** Uma linha por (moeda, sentido); entradas e saídas nunca são compensadas e moedas nunca somadas. */
export function movementSummaryRows(summary: MovementSummary | undefined): SummaryRow[] {
  return summaryRows(summary?.totals ?? [], (item) => ({ count: item.count, amount: item.amount }));
}

export function transactionSummaryRows(summary: TransactionSummary | undefined): SummaryRow[] {
  return summaryRows(summary?.totals ?? [], (item) => ({ count: item.count, amount: item.gross_amount }));
}
