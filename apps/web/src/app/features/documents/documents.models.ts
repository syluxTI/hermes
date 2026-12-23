import { AccentState, HxOption, formatDate, formatMoney, isCivilDate } from '../../ui';

/**
 * Tipos e lógica pura das telas da biblioteca de documentos.
 * O contrato das rotas é `services/api/internal/documents` (campos pelas tags `json`).
 */

export interface UserRef {
  id: string;
  full_name: string;
}

/** Um envio do documento. O conteúdo de uma versão nunca muda. */
export interface DocumentVersion {
  id: string;
  document_id: string;
  version: number;
  file_name: string;
  mime_type: string;
  file_size: number;
  checksum_sha256: string;
  note: string | null;
  uploaded_by: UserRef | null;
  created_at: string;
  detected_format: string;
  text_status: string;
  text_failure: string | null;
  page_count: number | null;
  ocr_applied: boolean;
  ocr_engine: string | null;
  /** Confiança média do OCR, de 0 a 1, como texto decimal; `null` quando desconhecida. */
  ocr_confidence: string | null;
  extractor_version: string | null;
  processed_at: string | null;
  warnings: string[] | null;
  content_purged_at: string | null;
}

export interface Retention {
  basis: string;
  /** Último dia de guarda obrigatória; `null` quando o prazo ainda não é calculável. */
  until: string | null;
  expired: boolean;
  active_link: boolean;
  legal_basis: string;
  explanation: string;
}

export interface ExtractionCounts {
  suggested: number;
  confirmed: number;
  rejected: number;
}

export interface ContractRef {
  id: string;
  title: string;
  counterparty_name: string;
  status: string;
  role: string;
}

export interface LibraryDocument {
  id: string;
  client_id: string;
  client_name: string | null;
  company_id: string | null;
  company_name: string | null;
  doc_type: string;
  title: string;
  notes: string | null;
  issued_at: string | null;
  reference_date: string | null;
  financial_account_id: string | null;
  financial_account_name: string | null;
  transaction_id: string | null;
  current_version: number;
  retention: Retention;
  purged_at: string | null;
  purge_reason: string | null;
  uploaded_by: UserRef | null;
  created_at: string;
  updated_at: string;
  current: DocumentVersion | null;
  extraction_counts: ExtractionCounts;
  versions?: DocumentVersion[];
  contracts?: ContractRef[];
}

export interface DocumentPage {
  page_number: number;
  /** `null` quando o conteúdo foi expurgado. */
  text: string | null;
  from_ocr: boolean;
  ocr_confidence: string | null;
}

export interface PagesResult {
  version: DocumentVersion;
  pages: DocumentPage[] | null;
}

/** `char_start` e `char_end` contam caracteres Unicode (pontos de código) no texto da página. */
export interface Extraction {
  id: string;
  document_id: string;
  document_version_id: string;
  version: number;
  page_number: number | null;
  char_start: number | null;
  char_end: number | null;
  excerpt: string;
  matched_text: string;
  excerpt_located: boolean;
  kind: string;
  value_amount: string | null;
  value_currency: string | null;
  /** Percentual em pontos percentuais: "2.49000000" = 2,49%. */
  value_rate: string | null;
  value_quantity: number | null;
  value_date: string | null;
  unit: string;
  extraction_method: string;
  extractor_version: string | null;
  confidence: string;
  from_ocr: boolean;
  status: string;
  reviewed_by: UserRef | null;
  reviewed_at: string | null;
  review_note: string | null;
  ocr_confirmed: boolean;
  created_by: UserRef | null;
  created_at: string;
  in_use: boolean;
}

export interface ReprocessResult {
  document: LibraryDocument;
  queued: boolean;
  new_suggestions: number;
}

function options(labels: Readonly<Record<string, string>>): readonly HxOption[] {
  return Object.entries(labels).map(([value, label]) => ({ value, label }));
}

function labelOf(labels: Readonly<Record<string, string>>, code: string): string {
  // Código que a tela não conhece aparece como veio, sem inventar significado.
  return labels[code] ?? code;
}

const DOC_TYPES: Readonly<Record<string, string>> = {
  contract: 'Contrato',
  amendment: 'Aditivo',
  termination: 'Distrato',
  invoice: 'Nota fiscal',
  receipt: 'Comprovante',
  bank_doc: 'Documento bancário',
  fee_table: 'Tabela de taxas',
  tax_doc: 'Documento tributário',
  other: 'Outro',
};

const TEXT_STATUSES: Readonly<Record<string, string>> = {
  pending: 'Leitura na fila',
  processing: 'Lendo o texto',
  ready: 'Texto lido',
  failed: 'Leitura falhou',
  unsupported: 'Formato sem leitura',
  purged: 'Conteúdo expurgado',
};

const TEXT_STATUS_ACCENTS: Readonly<Record<string, AccentState>> = {
  pending: 'cold',
  processing: 'cold',
  ready: 'ok',
  failed: 'hot',
  unsupported: 'warn',
  purged: 'neutral',
};

const KINDS: Readonly<Record<string, string>> = {
  monetary_value: 'Valor monetário',
  percentage: 'Percentual',
  penalty: 'Multa',
  interest: 'Juros',
  deadline: 'Prazo',
  date: 'Data',
  cancellation: 'Condição de cancelamento',
  adjustment: 'Reajuste',
  termination: 'Rescisão',
  obligation: 'Obrigação',
};

const UNITS: Readonly<Record<string, string>> = {
  currency: 'Valor em moeda',
  percent: 'Percentual',
  percent_per_day: 'Percentual ao dia',
  percent_per_month: 'Percentual ao mês',
  percent_per_year: 'Percentual ao ano',
  days: 'Dias corridos',
  business_days: 'Dias úteis',
  months: 'Meses',
  years: 'Anos',
  date: 'Data',
  text: 'Somente texto (sem valor)',
};

const METHODS: Readonly<Record<string, string>> = {
  manual: 'Registro manual',
  parser: 'Extrator por regras',
  ai_assisted: 'Assistida por IA',
};

const EXTRACTION_STATUSES: Readonly<Record<string, string>> = {
  suggested: 'Sugestão',
  confirmed: 'Confirmada',
  rejected: 'Rejeitada',
};

const EXTRACTION_ACCENTS: Readonly<Record<string, AccentState>> = {
  suggested: 'warn',
  confirmed: 'ok',
  rejected: 'neutral',
};

const CONTRACT_ROLES: Readonly<Record<string, string>> = {
  source: 'Documento de origem',
  termination: 'Documento do encerramento',
  amendment: 'Documento de aditivo',
};

export const DOC_TYPE_OPTIONS = options(DOC_TYPES);
export const TEXT_STATUS_OPTIONS = options(TEXT_STATUSES);
export const KIND_OPTIONS = options(KINDS);
export const UNIT_OPTIONS = options(UNITS);
export const EXTRACTION_STATUS_OPTIONS = options(EXTRACTION_STATUSES);
export const RETENTION_OPTIONS: readonly HxOption[] = [
  { value: 'expired', label: 'Prazo de guarda vencido' },
  { value: 'purged', label: 'Conteúdo expurgado' },
];

export const docTypeLabel = (code: string): string => labelOf(DOC_TYPES, code);
export const textStatusLabel = (code: string): string => labelOf(TEXT_STATUSES, code);
export const textStatusAccent = (code: string): AccentState => TEXT_STATUS_ACCENTS[code] ?? 'neutral';
export const kindLabel = (code: string): string => labelOf(KINDS, code);
export const unitLabel = (code: string): string => labelOf(UNITS, code);
export const methodLabel = (code: string): string => labelOf(METHODS, code);
export const extractionStatusLabel = (code: string): string => labelOf(EXTRACTION_STATUSES, code);
export const extractionAccent = (code: string): AccentState => EXTRACTION_ACCENTS[code] ?? 'neutral';
export const contractRoleLabel = (code: string): string => labelOf(CONTRACT_ROLES, code);

// ---- Filtros da lista ----

export interface DocumentFilters extends Record<string, string> {
  q: string;
  in_text: string;
  client_id: string;
  company_id: string;
  doc_type: string;
  text_status: string;
  pending_extractions: string;
  retention: string;
  contract_id: string;
  financial_account_id: string;
  transaction_id: string;
}

export const DOCUMENT_FILTER_DEFAULTS: DocumentFilters = {
  q: '',
  in_text: '',
  client_id: '',
  company_id: '',
  doc_type: '',
  text_status: '',
  pending_extractions: '',
  retention: '',
  contract_id: '',
  financial_account_id: '',
  transaction_id: '',
};

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export function isUuid(value: string): boolean {
  return UUID.test(value);
}

/**
 * Filtros da URL → parâmetros de `GET /documents`. Valor que a API recusaria (identificador
 * malformado vindo de um link, opção desconhecida) é descartado em vez de virar erro 422 na tela.
 * `in_text` só vale junto de um termo de busca.
 */
export function documentQuery(filters: DocumentFilters): Record<string, string> {
  const query: Record<string, string> = {};
  const q = filters.q.trim();
  if (q !== '') {
    query['q'] = q;
    if (filters.in_text === 'true') {
      query['in_text'] = 'true';
    }
  }
  for (const key of ['client_id', 'company_id', 'contract_id', 'financial_account_id', 'transaction_id'] as const) {
    if (isUuid(filters[key])) {
      query[key] = filters[key];
    }
  }
  if (filters.doc_type in DOC_TYPES) {
    query['doc_type'] = filters.doc_type;
  }
  if (filters.text_status in TEXT_STATUSES) {
    query['text_status'] = filters.text_status;
  }
  if (filters.pending_extractions === 'true') {
    query['pending_extractions'] = 'true';
  }
  if (filters.retention === 'expired' || filters.retention === 'purged') {
    query['retention'] = filters.retention;
  }
  return query;
}

// ---- Envio ----

/** Limite padrão do servidor (HERMES_STORAGE_MAX_UPLOAD_MB = 64). O servidor é quem decide: 413 se exceder. */
export const DEFAULT_MAX_UPLOAD_BYTES = 64 * 1024 * 1024;

export interface UploadDraft {
  readonly fileCount: number;
  readonly fileSize: number;
  readonly companyId: string;
  readonly clientId: string;
  readonly docType: string;
  readonly issuedAt: string;
  readonly referenceDate: string;
}

/** Motivo que impede o envio, ou `null` quando pode enviar. */
export function uploadBlocker(draft: UploadDraft): string | null {
  if (draft.fileCount === 0) {
    return 'Escolha o arquivo do documento.';
  }
  if (draft.fileCount > 1) {
    return 'Envie um arquivo por documento.';
  }
  if (draft.fileSize === 0) {
    return 'O arquivo está vazio.';
  }
  if (draft.companyId === '' && draft.clientId === '') {
    return 'Escolha a empresa ou o cliente dono do documento.';
  }
  if (draft.docType === '') {
    return 'Escolha o tipo de documento.';
  }
  if (draft.issuedAt !== '' && !isCivilDate(draft.issuedAt)) {
    return 'Data de emissão inválida.';
  }
  if (draft.referenceDate !== '' && !isCivilDate(draft.referenceDate)) {
    return 'Data de competência inválida.';
  }
  return null;
}

export interface UploadFields {
  readonly file: File;
  readonly companyId: string;
  readonly clientId: string;
  readonly docType: string;
  readonly title: string;
  readonly notes: string;
  readonly issuedAt: string;
  readonly referenceDate: string;
  readonly financialAccountId: string;
}

/** Monta o multipart de `POST /documents`. Campo vazio não é enviado (ausente = desconhecido). */
export function buildUploadForm(fields: UploadFields): FormData {
  const form = new FormData();
  const set = (name: string, value: string): void => {
    if (value.trim() !== '') {
      form.set(name, value.trim());
    }
  };
  if (fields.companyId !== '') {
    set('company_id', fields.companyId);
  } else {
    set('client_id', fields.clientId);
  }
  set('doc_type', fields.docType);
  set('title', fields.title);
  set('notes', fields.notes);
  set('issued_at', fields.issuedAt);
  set('reference_date', fields.referenceDate);
  set('financial_account_id', fields.financialAccountId);
  form.set('file', fields.file, fields.file.name);
  return form;
}

// ---- Valores extraídos ----

/**
 * Formata um decimal exato com vírgula, sem passar por ponto flutuante e sem arredondar:
 * "2.49000000" → "2,49"; "1234.500000" → "1.234,5"; "0.00000000" → "0".
 */
export function formatExactDecimal(raw: string | null | undefined): string | null {
  if (typeof raw !== 'string' || !/^[+-]?\d+(\.\d+)?$/.test(raw)) {
    return null;
  }
  const negative = raw.startsWith('-');
  const [whole, fraction = ''] = raw.replace(/^[+-]/, '').split('.');
  const trimmed = fraction.replace(/0+$/, '');
  const grouped = whole.replace(/^0+(?=\d)/, '').replace(/\B(?=(\d{3})+(?!\d))/g, '.');
  const text = trimmed === '' ? grouped : `${grouped},${trimmed}`;
  return negative && /[1-9]/.test(text) ? `-${text}` : text;
}

const RATE_SUFFIX: Readonly<Record<string, string>> = {
  percent: '%',
  percent_per_day: '% ao dia',
  percent_per_month: '% ao mês',
  percent_per_year: '% ao ano',
};

const QUANTITY_UNITS: Readonly<Record<string, readonly [string, string]>> = {
  days: ['dia', 'dias'],
  business_days: ['dia útil', 'dias úteis'],
  months: ['mês', 'meses'],
  years: ['ano', 'anos'],
};

type ExtractionValue = Pick<Extraction, 'unit' | 'value_amount' | 'value_currency' | 'value_rate' | 'value_quantity' | 'value_date'>;

/**
 * Valor tipado de uma extração, para exibição. `null` quando a extração não tem valor (condição em
 * texto) ou quando o valor esperado pela unidade não veio — nunca um zero inventado.
 */
export function extractionValue(e: ExtractionValue): string | null {
  if (e.unit === 'currency') {
    return e.value_amount === null ? null : formatMoney(e.value_amount, { currency: e.value_currency ?? undefined });
  }
  if (e.unit in RATE_SUFFIX) {
    const rate = formatExactDecimal(e.value_rate);
    return rate === null ? null : `${rate}${RATE_SUFFIX[e.unit]}`;
  }
  if (e.unit in QUANTITY_UNITS) {
    if (e.value_quantity === null) {
      return null;
    }
    const [one, many] = QUANTITY_UNITS[e.unit];
    return `${e.value_quantity} ${e.value_quantity === 1 ? one : many}`;
  }
  if (e.unit === 'date') {
    return e.value_date === null ? null : formatDate(e.value_date);
  }
  return null;
}

/** Confiança de 0 a 1 (texto decimal) como percentual inteiro: "0.7500" → "75%". Não é valor monetário. */
export function confidenceLabel(raw: string | null | undefined): string | null {
  const match = /^(\d+)(?:\.(\d+))?$/.exec(raw ?? '');
  if (!match) {
    return null;
  }
  const digits = `${match[1]}${(match[2] ?? '').padEnd(4, '0').slice(0, 4)}`;
  const hundredths = BigInt(digits); // confiança × 10.000
  const percent = (hundredths + 50n) / 100n;
  return `${percent}%`;
}

// ---- Texto da página com as extrações destacadas ----

export interface TextSegment {
  readonly text: string;
  /** Extração que cobre o segmento; `null` para texto comum. */
  readonly extraction: Extraction | null;
}

/**
 * Parte o texto da página em segmentos, destacando o termo de cada extração localizada.
 * As posições da API contam pontos de código Unicode — não unidades UTF-16 —, então o recorte é
 * feito sobre `Array.from(text)`. Posições fora do texto ou sobrepostas a um destaque anterior são
 * ignoradas (a extração continua na lista ao lado; só não é pintada).
 */
export function highlightSegments(text: string, extractions: readonly Extraction[], pageNumber: number): TextSegment[] {
  const points = Array.from(text);
  const marks = extractions
    .filter(
      (e) =>
        e.page_number === pageNumber &&
        e.excerpt_located &&
        e.status !== 'rejected' &&
        e.char_start !== null &&
        e.char_end !== null &&
        e.char_start >= 0 &&
        e.char_end > e.char_start &&
        e.char_end <= points.length,
    )
    .sort((a, b) => (a.char_start as number) - (b.char_start as number) || (b.char_end as number) - (a.char_end as number));

  const segments: TextSegment[] = [];
  let cursor = 0;
  for (const mark of marks) {
    const start = mark.char_start as number;
    const end = mark.char_end as number;
    if (start < cursor) {
      continue;
    }
    if (start > cursor) {
      segments.push({ text: points.slice(cursor, start).join(''), extraction: null });
    }
    segments.push({ text: points.slice(start, end).join(''), extraction: mark });
    cursor = end;
  }
  if (cursor < points.length || segments.length === 0) {
    segments.push({ text: points.slice(cursor).join(''), extraction: null });
  }
  return segments;
}

// ---- Validação humana ----

export type ReviewDecision = 'confirm' | 'reject' | 'revert';

/** Decisões que o estado atual da extração admite. */
export function decisionsFor(e: Pick<Extraction, 'status' | 'in_use'>): readonly ReviewDecision[] {
  if (e.status === 'suggested') {
    return ['confirm', 'reject'];
  }
  // Extração em uso por cláusula não pode voltar a sugestão: a API recusa (extraction_in_use).
  return e.in_use ? [] : ['revert'];
}

export interface ReviewDraft {
  readonly decision: ReviewDecision;
  readonly note: string;
  readonly fromOcr: boolean;
  readonly confirmOcr: boolean;
}

/** Motivo que impede registrar a decisão, ou `null`. Espelha as regras da API (BR-014 para OCR). */
export function reviewBlocker(draft: ReviewDraft): string | null {
  if (draft.decision !== 'confirm' && draft.note.trim() === '') {
    return draft.decision === 'reject' ? 'Informe o motivo da rejeição.' : 'Informe o motivo da reversão.';
  }
  if (draft.decision === 'confirm' && draft.fromOcr && !draft.confirmOcr) {
    return 'Valor lido por OCR: confira com o original e marque a conferência.';
  }
  return null;
}

export function reviewBody(draft: ReviewDraft): { decision: ReviewDecision; note: string; confirm_ocr: boolean } {
  return { decision: draft.decision, note: draft.note.trim(), confirm_ocr: draft.decision === 'confirm' && draft.confirmOcr };
}

// ---- Extração manual ----

export type ValueField = 'amount' | 'rate' | 'quantity' | 'date' | 'none';

/** Qual valor a unidade pede. */
export function valueFieldOf(unit: string): ValueField {
  if (unit === 'currency') {
    return 'amount';
  }
  if (unit in RATE_SUFFIX) {
    return 'rate';
  }
  if (unit in QUANTITY_UNITS) {
    return 'quantity';
  }
  return unit === 'date' ? 'date' : 'none';
}

/**
 * Percentual digitado (vírgula ou ponto decimal) → texto decimal com ponto, sem ponto flutuante.
 * Vazio → `null`; inválido, negativo ou com mais de 8 casas → `undefined`.
 */
export function parseRateInput(text: string): string | null | undefined {
  const raw = text.trim().replace(/\s|%/g, '');
  if (raw === '') {
    return null;
  }
  const match = /^(\d{1,4})(?:[.,](\d{1,8}))?$/.exec(raw);
  if (!match) {
    return undefined;
  }
  return match[2] === undefined ? match[1] : `${match[1]}.${match[2]}`;
}

export interface ManualDraft {
  readonly version: number;
  readonly textReady: boolean;
  readonly pageNumber: string;
  readonly excerpt: string;
  readonly matchedText: string;
  readonly kind: string;
  readonly unit: string;
  readonly amount: string | null;
  readonly currency: string;
  readonly rate: string;
  readonly quantity: string;
  readonly date: string;
}

export interface ManualBody {
  version: number;
  page_number: number | null;
  excerpt: string;
  matched_text: string;
  kind: string;
  unit: string;
  value_amount: string | null;
  value_currency: string | null;
  value_rate: string | null;
  value_quantity: number | null;
  value_date: string | null;
}

/** Erros por campo do rascunho de extração manual (chaves iguais às da API). Vazio = pode enviar. */
export function manualErrors(draft: ManualDraft): Record<string, string> {
  const errors: Record<string, string> = {};
  if (draft.excerpt.trim() === '') {
    errors['excerpt'] = 'Transcreva o trecho do documento.';
  } else if (Array.from(draft.excerpt.trim()).length > 2000) {
    errors['excerpt'] = 'O trecho tem no máximo 2.000 caracteres.';
  }
  if (draft.kind === '') {
    errors['kind'] = 'Escolha o tipo de informação.';
  }
  if (draft.unit === '') {
    errors['unit'] = 'Escolha a unidade.';
  }
  const page = draft.pageNumber.trim();
  if (page !== '' && !/^[1-9]\d{0,5}$/.test(page)) {
    errors['page_number'] = 'Página inválida.';
  } else if (page === '' && draft.textReady) {
    // Com o texto lido, a API exige a página para localizar o trecho literal.
    errors['page_number'] = 'Informe a página em que o trecho está.';
  }
  switch (valueFieldOf(draft.unit)) {
    case 'amount':
      if (draft.amount === null) {
        errors['value_amount'] = 'Informe o valor.';
      }
      if (!/^[A-Za-z]{3}$/.test(draft.currency.trim())) {
        errors['value_currency'] = 'Informe a moeda com três letras.';
      }
      break;
    case 'rate': {
      const rate = parseRateInput(draft.rate);
      if (rate === null) {
        errors['value_rate'] = 'Informe o percentual.';
      } else if (rate === undefined) {
        errors['value_rate'] = 'Percentual inválido. Use até 8 casas decimais.';
      }
      break;
    }
    case 'quantity':
      if (!/^\d{1,6}$/.test(draft.quantity.trim())) {
        errors['value_quantity'] = 'Informe a quantidade em número inteiro.';
      }
      break;
    case 'date':
      if (!isCivilDate(draft.date)) {
        errors['value_date'] = 'Informe a data.';
      }
      break;
    case 'none':
      break;
  }
  return errors;
}

/** Corpo de `POST /documents/{id}/extractions`. Só o valor que a unidade pede é enviado; o resto é `null`. */
export function manualBody(draft: ManualDraft): ManualBody {
  const field = valueFieldOf(draft.unit);
  const page = draft.pageNumber.trim();
  return {
    version: draft.version,
    page_number: page === '' ? null : Number.parseInt(page, 10),
    excerpt: draft.excerpt.trim(),
    matched_text: draft.matchedText.trim(),
    kind: draft.kind,
    unit: draft.unit,
    value_amount: field === 'amount' ? draft.amount : null,
    value_currency: field === 'amount' ? draft.currency.trim().toUpperCase() : null,
    value_rate: field === 'rate' ? (parseRateInput(draft.rate) ?? null) : null,
    value_quantity: field === 'quantity' ? Number.parseInt(draft.quantity.trim(), 10) : null,
    value_date: field === 'date' ? draft.date : null,
  };
}

// ---- Estados ----

/** A leitura do texto ainda está em andamento: a tela consulta de novo sozinha. */
export function isReading(version: Pick<DocumentVersion, 'text_status'> | null | undefined): boolean {
  return version?.text_status === 'pending' || version?.text_status === 'processing';
}

/** Reprocessar só faz sentido com conteúdo presente e fora de leitura em andamento. */
export function canReprocess(version: Pick<DocumentVersion, 'text_status' | 'content_purged_at'> | null | undefined): boolean {
  return !!version && version.content_purged_at === null && !isReading(version) && version.text_status !== 'purged';
}

/** Explicação do estado da leitura, com o motivo que o servidor registrou quando houver. */
export function textStatusDetail(version: DocumentVersion): string {
  switch (version.text_status) {
    case 'pending':
      return 'O original está guardado. A leitura do texto aguarda o worker.';
    case 'processing':
      return 'O worker está lendo o texto do documento.';
    case 'ready':
      return version.ocr_applied
        ? 'Texto obtido por OCR: todo valor vindo dele exige conferência com o original antes de ser confirmado.'
        : 'Texto lido da camada de texto do próprio arquivo.';
    case 'failed':
      return version.text_failure ?? 'A leitura falhou sem motivo registrado.';
    case 'unsupported':
      return version.text_failure ?? 'Não há leitor de texto para este formato. O original está guardado e pode ser baixado.';
    case 'purged':
      return 'O conteúdo foi expurgado ao fim do prazo de retenção. Restam os metadados, as extrações e a trilha.';
    default:
      return version.text_status;
  }
}

export interface RetentionView {
  readonly label: string;
  readonly accent: AccentState;
}

export function retentionView(doc: Pick<LibraryDocument, 'retention' | 'purged_at'>): RetentionView {
  if (doc.purged_at !== null) {
    return { label: 'Conteúdo expurgado', accent: 'neutral' };
  }
  if (doc.retention.until === null) {
    return { label: 'Prazo de guarda ainda não calculável', accent: 'neutral' };
  }
  if (!doc.retention.expired) {
    return { label: `Guarda obrigatória até ${formatDate(doc.retention.until)}`, accent: 'ok' };
  }
  return doc.retention.active_link
    ? { label: `Prazo vencido em ${formatDate(doc.retention.until)} · mantido por vínculo ativo`, accent: 'warn' }
    : { label: `Prazo vencido em ${formatDate(doc.retention.until)}`, accent: 'warn' };
}
