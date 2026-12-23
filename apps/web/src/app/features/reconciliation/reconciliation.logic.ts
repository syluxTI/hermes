/**
 * Lógica pura das telas de conciliação: rótulos, agrupamentos, comparação campo a campo,
 * validação e tradução de erros. Nada aqui toca HTTP nem Angular (além de tipos).
 *
 * Dinheiro e confiança chegam como `string` decimal e só são formatados para exibição: nenhuma
 * função deste arquivo usa `Number()`/`parseFloat` para fazer conta.
 */
import { HttpErrorResponse } from '@angular/common/http';

import { ApiProblem } from '../../core/api';
import {
  AccentState,
  HxOption,
  HxTimelineEvent,
  cleanTaxId,
  compareDecimal,
  formatCount,
  formatDate,
  formatDateTime,
  formatMoney,
  formatTaxId,
  isCivilDate,
} from '../../ui';
import {
  AccountTotal,
  CRITERION_KEYS,
  Candidate,
  CreateRunBody,
  Criterion,
  ITEM_STATUSES,
  Item,
  ItemDetail,
  ManualMatchBody,
  ReconciliationEvent,
  RecordKind,
  RecordRef,
  Ruleset,
  Run,
  RunCounts,
  SUMMARY_STATUSES,
  StatusTotal,
} from './reconciliation.model';

export const UNKNOWN = '—';
export const POLL_INTERVAL_MS = 2500;
export const MIN_JUSTIFICATION = 5;
export const MAX_JUSTIFICATION = 2000;
/** Limite do período de uma execução (`MaxPeriodDays` no backend). */
export const MAX_PERIOD_DAYS = 366;

type Labels = Readonly<Record<string, string>>;

function labelIn(labels: Labels, key: string | null | undefined): string {
  if (key === null || key === undefined || key === '') {
    return UNKNOWN;
  }
  return labels[key] ?? key;
}

function optionsOf(keys: readonly string[], labels: Labels): readonly HxOption[] {
  return keys.map((value) => ({ value, label: labels[value] ?? value }));
}

/* ------------------------------------------------------------------ rótulos */

export const STATUS_LABELS: Labels = {
  auto_reconciled: 'Conciliada automaticamente',
  reconciled_with_remarks: 'Conciliada com ressalvas',
  awaiting_review: 'Aguardando revisão',
  divergent: 'Divergente',
  duplicate: 'Duplicidade',
  unmatched: 'Sem correspondência',
  critical_inconsistency: 'Inconsistência crítica',
  unreconciled: 'Ainda não conciliada',
};

const STATUS_STATES: Readonly<Record<string, AccentState>> = {
  auto_reconciled: 'ok',
  reconciled_with_remarks: 'ok',
  awaiting_review: 'cold',
  divergent: 'warn',
  duplicate: 'warn',
  unmatched: 'neutral',
  critical_inconsistency: 'hot',
  unreconciled: 'neutral',
};

export const RUN_STATUS_LABELS: Labels = {
  queued: 'Na fila',
  running: 'Em execução',
  completed: 'Concluída',
  failed: 'Falhou',
};

const RUN_STATUS_STATES: Readonly<Record<string, AccentState>> = {
  queued: 'neutral',
  running: 'cold',
  completed: 'ok',
  failed: 'hot',
};

export const REVIEW_LABELS: Labels = {
  none: 'Não exige revisão',
  pending: 'Pendente de revisão',
  approved: 'Aprovada',
  rejected: 'Rejeitada',
};

const REVIEW_STATES_ACCENT: Readonly<Record<string, AccentState>> = {
  none: 'neutral',
  pending: 'cold',
  approved: 'ok',
  rejected: 'warn',
};

export const MATCH_TYPE_LABELS: Labels = {
  exact: 'Exata',
  approximate: 'Aproximada',
  manual: 'Manual',
  none: 'Sem correspondência',
};

export const ORIGIN_LABELS: Labels = {
  engine: 'Motor de conciliação',
  manual: 'Decisão manual',
};

export const CARDINALITY_LABELS: Labels = {
  '1:1': 'Uma transação × uma movimentação',
  '1:N': 'Uma transação × várias movimentações',
  'N:1': 'Várias transações × uma movimentação',
  none: 'Um lado só',
};

export const BASIS_LABELS: Labels = {
  gross: 'Valor bruto',
  net: 'Valor líquido',
};

export const REASON_LABELS: Labels = {
  exact_match: 'Correspondência exata',
  approximate_match: 'Correspondência aproximada',
  confidence_between_floor_and_auto: 'Confiança entre o piso de revisão e o limiar automático',
  date_divergence_within_window: 'Datas diferentes, dentro da janela',
  group_sum: 'Agrupamento por soma',
  group_identifier: 'Agrupamento por identificador',
  amount_mismatch: 'Valor não confere',
  material_divergence: 'Divergência material de valor',
  identity_break: 'Identidade bruto − taxa − imposto − desconto = líquido violada',
  duplicate: 'Registro duplicado',
  ambiguous: 'Mais de um candidato possível',
  low_confidence: 'Confiança abaixo do piso',
  missing_movement: 'Sem movimentação correspondente',
  pending_settlement: 'Liquidação ainda pendente',
  missing_transaction: 'Sem transação correspondente',
  suggestion_approved: 'Sugestão aprovada por uma pessoa',
  manual_match: 'Associação manual',
  candidates_rejected: 'Candidatos rejeitados por uma pessoa',
};

/** Rótulos dos critérios, os mesmos de `engine.CriterionLabels`, com inicial maiúscula. */
export const CRITERION_LABELS: Labels = {
  transaction_id: 'ID da transação',
  charge_id: 'ID da cobrança',
  external_reference: 'Referência externa',
  gross_amount: 'Valor bruto',
  net_amount: 'Valor líquido',
  occurred_date: 'Data do fato',
  settlement_date: 'Data de liquidação',
  counterparty_tax_id: 'CPF/CNPJ',
  counterparty_name: 'Cliente',
  installment: 'Parcela',
  fee: 'Taxa',
  institution: 'Instituição',
  description: 'Descrição',
};

export const OUTCOME_LABELS: Labels = {
  met: 'Atendido',
  partial: 'Parcial',
  not_met: 'Não atendido',
  not_applicable: 'Não se aplica',
};

const OUTCOME_STATES: Readonly<Record<string, AccentState>> = {
  met: 'ok',
  partial: 'warn',
  not_met: 'hot',
  not_applicable: 'neutral',
};

export const END_KIND_LABELS: Labels = {
  superseded: 'Substituído por execução posterior',
  replaced: 'Substituído por decisão de uma pessoa',
  unmatched: 'Desassociado por uma pessoa',
  rejected: 'Rejeitado por uma pessoa',
};

export const EVENT_LABELS: Labels = {
  approved: 'Resultado aprovado',
  rejected: 'Resultado rejeitado',
  candidate_rejected: 'Candidato rejeitado',
  suggestion_approved: 'Sugestão aprovada (associação criada)',
  replaced: 'Substituído por outro resultado',
  unmatched: 'Associação desfeita',
  manual_matched: 'Associação manual criada',
};

export const DECISION_LABELS: Labels = {
  pending: 'Pendente',
  accepted: 'Aceito',
  rejected: 'Rejeitado',
};

export const DIRECTION_LABELS: Labels = {
  inflow: 'Entrada',
  outflow: 'Saída',
};

export const KIND_LABELS: Readonly<Record<RecordKind, string>> = {
  transaction: 'Transação',
  movement: 'Movimentação',
};

export const statusLabel = (status: string | null | undefined): string => labelIn(STATUS_LABELS, status);
export const statusState = (status: string): AccentState => STATUS_STATES[status] ?? 'neutral';
export const runStatusLabel = (status: string): string => labelIn(RUN_STATUS_LABELS, status);
export const runStatusState = (status: string): AccentState => RUN_STATUS_STATES[status] ?? 'neutral';
export const reviewLabel = (state: string): string => labelIn(REVIEW_LABELS, state);
export const reviewState = (state: string): AccentState => REVIEW_STATES_ACCENT[state] ?? 'neutral';
export const matchTypeLabel = (type: string): string => labelIn(MATCH_TYPE_LABELS, type);
export const originLabel = (origin: string): string => labelIn(ORIGIN_LABELS, origin);
export const reasonLabel = (code: string | null | undefined): string => labelIn(REASON_LABELS, code);
export const criterionLabel = (key: string): string => labelIn(CRITERION_LABELS, key);
export const outcomeLabel = (outcome: string): string => labelIn(OUTCOME_LABELS, outcome);
export const outcomeState = (outcome: string): AccentState => OUTCOME_STATES[outcome] ?? 'neutral';
export const endKindLabel = (kind: string | null | undefined): string => labelIn(END_KIND_LABELS, kind);
export const eventLabel = (type: string): string => labelIn(EVENT_LABELS, type);
export const decisionLabel = (decision: string): string => labelIn(DECISION_LABELS, decision);
export const basisLabel = (basis: string | null | undefined): string => labelIn(BASIS_LABELS, basis);
export const cardinalityLabel = (value: string): string => labelIn(CARDINALITY_LABELS, value);

export const STATUS_OPTIONS = optionsOf(ITEM_STATUSES, STATUS_LABELS);
export const REVIEW_OPTIONS = optionsOf(['none', 'pending', 'approved', 'rejected'], REVIEW_LABELS);
export const MATCH_TYPE_OPTIONS = optionsOf(['exact', 'approximate', 'manual', 'none'], MATCH_TYPE_LABELS);
export const RUN_STATUS_OPTIONS = optionsOf(['queued', 'running', 'completed', 'failed'], RUN_STATUS_LABELS);

/* --------------------------------------------------------------- formatação */

/**
 * Decimal em texto → notação brasileira, sem arredondar nem converter para número.
 * `"0.40"` → `"0,40"`. `null`, vazio ou texto que não é decimal → travessão.
 */
export function formatDecimalText(raw: string | null | undefined): string {
  if (raw === null || raw === undefined) {
    return UNKNOWN;
  }
  const text = raw.trim();
  return /^-?\d+(\.\d+)?$/.test(text) ? text.replace('.', ',') : UNKNOWN;
}

/**
 * Confiança `"0.9545"` → `"95,45%"`, por deslocamento da vírgula no próprio texto (sem ponto
 * flutuante). `null` → travessão: resultado sem pontuação não tem confiança zero.
 */
export function formatConfidence(raw: string | null | undefined): string {
  if (raw === null || raw === undefined) {
    return UNKNOWN;
  }
  const text = raw.trim();
  if (!/^\d+(\.\d+)?$/.test(text)) {
    return UNKNOWN;
  }
  const [whole, fraction = ''] = text.split('.');
  const padded = fraction.padEnd(2, '0');
  const integer = (whole + padded.slice(0, 2)).replace(/^0+(?=\d)/, '');
  const rest = padded.slice(2).replace(/0+$/, '');
  return `${integer}${rest === '' ? '' : `,${rest}`}%`;
}

/** Diferença em dias com sinal: movimentação menos a data de referência da transação. */
export function formatDayDifference(days: number | null | undefined): string {
  if (days === null || days === undefined) {
    return UNKNOWN;
  }
  if (days === 0) {
    return 'mesmo dia';
  }
  const abs = Math.abs(days);
  return `${abs} ${abs === 1 ? 'dia' : 'dias'} ${days > 0 ? 'depois' : 'antes'}`;
}

export function formatDuration(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || ms < 0) {
    return UNKNOWN;
  }
  if (ms < 1000) {
    return `${ms} ms`;
  }
  const seconds = Math.floor(ms / 1000);
  if (seconds < 60) {
    return `${seconds},${String(Math.floor((ms % 1000) / 100))} s`;
  }
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) {
    return `${minutes} min ${seconds % 60} s`;
  }
  return `${Math.floor(minutes / 60)} h ${minutes % 60} min`;
}

export function runPeriod(run: Pick<Run, 'period_start' | 'period_end'>): string {
  return `${formatDate(run.period_start)} a ${formatDate(run.period_end)}`;
}

/** Escopo da execução: cliente, e empresa/conta quando foram informadas. */
export function runScope(run: Pick<Run, 'client_name' | 'company_name' | 'account_name' | 'company_id' | 'financial_account_id'>): string {
  const parts = [run.client_name];
  if (run.company_id) {
    parts.push(run.company_name ?? 'empresa não identificada');
  }
  if (run.financial_account_id) {
    parts.push(run.account_name ?? 'conta não identificada');
  }
  return parts.join(' · ');
}

export function isRunPending(status: string): boolean {
  return status === 'queued' || status === 'running';
}

/** Contagem de uma execução; `counts` nulo (execução não terminou) é desconhecido, nunca zero. */
export function countText(counts: RunCounts | null | undefined, key: keyof RunCounts): string {
  if (!counts) {
    return UNKNOWN;
  }
  const value = counts[key];
  return typeof value === 'number' ? formatCount(value) : UNKNOWN;
}

export interface CountRow {
  readonly key: keyof RunCounts;
  readonly label: string;
  readonly value: string;
  readonly state: AccentState;
}

const COUNT_ROWS: readonly { key: keyof RunCounts; label: string; state: AccentState }[] = [
  { key: 'transactions', label: 'Transações avaliadas', state: 'neutral' },
  { key: 'movements', label: 'Movimentações avaliadas', state: 'neutral' },
  { key: 'items', label: 'Resultados produzidos', state: 'neutral' },
  { key: 'auto_reconciled', label: STATUS_LABELS['auto_reconciled'], state: 'ok' },
  { key: 'reconciled_with_remarks', label: STATUS_LABELS['reconciled_with_remarks'], state: 'ok' },
  { key: 'awaiting_review', label: STATUS_LABELS['awaiting_review'], state: 'cold' },
  { key: 'divergent', label: STATUS_LABELS['divergent'], state: 'warn' },
  { key: 'duplicate', label: STATUS_LABELS['duplicate'], state: 'warn' },
  { key: 'unmatched', label: STATUS_LABELS['unmatched'], state: 'neutral' },
  { key: 'critical_inconsistency', label: STATUS_LABELS['critical_inconsistency'], state: 'hot' },
  { key: 'requires_review', label: 'Exigem revisão humana', state: 'cold' },
  { key: 'preserved', label: 'Preservados (não refeitos)', state: 'neutral' },
  { key: 'superseded', label: 'Substituídos por esta execução', state: 'neutral' },
];

export function countRows(counts: RunCounts | null | undefined): CountRow[] {
  return COUNT_ROWS.map((row) => ({ ...row, value: countText(counts, row.key) }));
}

/* ------------------------------------------------------------------- resumo */

export interface SummaryRow {
  readonly status: string;
  readonly label: string;
  readonly state: AccentState;
  /** `null`: a API não devolveu linha para este estado nesta moeda (nenhum registro). */
  readonly transactions: { count: number; amount: string } | null;
  readonly movements: { count: number; amount: string } | null;
}

export interface SummaryGroup {
  readonly currency: string;
  readonly rows: SummaryRow[];
}

function statusOrder(status: string): number {
  const index = (SUMMARY_STATUSES as readonly string[]).indexOf(status);
  return index === -1 ? SUMMARY_STATUSES.length : index;
}

/**
 * Resumo por estado, **um grupo por moeda**. Os valores vêm prontos da API por (estado, moeda) e
 * não são somados aqui — muito menos entre moedas.
 */
export function summaryGroups(
  transactions: readonly StatusTotal[] | null | undefined,
  movements: readonly StatusTotal[] | null | undefined,
): SummaryGroup[] {
  const groups = new Map<string, Map<string, { transactions: SummaryRow['transactions']; movements: SummaryRow['movements'] }>>();
  const cell = (currency: string, status: string) => {
    let byStatus = groups.get(currency);
    if (!byStatus) {
      byStatus = new Map();
      groups.set(currency, byStatus);
    }
    let row = byStatus.get(status);
    if (!row) {
      row = { transactions: null, movements: null };
      byStatus.set(status, row);
    }
    return row;
  };
  for (const total of transactions ?? []) {
    cell(total.currency, total.status).transactions = { count: total.count, amount: total.amount };
  }
  for (const total of movements ?? []) {
    cell(total.currency, total.status).movements = { count: total.count, amount: total.amount };
  }
  return [...groups.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([currency, byStatus]) => ({
      currency,
      rows: [...byStatus.entries()]
        .sort(([a], [b]) => statusOrder(a) - statusOrder(b))
        .map(([status, row]) => ({ status, label: statusLabel(status), state: statusState(status), ...row })),
    }));
}

export interface AccountRow extends AccountTotal {
  readonly key: string;
  readonly label: string;
  readonly state: AccentState;
}

/** Movimentações por conta, estado e moeda, ordenadas por conta, moeda e estado. Nada é somado. */
export function accountRows(accounts: readonly AccountTotal[] | null | undefined): AccountRow[] {
  return [...(accounts ?? [])]
    .sort(
      (a, b) =>
        a.account_name.localeCompare(b.account_name) ||
        a.financial_account_id.localeCompare(b.financial_account_id) ||
        a.currency.localeCompare(b.currency) ||
        statusOrder(a.status) - statusOrder(b.status),
    )
    .map((row) => ({
      ...row,
      key: `${row.financial_account_id}|${row.currency}|${row.status}`,
      label: statusLabel(row.status),
      state: statusState(row.status),
    }));
}

/* ------------------------------------------------------- execução: formulário */

export interface RunForm {
  client_id: string;
  company_id: string;
  financial_account_id: string;
  period_start: string;
  period_end: string;
}

export function emptyRunForm(): RunForm {
  return { client_id: '', company_id: '', financial_account_id: '', period_start: '', period_end: '' };
}

function civilDays(a: string, b: string): number {
  const utc = (value: string): number => {
    const [year, month, day] = value.split('-').map((part) => parseInt(part, 10));
    return Date.UTC(year, month - 1, day);
  };
  return Math.round((utc(b) - utc(a)) / 86_400_000);
}

/** Validação de tela do pedido de execução, espelhando as recusas 422 do backend. */
export function validateRunForm(form: RunForm): Record<string, string> {
  const errors: Record<string, string> = {};
  if (form.client_id === '') {
    errors['client_id'] = 'Escolha o cliente.';
  }
  if (!isCivilDate(form.period_start)) {
    errors['period_start'] = 'Informe o início do período.';
  }
  if (!isCivilDate(form.period_end)) {
    errors['period_end'] = 'Informe o fim do período.';
  }
  if (isCivilDate(form.period_start) && isCivilDate(form.period_end)) {
    const days = civilDays(form.period_start, form.period_end);
    if (days < 0) {
      errors['period_end'] = RUN_FIELD_MESSAGES['before_period_start'];
    } else if (days + 1 > MAX_PERIOD_DAYS) {
      errors['period_end'] = RUN_FIELD_MESSAGES['period_too_long'];
    }
  }
  return errors;
}

/** Corpo de `POST /runs`: empresa e conta só vão quando escolhidas. */
export function buildRunBody(form: RunForm): CreateRunBody {
  const body: CreateRunBody = {
    client_id: form.client_id,
    period_start: form.period_start,
    period_end: form.period_end,
  };
  if (form.company_id !== '') {
    body.company_id = form.company_id;
  }
  if (form.financial_account_id !== '') {
    body.financial_account_id = form.financial_account_id;
  }
  return body;
}

const RUN_FIELD_MESSAGES: Labels = {
  required: 'Campo obrigatório.',
  invalid_uuid: 'Identificador inválido.',
  invalid_date: 'Data inválida. Use dia, mês e ano.',
  before_period_start: 'O fim do período não pode ser anterior ao início.',
  period_too_long: `O período não pode passar de ${MAX_PERIOD_DAYS} dias.`,
  not_found: 'Registro não encontrado ou fora do seu escopo.',
};

/* ------------------------------------------------------------ erros da API */

interface RawFieldError {
  field: string;
  code: string;
}

function rawFieldErrors(error: unknown): RawFieldError[] {
  if (!(error instanceof HttpErrorResponse)) {
    return [];
  }
  const errors = (error.error as { errors?: unknown } | null)?.errors;
  if (!Array.isArray(errors)) {
    return [];
  }
  return errors.filter(
    (item): item is RawFieldError => typeof item?.field === 'string' && typeof item?.code === 'string',
  );
}

/**
 * Código do problema (`reconciliation_item_inactive`, …). O backend o publica como último segmento
 * de `type` (RFC 7807); `code`, se um dia vier no corpo, tem precedência.
 */
export function problemCode(error: unknown): string | null {
  if (!(error instanceof HttpErrorResponse)) {
    return null;
  }
  const body = error.error as { code?: unknown; type?: unknown } | null;
  if (typeof body?.code === 'string' && body.code !== '') {
    return body.code;
  }
  if (typeof body?.type === 'string' && body.type !== '') {
    const tail = body.type.split(/[/#]/).filter((part) => part !== '').pop();
    return tail ?? null;
  }
  return null;
}

const DECISION_FIELD_MESSAGES: Readonly<Record<string, Labels>> = {
  justification: {
    required: 'Informe a justificativa.',
    too_short: `A justificativa precisa de ao menos ${MIN_JUSTIFICATION} caracteres.`,
    too_long: `A justificativa não pode passar de ${MAX_JUSTIFICATION} caracteres.`,
  },
  candidate_id: {
    required: 'Este resultado aguarda revisão: escolha o candidato a aprovar.',
    not_found: 'O candidato não existe mais neste resultado. Recarregue a página.',
    not_applicable: 'Este resultado não é decidido por candidato.',
    invalid_uuid: 'Identificador de candidato inválido.',
    currency_mismatch: 'O candidato está em outra moeda: registros de moedas diferentes não se associam.',
  },
  transaction_ids: {
    required: 'Escolha ao menos uma transação.',
    too_many: 'Transações demais em uma só associação.',
    invalid_uuid: 'Identificador de transação inválido.',
    duplicated: 'A mesma transação foi escolhida mais de uma vez.',
    many_to_many: 'Não é possível associar várias transações a várias movimentações.',
    not_found: 'Transação não encontrada ou fora do seu escopo.',
    currency_mismatch: 'As transações escolhidas estão em moedas diferentes.',
    direction_mismatch: 'As transações escolhidas têm sentidos diferentes (entrada e saída).',
  },
  movement_ids: {
    required: 'Escolha ao menos uma movimentação.',
    too_many: 'Movimentações demais em uma só associação.',
    invalid_uuid: 'Identificador de movimentação inválido.',
    duplicated: 'A mesma movimentação foi escolhida mais de uma vez.',
    many_to_many: 'Não é possível associar várias transações a várias movimentações.',
    not_found: 'Movimentação não encontrada ou fora do seu escopo.',
    currency_mismatch: 'A movimentação está em moeda diferente da transação.',
    direction_mismatch: 'A movimentação tem sentido diferente (entrada e saída) do da transação.',
  },
};

function translate(errors: readonly RawFieldError[], table: (field: string) => Labels | undefined): Record<string, string> {
  const out: Record<string, string> = {};
  for (const { field, code } of errors) {
    if (!(field in out)) {
      out[field] = table(field)?.[code] ?? `Valor recusado (${code}).`;
    }
  }
  return out;
}

/** Mensagens por campo de um 422 de `POST /runs`. */
export function runFieldErrors(error: unknown): Record<string, string> {
  return translate(rawFieldErrors(error), () => RUN_FIELD_MESSAGES);
}

/** Mensagens por campo de um 422 de aprovar, rejeitar, desassociar ou associar. */
export function decisionFieldErrors(error: unknown): Record<string, string> {
  return translate(rawFieldErrors(error), (field) => DECISION_FIELD_MESSAGES[field]);
}

/** Códigos 409 que significam "o que está na tela ficou velho": recarregar resolve. */
const STALE_CODES: readonly string[] = [
  'reconciliation_item_inactive',
  'reconciliation_not_pending',
  'reconciliation_candidate_decided',
  'reconciliation_candidate_invalid',
  'reconciliation_counterpart_unavailable',
  'reconciliation_already_matched',
];

export interface DecisionFailure {
  /** Erro do campo de justificativa, exibido no próprio campo. */
  readonly justification: string | null;
  /** Mensagem geral (demais campos, conflito, falha). */
  readonly message: string | null;
  readonly code: string | null;
  /** O estado exibido está desatualizado: ofereça recarregar. */
  readonly stale: boolean;
}

/** Traduz a falha de uma decisão: 422 por campo, 409 com o `detail` do backend, demais pelo detalhe. */
export function decisionFailure(error: unknown, problem: ApiProblem): DecisionFailure {
  const fields = decisionFieldErrors(error);
  const justification = fields['justification'] ?? null;
  const others = Object.entries(fields)
    .filter(([field]) => field !== 'justification')
    .map(([, message]) => message);
  const code = problemCode(error);
  if (problem.status === 422 && (justification !== null || others.length > 0)) {
    return { justification, message: others.length > 0 ? others.join(' ') : null, code, stale: false };
  }
  return {
    justification: null,
    message: problem.detail,
    code,
    stale: problem.status === 409 && code !== null && STALE_CODES.includes(code),
  };
}

/** Validação de tela da justificativa obrigatória (mesmos limites do backend). */
export function justificationError(text: string): string | null {
  const length = [...text.trim()].length;
  if (length === 0) {
    return DECISION_FIELD_MESSAGES['justification']['required'];
  }
  if (length < MIN_JUSTIFICATION) {
    return DECISION_FIELD_MESSAGES['justification']['too_short'];
  }
  if (length > MAX_JUSTIFICATION) {
    return DECISION_FIELD_MESSAGES['justification']['too_long'];
  }
  return null;
}

/* ------------------------------------------------------- critérios e ruleset */

/** `criteria` é JSON gravado: aceita só array de objetos com `key`; o resto vira lista vazia. */
export function criteriaOf(raw: unknown): Criterion[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  const text = (value: unknown): string => (typeof value === 'string' ? value : '');
  const optional = (value: unknown): string | null => (typeof value === 'string' && value !== '' ? value : null);
  return raw
    .filter((item): item is Record<string, unknown> => typeof item === 'object' && item !== null && typeof (item as { key?: unknown }).key === 'string')
    .map((item) => ({
      key: text(item['key']),
      weight: text(item['weight']),
      outcome: text(item['outcome']),
      contribution: text(item['contribution']),
      transaction_value: optional(item['transaction_value']),
      movement_value: optional(item['movement_value']),
      note: text(item['note']),
    }));
}

export interface CriterionRow {
  readonly key: string;
  readonly label: string;
  readonly weight: string;
  readonly outcome: string;
  readonly outcomeLabel: string;
  readonly state: AccentState;
  readonly contribution: string;
  readonly transactionValue: string;
  readonly movementValue: string;
  readonly note: string;
}

/** Linhas da tabela de pontuação: a contribuição de cada critério, como o motor gravou. */
export function criterionRows(raw: unknown): CriterionRow[] {
  return criteriaOf(raw).map((criterion) => ({
    key: criterion.key,
    label: criterionLabel(criterion.key),
    weight: formatDecimalText(criterion.weight),
    outcome: criterion.outcome,
    outcomeLabel: outcomeLabel(criterion.outcome),
    state: outcomeState(criterion.outcome),
    contribution: formatDecimalText(criterion.contribution),
    transactionValue: criterion.transaction_value ?? UNKNOWN,
    movementValue: criterion.movement_value ?? UNKNOWN,
    note: criterion.note,
  }));
}

export function rulesetOf(raw: unknown): Ruleset | null {
  return typeof raw === 'object' && raw !== null && !Array.isArray(raw) ? (raw as Ruleset) : null;
}

export interface WeightRow {
  readonly key: string;
  readonly label: string;
  readonly weight: string;
}

/**
 * Pesos congelados na execução, na ordem dos treze critérios. Critério que o ruleset gravado não
 * traz aparece com travessão (desconhecido), nunca com peso zero.
 */
export function weightRows(ruleset: Ruleset | null): WeightRow[] {
  const weights = Array.isArray(ruleset?.weights) ? ruleset.weights : [];
  const known = new Map(weights.filter((w) => typeof w?.key === 'string').map((w) => [w.key, w.weight]));
  const keys = [...CRITERION_KEYS, ...[...known.keys()].filter((key) => !(CRITERION_KEYS as readonly string[]).includes(key))];
  return keys.map((key) => ({
    key,
    label: criterionLabel(key),
    weight: formatDecimalText(typeof known.get(key) === 'string' ? known.get(key) : null),
  }));
}

export interface ParameterRow {
  readonly label: string;
  readonly value: string;
  readonly hint: string;
}

function daysText(days: number | undefined): string {
  return typeof days === 'number' ? `${days} ${days === 1 ? 'dia' : 'dias'}` : UNKNOWN;
}

/** Parâmetros congelados no pedido da execução (tolerâncias, janelas, limiares). */
export function rulesetParameters(ruleset: Ruleset | null): ParameterRow[] {
  const decimal = (value: unknown): string => formatDecimalText(typeof value === 'string' ? value : null);
  return [
    { label: 'Tolerância absoluta de valor', value: decimal(ruleset?.amount_tolerance_absolute), hint: 'Diferença de valor aceita, na moeda do registro.' },
    { label: 'Tolerância relativa de valor', value: decimal(ruleset?.amount_tolerance_relative), hint: 'Fração do valor esperado aceita como diferença.' },
    { label: 'Janela de data', value: daysText(ruleset?.date_window_days), hint: 'Distância máxima entre a data do fato e a da movimentação.' },
    { label: 'Janela de liquidação', value: daysText(ruleset?.settlement_window_days), hint: 'Prazo em que a liquidação ainda é considerada pendente.' },
    { label: 'Limiar de conciliação automática', value: formatConfidence(ruleset?.auto_match_confidence), hint: 'Confiança a partir da qual o motor concilia sozinho.' },
    { label: 'Piso de revisão', value: formatConfidence(ruleset?.review_confidence_floor), hint: 'Abaixo do limiar e acima deste piso, o par vai para revisão humana.' },
    { label: 'Piso de candidato', value: formatConfidence(ruleset?.candidate_floor), hint: 'Abaixo deste piso o par nem é candidato.' },
    { label: 'Diferença material', value: decimal(ruleset?.material_difference), hint: 'Valor a partir do qual uma divergência é material.' },
    { label: 'Candidatos por registro', value: typeof ruleset?.max_candidates === 'number' ? String(ruleset.max_candidates) : UNKNOWN, hint: 'Quantos candidatos a revisão humana recebe.' },
    { label: 'Fuso das datas civis', value: typeof ruleset?.timezone === 'string' && ruleset.timezone !== '' ? ruleset.timezone : UNKNOWN, hint: 'Fuso usado nas janelas e na detecção de duplicidade.' },
  ];
}

/* ------------------------------------------------------ comparação lado a lado */

export type DiffStatus = 'equal' | 'different' | 'unknown' | 'one_sided';

export interface DiffRow {
  readonly key: string;
  readonly label: string;
  /** Um valor por registro do lado, já formatado; desconhecido é travessão. */
  readonly transactions: string[];
  readonly movements: string[];
  readonly status: DiffStatus;
  readonly note: string | null;
}

export const DIFF_STATUS_LABELS: Readonly<Record<DiffStatus, string>> = {
  equal: 'Igual',
  different: 'Diferente',
  unknown: 'Não comparável',
  one_sided: 'Só um lado',
};

function normalizeText(value: string | null | undefined): string {
  return (value ?? '')
    .normalize('NFD')
    .replace(/[\u0300-\u036f]/g, '')
    .toLowerCase()
    .replace(/\s+/g, ' ')
    .trim();
}

/** Compara as chaves normalizadas dos dois lados; chave vazia é valor desconhecido. */
function compareKeys(left: readonly string[], right: readonly string[]): DiffStatus {
  if (left.length === 0 || right.length === 0) {
    return 'one_sided';
  }
  if ([...left, ...right].some((key) => key === '')) {
    return 'unknown';
  }
  const first = left[0];
  return [...left, ...right].every((key) => key === first) ? 'equal' : 'different';
}

function identifiers(record: RecordRef): string[] {
  return [record.external_reference, record.document_number, record.source_record_id]
    .map((value) => (value ?? '').trim())
    .filter((value) => value !== '');
}

function recordAmount(record: RecordRef): string {
  return formatMoney(record.member_amount ?? record.amount, { currency: record.currency });
}

/**
 * Comparação campo a campo entre a(s) transação(ões) e a(s) movimentação(ões) de um resultado.
 *
 * Valor: compara os totais que o resultado considerou (`transaction_amount` × `movement_amount`),
 * com aritmética decimal exata — é a mesma base da diferença gravada. Texto: ignora caixa, acento e
 * espaços repetidos. Data: dia civil em America/Sao_Paulo. Valor ausente de um lado é "não
 * comparável", nunca "diferente": não se afirma divergência sobre o que não se conhece.
 */
export function compareSides(item: Pick<Item, 'transactions' | 'movements' | 'transaction_amount' | 'movement_amount' | 'amount_basis'>): DiffRow[] {
  const txs = item.transactions ?? [];
  const movs = item.movements ?? [];
  const both = txs.length > 0 && movs.length > 0;

  const row = (
    key: string,
    label: string,
    display: (record: RecordRef) => string,
    keyOf: (record: RecordRef) => string,
    note: string | null = null,
  ): DiffRow => ({
    key,
    label,
    transactions: txs.map(display),
    movements: movs.map(display),
    status: compareKeys(txs.map(keyOf), movs.map(keyOf)),
    note,
  });

  let amountStatus: DiffStatus = 'one_sided';
  if (both) {
    const order = compareDecimal(item.transaction_amount, item.movement_amount);
    amountStatus = order === null ? 'unknown' : order === 0 ? 'equal' : 'different';
  }
  const amount: DiffRow = {
    key: 'amount',
    label: 'Valor',
    transactions: txs.map(recordAmount),
    movements: movs.map(recordAmount),
    status: amountStatus,
    note: item.amount_basis ? `Base da comparação: ${basisLabel(item.amount_basis).toLowerCase()} da transação.` : null,
  };

  const txIds = new Set(txs.flatMap(identifiers).map(normalizeText));
  const shared = both && movs.flatMap(identifiers).some((value) => txIds.has(normalizeText(value)));
  const anyIdentifier = (records: readonly RecordRef[]): boolean => records.some((record) => identifiers(record).length > 0);
  const identifier: DiffRow = {
    key: 'identifier',
    label: 'Identificador / documento',
    transactions: txs.map((record) => identifiers(record).join(' · ') || UNKNOWN),
    movements: movs.map((record) => identifiers(record).join(' · ') || UNKNOWN),
    status: !both ? 'one_sided' : shared ? 'equal' : anyIdentifier(txs) && anyIdentifier(movs) ? 'different' : 'unknown',
    note: both ? (shared ? 'Há identificador em comum entre os dois lados.' : 'Nenhum identificador em comum.') : null,
  };

  return [
    amount,
    row('date', 'Data', (r) => formatDateTime(r.occurred_at), (r) => (r.occurred_at ? formatDate(r.occurred_at, '') : '')),
    row('description', 'Descrição', (r) => r.description.trim() || UNKNOWN, (r) => normalizeText(r.description)),
    row('counterparty', 'Contraparte', (r) => r.counterparty_name?.trim() || UNKNOWN, (r) => normalizeText(r.counterparty_name)),
    row('tax_id', 'CPF/CNPJ', (r) => (r.counterparty_tax_id ? formatTaxId(r.counterparty_tax_id) : UNKNOWN), (r) => cleanTaxId(r.counterparty_tax_id)),
    row(
      'account',
      'Conta',
      (r) => (r.account_name ? [r.account_name, r.institution_name].filter(Boolean).join(' · ') : UNKNOWN),
      (r) => r.financial_account_id ?? '',
    ),
    identifier,
  ];
}

/* ------------------------------------------------------------- ações do item */

type ItemState = Pick<Item, 'active' | 'review_state' | 'status' | 'transactions' | 'movements'>;

export function isTwoSided(item: Pick<Item, 'transactions' | 'movements'>): boolean {
  return (item.transactions?.length ?? 0) > 0 && (item.movements?.length ?? 0) > 0;
}

export function isReviewable(item: ItemState): boolean {
  return item.active && item.review_state === 'pending';
}

/** Em `awaiting_review` a decisão é por candidato; nos demais estados, sobre o resultado inteiro. */
export function decidesByCandidate(item: ItemState): boolean {
  return isReviewable(item) && item.status === 'awaiting_review';
}

/** Aprovar o resultado inteiro (não se aplica a `awaiting_review`). */
export function canApproveItem(item: ItemState): boolean {
  return isReviewable(item) && item.status !== 'awaiting_review';
}

/**
 * Rejeitar o resultado inteiro: associação (dois lados) ou duplicidade. Fato apurado no próprio
 * registro (ex.: quebra de identidade de um lado só) não é rejeitável — o backend devolveria
 * `reconciliation_not_rejectable`.
 */
export function canRejectItem(item: ItemState): boolean {
  return isReviewable(item) && item.status !== 'awaiting_review' && (isTwoSided(item) || item.status === 'duplicate');
}

export function canUnmatch(item: ItemState): boolean {
  return item.active && isTwoSided(item);
}

/** Associação manual parte de um resultado vigente de um lado só. */
export function canManualMatch(item: ItemState): boolean {
  const txs = item.transactions?.length ?? 0;
  const movs = item.movements?.length ?? 0;
  return item.active && txs + movs > 0 && (txs === 0 || movs === 0);
}

export function candidateIsPending(candidate: Pick<Candidate, 'id' | 'decision'>): boolean {
  return candidate.id !== null && candidate.decision === 'pending';
}

/** Por que um candidato ao vivo não pode ser escolhido para a associação manual; `null` = pode. */
export function candidateBlock(candidate: Pick<Candidate, 'available' | 'rejected' | 'active_item'>): string | null {
  if (candidate.rejected) {
    return 'Uma pessoa já declarou que este par não se corresponde.';
  }
  if (!candidate.available) {
    return candidate.active_item?.two_sided
      ? 'Esta contraparte já está associada em outro resultado vigente: desassocie-a antes.'
      : 'Esta contraparte não está disponível para associação agora.';
  }
  return null;
}

/** Registro de onde parte a busca de candidatos de um resultado de um lado só. */
export function anchorRecord(item: Pick<Item, 'transactions' | 'movements'>): RecordRef | null {
  return item.transactions?.[0] ?? item.movements?.[0] ?? null;
}

/** Erro de tela da seleção da associação manual; `null` = pode enviar. */
export function manualSelectionError(item: Pick<Item, 'transactions' | 'movements'>, selected: readonly string[]): string | null {
  if (selected.length === 0) {
    return 'Escolha ao menos um candidato para associar.';
  }
  const own = (item.transactions?.length ?? 0) + (item.movements?.length ?? 0);
  if (own > 1 && selected.length > 1) {
    return 'Não é possível associar vários registros a vários: escolha um só candidato.';
  }
  return null;
}

/** Corpo de `POST /matches` a partir de um resultado de um lado só e dos candidatos escolhidos. */
export function buildManualMatch(
  item: Pick<Item, 'transactions' | 'movements'>,
  selected: readonly string[],
  justification: string,
): ManualMatchBody {
  const txs = (item.transactions ?? []).map((record) => record.id);
  const movs = (item.movements ?? []).map((record) => record.id);
  return txs.length > 0
    ? { transaction_ids: txs, movement_ids: [...selected], justification: justification.trim() }
    : { transaction_ids: [...selected], movement_ids: movs, justification: justification.trim() };
}

/* ---------------------------------------------------------- filtros e listas */

/** Filtros não vazios, com espaços aparados, prontos para a query string da API. */
export function queryOf(filters: Readonly<Record<string, string>>, keys?: readonly string[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const key of keys ?? Object.keys(filters)) {
    const text = (filters[key] ?? '').trim();
    if (text !== '') {
      out[key] = text;
    }
  }
  return out;
}

export const SUMMARY_FILTER_KEYS = ['client_id', 'company_id', 'financial_account_id', 'date_from', 'date_to'] as const;
export const QUEUE_FILTER_KEYS = ['client_id', 'company_id', 'financial_account_id', 'status', 'match_type', 'currency'] as const;
export const RUN_ITEM_FILTER_KEYS = ['status', 'match_type', 'review_state'] as const;

/** Resumo de um lado de um resultado para as listas: descrição e quantidade. */
export function sideText(records: readonly RecordRef[] | null | undefined, absent: string): string {
  const list = records ?? [];
  if (list.length === 0) {
    return absent;
  }
  const first = list[0].description.trim() || list[0].counterparty_name?.trim() || 'Sem descrição';
  return list.length === 1 ? first : `${first} (+${list.length - 1})`;
}

/** Situação de vigência de um resultado, para as listas da execução. */
export function validityText(item: Pick<Item, 'active' | 'end_kind'>): string {
  return item.active ? 'Vigente' : endKindLabel(item.end_kind);
}

/* ----------------------------------------------------------------- histórico */

/** Eventos de decisão humana de um resultado → linha do tempo (autor, instante, justificativa). */
export function eventTimeline(events: readonly ReconciliationEvent[] | null | undefined): HxTimelineEvent[] {
  return (events ?? []).map((event) => ({
    id: event.id,
    at: event.created_at,
    actor: event.actor?.full_name || null,
    action: eventLabel(event.event_type),
    detail: event.justification ? `Justificativa: ${event.justification}` : null,
    state: event.event_type === 'rejected' || event.event_type === 'candidate_rejected' || event.event_type === 'unmatched' ? 'warn' : 'neutral',
    data: event.details,
  }));
}

export interface HistoryEntry {
  readonly id: string;
  readonly current: boolean;
  readonly status: string;
  readonly statusLabel: string;
  readonly state: AccentState;
  readonly origin: string;
  readonly createdAt: string;
  readonly createdBy: string | null;
  /** Como o resultado deixou de valer; `null` enquanto vigente. */
  readonly ending: string | null;
  readonly endedAt: string | null;
  readonly endedBy: string | null;
  readonly endReason: string | null;
  readonly reviewNotes: string | null;
  readonly events: HxTimelineEvent[];
}

/** Histórico de um registro: resultados do mais recente para o mais antigo, como a API devolve. */
export function historyEntries(items: readonly ItemDetail[] | null | undefined, currentId: string): HistoryEntry[] {
  return (items ?? []).map((item) => ({
    id: item.id,
    current: item.id === currentId,
    status: item.status,
    statusLabel: statusLabel(item.status),
    state: statusState(item.status),
    origin: originLabel(item.origin),
    createdAt: item.created_at,
    createdBy: item.created_by?.full_name ?? null,
    ending: item.active ? null : endKindLabel(item.end_kind),
    endedAt: item.ended_at,
    endedBy: item.ended_by?.full_name ?? null,
    endReason: item.end_reason,
    reviewNotes: item.review_notes,
    events: eventTimeline(item.events),
  }));
}
