/**
 * Lógica pura da tela do assistente: leitura conferida da saída de uma proposta, rótulos, validação
 * dos formulários e contas de uso.
 *
 * Regra central (BR-102): uma proposta só é exibida com os cinco blocos — origem, evidências,
 * critérios, confiança e limitações. Se a saída recebida não os tiver, `readOutput` devolve o motivo
 * e a tela não mostra conteúdo nem oferece decisão. Nada aqui inventa texto que o backend não mandou.
 */
import { AccentState, HxOption, formatCount, formatDate, formatMoney, isCivilDate } from '../../ui';
import { AnalysisRequest, Consent, Proposal, PurposeInfo, Run, RunStatus, Usage } from './assistant.model';

export const UNKNOWN = '—';

type Labels = Readonly<Record<string, string>>;

/* ------------------------------------------------------------------ saída da proposta */

export interface EvidenceView {
  readonly ref: string;
  readonly refLabel: string;
  readonly excerpt: string;
  readonly note: string;
}

export interface DiscardedView {
  readonly what: string;
  readonly reason: string;
  readonly detail: string;
}

export interface ItemView {
  readonly title: string;
  readonly lines: readonly { readonly label: string; readonly value: string }[];
}

export interface OutputView {
  readonly summary: string;
  readonly origin: {
    readonly description: string;
    readonly sources: readonly string[];
    readonly provider: string;
    readonly model: string;
    readonly promptVersion: string;
    readonly dataCategories: readonly string[];
  };
  readonly evidence: readonly EvidenceView[];
  readonly criteria: readonly string[];
  readonly confidence: { readonly level: string; readonly label: string; readonly state: AccentState; readonly rationale: string };
  readonly limitations: readonly string[];
  readonly items: readonly ItemView[];
  readonly discarded: readonly DiscardedView[];
}

export type OutputResult = { readonly ok: true; readonly view: OutputView } | { readonly ok: false; readonly missing: readonly string[] };

export const BLOCK_LABELS: Labels = {
  origin: 'Origem',
  evidence: 'Evidências',
  criteria: 'Critérios',
  confidence: 'Confiança',
  limitations: 'Limitações',
};

const CONFIDENCE: Readonly<Record<string, { label: string; state: AccentState }>> = {
  low: { label: 'Baixa', state: 'warn' },
  medium: { label: 'Média', state: 'neutral' },
  high: { label: 'Alta', state: 'ok' },
};

const REF_KINDS: Labels = {
  transaction: 'Transação',
  movement: 'Movimentação',
  page: 'Página',
  document: 'Documento',
  audit: 'Auditoria',
  finding: 'Achado',
  evidence: 'Evidência',
  dispute: 'Contestação',
  total: 'Total',
};

const DISCARD_KINDS: Labels = {
  origin_source: 'Fonte da origem',
  evidence: 'Evidência',
  extraction: 'Extração',
  anomaly: 'Apontamento',
  anomaly_ref: 'Transação do apontamento',
  movement: 'Movimentação sugerida',
  section: 'Seção',
  section_source: 'Fonte da seção',
  finding: 'Achado',
};

const DISCARD_REASONS: Labels = {
  unknown_ref: 'aponta um registro que não foi enviado',
  unknown_page: 'aponta uma página que não foi enviada',
  excerpt_not_found: 'o trecho não existe literalmente no documento',
  invalid_value: 'o valor não corresponde à unidade informada',
  already_extracted: 'a extração já existe no documento',
  invalid_item: 'o item veio incompleto',
  duplicated: 'repetido',
  over_limit: 'acima do limite de itens',
  no_source: 'sem fonte conferida',
  too_long: 'texto longo demais',
};

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function text(value: unknown): string {
  return typeof value === 'string' ? value.trim() : '';
}

function texts(value: unknown): string[] {
  return Array.isArray(value) ? value.map(text).filter((entry) => entry !== '') : [];
}

/** `transaction:<uuid>` → "Transação 1a2b3c4d"; `page:3` → "Página 3". Formato desconhecido é exibido como veio. */
export function refLabel(ref: string): string {
  const at = ref.indexOf(':');
  if (at <= 0) {
    return ref;
  }
  const kind = REF_KINDS[ref.slice(0, at)];
  const rest = ref.slice(at + 1);
  if (!kind) {
    return ref;
  }
  return `${kind} ${/^[0-9a-f]{8}-[0-9a-f-]{27}$/i.test(rest) ? rest.slice(0, 8) : rest}`;
}

/**
 * Lê a saída de uma proposta conferindo os cinco blocos obrigatórios. O backend já rejeita resposta
 * sem eles; a tela confere de novo porque exibir proposta incompleta é exatamente o que BR-102 proíbe.
 */
export function readOutput(output: unknown, purpose: string): OutputResult {
  const root = isRecord(output) ? output : {};
  const origin = isRecord(root['origin']) ? root['origin'] : {};
  const confidence = isRecord(root['confidence']) ? root['confidence'] : {};
  const evidence = (Array.isArray(root['evidence']) ? root['evidence'] : [])
    .filter(isRecord)
    .map((entry) => ({ ref: text(entry['ref']), refLabel: refLabel(text(entry['ref'])), excerpt: text(entry['excerpt']), note: text(entry['note']) }))
    .filter((entry) => entry.ref !== '');
  const criteria = texts(root['criteria']);
  const limitations = texts(root['limitations']);
  const level = text(confidence['level']);

  const missing: string[] = [];
  if (text(origin['description']) === '' || texts(origin['sources']).length === 0) {
    missing.push('origin');
  }
  if (evidence.length === 0) {
    missing.push('evidence');
  }
  if (criteria.length === 0) {
    missing.push('criteria');
  }
  if (!CONFIDENCE[level] || text(confidence['rationale']) === '') {
    missing.push('confidence');
  }
  if (limitations.length === 0) {
    missing.push('limitations');
  }
  if (missing.length > 0) {
    return { ok: false, missing };
  }
  return {
    ok: true,
    view: {
      summary: text(root['summary']),
      origin: {
        description: text(origin['description']),
        sources: texts(origin['sources']).map(refLabel),
        provider: text(origin['provider']),
        model: text(origin['model']),
        promptVersion: text(origin['prompt_version']),
        dataCategories: texts(origin['data_categories']),
      },
      evidence,
      criteria,
      confidence: { level, ...CONFIDENCE[level], rationale: text(confidence['rationale']) },
      limitations,
      items: (Array.isArray(root['items']) ? root['items'] : []).filter(isRecord).map((item) => itemView(purpose, item)),
      discarded: (Array.isArray(root['discarded']) ? root['discarded'] : []).filter(isRecord).map((entry) => ({
        what: DISCARD_KINDS[text(entry['kind'])] ?? text(entry['kind']),
        reason: DISCARD_REASONS[text(entry['reason'])] ?? text(entry['reason']),
        detail: text(entry['detail']),
      })),
    },
  };
}

const KIND_LABELS: Labels = {
  sale: 'Venda',
  charge: 'Cobrança',
  payment: 'Pagamento',
  refund: 'Reembolso',
  chargeback: 'Chargeback',
  transfer: 'Transferência',
  fee: 'Tarifa',
  tax: 'Tributo',
  advance: 'Antecipação',
  settlement: 'Liquidação',
  adjustment: 'Ajuste',
  other: 'Outro',
};

const EXTRACTION_KINDS: Labels = {
  monetary_value: 'Valor monetário',
  percentage: 'Percentual',
  penalty: 'Multa',
  interest: 'Juros',
  deadline: 'Prazo',
  date: 'Data',
  cancellation: 'Cancelamento',
  adjustment: 'Reajuste',
  termination: 'Rescisão',
  obligation: 'Obrigação',
};

const UNIT_SUFFIX: Labels = {
  percent: '%',
  percent_per_day: '% ao dia',
  percent_per_month: '% ao mês',
  percent_per_year: '% ao ano',
  days: 'dia(s)',
  business_days: 'dia(s) útil(eis)',
  months: 'mês(es)',
  years: 'ano(s)',
};

/** Valor de uma extração proposta, formatado só para exibição. Sem valor estruturado → `null`. */
export function extractionValue(item: Record<string, unknown>): string | null {
  const unit = text(item['unit']);
  if (unit === 'currency' && text(item['value_amount']) !== '') {
    return formatMoney(text(item['value_amount']), { currency: text(item['value_currency']) || undefined });
  }
  if (unit.startsWith('percent') && text(item['value_rate']) !== '') {
    return `${text(item['value_rate']).replace('.', ',')}${UNIT_SUFFIX[unit] ?? ''}`;
  }
  if (typeof item['value_quantity'] === 'number' && UNIT_SUFFIX[unit]) {
    return `${formatCount(item['value_quantity'])} ${UNIT_SUFFIX[unit]}`;
  }
  if (unit === 'date' && isCivilDate(text(item['value_date']))) {
    return formatDate(text(item['value_date']));
  }
  return null;
}

function line(label: string, value: string): { label: string; value: string } {
  return { label, value };
}

/** Item de uma proposta em linhas rótulo/valor, conforme a finalidade. Campo ausente não vira linha. */
export function itemView(purpose: string, item: Record<string, unknown>): ItemView {
  const refs = (value: unknown): string => texts(value).map(refLabel).join(', ');
  let title = '';
  let lines: { label: string; value: string }[] = [];
  switch (purpose) {
    case 'document_interpretation':
      title = `${EXTRACTION_KINDS[text(item['kind'])] ?? text(item['kind'])} · página ${String(item['page_number'] ?? UNKNOWN)}`;
      lines = [
        line('Trecho do documento', text(item['excerpt'])),
        line('Valor proposto', extractionValue(item) ?? ''),
        line('Observação', text(item['note'])),
      ];
      break;
    case 'transaction_classification':
      title = `${KIND_LABELS[text(item['proposed_kind'])] ?? text(item['proposed_kind'])} · ${text(item['proposed_category'])}`;
      lines = [line('Transação', refLabel(text(item['transaction_ref']))), line('Justificativa', text(item['rationale']))];
      break;
    case 'anomaly_detection':
      title = text(item['title']);
      lines = [
        line('Atenção sugerida', CONFIDENCE[text(item['attention'])]?.label ?? text(item['attention'])),
        line('O que destoa', text(item['description'])),
        line('Transações', refs(item['transaction_refs'])),
      ];
      break;
    case 'reconciliation_suggestion':
      title = refLabel(text(item['movement_ref']));
      lines = [line('Por que pode corresponder', text(item['rationale']))];
      break;
    case 'evidence_organization':
      title = refLabel(text(item['finding_ref']));
      lines = [line('Ordem proposta das evidências', refs(item['evidence_refs'])), line('Observação', text(item['note']))];
      break;
    default:
      title = text(item['title']);
      lines = [line('Texto', text(item['text'])), line('Fontes', refs(item['source_refs']))];
  }
  return { title: title || 'Item', lines: lines.filter((entry) => entry.value !== '') };
}

/* ------------------------------------------------------------------ rótulos de estado */

export const RUN_STATUS: Readonly<Record<RunStatus, { label: string; state: AccentState }>> = {
  queued: { label: 'Na fila', state: 'cold' },
  running: { label: 'Em execução', state: 'cold' },
  succeeded: { label: 'Proposta gerada', state: 'ok' },
  rejected: { label: 'Resposta rejeitada', state: 'warn' },
  blocked: { label: 'Bloqueada', state: 'warn' },
  failed: { label: 'Falhou', state: 'hot' },
};

export function runStatus(status: string): { label: string; state: AccentState } {
  return RUN_STATUS[status as RunStatus] ?? { label: status, state: 'neutral' };
}

export const RUN_STATUS_OPTIONS: readonly HxOption[] = (Object.keys(RUN_STATUS) as RunStatus[]).map((value) => ({
  value,
  label: RUN_STATUS[value].label,
}));

export const PROPOSAL_STATUS: Readonly<Record<string, { label: string; state: AccentState }>> = {
  proposed: { label: 'Aguardando decisão', state: 'cold' },
  accepted: { label: 'Aceita', state: 'ok' },
  rejected: { label: 'Rejeitada', state: 'neutral' },
};

export function proposalStatus(status: string): { label: string; state: AccentState } {
  return PROPOSAL_STATUS[status] ?? { label: status, state: 'neutral' };
}

export const PROPOSAL_STATUS_OPTIONS: readonly HxOption[] = [
  { value: 'proposed', label: 'Aguardando decisão' },
  { value: 'accepted', label: 'Aceitas' },
  { value: 'rejected', label: 'Rejeitadas' },
  { value: 'all', label: 'Todas' },
];

export const ENTITY_LABELS: Labels = {
  document: 'Documento',
  transaction: 'Transação',
  company: 'Empresa',
  audit: 'Auditoria',
  dispute: 'Contestação',
};

/** Onde a pessoa encontra o identificador do registro a analisar. */
export const ENTITY_HINTS: Labels = {
  document: 'Copie o identificador na tela do documento, em Documentos.',
  transaction: 'Copie o identificador na tela da transação, em Transações.',
  audit: 'Copie o identificador na tela da auditoria, em Auditorias.',
  dispute: 'Copie o identificador na tela da contestação, em Auditorias.',
};

const FORWARDED_LABELS: Labels = {
  document_extraction: 'Extração sugerida na biblioteca de documentos',
  reconciliation_item: 'Item aguardando revisão na conciliação',
};

export interface ForwardedView {
  readonly label: string;
  readonly id: string;
  readonly route: readonly string[] | null;
}

/** Registros criados em fila de revisão humana na aceitação, com o caminho da tela quando ele é conhecido. */
export function forwardedViews(proposal: Proposal): readonly ForwardedView[] {
  return (proposal.forwarded ?? []).map((entry) => ({
    label: FORWARDED_LABELS[entry.type] ?? entry.type,
    id: entry.id,
    route:
      entry.type === 'document_extraction'
        ? ['/documentos', proposal.entity_id]
        : entry.type === 'reconciliation_item'
          ? ['/conciliacao/itens', entry.id]
          : null,
  }));
}

/* ------------------------------------------------------------------ consentimentos */

export interface ConsentRow {
  readonly purpose: PurposeInfo;
  readonly active: Consent | null;
  /** Último consentimento revogado, quando não há um vigente. */
  readonly lastRevoked: Consent | null;
}

/** Uma linha por finalidade: o consentimento vigente do cliente, ou o último revogado. */
export function consentRows(purposes: readonly PurposeInfo[], consents: readonly Consent[]): readonly ConsentRow[] {
  return purposes.map((purpose) => {
    const own = consents.filter((consent) => consent.purpose === purpose.key);
    const revoked = own.filter((consent) => !consent.active).sort((a, b) => (b.revoked_at ?? '').localeCompare(a.revoked_at ?? ''));
    return { purpose, active: own.find((consent) => consent.active) ?? null, lastRevoked: revoked[0] ?? null };
  });
}

export function purposeOptions(purposes: readonly PurposeInfo[]): readonly HxOption[] {
  return purposes.map((purpose) => ({ value: purpose.key, label: purpose.label }));
}

/* ------------------------------------------------------------------ pedido de análise */

export interface RequestForm {
  readonly purpose: PurposeInfo | null;
  readonly entityId: string;
  readonly periodStart: string;
  readonly periodEnd: string;
  readonly pageStart: string;
  readonly pageEnd: string;
}

export type RequestErrors = Partial<Record<'purpose' | 'entity_id' | 'period_start' | 'period_end' | 'page_start' | 'page_end', string>>;

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const PAGE = /^[1-9][0-9]{0,5}$/;

/** Mesmo limite do backend (`maxPeriodDays`): acima dele a API responde `period_too_long`. */
export const MAX_PERIOD_DAYS = 366;

function civilDays(from: string, to: string): number {
  return Math.round((Date.parse(`${to}T00:00:00Z`) - Date.parse(`${from}T00:00:00Z`)) / 86_400_000);
}

export function validateRequest(form: RequestForm): RequestErrors {
  const errors: RequestErrors = {};
  if (!form.purpose) {
    errors.purpose = 'Escolha a finalidade.';
    return errors;
  }
  if (form.entityId.trim() === '') {
    errors.entity_id = `Informe ${form.purpose.entity_type === 'company' ? 'a empresa' : 'o identificador do registro'}.`;
  } else if (!UUID.test(form.entityId.trim())) {
    errors.entity_id = 'Identificador inválido.';
  }
  if (form.purpose.needs_period) {
    if (!isCivilDate(form.periodStart)) {
      errors.period_start = 'Informe o início do período.';
    }
    if (!isCivilDate(form.periodEnd)) {
      errors.period_end = 'Informe o fim do período.';
    } else if (isCivilDate(form.periodStart)) {
      const days = civilDays(form.periodStart, form.periodEnd);
      if (days < 0) {
        errors.period_end = 'O fim do período não pode ser anterior ao início.';
      } else if (days > MAX_PERIOD_DAYS) {
        errors.period_end = `O período pode ter no máximo ${MAX_PERIOD_DAYS} dias.`;
      }
    }
  }
  if (form.purpose.accepts_pages) {
    const start = form.pageStart.trim();
    const end = form.pageEnd.trim();
    if (start !== '' && !PAGE.test(start)) {
      errors.page_start = 'Página inválida.';
    }
    if (end !== '' && !PAGE.test(end)) {
      errors.page_end = 'Página inválida.';
    } else if (end !== '' && PAGE.test(start) && Number.parseInt(end, 10) < Number.parseInt(start, 10)) {
      errors.page_end = 'A página final não pode ser anterior à inicial.';
    }
  }
  return errors;
}

/** Corpo do `POST /ai/analyses`: só os campos que a finalidade usa. Chame depois de `validateRequest`. */
export function requestBody(form: RequestForm): AnalysisRequest {
  const body: AnalysisRequest = { purpose: form.purpose?.key ?? '', entity_id: form.entityId.trim() };
  if (form.purpose?.needs_period) {
    body.period_start = form.periodStart;
    body.period_end = form.periodEnd;
  }
  if (form.purpose?.accepts_pages) {
    if (form.pageStart.trim() !== '') {
      body.page_start = Number.parseInt(form.pageStart.trim(), 10);
    }
    if (form.pageEnd.trim() !== '') {
      body.page_end = Number.parseInt(form.pageEnd.trim(), 10);
    }
  }
  return body;
}

/** Justificativa de decisão e motivo de revogação: obrigatórios, com o mesmo limite do backend. */
export function justificationError(value: string, what = 'a justificativa'): string | null {
  if (value.trim() === '') {
    return `Informe ${what}.`;
  }
  return value.trim().length > 2000 ? 'Texto longo demais (máximo de 2000 caracteres).' : null;
}

/* ------------------------------------------------------------------ uso e custo */

/** Tokens são contagens inteiras; `null` é "ainda não houve chamada", nunca zero. */
export function tokensLabel(value: number | null | undefined): string {
  return value === null || value === undefined ? UNKNOWN : formatCount(value);
}

/** Custo estimado em dólares, com 4 casas (os valores por análise são frações de centavo). */
export function costLabel(value: string | null | undefined): string {
  return value === null || value === undefined ? UNKNOWN : formatMoney(value, { currency: 'USD', scale: 4 });
}

export interface BudgetView {
  readonly clientId: string;
  readonly clientName: string;
  readonly used: string;
  /** `null` quando o orçamento está desligado (zero). */
  readonly budget: string | null;
  /** Percentual inteiro consumido, limitado a 100 para a barra; `null` sem orçamento. */
  readonly percent: number | null;
  readonly exceeded: boolean;
}

/** Consumo do mês por cliente frente ao orçamento. Contagem de tokens é inteira: divisão inteira basta. */
export function budgetViews(usage: Usage): readonly BudgetView[] {
  const budget = usage.monthly_token_budget;
  return usage.clients.map((client) => ({
    clientId: client.client_id,
    clientName: client.client_name,
    used: formatCount(client.tokens_used),
    budget: budget > 0 ? formatCount(budget) : null,
    percent: budget > 0 ? Math.min(100, Math.floor((client.tokens_used * 100) / budget)) : null,
    exceeded: budget > 0 && client.tokens_used >= budget,
  }));
}

/** Há análise ainda sem desfecho na lista: a tela oferece "Atualizar". */
export function hasOpenRuns(runs: readonly Run[]): boolean {
  return runs.some((run) => run.status === 'queued' || run.status === 'running');
}

/** `AAAA-MM` do mês corrente no fuso da instância, para o filtro de uso. */
export function isMonth(value: string): boolean {
  return /^\d{4}-(0[1-9]|1[0-2])$/.test(value);
}
