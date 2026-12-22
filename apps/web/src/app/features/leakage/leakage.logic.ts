/**
 * Lógica pura do vazamento de receita: rótulos, cartões por estágio, disponibilidade dos detectores,
 * mudança de estágio guiada, validação e tradução de erros. Nada aqui toca HTTP nem Angular.
 *
 * Regras que este arquivo garante (BR-061 a BR-065):
 *  - dinheiro é `string` decimal e só é formatado — nenhuma função usa `Number()`/`parseFloat` em valor;
 *  - **nada é somado**: nem entre estágios, nem entre moedas, nem entre apurado e estimado. Cada
 *    `StageValue` da API é exibido como veio; não existe total geral;
 *  - valor estimado é sempre rotulado "estimado" e nunca aparece como recuperado;
 *  - `null` é "não quantificado"/desconhecido, nunca zero; detector sem dados é "indisponível: <motivo>".
 */
import { HttpErrorResponse } from '@angular/common/http';

import { ApiProblem, fieldMessage } from '../../core/api';
import { AccentState, HxOption, HxTimelineEvent, compareDecimal, formatCount, formatDate, formatMoney, isCivilDate } from '../../ui';
import {
  Availability,
  CreateRunBody,
  DETECTOR_KEYS,
  DetectorRun,
  Finding,
  HUMAN_DISMISS_KINDS,
  LeakageEvent,
  PromoteBody,
  Run,
  STAGES,
  StageSummary,
  StageValue,
  Transition,
} from './leakage.model';

export const UNKNOWN = '—';
export const NOT_QUANTIFIED = 'não quantificado';
export const POLL_INTERVAL_MS = 2500;
/** `minJustificationSize` do backend. */
export const MIN_JUSTIFICATION = 10;
/** `leakage.MaxPeriodDays`. */
export const MAX_PERIOD_DAYS = 731;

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

export const STAGE_LABELS: Labels = {
  identified: 'Identificado',
  estimated: 'Estimado',
  under_analysis: 'Em análise',
  validated: 'Validado',
  disputed: 'Em contestação',
  recovered: 'Recuperado',
  dismissed: 'Descartado',
};

const STAGE_STATES: Readonly<Record<string, AccentState>> = {
  identified: 'cold',
  estimated: 'warn',
  under_analysis: 'cold',
  validated: 'hot',
  disputed: 'warn',
  recovered: 'ok',
  dismissed: 'neutral',
};

/** Os treze detectores, com os rótulos de `leakage/detectors.go`. */
export const DETECTOR_LABELS: Labels = {
  charge_after_termination: 'Cobrança após encerramento de contrato',
  excess_fee: 'Taxa excedente',
  duplicate_charge: 'Cobrança duplicada',
  partial_receipt: 'Recebimento parcial',
  settlement_divergence: 'Divergência de liquidação',
  sale_without_receipt: 'Venda sem recebimento',
  missing_refund: 'Estorno ausente',
  withheld_amount: 'Valor retido',
  inconsistent_advance: 'Antecipação inconsistente',
  recurring_tariff: 'Tarifa recorrente',
  unidentified_payment: 'Pagamento não identificado',
  unregistered_revenue: 'Receita não registrada',
  unclassified_expense: 'Despesa não classificada',
};

export const REQUIRES_LABELS: Labels = {
  ledger: 'Transações e movimentações',
  reconciliation: 'Conciliação concluída no período',
  audit: 'Auditoria executada no período',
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

export const DISMISS_KIND_LABELS: Labels = {
  false_positive: 'Falso positivo',
  unrecoverable: 'Irrecuperável',
  not_a_loss: 'Não é perda',
  condition_cleared: 'A condição deixou de existir nos dados',
};

export const EVENT_LABELS: Labels = {
  detected: 'Achado detectado',
  updated: 'Achado atualizado por nova execução',
  signal_added: 'Sinal correlato agrupado',
  condition_cleared: 'A condição deixou de existir nos dados',
  stage_changed: 'Mudança de estágio',
};

export const PROOF_KIND_LABELS: Labels = {
  transaction: 'Transação de entrada (crédito)',
  movement: 'Movimentação de entrada no extrato',
  document: 'Documento comprobatório',
};

export const stageLabel = (stage: string | null | undefined): string => labelIn(STAGE_LABELS, stage);
export const stageState = (stage: string): AccentState => STAGE_STATES[stage] ?? 'neutral';
export const detectorLabel = (key: string | null | undefined): string => labelIn(DETECTOR_LABELS, key);
export const requiresLabel = (key: string | null | undefined): string => labelIn(REQUIRES_LABELS, key);
export const runStatusLabel = (status: string): string => labelIn(RUN_STATUS_LABELS, status);
export const runStatusState = (status: string): AccentState => RUN_STATUS_STATES[status] ?? 'neutral';
export const dismissKindLabel = (kind: string | null | undefined): string => labelIn(DISMISS_KIND_LABELS, kind);
export const eventLabel = (type: string): string => labelIn(EVENT_LABELS, type);

export const STAGE_OPTIONS = optionsOf(STAGES, STAGE_LABELS);
export const DETECTOR_OPTIONS = optionsOf(DETECTOR_KEYS, DETECTOR_LABELS);
export const DISMISS_OPTIONS = optionsOf(HUMAN_DISMISS_KINDS, DISMISS_KIND_LABELS);
export const PROOF_KIND_OPTIONS = optionsOf(['transaction', 'movement', 'document'], PROOF_KIND_LABELS);
export const RECURRING_OPTIONS: readonly HxOption[] = [
  { value: 'true', label: 'Só recorrentes' },
  { value: 'false', label: 'Só não recorrentes' },
];
export const ESTIMATE_OPTIONS: readonly HxOption[] = [
  { value: 'true', label: 'Só valor estimado' },
  { value: 'false', label: 'Só valor apurado' },
];

export function isRunPending(status: string): boolean {
  return status === 'queued' || status === 'running';
}

/* ------------------------------------------------------- cartões por estágio */

/** Natureza de um valor: apurado nos registros, estimado (com método) ou recuperado (comprovado). */
export type ValueNature = 'measured' | 'estimated' | 'recovered';

export const NATURE_LABELS: Readonly<Record<ValueNature, string>> = {
  measured: 'Apurado',
  estimated: 'Estimado',
  recovered: 'Valor recuperado',
};

/**
 * Natureza de um `StageValue`. No estágio "Recuperado" o que se mostra é o valor recuperado
 * (comprovado) — por isso ele **nunca** é rotulado como estimado, e um valor estimado de outro
 * estágio nunca é rotulado como recuperado.
 */
export function valueNature(stage: string, value: Pick<StageValue, 'estimated' | 'amount_basis'>): ValueNature {
  if (stage === 'recovered') {
    return 'recovered';
  }
  return value.estimated ? 'estimated' : 'measured';
}

export interface StageValueView {
  readonly key: string;
  readonly currency: string;
  readonly nature: ValueNature;
  readonly natureLabel: string;
  /** Exatamente o que a API mandou; `null` = nenhum achado do grupo tem valor quantificado. */
  readonly amount: string | null;
  readonly count: number;
  readonly unknownCount: number;
  readonly absentReason: string;
}

export interface StageCard {
  readonly stage: string;
  readonly label: string;
  readonly state: AccentState;
  readonly count: number;
  readonly values: StageValueView[];
}

const NATURE_ORDER: Readonly<Record<ValueNature, number>> = { measured: 0, recovered: 0, estimated: 1 };

function valueViews(stage: string, values: readonly StageValue[] | null | undefined): StageValueView[] {
  return (values ?? [])
    .map((value, index) => {
      const nature = valueNature(stage, value);
      return {
        key: `${value.currency}|${nature}|${index}`,
        currency: value.currency,
        nature,
        natureLabel: NATURE_LABELS[nature],
        amount: value.amount,
        count: value.count,
        unknownCount: value.unknown_amount_count,
        absentReason:
          nature === 'recovered'
            ? 'Nenhum valor recuperado registrado para este grupo'
            : 'Não quantificado: nenhum achado deste grupo tem valor apurado ou estimado',
      };
    })
    .sort((a, b) => a.currency.localeCompare(b.currency) || NATURE_ORDER[a.nature] - NATURE_ORDER[b.nature]);
}

/**
 * Sempre sete cartões, um por estágio, na ordem de BR-061. Cada cartão lista os valores que a API
 * devolveu, um por (moeda, natureza). **Nenhum valor é somado**: não há total do cartão, total geral,
 * nem soma entre moedas ou entre apurado e estimado. `count` é a contagem de achados do estágio que o
 * servidor mandou.
 */
export function stageCards(stages: readonly StageSummary[] | null | undefined): StageCard[] {
  const byStage = new Map((stages ?? []).map((item) => [item.stage, item]));
  return STAGES.map((stage) => {
    const item = byStage.get(stage);
    return {
      stage,
      label: STAGE_LABELS[stage],
      state: stageState(stage),
      count: item?.count ?? 0,
      values: valueViews(stage, item?.values),
    };
  });
}

/** `true` quando algum estágio tem achado (para o estado vazio de um bloco). */
export function hasAnyFinding(stages: readonly StageSummary[] | null | undefined): boolean {
  return (stages ?? []).some((item) => item.count > 0);
}

/* ------------------------------------------------------------- detectores */

export interface AvailabilityView {
  readonly status: 'available' | 'unavailable' | 'unknown';
  readonly state: AccentState;
  readonly label: string;
  /** Texto completo: "indisponível: <motivo>" ou o pedido de selecionar um cliente. */
  readonly text: string | null;
}

function unavailableText(reason: string | null | undefined): string {
  const text = reason?.trim() ?? '';
  if (text === '') {
    return 'indisponível: o servidor não informou o motivo';
  }
  return /^indispon[ií]vel/i.test(text) ? text : `indisponível: ${text}`;
}

/**
 * Disponibilidade de um detector. Indisponível mostra sempre o motivo (nunca um zero); `unknown`
 * pede a seleção de um cliente, porque a disponibilidade depende dos dados de cada cliente.
 */
export function availabilityView(availability: Availability | null | undefined): AvailabilityView {
  const status = availability?.status;
  if (status === 'available') {
    return { status: 'available', state: 'ok', label: 'Disponível', text: null };
  }
  if (status === 'unavailable') {
    return { status: 'unavailable', state: 'warn', label: 'Indisponível', text: unavailableText(availability?.reason) };
  }
  return {
    status: 'unknown',
    state: 'neutral',
    label: 'Selecione um cliente',
    text: 'Selecione um cliente: a disponibilidade depende dos dados de cada cliente e do período.',
  };
}

export interface DetectorRunView {
  readonly key: string;
  readonly label: string;
  readonly version: string;
  readonly available: boolean;
  readonly state: AccentState;
  /** "Disponível" ou "indisponível: <motivo>". */
  readonly availability: string;
  readonly candidates: string;
  readonly created: string;
  readonly updated: string;
  readonly merged: string;
  readonly unchanged: string;
  readonly cleared: string;
}

/**
 * Resultado por detector de uma execução. Detector indisponível não rodou: suas contagens são
 * travessão (desconhecido), nunca zero. `detectors` nulo (execução não terminou) → lista vazia.
 */
export function detectorRunViews(raw: unknown): DetectorRunView[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  return raw
    .filter((item): item is DetectorRun => typeof item === 'object' && item !== null && typeof (item as { key?: unknown }).key === 'string')
    .map((item) => {
      const available = item.available === true;
      const count = (value: unknown): string => (available && typeof value === 'number' ? formatCount(value) : UNKNOWN);
      return {
        key: item.key,
        label: detectorLabel(item.key),
        version: item.version || UNKNOWN,
        available,
        state: available ? 'ok' : 'warn',
        availability: available ? 'Disponível' : unavailableText(item.reason),
        candidates: count(item.candidates),
        created: count(item.created),
        updated: count(item.updated),
        merged: count(item.merged),
        unchanged: count(item.unchanged),
        cleared: count(item.cleared),
      };
    });
}

/** Contagem de uma execução; `null` (execução não terminou) é desconhecido, nunca zero. */
export function runCount(value: number | null | undefined): string {
  return typeof value === 'number' ? formatCount(value) : UNKNOWN;
}

export function runPeriod(run: Pick<Run, 'period_start' | 'period_end'>): string {
  return `${formatDate(run.period_start)} a ${formatDate(run.period_end)}`;
}

export function runScope(run: Pick<Run, 'client_name' | 'company_id' | 'company_name'>): string {
  return run.company_id ? `${run.client_name} · ${run.company_name ?? 'empresa não identificada'}` : run.client_name;
}

/* ------------------------------------------------------------------ achados */

/**
 * Confiança `"0.9"` → `"90%"`, por deslocamento da vírgula no próprio texto (sem ponto flutuante).
 * Ausente ou inválida → travessão.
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

export interface FindingAmount {
  /** O valor a exibir; `null` = não quantificado. */
  readonly value: string | null;
  readonly nature: ValueNature;
  readonly natureLabel: string;
  /** Texto para leitor de tela e modo texto: nunca "0,00" para desconhecido. */
  readonly text: string;
  /** Método da estimativa, só quando o valor é estimado. */
  readonly method: string | null;
}

/**
 * Valor de um achado para exibição. No estágio "Recuperado" mostra o valor **recuperado**
 * (comprovado), nunca a estimativa. Estimado vem com o método. `null` é "não quantificado".
 */
export function findingAmount(
  finding: Pick<Finding, 'stage' | 'amount' | 'currency' | 'amount_is_estimate' | 'estimation_method' | 'recovered_amount'>,
): FindingAmount {
  if (finding.stage === 'recovered') {
    return {
      value: finding.recovered_amount,
      nature: 'recovered',
      natureLabel: NATURE_LABELS.recovered,
      text: formatMoney(finding.recovered_amount, { currency: finding.currency, unknown: 'valor recuperado não informado' }),
      method: null,
    };
  }
  const estimated = finding.amount_is_estimate && finding.amount !== null;
  return {
    value: finding.amount,
    nature: estimated ? 'estimated' : 'measured',
    natureLabel: finding.amount === null ? NOT_QUANTIFIED : NATURE_LABELS[estimated ? 'estimated' : 'measured'],
    text: formatMoney(finding.amount, { currency: finding.currency, unknown: NOT_QUANTIFIED }) + (estimated ? ' (estimado)' : ''),
    method: estimated ? (finding.estimation_method?.trim() || 'método de estimativa não informado') : null,
  };
}

/** Detectores correlatos agrupados no achado, sem repetir o principal. */
export function correlatedLabels(finding: Pick<Finding, 'detector_key' | 'correlated_detectors'>): string[] {
  return (finding.correlated_detectors ?? []).filter((key) => key !== finding.detector_key).map(detectorLabel);
}

/* ---------------------------------------------------------- filtros e query */

export const FILTER_DEFAULTS = {
  client_id: '',
  company_id: '',
  detector_key: '',
  currency: '',
  date_from: '',
  date_to: '',
  stage: '',
  is_recurring: '',
  amount_is_estimate: '',
  /** Achado aberto no painel lateral (não é filtro). */
  achado: '',
};

export type LeakageFilters = typeof FILTER_DEFAULTS;

/** Filtros que recortam indicadores e detectores (o estágio não entra: os sete sempre aparecem). */
export const SUMMARY_FILTER_KEYS = ['client_id', 'company_id', 'detector_key', 'currency', 'date_from', 'date_to'] as const;
export const FINDING_FILTER_KEYS = [...SUMMARY_FILTER_KEYS, 'stage', 'is_recurring', 'amount_is_estimate'] as const;
export const LIST_ONLY_FILTER_KEYS = ['stage', 'is_recurring', 'amount_is_estimate'] as const;

/** Filtros não vazios, com espaços aparados, prontos para a query string da API. */
export function queryOf(filters: Readonly<Record<string, string>>, keys: readonly string[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const key of keys) {
    const text = (filters[key] ?? '').trim();
    if (text !== '') {
      out[key] = text;
    }
  }
  return out;
}

/* ------------------------------------------------------- execução: formulário */

export interface RunForm {
  client_id: string;
  company_id: string;
  period_start: string;
  period_end: string;
}

function civilDays(a: string, b: string): number {
  const utc = (value: string): number => {
    const [year, month, day] = value.split('-').map((part) => parseInt(part, 10));
    return Date.UTC(year, month - 1, day);
  };
  return Math.round((utc(b) - utc(a)) / 86_400_000);
}

const RUN_FIELD_MESSAGES: Labels = {
  required: 'Campo obrigatório.',
  before_period_start: 'O fim do período não pode ser anterior ao início.',
  period_too_long: `O período não pode passar de ${MAX_PERIOD_DAYS} dias.`,
  not_found: 'Registro não encontrado ou fora do seu escopo.',
};

/** Validação de tela do pedido de detecção, espelhando as recusas 422 do backend. */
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

/** Corpo de `POST /leakage/runs`: a empresa só vai quando escolhida. */
export function buildRunBody(form: RunForm): CreateRunBody {
  const body: CreateRunBody = { client_id: form.client_id, period_start: form.period_start, period_end: form.period_end };
  if (form.company_id !== '') {
    body.company_id = form.company_id;
  }
  return body;
}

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
  return errors.filter((item): item is RawFieldError => typeof item?.field === 'string' && typeof item?.code === 'string');
}

/** Código do problema: o backend o publica como último segmento de `type` (RFC 7807). */
export function problemCode(error: unknown): string | null {
  if (!(error instanceof HttpErrorResponse)) {
    return null;
  }
  const body = error.error as { code?: unknown; type?: unknown } | null;
  if (typeof body?.code === 'string' && body.code !== '') {
    return body.code;
  }
  if (typeof body?.type === 'string' && body.type !== '') {
    return body.type.split(/[/#]/).filter((part) => part !== '').pop() ?? null;
  }
  return null;
}

/** Mensagens por campo de um 422 de `POST /leakage/runs`. */
export function runFieldErrors(error: unknown): Record<string, string> {
  const out: Record<string, string> = {};
  for (const { field, code } of rawFieldErrors(error)) {
    if (!(field in out)) {
      out[field] = RUN_FIELD_MESSAGES[code] ?? fieldMessage(code);
    }
  }
  return out;
}

/* ------------------------------------------------------ mudança de estágio */

export type ProofKind = 'transaction' | 'movement' | 'document';

export interface PromoteForm {
  justification: string;
  /** String decimal vinda de `HxMoneyInput`, ou `null` (vazio). */
  amount: string | null;
  estimation_method: string;
  dismiss_kind: string;
  recovered_amount: string | null;
  proof_kind: string;
  proof_id: string;
}

export function emptyPromoteForm(): PromoteForm {
  return { justification: '', amount: null, estimation_method: '', dismiss_kind: '', recovered_amount: null, proof_kind: 'transaction', proof_id: '' };
}

/** O que o destino exige, segundo o servidor (`transitions[].requires`). */
export function requiresOf(transition: Pick<Transition, 'requires'> | null | undefined): ReadonlySet<string> {
  return new Set(transition?.requires ?? []);
}

/** Campos que o formulário mostra para um destino. Valor apurado é opcional ao validar. */
export interface PromoteFields {
  readonly justification: boolean;
  readonly amount: boolean;
  readonly amountRequired: boolean;
  readonly estimationMethod: boolean;
  readonly dismissKind: boolean;
  readonly recovered: boolean;
  readonly proof: boolean;
}

export function promoteFields(transition: Pick<Transition, 'target_stage' | 'requires'> | null | undefined): PromoteFields {
  const requires = requiresOf(transition);
  return {
    justification: true,
    amount: requires.has('amount') || transition?.target_stage === 'validated',
    amountRequired: requires.has('amount'),
    estimationMethod: requires.has('estimation_method'),
    dismissKind: requires.has('dismiss_kind'),
    recovered: requires.has('recovered_amount'),
    proof: requires.has('proof'),
  };
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

/**
 * Validação de tela da mudança de estágio: exige exatamente o que `requires` pede. Justificativa com
 * ao menos 10 caracteres; "estimado" pede valor e método; descarte pede o tipo; "recuperado" pede
 * valor recuperado positivo e uma comprovação (BR-064). Comparações de valor usam decimal exato.
 */
export function validatePromote(form: PromoteForm, transition: Pick<Transition, 'target_stage' | 'requires'>): Record<string, string> {
  const fields = promoteFields(transition);
  const errors: Record<string, string> = {};
  const length = [...form.justification.trim()].length;
  if (length === 0) {
    errors['justification'] = 'Informe a justificativa.';
  } else if (length < MIN_JUSTIFICATION) {
    errors['justification'] = `A justificativa precisa de ao menos ${MIN_JUSTIFICATION} caracteres.`;
  }
  if (fields.amountRequired && form.amount === null) {
    errors['amount'] = 'Informe o valor estimado.';
  }
  if (fields.estimationMethod && form.estimation_method.trim() === '') {
    errors['estimation_method'] = 'Descreva o método da estimativa.';
  }
  if (fields.dismissKind && !(HUMAN_DISMISS_KINDS as readonly string[]).includes(form.dismiss_kind)) {
    errors['dismiss_kind'] = 'Escolha o tipo de descarte.';
  }
  if (fields.recovered && compareDecimal(form.recovered_amount, '0') !== 1) {
    errors['recovered_amount'] = 'Informe o valor recuperado, maior que zero.';
  }
  if (fields.proof) {
    const id = form.proof_id.trim();
    if (id === '') {
      errors['proof'] = 'Informe a comprovação: recuperado exige o registro ou documento que comprova o crédito.';
    } else if (!UUID.test(id)) {
      errors['proof'] = 'Identificador inválido: use o identificador (UUID) do registro ou documento.';
    }
  }
  return errors;
}

/** Corpo de `POST /leakage/findings/:id/promote`: só os campos que o destino usa. */
export function buildPromoteBody(form: PromoteForm, transition: Pick<Transition, 'target_stage' | 'requires'>): PromoteBody {
  const fields = promoteFields(transition);
  const body: PromoteBody = { target_stage: transition.target_stage, justification: form.justification.trim() };
  if (fields.amount && form.amount !== null) {
    body.amount = form.amount;
  }
  if (fields.estimationMethod) {
    body.estimation_method = form.estimation_method.trim();
  }
  if (fields.dismissKind) {
    body.dismiss_kind = form.dismiss_kind;
  }
  if (fields.recovered && form.recovered_amount !== null) {
    body.recovered_amount = form.recovered_amount;
  }
  if (fields.proof) {
    const id = form.proof_id.trim();
    if (form.proof_kind === 'movement') {
      body.proof_movement_id = id;
    } else if (form.proof_kind === 'document') {
      body.proof_document_id = id;
    } else {
      body.proof_transaction_id = id;
    }
  }
  return body;
}

const PROMOTE_FIELD_MESSAGES: Readonly<Record<string, Labels>> = {
  justification: { required: `A justificativa precisa de ao menos ${MIN_JUSTIFICATION} caracteres.` },
  amount: { required: 'Informe o valor estimado.' },
  estimation_method: { required: 'Descreva o método da estimativa.' },
  dismiss_kind: { invalid_value: 'Escolha o tipo de descarte.' },
  recovered_amount: {
    required: 'Informe o valor recuperado, maior que zero.',
    recovered_exceeds_amount: 'O valor recuperado não pode ser maior que o valor apurado do achado.',
  },
  proof: {
    proof_required: 'Informe a comprovação: recuperado exige o registro ou documento que comprova o crédito.',
    not_found: 'Comprovação não encontrada: precisa ser um crédito (entrada) ou documento do mesmo cliente.',
    invalid_uuid: 'Identificador de comprovação inválido.',
  },
  target_stage: { invalid_value: 'Estágio de destino inválido.' },
};

const PROOF_FIELDS = ['proof_transaction_id', 'proof_movement_id', 'proof_document_id'];
const GENERIC_422 = 'A requisição tem campos inválidos';

export interface PromoteFailure {
  /** Mensagens por campo do formulário (`proof_*_id` caem em `proof`). */
  readonly fields: Record<string, string>;
  /** Mensagem geral: o `detail` do servidor em 409 e em regra de negócio. */
  readonly message: string | null;
  readonly code: string | null;
  /** 409: o estado exibido pode estar velho — ofereça recarregar. */
  readonly conflict: boolean;
}

/**
 * Traduz a falha da mudança de estágio. 409 (`invalid_transition`, `managed_by_dispute`,
 * `use_dispute_flow`, …) mostra a mensagem do servidor, sem reinterpretar. 422 vai para os campos.
 */
export function promoteFailure(error: unknown, problem: ApiProblem): PromoteFailure {
  const code = problemCode(error);
  const fields: Record<string, string> = {};
  for (const item of rawFieldErrors(error)) {
    const field = PROOF_FIELDS.includes(item.field) ? 'proof' : item.field;
    if (!(field in fields)) {
      fields[field] = PROMOTE_FIELD_MESSAGES[field]?.[item.code] ?? fieldMessage(item.code);
    }
  }
  if (problem.status === 422 && Object.keys(fields).length > 0) {
    const generic = problem.detail.trim() === GENERIC_422 || problem.detail.trim() === 'Revise os campos destacados.';
    return { fields, message: generic ? null : problem.detail, code, conflict: false };
  }
  return { fields: {}, message: problem.detail, code, conflict: problem.status === 409 };
}

/* ----------------------------------------------------------------- histórico */

function eventDetail(event: LeakageEvent): string | null {
  const parts: string[] = [];
  if (event.from_stage || event.to_stage) {
    parts.push(
      event.from_stage && event.to_stage
        ? `De “${stageLabel(event.from_stage)}” para “${stageLabel(event.to_stage)}”.`
        : `Estágio: ${stageLabel(event.to_stage ?? event.from_stage)}.`,
    );
  }
  if (event.justification?.trim()) {
    parts.push(`Justificativa: ${event.justification.trim()}`);
  }
  return parts.length > 0 ? parts.join(' ') : null;
}

/** Histórico do achado → linha do tempo. Evento do motor aparece como "motor de detecção". */
export function eventTimeline(events: readonly LeakageEvent[] | null | undefined): HxTimelineEvent[] {
  return (events ?? []).map((event) => ({
    id: event.id,
    at: event.created_at,
    actor: event.actor?.full_name || (event.actor_type === 'user' ? null : 'Motor de detecção'),
    action:
      event.event_type === 'stage_changed' && event.to_stage
        ? `${eventLabel(event.event_type)}: ${stageLabel(event.to_stage)}`
        : eventLabel(event.event_type),
    detail: eventDetail(event),
    state: event.event_type === 'condition_cleared' ? 'warn' : 'neutral',
    data: event.details ?? undefined,
  }));
}
