/**
 * Regras puras da tela de importação: máquina de estados dirigida por `ingestion.status`,
 * montagem e validação do mapeamento, tradução de problemas, política de idempotência da
 * promoção, regra de OCR (BR-014), sondagem e conferência de arquivos antes do envio.
 * Nada aqui toca rede ou DOM: tudo é coberto por `imports.logic.spec.ts`.
 */
import { newIdempotencyKey } from '../../core/api';
import {
  formatBytes,
  formatCount,
  formatDate,
  formatDateTime,
  formatMoney,
  formatTaxId,
  negateDecimal,
  normalizeDecimal,
} from '../../core/format';
import {
  AmountMode,
  CommitBody,
  DateFormat,
  DecimalStyle,
  DuplicateOf,
  EntityKind,
  EntityRecord,
  FieldInfo,
  Ingestion,
  IngestionResult,
  IngestionStatus,
  IngestionTarget,
  Issue,
  Mapping,
  Normalized,
  PreviewTable,
  StagingSummary,
  Suggestion,
  ValidationStatus,
} from './imports.models';

export type Accent = 'neutral' | 'ok' | 'warn' | 'hot' | 'cold';

// ───────────────────────────── rótulos ─────────────────────────────

const STATUS_LABELS: Readonly<Record<IngestionStatus, string>> = {
  uploaded: 'Na fila de leitura',
  parsing: 'Lendo o arquivo',
  awaiting_mapping: 'Aguardando mapeamento',
  validating: 'Validando as linhas',
  staged: 'Pronta para importar',
  imported: 'Importada',
  rejected: 'Rejeitada',
  failed: 'Falha na leitura',
  discarded: 'Descartada',
};

const STATUS_ACCENTS: Readonly<Record<IngestionStatus, Accent>> = {
  uploaded: 'neutral',
  parsing: 'neutral',
  awaiting_mapping: 'warn',
  validating: 'neutral',
  staged: 'cold',
  imported: 'ok',
  rejected: 'hot',
  failed: 'hot',
  discarded: 'neutral',
};

export const INGESTION_STATUSES = Object.keys(STATUS_LABELS) as IngestionStatus[];

export function statusLabel(status: string): string {
  return STATUS_LABELS[status as IngestionStatus] ?? status;
}

export function statusAccent(status: string): Accent {
  return STATUS_ACCENTS[status as IngestionStatus] ?? 'neutral';
}

const TARGET_LABELS: Readonly<Record<IngestionTarget, string>> = {
  bank_statement: 'Extrato bancário',
  transactions: 'Transações',
  clients: 'Clientes',
  companies: 'Empresas',
  financial_accounts: 'Contas financeiras',
};

export const CADASTRAL_TARGETS: readonly IngestionTarget[] = ['clients', 'companies', 'financial_accounts'];

export const INGESTION_TARGETS: readonly IngestionTarget[] = [
  'bank_statement',
  'transactions',
  ...CADASTRAL_TARGETS,
];

export function targetLabel(target: string): string {
  return TARGET_LABELS[target as IngestionTarget] ?? target;
}

export function isCadastralTarget(target: string): boolean {
  return CADASTRAL_TARGETS.includes(target as IngestionTarget);
}

export const ACCOUNT_KINDS: readonly { readonly value: string; readonly label: string }[] = [
  { value: 'bank_account', label: 'Conta bancária' },
  { value: 'payment_gateway', label: 'Gateway de pagamento' },
  { value: 'acquirer', label: 'Adquirente' },
  { value: 'wallet', label: 'Carteira digital' },
  { value: 'internal', label: 'Conta interna' },
];

export function entityRoute(kind: string, id: string): readonly string[] | null {
  switch (kind) {
    case 'client':
      return ['/clientes', id];
    case 'company':
      return ['/empresas', id];
    case 'financial_account':
      return ['/contas', id];
    default:
      return null;
  }
}

const ENTITY_LABELS: Readonly<Record<EntityKind, string>> = {
  client: 'cliente',
  company: 'empresa',
  financial_account: 'conta financeira',
  entity: 'cadastro',
};

export function entityLabel(kind: string): string {
  return ENTITY_LABELS[kind as EntityKind] ?? 'cadastro';
}

export function formatLabel(format: string | null | undefined): string {
  if (!format || format === 'unknown') {
    return 'não reconhecido';
  }
  return format.toUpperCase();
}

const VALIDATION_LABELS: Readonly<Record<ValidationStatus, string>> = {
  valid: 'Válida',
  warning: 'Com aviso',
  invalid: 'Inválida',
  duplicate: 'Duplicada',
  pending: 'Pendente',
};

const VALIDATION_ACCENTS: Readonly<Record<ValidationStatus, Accent>> = {
  valid: 'ok',
  warning: 'warn',
  invalid: 'hot',
  duplicate: 'cold',
  pending: 'neutral',
};

export function validationLabel(status: string): string {
  return VALIDATION_LABELS[status as ValidationStatus] ?? status;
}

export function validationAccent(status: string): Accent {
  return VALIDATION_ACCENTS[status as ValidationStatus] ?? 'neutral';
}

export const DIRECTION_LABELS: Readonly<Record<string, string>> = { inflow: 'Entrada', outflow: 'Saída' };

/** Tipos canônicos de transação aceitos em `default_kind` (normalize/catalog.go). */
export const TRANSACTION_KINDS: readonly { readonly value: string; readonly label: string }[] = [
  { value: 'sale', label: 'Venda' },
  { value: 'charge', label: 'Cobrança' },
  { value: 'payment', label: 'Pagamento' },
  { value: 'refund', label: 'Estorno' },
  { value: 'chargeback', label: 'Chargeback' },
  { value: 'transfer', label: 'Transferência' },
  { value: 'fee', label: 'Taxa' },
  { value: 'tax', label: 'Imposto' },
  { value: 'advance', label: 'Antecipação' },
  { value: 'settlement', label: 'Liquidação' },
  { value: 'adjustment', label: 'Ajuste' },
  { value: 'other', label: 'Outro' },
];

const TX_STATUS_LABELS: Readonly<Record<string, string>> = {
  pending: 'Pendente',
  settled: 'Liquidada',
  canceled: 'Cancelada',
  refunded: 'Estornada',
  disputed: 'Em disputa',
};

// ───────────────────────────── máquina de estados ─────────────────────────────

export type FlowStage = 'reading' | 'mapping' | 'review' | 'imported' | 'failed' | 'rejected' | 'discarded';

export interface FlowActions {
  /** `PUT /mapping` — só em `awaiting_mapping` ou `staged` ainda não importado. */
  readonly saveMapping: boolean;
  /** `POST /validate`. */
  readonly validate: boolean;
  /** Reabrir o mapeamento de uma ingestão já conferida (`staged`). */
  readonly editMapping: boolean;
  /** `GET /staging` faz sentido (já houve validação). */
  readonly viewStaging: boolean;
  /** `POST /commit`. */
  readonly commit: boolean;
  readonly reprocess: boolean;
  readonly discard: boolean;
  readonly exportStaging: boolean;
}

export interface FlowState {
  readonly stage: FlowStage;
  readonly steps: readonly string[];
  /** Índice da etapa atual em `steps`; igual a `steps.length` quando tudo foi concluído. */
  readonly step: number;
  /** Estado transitório: a tela sonda a API até mudar. */
  readonly polling: boolean;
  /** Estado final: nenhum avanço automático acontece a partir daqui. */
  readonly terminal: boolean;
  /** Formato com mapeamento de colunas (tudo menos OFX). */
  readonly tabular: boolean;
  readonly actions: FlowActions;
}

export type Can = (permission: string) => boolean;

const TABULAR_STEPS = ['Leitura', 'Mapeamento', 'Conferência', 'Importação', 'Importada'] as const;
const OFX_STEPS = ['Leitura', 'Conferência', 'Importação', 'Importada'] as const;

/** Estados em que o backend ainda está trabalhando e a tela deve sondar. */
export function isTransient(status: string): boolean {
  return status === 'uploaded' || status === 'parsing' || status === 'validating';
}

/**
 * `status → etapa e ações permitidas`. A tela não decide transições: só reflete o estado que o
 * backend devolve e oferece o que o contrato aceita naquele estado, para quem tem a permissão.
 * `confirming` indica a confirmação de importação aberta ou em envio (etapa "Importação").
 */
export function flowOf(
  ingestion: Pick<Ingestion, 'status' | 'detected_format'>,
  can: Can,
  options: { readonly confirming?: boolean } = {},
): FlowState {
  const tabular = ingestion.detected_format !== 'ofx';
  const steps: readonly string[] = tabular ? TABULAR_STEPS : OFX_STEPS;
  const at = (name: string): number => steps.indexOf(name);
  const canImport = can('ingestion.import');
  const canCommit = can('ingestion.commit');
  const canExport = can('reports.export') && can('reports.read');

  const none: FlowActions = {
    saveMapping: false,
    validate: false,
    editMapping: false,
    viewStaging: false,
    commit: false,
    reprocess: false,
    discard: false,
    exportStaging: false,
  };
  const base = { steps, tabular };

  switch (ingestion.status) {
    case 'uploaded':
    case 'parsing':
      return { ...base, stage: 'reading', step: at('Leitura'), polling: true, terminal: false, actions: none };
    case 'failed':
      return {
        ...base,
        stage: 'failed',
        step: at('Leitura'),
        polling: false,
        terminal: true,
        actions: { ...none, reprocess: canImport, discard: canImport },
      };
    case 'awaiting_mapping':
      return {
        ...base,
        stage: 'mapping',
        step: Math.max(at('Mapeamento'), 0),
        polling: false,
        terminal: false,
        actions: { ...none, saveMapping: canImport, validate: canImport, reprocess: canImport, discard: canImport },
      };
    case 'validating':
      return { ...base, stage: 'review', step: at('Conferência'), polling: true, terminal: false, actions: none };
    case 'staged':
      return {
        ...base,
        stage: 'review',
        step: options.confirming ? at('Importação') : at('Conferência'),
        polling: false,
        terminal: false,
        actions: {
          saveMapping: tabular && canImport,
          validate: tabular && canImport,
          editMapping: tabular && canImport,
          viewStaging: true,
          commit: canCommit,
          reprocess: canImport,
          discard: canImport,
          exportStaging: canExport,
        },
      };
    case 'rejected':
      return {
        ...base,
        stage: 'rejected',
        step: at('Conferência'),
        polling: false,
        terminal: true,
        actions: { ...none, viewStaging: true, reprocess: canImport, discard: canImport, exportStaging: canExport },
      };
    case 'imported':
      return {
        ...base,
        stage: 'imported',
        step: steps.length,
        polling: false,
        terminal: true,
        // Sem "descartar": dado promovido nunca é apagado (a API devolve 409).
        actions: { ...none, viewStaging: true, reprocess: canImport, exportStaging: canExport },
      };
    case 'discarded':
    default:
      return { ...base, stage: 'discarded', step: -1, polling: false, terminal: true, actions: none };
  }
}

// ───────────────────────────── sondagem ─────────────────────────────

export const POLL_INTERVAL_MS = 3000;

/** Há algo em andamento? Sem nada transitório a sondagem para. */
export function shouldPoll(statuses: readonly string[]): boolean {
  return statuses.some(isTransient);
}

export interface PollingOptions {
  readonly intervalMs?: number;
  /** Consultado a cada ciclo; `false` encerra a sondagem. */
  readonly active: () => boolean;
  /** Aba visível? Com a aba oculta o ciclo é pulado, sem requisição. */
  readonly visible?: () => boolean;
  readonly tick: () => void;
}

export interface PollingHandle {
  readonly running: () => boolean;
  stop(): void;
}

/**
 * Sondagem moderada: um ciclo a cada `intervalMs`, só com a aba visível, e que se encerra sozinha
 * assim que `active()` devolve `false`. Quem chama reinicia quando voltar a haver algo em andamento.
 */
export function startPolling(options: PollingOptions): PollingHandle {
  const interval = options.intervalMs ?? POLL_INTERVAL_MS;
  const visible = options.visible ?? (() => typeof document === 'undefined' || document.visibilityState === 'visible');
  let timer: ReturnType<typeof setTimeout> | null = null;
  let running = true;

  const cycle = (): void => {
    timer = null;
    if (!running) {
      return;
    }
    if (!options.active()) {
      running = false;
      return;
    }
    if (visible()) {
      options.tick();
    }
    timer = setTimeout(cycle, interval);
  };
  timer = setTimeout(cycle, interval);

  return {
    running: () => running,
    stop: () => {
      running = false;
      if (timer !== null) {
        clearTimeout(timer);
        timer = null;
      }
    },
  };
}

// ───────────────────────────── envio de arquivos ─────────────────────────────

export const MAX_FILES = 20;
export const MAX_FILE_BYTES = 64 * 1024 * 1024;
export const ACCEPTED_EXTENSIONS: readonly string[] = ['ofx', 'csv', 'xlsx', 'xls', 'pdf'];
export const ACCEPT_ATTRIBUTE = ACCEPTED_EXTENSIONS.map((ext) => `.${ext}`).join(',');

export interface FileLike {
  readonly name: string;
  readonly size: number;
}

export interface RefusedFile {
  readonly name: string;
  readonly reason: string;
}

export interface FileCheck<F extends FileLike> {
  readonly accepted: readonly F[];
  readonly refused: readonly RefusedFile[];
}

function extensionOf(name: string): string {
  const dot = name.lastIndexOf('.');
  return dot < 0 ? '' : name.slice(dot + 1).toLowerCase();
}

/**
 * Conferência local antes de enviar (formato, vazio, 64 MB por arquivo, 20 arquivos por envio).
 * Evita uma viagem que a API recusaria; a API continua sendo a autoridade.
 */
export function checkFiles<F extends FileLike>(files: readonly F[]): FileCheck<F> {
  const accepted: F[] = [];
  const refused: RefusedFile[] = [];
  const seen = new Set<string>();
  for (const file of files) {
    const identity = `${file.name}\u0000${file.size}`;
    if (!ACCEPTED_EXTENSIONS.includes(extensionOf(file.name))) {
      refused.push({ name: file.name, reason: 'Formato não suportado. Envie OFX, CSV, XLSX, XLS ou PDF.' });
    } else if (file.size === 0) {
      refused.push({ name: file.name, reason: 'Arquivo vazio.' });
    } else if (file.size > MAX_FILE_BYTES) {
      refused.push({
        name: file.name,
        reason: `Arquivo de ${formatBytes(file.size)}: acima do limite de ${MAX_FILE_BYTES / (1024 * 1024)} MB por arquivo.`,
      });
    } else if (seen.has(identity)) {
      refused.push({ name: file.name, reason: 'Arquivo repetido na mesma seleção.' });
    } else if (accepted.length >= MAX_FILES) {
      refused.push({ name: file.name, reason: `Limite de ${MAX_FILES} arquivos por envio. Envie este em seguida.` });
    } else {
      seen.add(identity);
      accepted.push(file);
    }
  }
  return { accepted, refused };
}

export interface UploadDraft {
  readonly target: string;
  readonly companyId: string;
  readonly accountId: string;
  readonly fileCount: number;
  /** Nomes dos arquivos escolhidos, para conferir o formato contra o destino. */
  readonly fileNames?: readonly string[];
}

/** Motivo pelo qual o envio ainda não pode começar, ou `null` se pode. */
export function uploadBlocker(draft: UploadDraft): string | null {
  if (!INGESTION_TARGETS.includes(draft.target as IngestionTarget)) {
    return 'Escolha o destino dos arquivos.';
  }
  if (draft.companyId === '') {
    return 'Escolha a empresa a que os arquivos pertencem.';
  }
  if (draft.target === 'bank_statement' && draft.accountId === '') {
    return 'Extrato bancário exige a conta financeira a que ele se refere.';
  }
  if (draft.fileCount === 0) {
    return 'Escolha ao menos um arquivo.';
  }
  if (draft.target !== 'bank_statement' && (draft.fileNames ?? []).some((name) => extensionOf(name) === 'ofx')) {
    return 'Arquivo OFX é extrato bancário: escolha o destino "Extrato bancário" ou retire o OFX da seleção.';
  }
  return null;
}

export interface ResultView {
  readonly accent: Accent;
  readonly title: string;
  readonly detail: string;
  /** Ingestão a abrir: a nova (`accepted`) ou a que já existia (`duplicate_file`). */
  readonly ingestionId: string | null;
  readonly linkLabel: string | null;
}

/** Texto de operador para o resultado de um arquivo, exatamente conforme o `outcome` da API. */
export function describeResult(result: IngestionResult): ResultView {
  switch (result.outcome) {
    case 'accepted':
      return {
        accent: 'ok',
        title: 'Recebido',
        detail: 'O arquivo foi guardado e entrou na fila de leitura. Nada foi gravado na base financeira ainda.',
        ingestionId: result.ingestion?.id ?? null,
        linkLabel: 'Acompanhar',
      };
    case 'duplicate_file': {
      const existing = result.duplicate_of;
      const when = existing ? ` em ${formatDateTime(existing.created_at)}` : '';
      const state = existing ? ` (situação: ${statusLabel(existing.status).toLowerCase()})` : '';
      return {
        accent: 'cold',
        title: 'Arquivo já enviado',
        detail: `Este mesmo arquivo já foi enviado${when}${state}. Nenhuma nova importação foi criada: enviar duas vezes não duplica dados.`,
        ingestionId: existing?.id ?? null,
        linkLabel: 'Abrir a importação existente',
      };
    }
    case 'rejected':
      return {
        accent: 'hot',
        title: 'Recusado',
        detail: result.reason?.trim() || 'A API recusou o arquivo sem informar o motivo.',
        ingestionId: null,
        linkLabel: null,
      };
    default:
      return {
        accent: 'warn',
        title: 'Resultado desconhecido',
        detail: `A API devolveu um resultado que esta tela não conhece (${String(result.outcome)}).`,
        ingestionId: null,
        linkLabel: null,
      };
  }
}

/** Resultado do arquivo `name` na resposta de um envio; `null` se a API não devolveu nenhum. */
export function resultFor(name: string, results: readonly IngestionResult[]): IngestionResult | null {
  return results.find((result) => result.file_name === name) ?? (results.length === 1 ? results[0] : null);
}

// ───────────────────────────── pré-visualização ─────────────────────────────

export interface GridRow {
  /** Índice da linha dentro da tabela: é o que `header_row` e `skip_rows` referenciam. */
  readonly index: number;
  /** Número da linha no arquivo de origem. */
  readonly rowNumber: number;
  readonly cells: readonly string[];
}

function sameCells(a: readonly string[], b: readonly string[]): boolean {
  const width = Math.max(a.length, b.length);
  for (let i = 0; i < width; i++) {
    if ((a[i] ?? '').trim() !== (b[i] ?? '').trim()) {
      return false;
    }
  }
  return true;
}

/**
 * Liga cada linha da amostra ao seu índice na tabela. A API informa o índice em cada linha; se ele
 * faltar, é deduzido: a amostra que inclui a própria linha de cabeçalho (na posição `header_row`,
 * com as mesmas células de `headers`) começa no índice 0; caso contrário começa logo depois dele.
 */
export function tableRows(table: PreviewTable): GridRow[] {
  const rows = table.rows ?? [];
  const headers = table.headers ?? [];
  const header = table.header_row;
  const includesHeader =
    header >= 0 && headers.length > 0 && rows.length > header && sameCells(rows[header].cells ?? [], headers);
  const offset = header >= 0 && !includesHeader ? header + 1 : 0;
  return rows.map((row, position) => ({
    index: typeof row.index === 'number' && Number.isInteger(row.index) && row.index >= 0 ? row.index : offset + position,
    rowNumber: row.row_number,
    cells: row.cells ?? [],
  }));
}

export function columnCount(table: PreviewTable): number {
  let width = Math.max(table.column_count ?? 0, table.headers?.length ?? 0);
  for (const row of table.rows ?? []) {
    width = Math.max(width, row.cells?.length ?? 0);
  }
  return width;
}

/** Texto de cabeçalho de cada coluna para a linha de cabeçalho escolhida (`''` quando não há). */
export function columnHeaders(table: PreviewTable, headerRow: number): string[] {
  const width = columnCount(table);
  let source: readonly string[] = [];
  if (headerRow >= 0) {
    if (headerRow === table.header_row && (table.headers?.length ?? 0) > 0) {
      source = table.headers;
    } else {
      source = tableRows(table).find((row) => row.index === headerRow)?.cells ?? [];
    }
  }
  return Array.from({ length: width }, (_, i) => (source[i] ?? '').trim());
}

export function columnName(index: number, header: string): string {
  return header === '' ? `Coluna ${index + 1}` : `Coluna ${index + 1} · ${header}`;
}

// ───────────────────────────── mapeamento ─────────────────────────────

/** Estado do formulário de mapeamento. Vazio em texto significa "detectar/usar o padrão". */
export interface MappingDraft {
  readonly table: number;
  readonly headerRow: number;
  readonly columns: Readonly<Record<string, number>>;
  readonly amountMode: AmountMode;
  readonly dateFormat: DateFormat;
  readonly decimalStyle: DecimalStyle;
  readonly defaultCurrency: string;
  readonly defaultKind: string;
  /** Não é editado na tela; é preservado como veio para não ser perdido ao salvar. */
  readonly timezone: string;
  readonly skipRows: readonly number[];
}

const AMOUNT_MODES: readonly AmountMode[] = ['signed', 'debit_credit', 'direction_column', 'all_inflow', 'all_outflow'];

export const AMOUNT_MODE_HELP: Readonly<Record<AmountMode, string>> = {
  signed: 'O arquivo tem uma única coluna de valor: número negativo é saída, positivo é entrada.',
  debit_credit:
    'O arquivo separa saídas e entradas em duas colunas. Mapeie "Débito" e "Crédito" e deixe a coluna de valor sem mapear.',
  direction_column:
    'O valor vem sem sinal e outra coluna diz o sentido (D/C, débito/crédito, entrada/saída). Mapeie também "Sentido".',
  all_inflow:
    'Toda linha é uma entrada (relatório de vendas ou recebimentos). Valor negativo é tratado como estorno, com aviso.',
  all_outflow: 'Toda linha é uma saída (relatório de pagamentos). Valor negativo é tratado como estorno, com aviso.',
};

function uniqueSorted(values: readonly number[]): number[] {
  return [...new Set(values.filter((value) => Number.isInteger(value) && value >= 0))].sort((a, b) => a - b);
}

export function emptyDraft(table: Pick<PreviewTable, 'index' | 'header_row'>): MappingDraft {
  return {
    table: table.index,
    headerRow: table.header_row,
    columns: {},
    amountMode: 'signed',
    dateFormat: '',
    decimalStyle: '',
    defaultCurrency: '',
    defaultKind: '',
    timezone: '',
    skipRows: [],
  };
}

export function draftFromMapping(mapping: Mapping): MappingDraft {
  const columns: Record<string, number> = {};
  for (const [field, index] of Object.entries(mapping.columns ?? {})) {
    if (Number.isInteger(index) && index >= 0) {
      columns[field] = index;
    }
  }
  const date = mapping.date_format ?? '';
  const decimal = mapping.decimal_style ?? '';
  return {
    table: mapping.table ?? 0,
    headerRow: mapping.header_row ?? -1,
    columns,
    amountMode: AMOUNT_MODES.includes(mapping.amount_mode) ? mapping.amount_mode : 'signed',
    dateFormat: date === 'dmy' || date === 'mdy' || date === 'ymd' ? date : '',
    decimalStyle: decimal === 'br' || decimal === 'us' ? decimal : '',
    defaultCurrency: (mapping.default_currency ?? '').trim().toUpperCase(),
    defaultKind: (mapping.default_kind ?? '').trim(),
    timezone: (mapping.timezone ?? '').trim(),
    skipRows: uniqueSorted(mapping.skip_rows ?? []),
  };
}

/** A sugestão do backend como ponto de partida do formulário. */
export function draftFromSuggestion(suggestion: Suggestion): MappingDraft {
  return draftFromMapping(suggestion.mapping);
}

/** Corpo de `PUT /mapping`: opcionais vazios são omitidos (o backend os trata como "detectar"/padrão). */
export function mappingFromDraft(draft: MappingDraft): Mapping {
  const columns: Record<string, number> = {};
  for (const field of Object.keys(draft.columns).sort()) {
    columns[field] = draft.columns[field];
  }
  const mapping: Mapping = {
    table: draft.table,
    header_row: draft.headerRow,
    columns,
    amount_mode: draft.amountMode,
  };
  if (draft.dateFormat !== '') {
    mapping.date_format = draft.dateFormat;
  }
  if (draft.decimalStyle !== '') {
    mapping.decimal_style = draft.decimalStyle;
  }
  const currency = draft.defaultCurrency.trim().toUpperCase();
  if (currency !== '') {
    mapping.default_currency = currency;
  }
  if (draft.defaultKind.trim() !== '') {
    mapping.default_kind = draft.defaultKind.trim();
  }
  if (draft.timezone.trim() !== '') {
    mapping.timezone = draft.timezone.trim();
  }
  const skip = uniqueSorted(draft.skipRows);
  if (skip.length > 0) {
    mapping.skip_rows = skip;
  }
  return mapping;
}

/** Remove colunas de campos que o destino não aceita (o backend recusaria o mapeamento inteiro). */
export function pruneDraft(draft: MappingDraft, fields: readonly FieldInfo[]): MappingDraft {
  if (fields.length === 0) {
    return draft;
  }
  const known = new Set(fields.map((field) => field.key));
  const columns: Record<string, number> = {};
  for (const [field, index] of Object.entries(draft.columns)) {
    if (known.has(field)) {
      columns[field] = index;
    }
  }
  return { ...draft, columns };
}

export function setColumn(draft: MappingDraft, field: string, column: number | null): MappingDraft {
  const columns: Record<string, number> = { ...draft.columns };
  if (column === null || !Number.isInteger(column) || column < 0) {
    delete columns[field];
  } else {
    columns[field] = column;
  }
  return { ...draft, columns };
}

export function toggleSkipRow(draft: MappingDraft, index: number): MappingDraft {
  const has = draft.skipRows.includes(index);
  return { ...draft, skipRows: uniqueSorted(has ? draft.skipRows.filter((row) => row !== index) : [...draft.skipRows, index]) };
}

/** Mesma forma canônica → mesmo mapeamento (para saber se há alteração não salva). */
export function mappingSignature(draft: MappingDraft): string {
  return JSON.stringify(mappingFromDraft(draft));
}

/** Campos que ocupam cada coluna, para rotular a grade da amostra. */
export function fieldsByColumn(draft: MappingDraft): Map<number, string[]> {
  const out = new Map<number, string[]>();
  for (const field of Object.keys(draft.columns).sort()) {
    const index = draft.columns[field];
    out.set(index, [...(out.get(index) ?? []), field]);
  }
  return out;
}

export interface MappingProblem {
  /** Campo canônico ao qual o problema se refere; `null` para problema geral. */
  readonly field: string | null;
  readonly message: string;
}

export interface MappingContext {
  readonly target: IngestionTarget;
  readonly fields: readonly FieldInfo[];
  readonly columnCount: number;
  /**
   * A sugestão não conseguiu decidir o formato de data / o separador decimal pela amostra. Deixar
   * em "detectar" faria toda linha ambígua ser inválida e o arquivo ser rejeitado: a tela exige a escolha.
   */
  readonly ambiguousDate?: boolean;
  readonly ambiguousDecimal?: boolean;
}

// Pares de campos que podem ler a mesma coluna sem contradição (normalize/mapping.go).
const COMPATIBLE_PAIRS: readonly (readonly [string, string])[] = [
  ['occurred_at', 'settled_at'],
  ['occurred_at', 'competence_date'],
  ['settled_at', 'competence_date'],
  ['description', 'counterparty_name'],
  ['description', 'movement_type'],
  ['direction', 'movement_type'],
  ['external_id', 'document_number'],
  ['external_id', 'external_reference'],
  ['document_number', 'external_reference'],
];

export function compatibleFields(a: string, b: string): boolean {
  return COMPATIBLE_PAIRS.some(([x, y]) => (x === a && y === b) || (x === b && y === a));
}

/**
 * Validação imediata do mapeamento, espelhando as regras de `normalize.CheckMapping` que evitam
 * um 409/422 óbvio. Não substitui o backend: coluna inexistente no arquivo inteiro, fuso e demais
 * conferências continuam com ele.
 */
export function validateMapping(draft: MappingDraft, context: MappingContext): MappingProblem[] {
  const problems: MappingProblem[] = [];
  const labels = new Map(context.fields.map((field) => [field.key, field.label]));
  const label = (field: string): string => labels.get(field) ?? field;
  const mapped = (field: string): boolean => field in draft.columns;
  const fail = (field: string | null, message: string): void => {
    problems.push({ field, message });
  };

  for (const field of Object.keys(draft.columns).sort()) {
    const index = draft.columns[field];
    if (context.fields.length > 0 && !labels.has(field)) {
      fail(field, `O campo "${field}" não existe para este destino de importação.`);
    } else if (context.columnCount > 0 && index >= context.columnCount) {
      fail(field, `${label(field)}: a coluna ${index + 1} não existe na tabela, que tem ${context.columnCount} colunas.`);
    }
  }

  for (const [column, sharing] of [...fieldsByColumn(draft).entries()].sort((a, b) => a[0] - b[0])) {
    for (let a = 0; a < sharing.length; a++) {
      for (let b = a + 1; b < sharing.length; b++) {
        if (!compatibleFields(sharing[a], sharing[b])) {
          fail(
            sharing[b],
            `A coluna ${column + 1} está mapeada para "${label(sharing[a])}" e para "${label(sharing[b])}", que não podem ler a mesma coluna.`,
          );
        }
      }
    }
  }

  if (isCadastralTarget(context.target)) {
    for (const field of context.fields) {
      if (field.required && !mapped(field.key) && !cadastralDefaulted(field.key, draft)) {
        fail(field.key, `Falta indicar a coluna de "${label(field.key)}".`);
      }
    }
    problems.push(...cadastralRules(draft, context, label));
    if (draft.headerRow < -1) {
      fail(null, 'Linha de cabeçalho inválida.');
    }
    return problems;
  }

  // Obrigatórios fixos do destino. As colunas de valor dependem do modo e são conferidas abaixo.
  const valueFields = new Set(['amount', 'gross_amount', 'debit', 'credit', 'direction']);
  const required = context.fields.filter((field) => field.required && !valueFields.has(field.key));
  if (!required.some((field) => field.key === 'occurred_at')) {
    required.unshift({ key: 'occurred_at', label: label('occurred_at'), required: true });
  }
  for (const field of required) {
    if (!mapped(field.key)) {
      fail(field.key, `Falta indicar a coluna de "${label(field.key)}".`);
    }
  }

  const transactions = context.target === 'transactions';
  const main = transactions ? 'gross_amount' : 'amount';
  const hasMain = transactions ? mapped('amount') || mapped('gross_amount') : mapped('amount');
  if (transactions && mapped('amount') && mapped('gross_amount')) {
    fail('amount', `"${label('amount')}" e "${label('gross_amount')}" estão mapeados ao mesmo tempo; os dois alimentam o valor bruto. Mantenha só um.`);
  }
  if (!AMOUNT_MODES.includes(draft.amountMode)) {
    fail('amount', 'Escolha como o valor e o sentido das linhas são lidos.');
  } else if (draft.amountMode === 'debit_credit') {
    for (const field of ['debit', 'credit']) {
      if (!mapped(field)) {
        fail(field, `O modo de débito e crédito exige a coluna de "${label(field)}".`);
      }
    }
    if (hasMain) {
      fail(main, 'No modo de débito e crédito o valor vem dessas duas colunas; remova o mapeamento da coluna de valor.');
    }
  } else {
    if (!hasMain) {
      fail(main, `Falta indicar a coluna de "${label(main)}".`);
    }
    for (const field of ['debit', 'credit']) {
      if (mapped(field)) {
        fail(field, `A coluna de "${label(field)}" só é usada no modo de débito e crédito em colunas separadas.`);
      }
    }
  }
  if (draft.amountMode === 'direction_column' && !mapped('direction')) {
    fail('direction', `O modo de valor com coluna de sentido exige a coluna de "${label('direction')}".`);
  } else if (draft.amountMode !== 'direction_column' && mapped('direction')) {
    fail('direction', `A coluna de "${label('direction')}" só é usada no modo de valor com coluna de sentido.`);
  }

  if (transactions) {
    const combined = mapped('installment');
    const number = mapped('installment_number');
    const total = mapped('installment_total');
    if (combined && (number || total)) {
      fail('installment', 'Mapeie a parcela em uma coluna única ("3/12") ou em colunas separadas de número e total, não das duas formas.');
    }
    if (total && !number && !combined) {
      fail('installment_total', 'O total de parcelas só pode ser importado junto com o número da parcela.');
    }
    if (draft.defaultKind !== '' && !TRANSACTION_KINDS.some((kind) => kind.value === draft.defaultKind)) {
      fail('default_kind', `O tipo padrão "${draft.defaultKind}" não é um tipo de transação conhecido.`);
    }
  }

  const currency = draft.defaultCurrency.trim();
  if (currency !== '' && !/^[A-Za-z]{3}$/.test(currency)) {
    fail('default_currency', 'A moeda padrão deve ser um código ISO 4217 de três letras (ex.: BRL, USD).');
  }
  if (context.ambiguousDate && draft.dateFormat === '') {
    fail('date_format', 'A amostra não permite saber se as datas são dia/mês ou mês/dia: escolha o formato de data.');
  }
  if (context.ambiguousDecimal && draft.decimalStyle === '') {
    fail('decimal_style', 'A amostra não permite saber qual é o separador decimal: escolha vírgula ou ponto.');
  }
  if (draft.headerRow < -1) {
    fail(null, 'Linha de cabeçalho inválida.');
  }
  return problems;
}

function cadastralDefaulted(field: string, draft: MappingDraft): boolean {
  return field === 'account_kind' && draft.defaultKind.trim() !== '';
}

function cadastralRules(
  draft: MappingDraft,
  context: MappingContext,
  label: (field: string) => string,
): MappingProblem[] {
  const problems: MappingProblem[] = [];
  const mapped = (field: string): boolean => field in draft.columns;
  const fail = (field: string | null, message: string): void => {
    problems.push({ field, message });
  };
  if (context.target === 'clients' && !mapped('contact_name')) {
    for (const field of ['contact_role', 'contact_email', 'contact_phone']) {
      if (mapped(field)) {
        fail(
          'contact_name',
          `Para importar "${label(field)}" é preciso mapear também a coluna de "${label('contact_name')}".`,
        );
        break;
      }
    }
  }
  if (context.target === 'financial_accounts') {
    const kind = draft.defaultKind.trim();
    if (kind !== '' && !ACCOUNT_KINDS.some((option) => option.value === kind)) {
      fail('default_kind', `O tipo padrão "${kind}" não é um tipo de conta conhecido.`);
    }
    if (mapped('opening_balance') !== mapped('opening_balance_date')) {
      fail(
        'opening_balance',
        'Saldo inicial e data do saldo inicial só podem ser importados juntos: mapeie as duas colunas ou nenhuma.',
      );
    }
    const currency = draft.defaultCurrency.trim();
    if (currency !== '' && !/^[A-Za-z]{3}$/.test(currency)) {
      fail('default_currency', 'A moeda padrão deve ser um código ISO 4217 de três letras (ex.: BRL, USD).');
    }
  }
  return problems;
}

/** Campos que precisam de coluna no modo de valor escolhido (para marcar o obrigatório na tela). */
export function requiredFields(draft: MappingDraft, context: Pick<MappingContext, 'target' | 'fields'>): Set<string> {
  if (isCadastralTarget(context.target)) {
    const required = new Set<string>();
    for (const field of context.fields) {
      if (field.required && !cadastralDefaulted(field.key, draft)) {
        required.add(field.key);
      }
    }
    return required;
  }
  const valueFields = ['amount', 'gross_amount', 'debit', 'credit', 'direction'];
  const out = new Set<string>(['occurred_at']);
  for (const field of context.fields) {
    if (field.required && !valueFields.includes(field.key)) {
      out.add(field.key);
    }
  }
  if (draft.amountMode === 'debit_credit') {
    out.add('debit');
    out.add('credit');
  } else if (context.target === 'transactions') {
    // "Valor" substitui "Valor bruto" quando o arquivo só tem uma coluna de valor.
    out.add('amount' in draft.columns && !('gross_amount' in draft.columns) ? 'amount' : 'gross_amount');
  } else {
    out.add('amount');
  }
  if (draft.amountMode === 'direction_column') {
    out.add('direction');
  }
  return out;
}

/** Campos que só fazem sentido em outro modo de valor: ficam ocultos enquanto não estiverem mapeados. */
export function fieldRelevant(field: string, draft: MappingDraft): boolean {
  if (field in draft.columns) {
    return true;
  }
  if (field === 'debit' || field === 'credit') {
    return draft.amountMode === 'debit_credit';
  }
  if (field === 'direction') {
    return draft.amountMode === 'direction_column';
  }
  return true;
}

/** Primeiro problema de cada campo, para exibir sob o seletor correspondente. */
export function problemsByField(problems: readonly MappingProblem[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const problem of problems) {
    if (problem.field !== null && !(problem.field in out)) {
      out[problem.field] = problem.message;
    }
  }
  return out;
}

export interface AmbiguityNotes {
  readonly date: string | null;
  readonly decimal: string | null;
}

function noteFrom(reasons: Readonly<Record<string, string>>, marker: string): string | null {
  for (const text of Object.values(reasons)) {
    const at = text.toLowerCase().indexOf(marker);
    if (at >= 0) {
      const start = text.lastIndexOf('. ', at);
      return text.slice(start < 0 ? 0 : start + 2).trim();
    }
  }
  return null;
}

/** Explicações da sugestão sobre formato de data e separador decimal ambíguos na amostra. */
export function ambiguityNotes(suggestion: Suggestion | null): AmbiguityNotes {
  const reasons = suggestion?.reasons ?? {};
  return {
    date: noteFrom(reasons, 'formato de data é ambíguo'),
    decimal: noteFrom(reasons, 'separador decimal é ambíguo'),
  };
}

export function confidenceAccent(confidence: number): Accent {
  if (!Number.isFinite(confidence)) {
    return 'neutral';
  }
  return confidence >= 0.8 ? 'ok' : confidence >= 0.5 ? 'warn' : 'hot';
}

// ───────────────────────────── problemas de validação ─────────────────────────────

// Rótulos genéricos dos campos canônicos, usados quando a pré-visualização (que traz os rótulos do
// destino) não está carregada.
const FIELD_LABELS: Readonly<Record<string, string>> = {
  occurred_at: 'Data',
  settled_at: 'Data de liquidação',
  competence_date: 'Data de competência',
  description: 'Descrição',
  amount: 'Valor',
  debit: 'Débito (saída)',
  credit: 'Crédito (entrada)',
  gross_amount: 'Valor bruto',
  net_amount: 'Valor líquido',
  fee_amount: 'Taxa',
  tax_amount: 'Imposto',
  discount_amount: 'Desconto',
  balance_after: 'Saldo após o lançamento',
  direction: 'Sentido',
  kind: 'Tipo',
  status: 'Situação',
  currency: 'Moeda',
  counterparty_name: 'Contraparte',
  counterparty_tax_id: 'CPF/CNPJ da contraparte',
  external_id: 'Identificador na origem',
  external_reference: 'Referência externa',
  document_number: 'Número do documento',
  installment_number: 'Número da parcela',
  installment_total: 'Total de parcelas',
  installment: 'Parcela',
  movement_type: 'Tipo de lançamento',
};

/** Rótulo de um campo canônico: o do destino (vindo da API) quando disponível, senão o genérico. */
export function fieldLabeler(fields: readonly FieldInfo[] = []): (field: string) => string {
  const labels = new Map(fields.map((field) => [field.key, field.label]));
  return (field) => labels.get(field) ?? FIELD_LABELS[field] ?? field;
}

const ISSUE_TEXTS: Readonly<Record<string, string>> = {
  required: 'Campo obrigatório vazio nesta linha',
  invalid_date: 'Data que não pôde ser lida',
  ambiguous_date: 'Data ambígua: não dá para saber se é dia/mês ou mês/dia',
  invalid_amount: 'Valor que não pôde ser lido como número',
  ambiguous_amount: 'Valor ambíguo: não dá para saber qual é o separador decimal',
  too_many_decimals: 'Valor com mais casas decimais do que o sistema guarda (6)',
  out_of_range: 'Valor fora do intervalo aceito',
  invalid_direction: 'Sentido (entrada/saída) não reconhecido',
  invalid_kind: 'Tipo de transação não reconhecido',
  invalid_status: 'Situação da transação não reconhecida',
  invalid_currency: 'Moeda não reconhecida',
  invalid_tax_id: 'CPF/CNPJ inválido ou mascarado',
  invalid_installment: 'Parcela que não pôde ser lida',
  identity_mismatch: 'O arquivo não parece ser da conta ou empresa escolhida',
  zero_amount: 'Valor zerado',
  future_date: 'Data no futuro',
  debit_and_credit: 'Débito e crédito preenchidos na mesma linha',
  currency_mismatch: 'Moeda diferente da moeda da conta',
  ocr_unconfirmed: 'Valor obtido por OCR ainda não conferido',
  duplicate_in_file: 'Linha repetida dentro do próprio arquivo',
  duplicate_in_ledger: 'Registro que já existe na base',
  balance_break: 'O saldo informado não fecha com os lançamentos',
  negative_reversal: 'Valor negativo onde não se esperava sinal: tratado como estorno, no sentido oposto',
  net_above_gross: 'Valor líquido maior que o bruto',
  external_id_conflict:
    'O identificador desta linha já existe com outra data, valor, sentido ou moeda — provavelmente vem de outro sistema de origem',
  settled_before_occurred: 'Liquidação anterior à data da transação',
  invalid_mapping: 'Mapeamento de colunas incoerente',
};

export const KNOWN_ISSUE_CODES = Object.keys(ISSUE_TEXTS);

export interface IssueView {
  readonly code: string;
  /** Tradução do código em linguagem de operador. */
  readonly title: string;
  /** Mensagem do backend, preservada. */
  readonly message: string;
  readonly fieldLabel: string | null;
  readonly severity: 'error' | 'warning';
  readonly severityLabel: string;
  readonly accent: Accent;
  readonly known: boolean;
}

/** Traduz um problema de linha. Código desconhecido é exibido como veio, sem inventar causa. */
export function explainIssue(issue: Issue, fieldLabel: (field: string) => string = (field) => field): IssueView {
  const known = issue.code in ISSUE_TEXTS;
  const severity = issue.severity === 'warning' ? 'warning' : 'error';
  return {
    code: issue.code,
    title: known ? ISSUE_TEXTS[issue.code] : `Problema não catalogado (${issue.code})`,
    message: (issue.message ?? '').trim(),
    fieldLabel: issue.field ? fieldLabel(issue.field) : null,
    severity,
    severityLabel: severity === 'warning' ? 'Aviso' : 'Erro',
    accent: severity === 'warning' ? 'warn' : 'hot',
    known,
  };
}

export interface DuplicateView {
  readonly text: string;
  /** Rota do registro existente, quando há tela de detalhe para ele. */
  readonly route: readonly string[] | null;
  /** Identificador para copiar quando não há tela de detalhe. */
  readonly id: string | null;
}

/** Diz do que a linha é duplicata: registro já existente na base ou outra linha do mesmo arquivo. */
export function describeDuplicate(duplicate: DuplicateOf): DuplicateView {
  switch (duplicate.kind) {
    case 'transaction':
      return {
        text: 'Duplicata de uma transação que já existe na base.',
        route: duplicate.id ? ['/transacoes', duplicate.id] : null,
        id: duplicate.id,
      };
    case 'movement':
      return { text: 'Duplicata de uma movimentação que já existe na base.', route: null, id: duplicate.id };
    case 'client':
    case 'company':
    case 'financial_account':
      return {
        text: `Já existe ${entityLabel(duplicate.kind)} com este cadastro na base; a linha não será criada de novo.`,
        route: duplicate.id ? entityRoute(duplicate.kind, duplicate.id) : null,
        id: duplicate.id,
      };
    case 'row':
      return {
        text:
          duplicate.row_number != null
            ? `Duplicata da linha ${duplicate.row_number} deste mesmo arquivo.`
            : 'Duplicata de outra linha deste mesmo arquivo.',
        route: null,
        id: null,
      };
    default:
      return { text: 'Duplicata de um registro existente.', route: null, id: duplicate.id ?? null };
  }
}

export interface Fact {
  readonly label: string;
  readonly value: string;
  readonly mono?: boolean;
}

/** Valor com o sentido aplicado: saída negativa, entrada positiva. Só para exibição. */
export function signedAmount(normalized: Pick<Normalized, 'amount' | 'direction'>): string | null {
  return normalized.direction === 'outflow' ? negateDecimal(normalized.amount) : normalizeDecimal(normalized.amount);
}

/** Campos preenchidos do registro normalizado, com rótulo de operador. Ausente não vira zero: some. */
export function isEntityRecord(record: Normalized | EntityRecord): record is EntityRecord {
  return (record as EntityRecord).values !== undefined;
}

const ENTITY_FIELD_ORDER: readonly string[] = [
  'legal_name',
  'trade_name',
  'tax_id',
  'status',
  'tax_regime',
  'main_activity_cnae',
  'company_tax_id',
  'company_id',
  'account_kind',
  'display_name',
  'institution_name',
  'institution_code',
  'branch',
  'account_number',
  'currency',
  'opening_balance',
  'opening_balance_date',
  'address_street',
  'address_number',
  'address_complement',
  'address_district',
  'address_city',
  'address_state',
  'address_postal_code',
  'contacts',
  'notes',
];

const ENTITY_EXTRA_LABELS: Readonly<Record<string, string>> = {
  company_id: 'Empresa de destino',
  contacts: 'Contatos',
  account_kind: 'Tipo de conta',
  company_tax_id: 'CNPJ da empresa',
};

const TAX_ID_FIELDS: readonly string[] = ['tax_id', 'company_tax_id'];

export function entityFacts(record: EntityRecord, fieldLabel: (field: string) => string = (field) => field): Fact[] {
  const keys = Object.keys(record.values);
  const ordered = [
    ...ENTITY_FIELD_ORDER.filter((key) => keys.includes(key)),
    ...keys.filter((key) => !ENTITY_FIELD_ORDER.includes(key)).sort(),
  ];
  const facts: Fact[] = [];
  for (const key of ordered) {
    const raw = record.values[key];
    if (raw == null || raw === '') {
      continue;
    }
    const label = ENTITY_EXTRA_LABELS[key] ?? fieldLabel(key);
    const value = TAX_ID_FIELDS.includes(key) ? formatTaxId(raw) : raw;
    const sealed = record.sealed ? key in record.sealed : false;
    facts.push({ label: sealed ? `${label} (cifrado)` : label, value, mono: TAX_ID_FIELDS.includes(key) || sealed });
  }
  return facts;
}

export interface EntitySummary {
  readonly title: string;
  readonly detail: string;
}

export function entitySummary(record: EntityRecord): EntitySummary {
  const value = (key: string): string => record.values[key] ?? '';
  const title = value('legal_name') || value('display_name') || value('trade_name') || 'Cadastro sem nome';
  const parts: string[] = [];
  const taxID = value('tax_id') || value('company_tax_id');
  if (taxID !== '') {
    parts.push(formatTaxId(taxID));
  }
  if (value('institution_name') !== '') {
    parts.push(value('institution_name'));
  }
  if (value('account_number') !== '') {
    parts.push(value('account_number'));
  }
  if (value('tax_regime') !== '') {
    parts.push(TAX_REGIME_LABELS[value('tax_regime')] ?? value('tax_regime'));
  }
  return { title, detail: parts.join(' · ') || '—' };
}

const TAX_REGIME_LABELS: Readonly<Record<string, string>> = {
  simples_nacional: 'Simples Nacional',
  lucro_presumido: 'Lucro presumido',
  lucro_real: 'Lucro real',
  undefined: 'Enquadramento indefinido',
};

export function normalizedFacts(normalized: Normalized): Fact[] {
  const facts: Fact[] = [];
  const money = (value: string | null | undefined): string | null =>
    value == null || value === '' ? null : formatMoney(value, { currency: normalized.currency });
  const add = (label: string, value: string | null | undefined, mono = false): void => {
    if (value != null && value !== '') {
      facts.push(mono ? { label, value, mono } : { label, value });
    }
  };
  add('Data', formatDateTime(normalized.occurred_at, ''));
  add('Competência', formatDate(normalized.competence_date, ''));
  add('Liquidação', normalized.settled_at ? formatDateTime(normalized.settled_at, '') : null);
  add('Sentido', DIRECTION_LABELS[normalized.direction] ?? normalized.direction);
  add(normalized.target === 'transactions' ? 'Valor bruto' : 'Valor', money(normalized.amount), true);
  add('Valor líquido', money(normalized.net_amount), true);
  add('Taxa', money(normalized.fee_amount), true);
  add('Imposto', money(normalized.tax_amount), true);
  add('Desconto', money(normalized.discount_amount), true);
  add('Saldo após o lançamento', money(normalized.balance_after), true);
  add('Moeda', normalized.currency, true);
  add('Descrição', normalized.description);
  add('Tipo', normalized.kind ? (TRANSACTION_KINDS.find((kind) => kind.value === normalized.kind)?.label ?? normalized.kind) : null);
  add('Situação', normalized.status ? (TX_STATUS_LABELS[normalized.status] ?? normalized.status) : null);
  add('Tipo de lançamento', normalized.movement_type);
  add('Contraparte', normalized.counterparty_name);
  add('CPF/CNPJ da contraparte', normalized.counterparty_tax_id ? formatTaxId(normalized.counterparty_tax_id) : null, true);
  add('Identificador na origem', normalized.external_id, true);
  add('Referência externa', normalized.external_reference, true);
  add('Número do documento', normalized.document_number, true);
  if (normalized.installment_number != null) {
    add(
      'Parcela',
      normalized.installment_total != null
        ? `${normalized.installment_number}/${normalized.installment_total}`
        : String(normalized.installment_number),
      true,
    );
  }
  return facts;
}

// ───────────────────────────── conferência e promoção ─────────────────────────────

/** Resumo do staging pelos contadores da própria ingestão, quando a grade ainda não respondeu. */
export function summaryFromIngestion(ingestion: Ingestion): StagingSummary {
  const counted = ingestion.valid_count + ingestion.warning_count + ingestion.error_count + ingestion.duplicate_count;
  return {
    valid: ingestion.valid_count,
    warning: ingestion.warning_count,
    invalid: ingestion.error_count,
    duplicate: ingestion.duplicate_count,
    pending: Math.max(0, ingestion.row_count - counted),
    total: ingestion.row_count,
  };
}

export interface CommitPlan {
  readonly promote: number;
  readonly skippedInvalid: number;
  readonly skippedDuplicates: number;
  readonly skippedWarnings: number;
  readonly pending: number;
}

/** O que a promoção fará com as linhas, dado o resumo do staging e a opção de incluir avisos. */
export function commitPlan(summary: StagingSummary, includeWarnings: boolean): CommitPlan {
  return {
    promote: summary.valid + (includeWarnings ? summary.warning : 0),
    skippedInvalid: summary.invalid,
    skippedDuplicates: summary.duplicate,
    skippedWarnings: includeWarnings ? 0 : summary.warning,
    pending: summary.pending,
  };
}

export interface CommitGate {
  readonly status: string;
  readonly ocrApplied: boolean;
  /** Marcação explícita "Conferi os valores contra o documento original". */
  readonly ocrChecked: boolean;
  readonly canCommit: boolean;
  readonly plan: CommitPlan | null;
}

/**
 * Motivo pelo qual a importação não pode ser confirmada, ou `null` se pode.
 * BR-014: valor obtido por OCR nunca é promovido sem a conferência explícita do operador.
 */
export function commitBlocker(gate: CommitGate): string | null {
  if (!gate.canCommit) {
    return 'Seu papel não tem permissão para promover dados para a base.';
  }
  if (gate.status !== 'staged') {
    return 'A importação só pode ser confirmada depois da conferência das linhas.';
  }
  if (gate.ocrApplied && !gate.ocrChecked) {
    return 'Este documento passou por OCR: marque que conferiu os valores contra o documento original.';
  }
  if (gate.plan === null) {
    return 'Aguarde o resumo da conferência.';
  }
  if (gate.plan.promote === 0) {
    return 'Nenhuma linha pode ser promovida com as opções atuais.';
  }
  return null;
}

export function commitBody(ingestion: Pick<Ingestion, 'ocr_applied'>, ocrChecked: boolean, includeWarnings: boolean): CommitBody {
  return { confirm_ocr: ingestion.ocr_applied && ocrChecked, include_warnings: includeWarnings };
}

function lines(count: number): string {
  return count === 1 ? '1 linha' : `${formatCount(count)} linhas`;
}

/** Texto da confirmação: exatamente o que vai acontecer. */
const COMMIT_DESTINATIONS: Readonly<Record<string, string>> = {
  bank_statement: 'movimentações da conta',
  transactions: 'transações',
  clients: 'clientes',
  companies: 'empresas',
  financial_accounts: 'contas financeiras',
};

export function commitMessage(plan: CommitPlan, target: string): string {
  const destination = COMMIT_DESTINATIONS[target] ?? 'registros';
  const parts = [`${lines(plan.promote)} ${plan.promote === 1 ? 'será promovida' : 'serão promovidas'} para a base como ${destination}.`];
  const out: string[] = [];
  if (plan.skippedInvalid > 0) {
    out.push(`${lines(plan.skippedInvalid)} por ${plan.skippedInvalid === 1 ? 'ser inválida' : 'serem inválidas'}`);
  }
  if (plan.skippedDuplicates > 0) {
    out.push(`${lines(plan.skippedDuplicates)} por ${plan.skippedDuplicates === 1 ? 'ser duplicata' : 'serem duplicatas'}`);
  }
  if (plan.skippedWarnings > 0) {
    out.push(`${lines(plan.skippedWarnings)} por ${plan.skippedWarnings === 1 ? 'ter aviso' : 'terem aviso'}`);
  }
  if (plan.pending > 0) {
    out.push(`${lines(plan.pending)} ainda sem validação`);
  }
  parts.push(
    out.length > 0
      ? `Ficam de fora, no staging com o motivo: ${out.join('; ')}.`
      : 'Nenhuma linha fica de fora.',
  );
  parts.push('A operação é tudo ou nada: se qualquer linha falhar ao gravar, nenhuma é promovida.');
  return parts.join(' ');
}

export interface CommitAttempt {
  readonly key: string;
  readonly body: CommitBody;
}

/** Falha em que não se sabe se o servidor processou: sem resposta, tempo esgotado ou erro 5xx. */
export function isRetriableFailure(status: number): boolean {
  return status === 0 || status === 408 || status === 429 || status >= 500;
}

/**
 * Política da `Idempotency-Key` da promoção: uma chave por tentativa de confirmação. O reenvio
 * depois de falha de rede repete a MESMA chave e o MESMO corpo (o servidor devolve o resultado
 * original sem promover de novo); só uma nova confirmação do operador gera chave nova.
 */
export class CommitAttempts {
  private pending: CommitAttempt | null = null;

  constructor(private readonly newKey: () => string = newIdempotencyKey) {}

  /** Tentativa que ficou sem resposta definitiva e pode ser reenviada. */
  get open(): CommitAttempt | null {
    return this.pending;
  }

  /** Nova confirmação do operador: chave nova, corpo congelado. */
  begin(body: CommitBody): CommitAttempt {
    this.pending = { key: this.newKey(), body: { ...body } };
    return this.pending;
  }

  /** Reenvio da tentativa em aberto. Nunca gera chave: sem tentativa em aberto devolve `null`. */
  retry(): CommitAttempt | null {
    return this.pending;
  }

  /**
   * Encerra a tentativa conforme a resposta. Resposta definitiva (sucesso ou recusa 4xx) libera a
   * chave; falha sem resposta mantém a tentativa para reenvio. Devolve `true` se cabe reenviar.
   */
  settle(status: number): boolean {
    if (status >= 200 && status < 300) {
      this.pending = null;
      return false;
    }
    if (isRetriableFailure(status)) {
      return this.pending !== null;
    }
    this.pending = null;
    return false;
  }

  /** O operador desistiu de reenviar. */
  abandon(): void {
    this.pending = null;
  }
}

export interface ResultLink {
  readonly label: string;
  readonly route: readonly string[];
  readonly query: Readonly<Record<string, string>> | null;
}

/** Atalhos para os registros criados por uma ingestão importada. */
export function resultLinks(
  ingestion: Pick<Ingestion, 'id' | 'target'>,
  bankStatementId: string | null = null,
): ResultLink[] {
  const links: ResultLink[] = [];
  if (isCadastralTarget(ingestion.target)) {
    const route = CADASTRAL_ROUTES[ingestion.target];
    if (route) {
      links.push({ label: `Ver ${targetLabel(ingestion.target).toLowerCase()}`, route: [route], query: null });
    }
    return links;
  }
  if (ingestion.target === 'bank_statement') {
    links.push({ label: 'Ver as movimentações criadas', route: ['/movimentacoes'], query: { ingestion_id: ingestion.id } });
  } else {
    links.push({ label: 'Ver as transações criadas', route: ['/transacoes'], query: { ingestion_id: ingestion.id } });
  }
  if (bankStatementId) {
    links.push({ label: 'Abrir o extrato', route: ['/extratos', bankStatementId], query: null });
  }
  return links;
}

const CADASTRAL_ROUTES: Readonly<Record<string, string>> = {
  clients: '/clientes',
  companies: '/empresas',
  financial_accounts: '/contas',
};

/** A exportação terminou (com sucesso ou não)? */
export function exportSettled(status: string): boolean {
  return status === 'ready' || status === 'failed' || status === 'expired';
}
