import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  Can,
  CommitAttempts,
  KNOWN_ISSUE_CODES,
  MAX_FILES,
  MAX_FILE_BYTES,
  MappingContext,
  MappingDraft,
  ambiguityNotes,
  checkFiles,
  columnHeaders,
  commitBlocker,
  commitBody,
  commitMessage,
  commitPlan,
  compatibleFields,
  describeDuplicate,
  describeResult,
  draftFromMapping,
  draftFromSuggestion,
  emptyDraft,
  explainIssue,
  exportSettled,
  fieldLabeler,
  fieldRelevant,
  fieldsByColumn,
  flowOf,
  isRetriableFailure,
  isTransient,
  mappingFromDraft,
  mappingSignature,
  normalizedFacts,
  problemsByField,
  pruneDraft,
  requiredFields,
  resultFor,
  resultLinks,
  setColumn,
  shouldPoll,
  signedAmount,
  startPolling,
  statusAccent,
  statusLabel,
  summaryFromIngestion,
  tableRows,
  toggleSkipRow,
  uploadBlocker,
  validateMapping,
} from './imports.logic';
import {
  FieldInfo,
  Ingestion,
  IngestionResult,
  IngestionStatus,
  Mapping,
  Normalized,
  PreviewTable,
  StagingSummary,
  Suggestion,
} from './imports.models';

const ALL: Can = () => true;
const NONE: Can = () => false;
const only =
  (...granted: string[]) =>
  (permission: string): boolean =>
    granted.includes(permission);

function ingestion(patch: Partial<Ingestion> = {}): Ingestion {
  return {
    id: 'ing-1',
    client_id: 'cli-1',
    company_id: 'com-1',
    financial_account_id: null,
    target: 'transactions',
    file_name: 'vendas.csv',
    file_size: 2048,
    mime_type: 'text/csv',
    checksum_sha256: 'a'.repeat(64),
    detected_format: 'csv',
    status: 'staged',
    row_count: 10,
    valid_count: 6,
    warning_count: 1,
    error_count: 2,
    duplicate_count: 1,
    promoted_count: 0,
    ocr_applied: false,
    ocr_confidence: null,
    ocr_confirmed_at: null,
    failure_reason: null,
    attempt: 1,
    reprocessed_from_id: null,
    uploaded_by: { id: 'usr-1', full_name: 'Operadora de Teste' },
    imported_at: null,
    created_at: '2026-12-01T12:00:00Z',
    updated_at: '2026-12-01T12:00:00Z',
    warnings: [],
    ...patch,
  };
}

const BANK_FIELDS: FieldInfo[] = [
  { key: 'occurred_at', label: 'Data do lançamento', required: true },
  { key: 'description', label: 'Histórico', required: false },
  { key: 'amount', label: 'Valor', required: true },
  { key: 'debit', label: 'Débito (saída)', required: false },
  { key: 'credit', label: 'Crédito (entrada)', required: false },
  { key: 'direction', label: 'Sentido (D/C)', required: false },
  { key: 'balance_after', label: 'Saldo após o lançamento', required: false },
  { key: 'movement_type', label: 'Tipo de lançamento', required: false },
  { key: 'document_number', label: 'Número do documento', required: false },
  { key: 'external_id', label: 'Identificador único', required: false },
  { key: 'counterparty_name', label: 'Contraparte', required: false },
  { key: 'currency', label: 'Moeda', required: false },
];

const TX_FIELDS: FieldInfo[] = [
  { key: 'occurred_at', label: 'Data da transação', required: true },
  { key: 'settled_at', label: 'Data de liquidação', required: false },
  { key: 'competence_date', label: 'Data de competência', required: false },
  { key: 'description', label: 'Descrição', required: false },
  { key: 'gross_amount', label: 'Valor bruto', required: true },
  { key: 'amount', label: 'Valor', required: false },
  { key: 'net_amount', label: 'Valor líquido', required: false },
  { key: 'fee_amount', label: 'Taxa', required: false },
  { key: 'debit', label: 'Débito (saída)', required: false },
  { key: 'credit', label: 'Crédito (entrada)', required: false },
  { key: 'direction', label: 'Sentido (D/C)', required: false },
  { key: 'kind', label: 'Tipo', required: false },
  { key: 'currency', label: 'Moeda', required: false },
  { key: 'external_id', label: 'Identificador da transação', required: false },
  { key: 'external_reference', label: 'Referência externa', required: false },
  { key: 'installment', label: 'Parcela (3/12)', required: false },
  { key: 'installment_number', label: 'Número da parcela', required: false },
  { key: 'installment_total', label: 'Total de parcelas', required: false },
];

const bank: MappingContext = { target: 'bank_statement', fields: BANK_FIELDS, columnCount: 6 };
const tx: MappingContext = { target: 'transactions', fields: TX_FIELDS, columnCount: 8 };

function draft(patch: Partial<MappingDraft> = {}): MappingDraft {
  return { ...emptyDraft({ index: 0, header_row: 0 }), ...patch };
}

describe('máquina de estados: status → etapa e ações', () => {
  const at = (status: IngestionStatus, format: Ingestion['detected_format'] = 'csv', can: Can = ALL) =>
    flowOf({ status, detected_format: format }, can);

  it('uploaded e parsing ficam em Leitura, sondando, sem nenhuma ação', () => {
    for (const status of ['uploaded', 'parsing'] as const) {
      const flow = at(status);
      expect(flow.stage).toBe('reading');
      expect(flow.steps[flow.step]).toBe('Leitura');
      expect(flow.polling).toBe(true);
      expect(flow.terminal).toBe(false);
      expect(Object.values(flow.actions).some(Boolean)).toBe(false);
    }
  });

  it('failed para em Leitura e só oferece reprocessar e descartar', () => {
    const flow = at('failed');
    expect(flow.stage).toBe('failed');
    expect(flow.steps[flow.step]).toBe('Leitura');
    expect(flow.polling).toBe(false);
    expect(flow.terminal).toBe(true);
    expect(flow.actions).toMatchObject({ reprocess: true, discard: true, commit: false, saveMapping: false, viewStaging: false });
  });

  it('awaiting_mapping abre o Mapeamento com salvar e validar', () => {
    const flow = at('awaiting_mapping');
    expect(flow.stage).toBe('mapping');
    expect(flow.steps[flow.step]).toBe('Mapeamento');
    expect(flow.polling).toBe(false);
    expect(flow.actions).toMatchObject({
      saveMapping: true,
      validate: true,
      commit: false,
      viewStaging: false,
      reprocess: true,
      discard: true,
    });
  });

  it('validating fica em Conferência, sondando, sem ações', () => {
    const flow = at('validating');
    expect(flow.stage).toBe('review');
    expect(flow.steps[flow.step]).toBe('Conferência');
    expect(flow.polling).toBe(true);
    expect(Object.values(flow.actions).some(Boolean)).toBe(false);
  });

  it('staged permite conferir, rever o mapeamento, importar, exportar, reprocessar e descartar', () => {
    const flow = at('staged');
    expect(flow.stage).toBe('review');
    expect(flow.steps[flow.step]).toBe('Conferência');
    expect(flow.polling).toBe(false);
    expect(flow.actions).toEqual({
      saveMapping: true,
      validate: true,
      editMapping: true,
      viewStaging: true,
      commit: true,
      reprocess: true,
      discard: true,
      exportStaging: true,
    });
  });

  it('staged com a confirmação aberta avança para a etapa Importação', () => {
    const flow = flowOf({ status: 'staged', detected_format: 'csv' }, ALL, { confirming: true });
    expect(flow.steps[flow.step]).toBe('Importação');
  });

  it('rejected é terminal: mostra o staging, sem importar nem editar mapeamento', () => {
    const flow = at('rejected');
    expect(flow.stage).toBe('rejected');
    expect(flow.terminal).toBe(true);
    expect(flow.actions).toMatchObject({
      viewStaging: true,
      commit: false,
      saveMapping: false,
      editMapping: false,
      reprocess: true,
      discard: true,
    });
  });

  it('imported conclui todas as etapas e nunca oferece descartar', () => {
    const flow = at('imported');
    expect(flow.stage).toBe('imported');
    expect(flow.step).toBe(flow.steps.length);
    expect(flow.terminal).toBe(true);
    expect(flow.actions).toMatchObject({ viewStaging: true, reprocess: true, exportStaging: true, discard: false, commit: false });
  });

  it('discarded é terminal e não oferece nada', () => {
    const flow = at('discarded');
    expect(flow.stage).toBe('discarded');
    expect(flow.terminal).toBe(true);
    expect(Object.values(flow.actions).some(Boolean)).toBe(false);
  });

  it('status desconhecido cai no estado sem ações (nunca oferece o que o contrato não prevê)', () => {
    const flow = flowOf({ status: 'novo_estado' as IngestionStatus, detected_format: 'csv' }, ALL);
    expect(Object.values(flow.actions).some(Boolean)).toBe(false);
  });

  it('OFX não tem etapa de mapeamento nem edição de mapeamento', () => {
    const flow = at('staged', 'ofx');
    expect(flow.tabular).toBe(false);
    expect(flow.steps).toEqual(['Leitura', 'Conferência', 'Importação', 'Importada']);
    expect(flow.steps[flow.step]).toBe('Conferência');
    expect(flow.actions).toMatchObject({ saveMapping: false, validate: false, editMapping: false, commit: true });
  });

  it('respeita as permissões: leitor só vê; importar e promover são permissões distintas', () => {
    const viewer = at('staged', 'csv', only('ingestion.read'));
    expect(viewer.actions).toEqual({
      saveMapping: false,
      validate: false,
      editMapping: false,
      viewStaging: true,
      commit: false,
      reprocess: false,
      discard: false,
      exportStaging: false,
    });
    const importer = at('staged', 'csv', only('ingestion.import'));
    expect(importer.actions).toMatchObject({ saveMapping: true, reprocess: true, discard: true, commit: false });
    const committer = at('staged', 'csv', only('ingestion.commit'));
    expect(committer.actions).toMatchObject({ commit: true, saveMapping: false, discard: false });
    expect(at('failed', 'csv', NONE).actions).toMatchObject({ reprocess: false, discard: false });
  });

  it('exportar exige ler e exportar relatórios', () => {
    expect(at('staged', 'csv', only('reports.export')).actions.exportStaging).toBe(false);
    expect(at('staged', 'csv', only('reports.export', 'reports.read')).actions.exportStaging).toBe(true);
  });

  it('todo status tem rótulo e cor', () => {
    const statuses: IngestionStatus[] = [
      'uploaded', 'parsing', 'awaiting_mapping', 'validating', 'staged', 'imported', 'rejected', 'failed', 'discarded',
    ];
    for (const status of statuses) {
      expect(statusLabel(status)).not.toBe(status);
      expect(['neutral', 'ok', 'warn', 'hot', 'cold']).toContain(statusAccent(status));
    }
    expect(statusLabel('outro')).toBe('outro');
  });
});

describe('sondagem', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it('só os estados transitórios pedem sondagem', () => {
    expect(isTransient('uploaded')).toBe(true);
    expect(isTransient('parsing')).toBe(true);
    expect(isTransient('validating')).toBe(true);
    for (const status of ['awaiting_mapping', 'staged', 'imported', 'rejected', 'failed', 'discarded']) {
      expect(isTransient(status)).toBe(false);
    }
    expect(shouldPoll(['staged', 'imported'])).toBe(false);
    expect(shouldPoll(['staged', 'parsing'])).toBe(true);
    expect(shouldPoll([])).toBe(false);
  });

  it('consulta a cada intervalo e para sozinha quando nada mais está em andamento', () => {
    let remaining = 2;
    const tick = vi.fn(() => {
      remaining--;
    });
    const handle = startPolling({ intervalMs: 3000, active: () => remaining > 0, visible: () => true, tick });

    vi.advanceTimersByTime(2999);
    expect(tick).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(tick).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(3000);
    expect(tick).toHaveBeenCalledTimes(2);
    expect(handle.running()).toBe(true);

    vi.advanceTimersByTime(3000);
    expect(handle.running()).toBe(false);
    vi.advanceTimersByTime(30000);
    expect(tick).toHaveBeenCalledTimes(2);
    expect(vi.getTimerCount()).toBe(0);
  });

  it('não consulta com a aba oculta, e retoma quando ela volta', () => {
    let visible = false;
    const tick = vi.fn();
    const handle = startPolling({ intervalMs: 1000, active: () => true, visible: () => visible, tick });
    vi.advanceTimersByTime(5000);
    expect(tick).not.toHaveBeenCalled();
    visible = true;
    vi.advanceTimersByTime(1000);
    expect(tick).toHaveBeenCalledTimes(1);
    handle.stop();
  });

  it('stop cancela o temporizador pendente', () => {
    const tick = vi.fn();
    const handle = startPolling({ intervalMs: 1000, active: () => true, visible: () => true, tick });
    handle.stop();
    vi.advanceTimersByTime(10000);
    expect(tick).not.toHaveBeenCalled();
    expect(handle.running()).toBe(false);
    expect(vi.getTimerCount()).toBe(0);
  });
});

describe('envio: conferência dos arquivos', () => {
  const file = (name: string, size = 100) => ({ name, size });

  it('aceita os cinco formatos, sem diferenciar maiúsculas', () => {
    const check = checkFiles([file('a.ofx'), file('b.CSV'), file('c.xlsx'), file('d.xls'), file('e.PDF')]);
    expect(check.accepted.map((f) => f.name)).toEqual(['a.ofx', 'b.CSV', 'c.xlsx', 'd.xls', 'e.PDF']);
    expect(check.refused).toEqual([]);
  });

  it('recusa formato não suportado, vazio e acima de 64 MB, cada um com o motivo', () => {
    const check = checkFiles([
      file('foto.png'),
      file('semextensao'),
      file('vazio.csv', 0),
      file('limite.pdf', MAX_FILE_BYTES),
      file('grande.pdf', MAX_FILE_BYTES + 1),
    ]);
    expect(check.accepted.map((f) => f.name)).toEqual(['limite.pdf']);
    expect(check.refused.map((r) => r.name)).toEqual(['foto.png', 'semextensao', 'vazio.csv', 'grande.pdf']);
    expect(check.refused[0].reason).toContain('Formato não suportado');
    expect(check.refused[2].reason).toBe('Arquivo vazio.');
    expect(check.refused[3].reason).toContain('acima do limite');
    expect(MAX_FILE_BYTES).toBe(64 * 1024 * 1024);
  });

  it('limita a 20 arquivos por envio e ignora o repetido na seleção', () => {
    const many = Array.from({ length: 22 }, (_, i) => file(`extrato-${i}.ofx`, 100 + i));
    const check = checkFiles([...many, file('extrato-0.ofx', 100)]);
    expect(check.accepted).toHaveLength(MAX_FILES);
    expect(check.refused).toHaveLength(3);
    expect(check.refused.filter((r) => r.reason.includes('Limite de 20'))).toHaveLength(2);
    expect(check.refused.filter((r) => r.reason.includes('repetido'))).toHaveLength(1);
  });

  it('bloqueia o envio até haver destino, empresa, conta (extrato) e arquivo', () => {
    const base = { target: 'bank_statement', companyId: 'c', accountId: 'a', fileCount: 1 };
    expect(uploadBlocker(base)).toBeNull();
    expect(uploadBlocker({ ...base, target: '' })).toContain('destino');
    expect(uploadBlocker({ ...base, companyId: '' })).toContain('empresa');
    expect(uploadBlocker({ ...base, accountId: '' })).toContain('conta financeira');
    expect(uploadBlocker({ ...base, fileCount: 0 })).toContain('ao menos um arquivo');
    expect(uploadBlocker({ ...base, target: 'transactions', accountId: '' })).toBeNull();
    // A API recusa OFX com destino transações.
    expect(uploadBlocker({ ...base, target: 'transactions', fileNames: ['vendas.csv', 'extrato.OFX'] })).toContain('OFX é extrato');
    expect(uploadBlocker({ ...base, target: 'bank_statement', fileNames: ['extrato.ofx'] })).toBeNull();
    expect(uploadBlocker({ ...base, target: 'transactions', fileNames: ['vendas.csv'] })).toBeNull();
  });
});

describe('envio: resultado por arquivo', () => {
  const accepted: IngestionResult = {
    file_name: 'a.ofx',
    outcome: 'accepted',
    ingestion: ingestion({ id: 'ing-novo', status: 'uploaded' }),
    duplicate_of: null,
    reason: null,
  };
  const duplicate: IngestionResult = {
    file_name: 'b.ofx',
    outcome: 'duplicate_file',
    ingestion: null,
    duplicate_of: ingestion({ id: 'ing-antigo', status: 'imported' }),
    reason: null,
  };
  const rejected: IngestionResult = {
    file_name: 'c.txt',
    outcome: 'rejected',
    ingestion: null,
    duplicate_of: null,
    reason: 'Formato não suportado.',
  };

  it('accepted aponta para a nova ingestão', () => {
    const view = describeResult(accepted);
    expect(view).toMatchObject({ accent: 'ok', ingestionId: 'ing-novo', linkLabel: 'Acompanhar' });
    expect(view.detail).toContain('Nada foi gravado na base financeira');
  });

  it('duplicate_file explica que nada foi duplicado e aponta para a ingestão existente', () => {
    const view = describeResult(duplicate);
    expect(view.accent).toBe('cold');
    expect(view.title).toBe('Arquivo já enviado');
    expect(view.ingestionId).toBe('ing-antigo');
    expect(view.detail).toContain('já foi enviado');
    expect(view.detail).toContain('importada');
    expect(view.detail).toContain('não duplica');
  });

  it('rejected mostra o motivo da API, sem link', () => {
    expect(describeResult(rejected)).toMatchObject({ accent: 'hot', detail: 'Formato não suportado.', ingestionId: null });
    expect(describeResult({ ...rejected, reason: null }).detail).toContain('sem informar o motivo');
  });

  it('resultado desconhecido não é tratado como sucesso', () => {
    const view = describeResult({ ...accepted, outcome: 'outro' as IngestionResult['outcome'] });
    expect(view.accent).toBe('warn');
    expect(view.ingestionId).toBeNull();
  });

  it('localiza o resultado do arquivo pelo nome; resposta vazia é ausência de resultado', () => {
    expect(resultFor('b.ofx', [accepted, duplicate, rejected])).toBe(duplicate);
    expect(resultFor('renomeado.ofx', [accepted])).toBe(accepted);
    expect(resultFor('x.ofx', [accepted, duplicate])).toBeNull();
    expect(resultFor('x.ofx', [])).toBeNull();
  });
});

describe('pré-visualização: linhas e colunas', () => {
  const table = (patch: Partial<PreviewTable> = {}): PreviewTable => ({
    index: 0,
    name: 'Planilha1',
    page: 0,
    header_row: 0,
    column_count: 3,
    total_rows: 100,
    headers: ['Data', 'Histórico', 'Valor'],
    rows: [
      { row_number: 2, cells: ['01/12/2026', 'PIX', '10,00'] },
      { row_number: 3, cells: ['02/12/2026', 'TED', '-5,00'] },
    ],
    ...patch,
  });

  it('usa o índice que a API informa em cada linha', () => {
    const t = table({
      header_row: 1,
      rows: [
        { index: 0, row_number: 1, cells: ['Banco X', '', ''] },
        { index: 1, row_number: 3, cells: ['Data', 'Histórico', 'Valor'] },
        { index: 2, row_number: 4, cells: ['01/12/2026', 'PIX', '10,00'] },
      ],
    });
    expect(tableRows(t).map((r) => [r.index, r.rowNumber])).toEqual([
      [0, 1],
      [1, 3],
      [2, 4],
    ]);
    expect(columnHeaders(t, 1)).toEqual(['Data', 'Histórico', 'Valor']);
    expect(columnHeaders(t, 0)).toEqual(['Banco X', '', '']);
  });

  it('amostra sem a linha de cabeçalho começa logo depois dela', () => {
    expect(tableRows(table()).map((r) => [r.index, r.rowNumber])).toEqual([
      [1, 2],
      [2, 3],
    ]);
  });

  it('amostra que inclui o cabeçalho começa no índice 0', () => {
    const t = table({
      header_row: 1,
      rows: [
        { row_number: 1, cells: ['Banco X', '', ''] },
        { row_number: 3, cells: ['Data', 'Histórico', 'Valor'] },
        { row_number: 4, cells: ['01/12/2026', 'PIX', '10,00'] },
      ],
    });
    expect(tableRows(t).map((r) => [r.index, r.rowNumber])).toEqual([
      [0, 1],
      [1, 3],
      [2, 4],
    ]);
  });

  it('tabela sem cabeçalho começa no índice 0', () => {
    const t = table({ header_row: -1, headers: [] });
    expect(tableRows(t).map((r) => r.index)).toEqual([0, 1]);
  });

  it('nomeia as colunas pelo cabeçalho escolhido', () => {
    expect(columnHeaders(table(), 0)).toEqual(['Data', 'Histórico', 'Valor']);
    expect(columnHeaders(table(), -1)).toEqual(['', '', '']);
    expect(columnHeaders(table(), 1)).toEqual(['01/12/2026', 'PIX', '10,00']);
    expect(columnHeaders(table({ column_count: 4 }), 0)).toEqual(['Data', 'Histórico', 'Valor', '']);
  });
});

describe('mapeamento: montagem (ida e volta)', () => {
  const mapping: Mapping = {
    table: 1,
    header_row: 2,
    columns: { occurred_at: 0, description: 1, amount: 3 },
    amount_mode: 'signed',
    date_format: 'dmy',
    decimal_style: 'br',
    default_currency: 'USD',
    timezone: 'America/Sao_Paulo',
    skip_rows: [40, 41],
  };

  it('Mapping → formulário → Mapping devolve o mesmo corpo', () => {
    expect(mappingFromDraft(draftFromMapping(mapping))).toEqual(mapping);
  });

  it('a partir da Suggestion: o formulário reproduz o mapeamento sugerido', () => {
    const suggestion: Suggestion = {
      mapping: { table: 0, header_row: 0, columns: { occurred_at: 0, debit: 2, credit: 3 }, amount_mode: 'debit_credit', skip_rows: [9] },
      confidence: 0.86,
      complete: true,
      reasons: { occurred_at: 'Cabeçalho "Data".' },
    };
    const fromSuggestion = draftFromSuggestion(suggestion);
    expect(fromSuggestion).toMatchObject({
      table: 0,
      headerRow: 0,
      columns: { occurred_at: 0, debit: 2, credit: 3 },
      amountMode: 'debit_credit',
      dateFormat: '',
      decimalStyle: '',
      skipRows: [9],
    });
    expect(mappingFromDraft(fromSuggestion)).toEqual(suggestion.mapping);
  });

  it('a partir da interface: omite opcionais vazios, normaliza a moeda e ordena as linhas ignoradas', () => {
    let d = emptyDraft({ index: 2, header_row: 4 });
    d = setColumn(d, 'occurred_at', 0);
    d = setColumn(d, 'amount', 5);
    d = setColumn(d, 'description', 1);
    d = setColumn(d, 'description', null);
    d = toggleSkipRow(toggleSkipRow(toggleSkipRow(d, 30), 12), 30);
    d = toggleSkipRow(d, 20);
    d = { ...d, defaultCurrency: ' usd ', amountMode: 'all_inflow' };
    expect(mappingFromDraft(d)).toEqual({
      table: 2,
      header_row: 4,
      columns: { amount: 5, occurred_at: 0 },
      amount_mode: 'all_inflow',
      default_currency: 'USD',
      skip_rows: [12, 20],
    });
    const body = mappingFromDraft(d);
    expect('date_format' in body).toBe(false);
    expect('decimal_style' in body).toBe(false);
    expect('default_kind' in body).toBe(false);
    expect('timezone' in body).toBe(false);
  });

  it('sem cabeçalho envia header_row -1', () => {
    expect(mappingFromDraft(emptyDraft({ index: 0, header_row: -1 })).header_row).toBe(-1);
  });

  it('tolera valores inesperados vindos da API sem inventar configuração', () => {
    const d = draftFromMapping({
      table: 0,
      header_row: 0,
      columns: { occurred_at: 0, amount: -1 },
      amount_mode: 'outro' as Mapping['amount_mode'],
      date_format: 'xyz',
      decimal_style: 'eu',
      skip_rows: [3, 3, -1],
    });
    expect(d.columns).toEqual({ occurred_at: 0 });
    expect(d.amountMode).toBe('signed');
    expect(d.dateFormat).toBe('');
    expect(d.decimalStyle).toBe('');
    expect(d.skipRows).toEqual([3]);
  });

  it('descarta colunas de campos que o destino não aceita', () => {
    const d = draft({ columns: { occurred_at: 0, amount: 1, gross_amount: 2, kind: 3 } });
    expect(pruneDraft(d, BANK_FIELDS).columns).toEqual({ occurred_at: 0, amount: 1 });
    expect(pruneDraft(d, []).columns).toEqual(d.columns);
  });

  it('a assinatura só muda quando o corpo enviado muda', () => {
    const a = draft({ columns: { occurred_at: 0, amount: 1 } });
    const b = draft({ columns: { amount: 1, occurred_at: 0 } });
    expect(mappingSignature(a)).toBe(mappingSignature(b));
    expect(mappingSignature(a)).not.toBe(mappingSignature(setColumn(a, 'amount', 2)));
  });

  it('agrupa os campos por coluna', () => {
    const grouped = fieldsByColumn(draft({ columns: { occurred_at: 0, settled_at: 0, amount: 2 } }));
    expect(grouped.get(0)).toEqual(['occurred_at', 'settled_at']);
    expect(grouped.get(2)).toEqual(['amount']);
  });
});

describe('mapeamento: validação imediata', () => {
  const fields = (problems: ReturnType<typeof validateMapping>) => problems.map((p) => p.field);

  it('extrato completo no modo com sinal não tem pendência', () => {
    expect(validateMapping(draft({ columns: { occurred_at: 0, amount: 2 } }), bank)).toEqual([]);
  });

  it('exige data e valor', () => {
    const problems = validateMapping(draft(), bank);
    expect(fields(problems)).toEqual(['occurred_at', 'amount']);
    expect(problems[0].message).toBe('Falta indicar a coluna de "Data do lançamento".');
    expect(problems[1].message).toBe('Falta indicar a coluna de "Valor".');
  });

  it('transações: "Valor" substitui "Valor bruto", mas os dois juntos são recusados', () => {
    expect(validateMapping(draft({ columns: { occurred_at: 0, amount: 1 } }), tx)).toEqual([]);
    expect(validateMapping(draft({ columns: { occurred_at: 0, gross_amount: 1 } }), tx)).toEqual([]);
    expect(fields(validateMapping(draft({ columns: { occurred_at: 0 } }), tx))).toEqual(['gross_amount']);
    const both = validateMapping(draft({ columns: { occurred_at: 0, amount: 1, gross_amount: 2 } }), tx);
    expect(fields(both)).toEqual(['amount']);
    expect(both[0].message).toContain('Mantenha só um');
  });

  it('modo débito e crédito exige as duas colunas e recusa a coluna de valor', () => {
    const missing = validateMapping(draft({ amountMode: 'debit_credit', columns: { occurred_at: 0 } }), bank);
    expect(fields(missing)).toEqual(['debit', 'credit']);
    const withAmount = validateMapping(
      draft({ amountMode: 'debit_credit', columns: { occurred_at: 0, debit: 1, credit: 2, amount: 3 } }),
      bank,
    );
    expect(fields(withAmount)).toEqual(['amount']);
    expect(validateMapping(draft({ amountMode: 'debit_credit', columns: { occurred_at: 0, debit: 1, credit: 2 } }), bank)).toEqual([]);
  });

  it('débito/crédito e sentido só valem no modo correspondente', () => {
    const stray = validateMapping(draft({ columns: { occurred_at: 0, amount: 1, debit: 2, direction: 3 } }), bank);
    expect(fields(stray)).toEqual(['debit', 'direction']);
    const noDirection = validateMapping(draft({ amountMode: 'direction_column', columns: { occurred_at: 0, amount: 1 } }), bank);
    expect(fields(noDirection)).toEqual(['direction']);
    expect(
      validateMapping(draft({ amountMode: 'direction_column', columns: { occurred_at: 0, amount: 1, direction: 2 } }), bank),
    ).toEqual([]);
  });

  it('recusa a mesma coluna em campos incompatíveis e aceita nos compatíveis', () => {
    const clash = validateMapping(draft({ columns: { occurred_at: 0, amount: 0 } }), bank);
    expect(clash).toHaveLength(1);
    expect(clash[0].message).toContain('A coluna 1 está mapeada para');
    expect(validateMapping(draft({ columns: { occurred_at: 0, settled_at: 0, competence_date: 0, gross_amount: 1 } }), tx)).toEqual([]);
    expect(validateMapping(draft({ columns: { occurred_at: 0, amount: 1, external_id: 2, document_number: 2 } }), bank)).toEqual([]);
    expect(compatibleFields('description', 'movement_type')).toBe(true);
    expect(compatibleFields('movement_type', 'description')).toBe(true);
    expect(compatibleFields('amount', 'balance_after')).toBe(false);
  });

  it('recusa coluna além da largura da tabela e campo estranho ao destino', () => {
    const wide = validateMapping(draft({ columns: { occurred_at: 0, amount: 9 } }), bank);
    expect(wide[0]).toEqual({ field: 'amount', message: 'Valor: a coluna 10 não existe na tabela, que tem 6 colunas.' });
    const foreign = validateMapping(draft({ columns: { occurred_at: 0, amount: 1, net_amount: 2 } }), bank);
    expect(foreign[0].message).toContain('não existe para este destino');
  });

  it('parcelas: forma única ou colunas separadas, nunca as duas; total exige número', () => {
    const base = { occurred_at: 0, gross_amount: 1 };
    expect(fields(validateMapping(draft({ columns: { ...base, installment: 2, installment_number: 3 } }), tx))).toEqual(['installment']);
    expect(fields(validateMapping(draft({ columns: { ...base, installment_total: 3 } }), tx))).toEqual(['installment_total']);
    expect(validateMapping(draft({ columns: { ...base, installment_number: 2, installment_total: 3 } }), tx)).toEqual([]);
  });

  it('confere moeda e tipo padrão', () => {
    const base = { occurred_at: 0, gross_amount: 1 };
    expect(fields(validateMapping(draft({ columns: base, defaultCurrency: 'REAL' }), tx))).toEqual(['default_currency']);
    expect(validateMapping(draft({ columns: base, defaultCurrency: 'usd' }), tx)).toEqual([]);
    expect(fields(validateMapping(draft({ columns: base, defaultKind: 'venda' }), tx))).toEqual(['default_kind']);
    expect(validateMapping(draft({ columns: base, defaultKind: 'sale' }), tx)).toEqual([]);
  });

  it('data ou decimal ambíguos na amostra exigem a escolha antes de salvar', () => {
    const columns = { occurred_at: 0, amount: 2 };
    const ambiguous = { ...bank, ambiguousDate: true, ambiguousDecimal: true };
    expect(fields(validateMapping(draft({ columns }), ambiguous))).toEqual(['date_format', 'decimal_style']);
    expect(fields(validateMapping(draft({ columns, dateFormat: 'dmy' }), ambiguous))).toEqual(['decimal_style']);
    expect(validateMapping(draft({ columns, dateFormat: 'dmy', decimalStyle: 'br' }), ambiguous)).toEqual([]);
    // Sem ambiguidade, "detectar automaticamente" continua válido.
    expect(validateMapping(draft({ columns }), bank)).toEqual([]);
  });

  it('entrega o primeiro problema de cada campo', () => {
    const problems = validateMapping(draft({ columns: { occurred_at: 0, amount: 0, debit: 0 } }), bank);
    const byField = problemsByField(problems);
    // Como no backend, o conflito é apontado no segundo campo (em ordem alfabética) de cada par.
    expect(Object.keys(byField).sort()).toEqual(['debit', 'occurred_at']);
    expect(byField['debit']).toContain('A coluna 1 está mapeada para "Valor" e para "Débito (saída)"');
    expect(problems.filter((p) => p.field === 'debit')).toHaveLength(2);
  });

  it('marca os obrigatórios conforme o modo de valor', () => {
    expect([...requiredFields(draft(), bank)].sort()).toEqual(['amount', 'occurred_at']);
    expect([...requiredFields(draft({ amountMode: 'debit_credit' }), bank)].sort()).toEqual(['credit', 'debit', 'occurred_at']);
    expect([...requiredFields(draft({ amountMode: 'direction_column' }), bank)].sort()).toEqual(['amount', 'direction', 'occurred_at']);
    expect([...requiredFields(draft(), tx)].sort()).toEqual(['gross_amount', 'occurred_at']);
    expect([...requiredFields(draft({ columns: { amount: 1 } }), tx)].sort()).toEqual(['amount', 'occurred_at']);
  });

  it('esconde os campos de outro modo enquanto não estiverem mapeados', () => {
    expect(fieldRelevant('debit', draft())).toBe(false);
    expect(fieldRelevant('debit', draft({ amountMode: 'debit_credit' }))).toBe(true);
    expect(fieldRelevant('debit', draft({ columns: { debit: 1 } }))).toBe(true);
    expect(fieldRelevant('direction', draft())).toBe(false);
    expect(fieldRelevant('direction', draft({ amountMode: 'direction_column' }))).toBe(true);
    expect(fieldRelevant('description', draft())).toBe(true);
  });

  it('extrai da sugestão as explicações de ambiguidade', () => {
    const notes = ambiguityNotes({
      mapping: { table: 0, header_row: 0, columns: {}, amount_mode: 'signed' },
      confidence: 0.5,
      complete: false,
      reasons: {
        occurred_at:
          'Cabeçalho "Data". O formato de data é ambíguo na amostra (dia e mês nunca passam de 12, ou há datas conflitantes): informe se o arquivo usa dia/mês ou mês/dia.',
        amount: 'O separador decimal é ambíguo na amostra: informe se o arquivo usa vírgula ou ponto decimal.',
      },
    });
    expect(notes.date?.startsWith('O formato de data é ambíguo')).toBe(true);
    expect(notes.decimal?.startsWith('O separador decimal é ambíguo')).toBe(true);
    expect(ambiguityNotes(null)).toEqual({ date: null, decimal: null });
  });
});

describe('problemas de validação: tradução dos códigos', () => {
  const CONTRACT_CODES = [
    'required', 'invalid_date', 'ambiguous_date', 'invalid_amount', 'ambiguous_amount', 'too_many_decimals',
    'out_of_range', 'invalid_direction', 'invalid_kind', 'invalid_status', 'invalid_currency', 'invalid_tax_id',
    'invalid_installment', 'identity_mismatch', 'zero_amount', 'future_date', 'debit_and_credit', 'currency_mismatch',
    'ocr_unconfirmed', 'duplicate_in_file', 'duplicate_in_ledger', 'balance_break',
    'negative_reversal', 'net_above_gross',
  'external_id_conflict', 'settled_before_occurred', 'invalid_mapping',
  ];

  it('conhece todos os códigos de model.go e os quatro extras da normalização', () => {
    expect([...KNOWN_ISSUE_CODES].sort()).toEqual([...CONTRACT_CODES].sort());
    for (const code of CONTRACT_CODES) {
      const view = explainIssue({ code, message: 'm', severity: 'error' });
      expect(view.known).toBe(true);
      expect(view.title).not.toContain(code);
      expect(view.title.length).toBeGreaterThan(8);
    }
  });

  it('traduz o código, preserva a mensagem do backend e rotula campo e gravidade', () => {
    const view = explainIssue(
      { field: 'amount', code: 'invalid_amount', message: 'Valor "1.2.3" não é um número.', severity: 'error' },
      fieldLabeler(BANK_FIELDS),
    );
    expect(view).toEqual({
      code: 'invalid_amount',
      title: 'Valor que não pôde ser lido como número',
      message: 'Valor "1.2.3" não é um número.',
      fieldLabel: 'Valor',
      severity: 'error',
      severityLabel: 'Erro',
      accent: 'hot',
      known: true,
    });
  });

  it('aviso é distinguido de erro', () => {
    const view = explainIssue({ code: 'negative_reversal', message: 'x', severity: 'warning' });
    expect(view).toMatchObject({ severity: 'warning', severityLabel: 'Aviso', accent: 'warn', fieldLabel: null });
  });

  it('código desconhecido é mostrado como veio, sem inventar causa', () => {
    const view = explainIssue({ code: 'novo_codigo', message: 'Mensagem do servidor.', severity: 'error' });
    expect(view.known).toBe(false);
    expect(view.title).toBe('Problema não catalogado (novo_codigo)');
    expect(view.message).toBe('Mensagem do servidor.');
  });

  it('rótulo de campo: o do destino tem precedência sobre o genérico', () => {
    expect(fieldLabeler(BANK_FIELDS)('occurred_at')).toBe('Data do lançamento');
    expect(fieldLabeler()('occurred_at')).toBe('Data');
    expect(fieldLabeler()('campo_novo')).toBe('campo_novo');
  });

  it('diz do que a linha é duplicata', () => {
    expect(describeDuplicate({ kind: 'transaction', id: 'tx-1' })).toEqual({
      text: 'Duplicata de uma transação que já existe na base.',
      route: ['/transacoes', 'tx-1'],
      id: 'tx-1',
    });
    expect(describeDuplicate({ kind: 'movement', id: 'mv-1' })).toMatchObject({ route: null, id: 'mv-1' });
    expect(describeDuplicate({ kind: 'row', id: null, row_number: 12 }).text).toBe('Duplicata da linha 12 deste mesmo arquivo.');
    expect(describeDuplicate({ kind: 'row', id: null }).text).toContain('outra linha');
  });
});

describe('registro normalizado', () => {
  const normalized: Normalized = {
    target: 'transactions',
    occurred_at: '2026-12-01T15:00:00Z',
    competence_date: '2026-12-01',
    direction: 'outflow',
    kind: 'sale',
    status: 'settled',
    amount: '1234.560000',
    net_amount: '1200.000000',
    fee_amount: null,
    currency: 'BRL',
    description: 'Venda 1',
    installment_number: 3,
    installment_total: 12,
  };

  it('aplica o sentido ao valor só para exibição, em aritmética exata', () => {
    expect(signedAmount(normalized)).toBe('-1234.560000');
    expect(signedAmount({ amount: '10.000000', direction: 'inflow' })).toBe('10.000000');
    expect(signedAmount({ amount: '', direction: 'outflow' })).toBeNull();
  });

  it('lista só os campos preenchidos: desconhecido não vira zero', () => {
    const facts = normalizedFacts(normalized);
    const labels = facts.map((f) => f.label);
    expect(labels).toContain('Valor bruto');
    expect(labels).toContain('Valor líquido');
    expect(labels).not.toContain('Taxa');
    expect(labels).not.toContain('Imposto');
    expect(labels).not.toContain('Contraparte');
    expect(facts.find((f) => f.label === 'Valor bruto')?.value).toBe('BRL 1.234,56');
    expect(facts.find((f) => f.label === 'Sentido')?.value).toBe('Saída');
    expect(facts.find((f) => f.label === 'Tipo')?.value).toBe('Venda');
    expect(facts.find((f) => f.label === 'Situação')?.value).toBe('Liquidada');
    expect(facts.find((f) => f.label === 'Parcela')?.value).toBe('3/12');
  });
});

describe('promoção: plano, OCR e idempotência', () => {
  const summary: StagingSummary = { valid: 6, warning: 1, invalid: 2, duplicate: 1, pending: 0, total: 10 };

  it('plano com e sem as linhas com aviso', () => {
    expect(commitPlan(summary, true)).toEqual({
      promote: 7,
      skippedInvalid: 2,
      skippedDuplicates: 1,
      skippedWarnings: 0,
      pending: 0,
    });
    expect(commitPlan(summary, false)).toMatchObject({ promote: 6, skippedWarnings: 1 });
  });

  it('resumo de reserva sai dos contadores da ingestão', () => {
    expect(summaryFromIngestion(ingestion())).toEqual(summary);
    expect(summaryFromIngestion(ingestion({ row_count: 12 })).pending).toBe(2);
  });

  it('a confirmação diz o que será promovido, o que fica de fora e que é tudo ou nada', () => {
    const text = commitMessage(commitPlan(summary, false), 'bank_statement');
    expect(text).toContain('6 linhas serão promovidas para a base como movimentações da conta.');
    expect(text).toContain('2 linhas por serem inválidas');
    expect(text).toContain('1 linha por ser duplicata');
    expect(text).toContain('1 linha por ter aviso');
    expect(text).toContain('tudo ou nada');
    const clean = commitMessage({ promote: 1, skippedInvalid: 0, skippedDuplicates: 0, skippedWarnings: 0, pending: 0 }, 'transactions');
    expect(clean).toContain('1 linha será promovida para a base como transações.');
    expect(clean).toContain('Nenhuma linha fica de fora.');
  });

  it('BR-014: com OCR, só a marcação explícita habilita a importação', () => {
    const gate = { status: 'staged', ocrApplied: true, ocrChecked: false, canCommit: true, plan: commitPlan(summary, true) };
    expect(commitBlocker(gate)).toContain('OCR');
    expect(commitBlocker({ ...gate, ocrChecked: true })).toBeNull();
    expect(commitBlocker({ ...gate, ocrApplied: false })).toBeNull();
  });

  it('confirm_ocr só vai verdadeiro quando houve OCR e o operador marcou a conferência', () => {
    expect(commitBody({ ocr_applied: true }, true, true)).toEqual({ confirm_ocr: true, include_warnings: true });
    expect(commitBody({ ocr_applied: true }, false, false)).toEqual({ confirm_ocr: false, include_warnings: false });
    expect(commitBody({ ocr_applied: false }, true, true)).toEqual({ confirm_ocr: false, include_warnings: true });
  });

  it('bloqueia sem permissão, fora de staged, sem resumo e sem linha promovível', () => {
    const gate = { status: 'staged', ocrApplied: false, ocrChecked: false, canCommit: true, plan: commitPlan(summary, true) };
    expect(commitBlocker({ ...gate, canCommit: false })).toContain('permissão');
    expect(commitBlocker({ ...gate, status: 'validating' })).toContain('depois da conferência');
    expect(commitBlocker({ ...gate, plan: null })).toContain('Aguarde');
    const onlyWarnings: StagingSummary = { valid: 0, warning: 3, invalid: 0, duplicate: 0, pending: 0, total: 3 };
    expect(commitBlocker({ ...gate, plan: commitPlan(onlyWarnings, false) })).toContain('Nenhuma linha');
    expect(commitBlocker({ ...gate, plan: commitPlan(onlyWarnings, true) })).toBeNull();
  });

  it('classifica as falhas em que não se sabe se o servidor processou', () => {
    for (const status of [0, 408, 429, 500, 502, 503, 504]) {
      expect(isRetriableFailure(status)).toBe(true);
    }
    for (const status of [400, 401, 403, 404, 409, 422]) {
      expect(isRetriableFailure(status)).toBe(false);
    }
  });

  describe('Idempotency-Key', () => {
    function attempts(): CommitAttempts {
      let n = 0;
      return new CommitAttempts(() => `chave-${++n}`);
    }
    const body = { confirm_ocr: false, include_warnings: true };

    it('reenvio depois de falha de rede usa a MESMA chave e o MESMO corpo', () => {
      const a = attempts();
      const first = a.begin(body);
      expect(first.key).toBe('chave-1');
      expect(a.settle(0)).toBe(true);
      const again = a.retry();
      expect(again).toBe(first);
      expect(again?.key).toBe('chave-1');
      expect(a.settle(503)).toBe(true);
      expect(a.retry()?.key).toBe('chave-1');
      expect(a.retry()?.body).toEqual(body);
    });

    it('o corpo da tentativa é congelado: mudar as opções na tela não altera o reenvio', () => {
      const a = attempts();
      const options = { confirm_ocr: true, include_warnings: true };
      a.begin(options);
      options.include_warnings = false;
      expect(a.retry()?.body).toEqual({ confirm_ocr: true, include_warnings: true });
    });

    it('nova confirmação do operador gera chave nova', () => {
      const a = attempts();
      const first = a.begin(body);
      a.settle(200);
      const second = a.begin(body);
      expect(second.key).toBe('chave-2');
      expect(second.key).not.toBe(first.key);
    });

    it('sucesso e recusa definitiva encerram a tentativa; não há o que reenviar', () => {
      const a = attempts();
      a.begin(body);
      expect(a.settle(200)).toBe(false);
      expect(a.retry()).toBeNull();
      a.begin(body);
      expect(a.settle(422)).toBe(false);
      expect(a.open).toBeNull();
      a.begin(body);
      expect(a.settle(409)).toBe(false);
      expect(a.retry()).toBeNull();
    });

    it('retry nunca cria chave; desistir descarta a tentativa em aberto', () => {
      const a = attempts();
      expect(a.retry()).toBeNull();
      a.begin(body);
      a.settle(0);
      a.abandon();
      expect(a.retry()).toBeNull();
      expect(a.begin(body).key).toBe('chave-2');
    });

    it('por padrão a chave é um UUID novo a cada confirmação', () => {
      const a = new CommitAttempts();
      const first = a.begin(body).key;
      a.settle(200);
      const second = a.begin(body).key;
      expect(first).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/);
      expect(second).not.toBe(first);
    });
  });

  it('atalhos para os registros criados', () => {
    expect(resultLinks({ id: 'ing-1', target: 'transactions' })).toEqual([
      { label: 'Ver as transações criadas', route: ['/transacoes'], query: { ingestion_id: 'ing-1' } },
    ]);
    expect(resultLinks({ id: 'ing-1', target: 'bank_statement' }, 'stmt-9')).toEqual([
      { label: 'Ver as movimentações criadas', route: ['/movimentacoes'], query: { ingestion_id: 'ing-1' } },
      { label: 'Abrir o extrato', route: ['/extratos', 'stmt-9'], query: null },
    ]);
  });

  it('a exportação termina em ready, failed ou expired', () => {
    expect(exportSettled('queued')).toBe(false);
    expect(exportSettled('running')).toBe(false);
    expect(exportSettled('ready')).toBe(true);
    expect(exportSettled('failed')).toBe(true);
    expect(exportSettled('expired')).toBe(true);
  });
});
