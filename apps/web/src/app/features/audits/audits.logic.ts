/**
 * Lógica pura das telas de auditoria e contestação: rótulos, tons, o que cada estado permite,
 * validação de formulários e tradução de erros. Nada aqui toca HTTP nem Angular (além de tipos).
 *
 * Dinheiro, taxa e confiança chegam como `string` decimal e só são formatados para exibição:
 * nenhuma função deste arquivo usa `Number()`/`parseFloat` para fazer conta, e nada soma moedas.
 */
import { HttpErrorResponse } from '@angular/common/http';

import { Problem, fieldMessage, problemOf } from '../../core/api';
import { AccentState, HxOption, HxTimelineEvent, formatDate, isCivilDate } from '../../ui';
import {
  AUDIT_CATEGORIES,
  AUDIT_STATUSES,
  Audit,
  CLASSIFICATIONS,
  CLASSIFICATION_BASES,
  CloseDisputeBody,
  CreateAuditBody,
  CreateDisputeBody,
  DISPUTABLE_CLASSIFICATIONS,
  DISPUTE_STATUSES,
  DisputeEvent,
  DisputeEventBody,
  EVIDENCE_TYPES,
  EvidenceBody,
  FEE_TYPES,
  FINDING_STATUSES,
  Finding,
  HistoryEvent,
  Lock,
  RecoveryBody,
  SubmitBody,
} from './audits.model';

export const UNKNOWN = '—';
export const POLL_INTERVAL_MS = 2500;
/** Tamanho mínimo de fundamentação, motivo e justificativa (`minRationaleSize`/`minTextSize` no backend). */
export const MIN_TEXT = 10;
export const MAX_TEXT = 4000;

type Labels = Readonly<Record<string, string>>;
type Tones = Readonly<Record<string, AccentState>>;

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

export const AUDIT_STATUS_LABELS: Labels = {
  draft: 'Rascunho',
  queued: 'Na fila',
  running: 'Em execução',
  in_review: 'Em revisão',
  validated: 'Validada',
  approved: 'Aprovada',
  rejected: 'Rejeitada',
  closed: 'Encerrada',
  failed: 'Falhou',
};

const AUDIT_STATUS_TONES: Tones = {
  draft: 'neutral',
  queued: 'neutral',
  running: 'cold',
  in_review: 'cold',
  validated: 'cold',
  approved: 'ok',
  rejected: 'warn',
  closed: 'neutral',
  failed: 'hot',
};

export const CATEGORY_LABELS: Labels = {
  all: 'Todas as cobranças',
  acquiring_fees: 'Taxas de adquirência',
  anticipation: 'Antecipação',
  bank_tariffs: 'Tarifas bancárias',
  interest_penalties: 'Juros e multas',
  other_charges: 'Outros encargos',
};

export const PRIORITY_LABELS: Labels = { low: 'Baixa', normal: 'Normal', high: 'Alta', critical: 'Crítica' };

export const FINDING_STATUS_LABELS: Labels = {
  pending_review: 'Pendente de revisão',
  no_review_needed: 'Não exige revisão',
  reviewed: 'Revisado',
  approved: 'Aprovado',
  rejected: 'Devolvido ao revisor',
};

const FINDING_STATUS_TONES: Tones = {
  pending_review: 'cold',
  no_review_needed: 'neutral',
  reviewed: 'cold',
  approved: 'ok',
  rejected: 'warn',
};

/**
 * Rótulos fiéis das nove classificações. "Sem base documental" NÃO é "indevida", e "Divergência
 * identificada" NÃO é "irregularidade": só `irregular_confirmed` usa a palavra irregularidade.
 */
export const CLASSIFICATION_LABELS: Labels = {
  regular: 'Regular',
  divergence_identified: 'Divergência identificada',
  possibly_undue: 'Possivelmente indevida',
  duplicated: 'Duplicada',
  above_contracted_rate: 'Acima da taxa contratada',
  no_documentary_basis_found: 'Sem base documental',
  possible_tax_inconsistency: 'Inconsistência tributária',
  requires_specialist_review: 'Requer revisão especializada',
  irregular_confirmed: 'Irregularidade confirmada',
};

/** Só a irregularidade confirmada é "hot". Falta de base documental é ausência de informação, não acusação. */
const CLASSIFICATION_TONES: Tones = {
  regular: 'ok',
  divergence_identified: 'warn',
  possibly_undue: 'warn',
  duplicated: 'warn',
  above_contracted_rate: 'warn',
  no_documentary_basis_found: 'neutral',
  possible_tax_inconsistency: 'warn',
  requires_specialist_review: 'cold',
  irregular_confirmed: 'hot',
};

export const FEE_TYPE_LABELS: Labels = {
  mdr: 'MDR',
  anticipation: 'Antecipação',
  installment: 'Parcelamento',
  bank_tariff: 'Tarifa bancária',
  gateway: 'Gateway',
  processing: 'Processamento',
  interest: 'Juros',
  penalty: 'Multa',
  other: 'Outro encargo',
};

export const EXPECTED_SOURCE_LABELS: Labels = {
  contract_clause: 'Cláusula contratual',
  contract_amendment: 'Aditivo contratual',
  fee_table: 'Tabela de tarifas',
  provider_doc: 'Documento do provedor',
  legal_rule: 'Norma legal',
  none: 'Nenhuma fonte encontrada',
};

export const EVIDENCE_TYPE_LABELS: Labels = {
  contract_clause: 'Cláusula contratual',
  fee_table: 'Tabela de tarifas',
  statement_line: 'Linha de extrato',
  invoice: 'Fatura',
  receipt: 'Comprovante',
  provider_doc: 'Documento do provedor',
  legal_rule: 'Norma legal',
  calculation: 'Memória de cálculo',
  external_file: 'Arquivo externo',
  raw_record: 'Registro bruto',
  reconciliation_result: 'Resultado de conciliação',
  market_reference: 'Referência de mercado (contexto, não é base)',
};

export const BASIS_LABELS: Labels = {
  contract_clause: 'Cláusula contratual',
  fee_table: 'Tabela de tarifas',
  provider_doc: 'Documento do provedor',
  legal_rule: 'Norma legal',
  document: 'Documento',
  market_comparison: 'Comparação com o mercado (contexto, não fundamenta)',
};

export const ORIGIN_LABELS: Labels = { engine: 'Motor de auditoria', human: 'Pessoa' };

export const HISTORY_EVENT_LABELS: Labels = {
  created: 'Achado criado pelo motor',
  recomputed: 'Recalculado em nova execução',
  classified: 'Classificado',
  reviewed: 'Revisado',
  approved: 'Aprovado',
  rejected: 'Devolvido ao revisor',
  reopened: 'Reaberto',
  evidence_added: 'Evidência anexada',
  evidence_revoked: 'Evidência revogada',
  flagged_for_reevaluation: 'Marcado para reavaliação',
  reevaluation_resolved: 'Reavaliação resolvida',
  superseded: 'Substituído por nova execução',
  closed: 'Encerrado',
};

export const DISPUTE_STATUS_LABELS: Labels = {
  draft: 'Rascunho',
  internal_review: 'Em revisão interna',
  awaiting_authorization: 'Aguardando autorização',
  authorized: 'Autorizada',
  submitted: 'Envio registrado',
  in_progress: 'Em andamento',
  partially_recovered: 'Parcialmente recuperada',
  recovered: 'Recuperada',
  rejected: 'Rejeitada pela contraparte',
  closed: 'Encerrada',
};

const DISPUTE_STATUS_TONES: Tones = {
  draft: 'neutral',
  internal_review: 'cold',
  awaiting_authorization: 'cold',
  authorized: 'ok',
  submitted: 'cold',
  in_progress: 'cold',
  partially_recovered: 'warn',
  recovered: 'ok',
  rejected: 'warn',
  closed: 'neutral',
};

/** "submitted" é o REGISTRO de um envio feito por uma pessoa: o rótulo nunca diz que o sistema enviou. */
export const DISPUTE_EVENT_LABELS: Labels = {
  created: 'Contestação criada',
  updated: 'Dados alterados',
  finding_added: 'Achado incluído',
  finding_removed: 'Achado retirado',
  sent_to_internal_review: 'Encaminhada à revisão interna',
  authorization_requested: 'Autorização solicitada',
  authorized: 'Autorizada (dossiê congelado)',
  authorization_refused: 'Autorização recusada',
  submitted: 'Envio registrado (feito por uma pessoa, fora do sistema)',
  response_recorded: 'Resposta registrada',
  note: 'Anotação',
  recovery_recorded: 'Recuperação registrada',
  recovery_reversed: 'Recuperação estornada',
  closed: 'Encerrada',
};

export const RESPONSE_OUTCOME_LABELS: Labels = {
  accepted: 'Aceita',
  partially_accepted: 'Aceita em parte',
  rejected: 'Recusada',
  pending: 'Pendente',
};

export const CLOSE_OUTCOME_LABELS: Labels = {
  recovered: 'Recuperada',
  partially_recovered: 'Parcialmente recuperada',
  not_recovered: 'Não recuperada',
  withdrawn: 'Retirada',
};

export const auditStatusLabel = (status: string | null | undefined): string => labelIn(AUDIT_STATUS_LABELS, status);
export const auditStatusTone = (status: string): AccentState => AUDIT_STATUS_TONES[status] ?? 'neutral';
export const categoryLabel = (key: string | null | undefined): string => labelIn(CATEGORY_LABELS, key);
export const findingStatusLabel = (status: string | null | undefined): string => labelIn(FINDING_STATUS_LABELS, status);
export const findingStatusTone = (status: string): AccentState => FINDING_STATUS_TONES[status] ?? 'neutral';
export const classificationLabel = (key: string | null | undefined): string => labelIn(CLASSIFICATION_LABELS, key);
export const classificationTone = (key: string): AccentState => CLASSIFICATION_TONES[key] ?? 'neutral';
export const feeTypeLabel = (key: string | null | undefined): string => labelIn(FEE_TYPE_LABELS, key);
export const expectedSourceLabel = (key: string | null | undefined): string => labelIn(EXPECTED_SOURCE_LABELS, key);
export const evidenceTypeLabel = (key: string | null | undefined): string => labelIn(EVIDENCE_TYPE_LABELS, key);
export const originLabel = (key: string | null | undefined): string => labelIn(ORIGIN_LABELS, key);
export const disputeStatusLabel = (status: string | null | undefined): string => labelIn(DISPUTE_STATUS_LABELS, status);
export const disputeStatusTone = (status: string): AccentState => DISPUTE_STATUS_TONES[status] ?? 'neutral';
export const closeOutcomeLabel = (key: string | null | undefined): string => labelIn(CLOSE_OUTCOME_LABELS, key);

export const AUDIT_STATUS_OPTIONS = optionsOf(AUDIT_STATUSES, AUDIT_STATUS_LABELS);
export const CATEGORY_OPTIONS = optionsOf(AUDIT_CATEGORIES, CATEGORY_LABELS);
export const FINDING_STATUS_OPTIONS = optionsOf(FINDING_STATUSES, FINDING_STATUS_LABELS);
export const CLASSIFICATION_OPTIONS = optionsOf(CLASSIFICATIONS, CLASSIFICATION_LABELS);
export const FEE_TYPE_OPTIONS = optionsOf(FEE_TYPES, FEE_TYPE_LABELS);
export const EVIDENCE_TYPE_OPTIONS = optionsOf(EVIDENCE_TYPES, EVIDENCE_TYPE_LABELS);
export const BASIS_OPTIONS = optionsOf(CLASSIFICATION_BASES, BASIS_LABELS);
export const DISPUTE_STATUS_OPTIONS = optionsOf(DISPUTE_STATUSES, DISPUTE_STATUS_LABELS);
export const RESPONSE_OUTCOME_OPTIONS = optionsOf(['accepted', 'partially_accepted', 'rejected', 'pending'], RESPONSE_OUTCOME_LABELS);
/** Só os desfechos que a pessoa escolhe; os de valor recuperado quem decide são os valores. */
export const CLOSE_OUTCOME_OPTIONS = optionsOf(['not_recovered', 'withdrawn'], CLOSE_OUTCOME_LABELS);
export const YES_NO_OPTIONS: readonly HxOption[] = [
  { value: 'true', label: 'Sim' },
  { value: 'false', label: 'Não' },
];


/* --------------------------------------------------------------- formatação */

/** Percentual já em pontos percentuais ("2.500000" → "2,5%"). `null` é desconhecido: travessão. */
export function formatPercent(raw: string | null | undefined): string {
  if (raw === null || raw === undefined || !/^-?\d+(\.\d+)?$/.test(raw.trim())) {
    return UNKNOWN;
  }
  const [whole, fraction = ''] = raw.trim().split('.');
  const rest = fraction.replace(/0+$/, '');
  return `${whole}${rest === '' ? '' : `,${rest}`}%`;
}

/** Confiança é fração de 0 a 1 em string ("0.8125" → "81,25%"), convertida deslocando a vírgula. */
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

export function periodText(start: string | null | undefined, end: string | null | undefined): string {
  return `${formatDate(start)} a ${formatDate(end)}`;
}

/** Motivos de uma trava, sempre como lista (o backend manda `[]`; `null` é tolerado). */
export function lockReasons(lock: Lock | null | undefined): readonly string[] {
  return lock?.reasons ?? [];
}

export function lockAllowed(lock: Lock | null | undefined): boolean {
  return lock?.allowed === true;
}

/* ------------------------------------------------- o que o estado da auditoria permite */

export function isAuditPending(status: string): boolean {
  return status === 'queued' || status === 'running';
}

function lockOf(...reasons: (string | null)[]): Lock {
  const list = reasons.filter((reason): reason is string => reason !== null);
  return { allowed: list.length === 0, reasons: list };
}

export interface AuditActions {
  readonly run: Lock;
  readonly approve: Lock;
  readonly reject: Lock;
  readonly close: Lock;
}

/**
 * Espelha as regras de estado de `audits/service.go` para explicar o botão desabilitado. O backend
 * continua sendo a autoridade: o que passar daqui ainda pode ser recusado lá, e a recusa é exibida.
 */
export function auditActions(audit: Pick<Audit, 'status' | 'pending_review_count'>): AuditActions {
  const reviewable = audit.status === 'in_review' || audit.status === 'validated';
  return {
    run: lockOf(
      isAuditPending(audit.status) ? 'A auditoria já está na fila ou em execução.' : null,
      audit.status === 'approved' || audit.status === 'closed'
        ? 'Auditoria aprovada ou encerrada não é reexecutada: crie uma nova auditoria para reavaliar o período.'
        : null,
    ),
    approve: lockOf(
      reviewable ? null : 'Só uma auditoria executada e em revisão pode ser aprovada.',
      reviewable && audit.pending_review_count > 0
        ? `Há ${audit.pending_review_count} achado(s) pendente(s) de revisão: a aprovação exige zero pendentes ou devolvidos.`
        : null,
    ),
    reject: lockOf(reviewable ? null : 'Só uma auditoria executada e em revisão pode ser rejeitada.'),
    close: lockOf(
      ['approved', 'rejected', 'draft', 'failed'].includes(audit.status)
        ? null
        : 'Só uma auditoria aprovada, rejeitada, em rascunho ou com falha pode ser encerrada.',
    ),
  };
}

export function runLabel(audit: Pick<Audit, 'run_count'>): string {
  return audit.run_count > 0 ? 'Reexecutar' : 'Executar';
}

/**
 * Um achado só entra em contestação se a auditoria está aprovada, ele está aprovado, vigente, fora de
 * outra contestação e com uma classificação conclusiva. Devolve o motivo de NÃO poder, ou `null`.
 * "Divergência identificada" e "sem base documental" não são conclusão e não sustentam contestação.
 */
export function disputeBlock(finding: Pick<Finding, 'status' | 'classification' | 'active' | 'dispute_id' | 'audit_status'>): string | null {
  if (finding.audit_status !== 'approved') {
    return 'A auditoria precisa estar aprovada.';
  }
  if (!finding.active) {
    return 'O achado foi encerrado.';
  }
  if (finding.status !== 'approved') {
    return 'O achado precisa estar aprovado.';
  }
  if (finding.dispute_id !== null) {
    return 'O achado já integra uma contestação.';
  }
  if (!DISPUTABLE_CLASSIFICATIONS.includes(finding.classification)) {
    return `"${classificationLabel(finding.classification)}" não é uma conclusão que sustente contestação.`;
  }
  return null;
}

/* ------------------------------------------------------------------ filtros */

/** Chaves da URL da tela → parâmetros de `GET /audits/:id/findings`. */
const FINDING_FILTER_PARAMS: Readonly<Record<string, string>> = {
  classification: 'classification',
  finding_status: 'status',
  fee_type: 'fee_type',
  has_impact: 'has_impact',
  needs_reevaluation: 'needs_reevaluation',
};
export const FINDING_FILTER_KEYS = Object.keys(FINDING_FILTER_PARAMS);

export function pick(filters: Readonly<Record<string, string>>, keys: readonly string[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const key of keys) {
    const value = filters[key];
    if (value !== undefined && value !== '') {
      out[key] = value;
    }
  }
  return out;
}

export function findingsQuery(filters: Readonly<Record<string, string>>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [key, param] of Object.entries(FINDING_FILTER_PARAMS)) {
    const value = filters[key];
    if (value !== undefined && value !== '') {
      out[param] = value;
    }
  }
  return out;
}

export function disputesQuery(filters: Readonly<Record<string, string>>): Record<string, string> {
  const out = pick(filters, ['client_id', 'audit_id']);
  if (filters['dispute_status']) {
    out['status'] = filters['dispute_status'];
  }
  return out;
}

/* ------------------------------------------------------------- validação */

export type Errors = Readonly<Record<string, string>>;

function length(text: string): number {
  return [...text.trim()].length;
}

/** Texto obrigatório com tamanho mínimo (fundamentação, motivo, justificativa). */
export function requiredText(text: string, what: string, min = MIN_TEXT): string | null {
  const size = length(text);
  if (size === 0) {
    return `Informe ${what}.`;
  }
  if (size < min) {
    return `Escreva ao menos ${min} caracteres.`;
  }
  if (size > MAX_TEXT) {
    return `Use no máximo ${MAX_TEXT} caracteres.`;
  }
  return null;
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export function isUuid(text: string): boolean {
  return UUID.test(text.trim());
}

function idError(text: string, what: string): string | null {
  if (text.trim() === '') {
    return `Informe ${what}.`;
  }
  return isUuid(text) ? null : 'Identificador inválido (esperado um UUID).';
}

export interface AuditForm {
  readonly client_id: string;
  readonly company_id: string;
  readonly title: string;
  readonly category: string;
  readonly period_start: string;
  readonly period_end: string;
  readonly run: boolean;
}

export function validateAuditForm(form: AuditForm): Errors {
  const errors: Record<string, string> = {};
  if (form.client_id === '') {
    errors['client_id'] = 'Escolha o cliente.';
  }
  if (!isCivilDate(form.period_start)) {
    errors['period_start'] = 'Informe o início do período.';
  }
  if (!isCivilDate(form.period_end)) {
    errors['period_end'] = 'Informe o fim do período.';
  } else if (isCivilDate(form.period_start) && form.period_end < form.period_start) {
    errors['period_end'] = 'O fim do período não pode ser anterior ao início.';
  }
  if (length(form.title) > 200) {
    errors['title'] = 'Título longo demais.';
  }
  return errors;
}

export function buildAuditBody(form: AuditForm): CreateAuditBody {
  const body: CreateAuditBody = { client_id: form.client_id, period_start: form.period_start, period_end: form.period_end };
  if (form.company_id !== '') {
    body.company_id = form.company_id;
  }
  if (form.title.trim() !== '') {
    body.title = form.title.trim();
  }
  if (form.category !== '') {
    body.category = form.category;
  }
  if (form.run) {
    body.run = true;
  }
  return body;
}

/** Classificar exige a classificação e a fundamentação (≥ 10 caracteres); o fundamento é opcional. */
export function validateClassify(classification: string, rationale: string): Errors {
  const errors: Record<string, string> = {};
  if (classification === '') {
    errors['classification'] = 'Escolha a classificação.';
  }
  const text = requiredText(rationale, 'a fundamentação');
  if (text !== null) {
    errors['rationale'] = text;
  }
  return errors;
}

/** Alvos aceitos por tipo de evidência (`evidenceRequires` no backend). Vazio = basta a nota. */
export const EVIDENCE_TARGETS: Readonly<Record<string, readonly string[]>> = {
  contract_clause: ['contract_clause_id'],
  fee_table: ['document_id'],
  invoice: ['document_id'],
  receipt: ['document_id'],
  provider_doc: ['document_id'],
  external_file: ['document_id'],
  legal_rule: ['tax_rule_id', 'document_id'],
  statement_line: ['movement_id', 'transaction_id', 'document_id'],
  raw_record: ['raw_record_id'],
  reconciliation_result: ['reconciliation_item_id'],
  calculation: [],
  market_reference: [],
};

export const TARGET_LABELS: Labels = {
  document_id: 'Documento',
  contract_clause_id: 'Cláusula contratual',
  tax_rule_id: 'Regra tributária',
  transaction_id: 'Transação',
  movement_id: 'Movimentação',
  raw_record_id: 'Registro bruto',
  reconciliation_item_id: 'Resultado de conciliação',
};

export function evidenceTargets(type: string): readonly HxOption[] {
  return (EVIDENCE_TARGETS[type] ?? []).map((value) => ({ value, label: TARGET_LABELS[value] ?? value }));
}

export interface EvidenceForm {
  readonly evidence_type: string;
  /** Campo de alvo escolhido (`document_id`, `movement_id`...). */
  readonly target: string;
  readonly target_id: string;
  readonly document_version: string;
  readonly page_number: string;
  readonly excerpt: string;
  readonly note: string;
}

function positiveInt(text: string): boolean {
  return /^[1-9]\d*$/.test(text.trim());
}

export function validateEvidence(form: EvidenceForm): Errors {
  const errors: Record<string, string> = {};
  if (form.evidence_type === '') {
    errors['evidence_type'] = 'Escolha o tipo de evidência.';
    return errors;
  }
  const targets = EVIDENCE_TARGETS[form.evidence_type] ?? [];
  if (targets.length === 0) {
    if (form.note.trim() === '') {
      errors['note'] = 'Este tipo de evidência exige a nota.';
    }
  } else {
    if (!targets.includes(form.target)) {
      errors['target'] = 'Escolha o alvo da evidência.';
    }
    const problem = idError(form.target_id, 'o identificador do alvo');
    if (problem !== null) {
      errors['target_id'] = problem;
    }
  }
  if (form.target === 'document_id') {
    if (form.document_version.trim() !== '' && !positiveInt(form.document_version)) {
      errors['document_version'] = 'Versão inválida.';
    }
    if (form.page_number.trim() !== '' && !positiveInt(form.page_number)) {
      errors['page_number'] = 'Página inválida.';
    }
  }
  return errors;
}

export function buildEvidenceBody(form: EvidenceForm): EvidenceBody {
  const body: EvidenceBody = { evidence_type: form.evidence_type };
  const targets = EVIDENCE_TARGETS[form.evidence_type] ?? [];
  if (targets.includes(form.target) && form.target_id.trim() !== '') {
    (body as unknown as Record<string, string>)[form.target] = form.target_id.trim();
  }
  if (form.target === 'document_id' && targets.includes('document_id')) {
    // Versão e página são ordinais inteiros (não dinheiro): `parseInt` aqui é seguro.
    if (positiveInt(form.document_version)) {
      body.document_version = Number.parseInt(form.document_version.trim(), 10);
    }
    if (positiveInt(form.page_number)) {
      body.page_number = Number.parseInt(form.page_number.trim(), 10);
    }
    if (form.excerpt.trim() !== '') {
      body.excerpt = form.excerpt.trim();
    }
  }
  if (form.note.trim() !== '') {
    body.note = form.note.trim();
  }
  return body;
}

export interface DisputeForm {
  readonly counterparty: string;
  readonly grounds: string;
  readonly deadline: string;
}

export function validateDisputeForm(form: DisputeForm, findingIds: readonly string[] | null = null): Errors {
  const errors: Record<string, string> = {};
  if (findingIds !== null && findingIds.length === 0) {
    errors['finding_ids'] = 'Selecione ao menos um achado aprovado.';
  }
  if (form.counterparty.trim() === '') {
    errors['counterparty'] = 'Informe a contraparte.';
  }
  if (form.deadline !== '' && !isCivilDate(form.deadline)) {
    errors['deadline'] = 'Data inválida.';
  }
  return errors;
}

export function buildDisputeBody(auditId: string, findingIds: readonly string[], form: DisputeForm): CreateDisputeBody {
  const body: CreateDisputeBody = { audit_id: auditId, finding_ids: [...findingIds], counterparty: form.counterparty.trim() };
  if (form.grounds.trim() !== '') {
    body.grounds = form.grounds.trim();
  }
  if (form.deadline !== '') {
    body.deadline = form.deadline;
  }
  return body;
}

export interface SubmissionForm {
  readonly channel_detail: string;
  readonly sent_on: string;
  readonly protocol: string;
  readonly note: string;
}

/** Registro de envio: a pessoa informa por onde e quando ELA enviou. */
export function validateSubmission(form: SubmissionForm, today: string): Errors {
  const errors: Record<string, string> = {};
  if (form.channel_detail.trim() === '') {
    errors['channel_detail'] = 'Informe por qual canal você enviou.';
  }
  if (!isCivilDate(form.sent_on)) {
    errors['sent_on'] = 'Informe a data em que o envio foi feito.';
  } else if (form.sent_on > today) {
    errors['sent_on'] = 'A data do envio não pode ser futura.';
  }
  return errors;
}

export function buildSubmissionBody(form: SubmissionForm): SubmitBody {
  // Sem `channel`: o único canal é o manual, e é o servidor que o grava.
  const body: SubmitBody = { channel_detail: form.channel_detail.trim(), sent_on: form.sent_on };
  if (form.protocol.trim() !== '') {
    body.protocol = form.protocol.trim();
  }
  if (form.note.trim() !== '') {
    body.note = form.note.trim();
  }
  return body;
}

export const PROOF_OPTIONS: readonly HxOption[] = [
  { value: 'credit_transaction_id', label: 'Transação de crédito' },
  { value: 'credit_movement_id', label: 'Movimentação de crédito' },
  { value: 'evidence_document_id', label: 'Documento comprobatório' },
];

export interface RecoveryForm {
  /** String decimal canônica vinda de `HxMoneyInput`; `null` = não informado. */
  readonly amount: string | null;
  readonly received_on: string;
  readonly proof_kind: string;
  readonly proof_id: string;
  /** Parcela por achado (id do achado de auditoria → valor decimal ou `null`). */
  readonly allocations: Readonly<Record<string, string | null>>;
  readonly note: string;
}

/**
 * Recuperação só existe com comprovação (BR-096). Com mais de um achado no dossiê, o valor é
 * repartido por achado. Nenhuma conta é feita aqui: a conferência da soma é do servidor.
 */
export function validateRecovery(form: RecoveryForm, findingIds: readonly string[], today: string): Errors {
  const errors: Record<string, string> = {};
  if (form.amount === null || !/^\d+(\.\d+)?$/.test(form.amount) || /^0+(\.0+)?$/.test(form.amount)) {
    errors['amount'] = 'Informe o valor recuperado (maior que zero).';
  }
  if (!isCivilDate(form.received_on)) {
    errors['received_on'] = 'Informe a data do recebimento.';
  } else if (form.received_on > today) {
    errors['received_on'] = 'A data do recebimento não pode ser futura.';
  }
  if (!PROOF_OPTIONS.some((option) => option.value === form.proof_kind)) {
    errors['proof_kind'] = 'Escolha a comprovação: sem comprovação não há valor recuperado.';
  }
  if (form.proof_id.trim() === '') {
    errors['proof_id'] = 'Informe o identificador da comprovação: sem comprovação não há valor recuperado.';
  } else if (!isUuid(form.proof_id)) {
    errors['proof_id'] = 'Identificador inválido (esperado um UUID).';
  }
  if (findingIds.length > 1 && !findingIds.some((id) => form.allocations[id] !== null && form.allocations[id] !== undefined)) {
    errors['allocations'] = 'Com mais de um achado, informe a parcela recuperada de cada achado.';
  }
  return errors;
}

export function buildRecoveryBody(form: RecoveryForm, findingIds: readonly string[]): RecoveryBody {
  const body: RecoveryBody = { amount: form.amount ?? '', received_on: form.received_on };
  if (form.proof_kind === 'credit_transaction_id' || form.proof_kind === 'credit_movement_id' || form.proof_kind === 'evidence_document_id') {
    body[form.proof_kind] = form.proof_id.trim();
  }
  if (findingIds.length > 1) {
    body.allocations = findingIds
      .map((id) => ({ audit_finding_id: id, amount: form.allocations[id] }))
      .filter((item): item is { audit_finding_id: string; amount: string } => typeof item.amount === 'string');
  }
  if (form.note.trim() !== '') {
    body.note = form.note.trim();
  }
  return body;
}

export function buildCloseBody(outcome: string, reason: string): CloseDisputeBody {
  const body: CloseDisputeBody = { reason: reason.trim() };
  if (outcome !== '') {
    body.outcome = outcome;
  }
  return body;
}

export function buildEventBody(kind: 'response_recorded' | 'note', description: string, outcome: string, occurredOn: string): DisputeEventBody {
  const body: DisputeEventBody = { event_type: kind, description: description.trim() };
  if (kind === 'response_recorded' && outcome !== '') {
    body.outcome = outcome;
  }
  if (occurredOn !== '') {
    body.occurred_on = occurredOn;
  }
  return body;
}

/* ----------------------------------------------------------- erros da API */

const FIELD_LABELS: Labels = {
  client_id: 'Cliente',
  company_id: 'Empresa',
  period_start: 'Início do período',
  period_end: 'Fim do período',
  title: 'Título',
  category: 'Categoria',
  classification: 'Classificação',
  rationale: 'Fundamentação',
  basis: 'Fundamento',
  reason: 'Motivo',
  note: 'Nota',
  evidence_type: 'Tipo de evidência',
  document_id: 'Documento',
  document_version: 'Versão do documento',
  page_number: 'Página',
  excerpt: 'Trecho',
  contract_clause_id: 'Cláusula contratual',
  tax_rule_id: 'Regra tributária',
  transaction_id: 'Transação',
  movement_id: 'Movimentação',
  raw_record_id: 'Registro bruto',
  reconciliation_item_id: 'Resultado de conciliação',
  audit_id: 'Auditoria',
  finding_ids: 'Achados',
  counterparty: 'Contraparte',
  grounds: 'Fundamentação',
  deadline: 'Prazo',
  channel: 'Canal',
  channel_detail: 'Canal informado',
  sent_on: 'Data do envio',
  protocol: 'Protocolo',
  description: 'Descrição',
  outcome: 'Desfecho',
  occurred_on: 'Data',
  amount: 'Valor',
  received_on: 'Data do recebimento',
  credit_transaction_id: 'Transação de crédito',
  credit_movement_id: 'Movimentação de crédito',
  evidence_document_id: 'Documento comprobatório',
  allocations: 'Parcelas por achado',
  'Idempotency-Key': 'Chave de idempotência',
};

/** Códigos desta fase que `core/api/problem.ts` ainda não traduz. */
const CODE_MESSAGES: Labels = {
  proof_required: 'Sem comprovação não há valor recuperado: informe a transação de crédito, a movimentação ou o documento.',
  in_the_future: 'A data não pode ser futura.',
  before_authorization: 'A data não pode ser anterior à autorização.',
  not_found: 'Registro não encontrado ou fora do seu escopo.',
};

export interface Failure {
  readonly status: number;
  /** Código da regra: o sufixo de `type` (ex.: `no_documentary_basis`, `mfa_required`). */
  readonly code: string | null;
  /** Texto pronto para exibir. Regra de negócio: o `detail` do servidor, sem reescrita. */
  readonly message: string;
  /** 409: o estado mudou no servidor; recarregar mostra o estado atual. */
  readonly stale: boolean;
}

/**
 * Traduz a falha de uma ação. 422/409/403 de regra de negócio trazem o `detail` do servidor e ele é
 * exibido como veio (ex.: BR-041). Validação de campos (`validation_failed`) vira "Campo: mensagem".
 */
export function failureOf(error: unknown): Failure {
  const problem = problemOf(error);
  const body =
    error instanceof HttpErrorResponse && typeof error.error === 'object' && error.error !== null
      ? (error.error as Partial<Problem>)
      : null;
  const type = typeof body?.type === 'string' ? body.type : '';
  const code = type === '' ? null : type.slice(type.lastIndexOf('/') + 1) || null;
  const items = Array.isArray(body?.errors) ? body.errors.filter((item) => typeof item?.code === 'string') : [];
  if (problem.status === 422 && items.length > 0 && (code === 'validation_failed' || code === null)) {
    const message = items
      .map((item) => {
        const text = CODE_MESSAGES[item.code] ?? fieldMessage(item.code);
        return item.field ? `${FIELD_LABELS[item.field] ?? item.field}: ${text}` : text;
      })
      .join(' ');
    return { status: 422, code, message, stale: false };
  }
  return { status: problem.status, code, message: problem.detail, stale: problem.status === 409 };
}

/* ------------------------------------------------------------- linhas do tempo */

function change(from: string | null, to: string | null, label: (key: string) => string): string | null {
  if (to === null || from === to) {
    return null;
  }
  return from === null ? label(to) : `${label(from)} → ${label(to)}`;
}

export function historyTimeline(history: readonly HistoryEvent[] | null | undefined): HxTimelineEvent[] {
  return (history ?? []).map((event) => {
    const parts = [
      change(event.from_classification, event.to_classification, classificationLabel),
      change(event.from_status, event.to_status, findingStatusLabel),
      event.rationale,
    ].filter((part): part is string => part !== null && part !== '');
    return {
      id: event.id,
      at: event.created_at,
      actor: event.actor?.full_name ?? (event.actor_type === 'system' || event.actor_type === 'engine' ? 'Motor de auditoria' : null),
      action: HISTORY_EVENT_LABELS[event.event_type] ?? event.event_type,
      detail: parts.length > 0 ? parts.join(' · ') : null,
      state: event.to_classification === 'irregular_confirmed' ? 'hot' : 'neutral',
      data: event.details,
    };
  });
}

export function disputeTimeline(events: readonly DisputeEvent[] | null | undefined): HxTimelineEvent[] {
  return (events ?? []).map((event) => ({
    id: event.id,
    at: event.occurred_at,
    actor: event.actor?.full_name ?? null,
    action: DISPUTE_EVENT_LABELS[event.event_type] ?? event.event_type,
    data: event.payload,
  }));
}
