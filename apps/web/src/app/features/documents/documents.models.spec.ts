import { HttpErrorResponse } from '@angular/common/http';
import { describe, expect, it } from 'vitest';

import { metadataDraftOf, metadataPatch } from './document-edit';
import { duplicateOf } from './document-upload';
import { extractionSummary } from './documents';
import {
  DOCUMENT_FILTER_DEFAULTS,
  DocumentVersion,
  Extraction,
  LibraryDocument,
  ManualDraft,
  buildUploadForm,
  canReprocess,
  confidenceLabel,
  decisionsFor,
  documentQuery,
  extractionValue,
  formatExactDecimal,
  highlightSegments,
  isReading,
  manualBody,
  manualErrors,
  parseRateInput,
  retentionView,
  reviewBlocker,
  reviewBody,
  textStatusDetail,
  uploadBlocker,
  valueFieldOf,
} from './documents.models';
import { fieldCodes } from './extraction-form';

const CLIENT = '0b0e7a52-6d0e-4b53-9d5c-0d9a4a1f3c11';
const COMPANY = '5f1c2f0e-3a77-4a55-8f27-1f3f6f1f8a22';

function extraction(patch: Partial<Extraction>): Extraction {
  return {
    id: 'e1',
    document_id: 'd1',
    document_version_id: 'v1',
    version: 1,
    page_number: 1,
    char_start: 0,
    char_end: 1,
    excerpt: '',
    matched_text: '',
    excerpt_located: true,
    kind: 'percentage',
    value_amount: null,
    value_currency: null,
    value_rate: null,
    value_quantity: null,
    value_date: null,
    unit: 'percent',
    extraction_method: 'parser',
    extractor_version: 'regras-pt-1.0.0',
    confidence: '0.7500',
    from_ocr: false,
    status: 'suggested',
    reviewed_by: null,
    reviewed_at: null,
    review_note: null,
    ocr_confirmed: false,
    created_by: null,
    created_at: '2026-12-01T12:00:00Z',
    in_use: false,
    ...patch,
  };
}

function version(patch: Partial<DocumentVersion>): DocumentVersion {
  return {
    id: 'v1',
    document_id: 'd1',
    version: 1,
    file_name: 'contrato.pdf',
    mime_type: 'application/pdf',
    file_size: 1024,
    checksum_sha256: 'a'.repeat(64),
    note: null,
    uploaded_by: null,
    created_at: '2026-12-01T12:00:00Z',
    detected_format: 'pdf',
    text_status: 'ready',
    text_failure: null,
    page_count: 1,
    ocr_applied: false,
    ocr_engine: null,
    ocr_confidence: null,
    extractor_version: null,
    processed_at: null,
    warnings: [],
    content_purged_at: null,
    ...patch,
  };
}

describe('documentQuery', () => {
  it('não envia nada quando não há filtro', () => {
    expect(documentQuery({ ...DOCUMENT_FILTER_DEFAULTS })).toEqual({});
  });

  it('envia os filtros válidos com os nomes da API', () => {
    expect(
      documentQuery({
        ...DOCUMENT_FILTER_DEFAULTS,
        q: '  alfa ',
        in_text: 'true',
        client_id: CLIENT,
        company_id: COMPANY,
        doc_type: 'contract',
        text_status: 'failed',
        pending_extractions: 'true',
        retention: 'expired',
        contract_id: CLIENT,
      }),
    ).toEqual({
      q: 'alfa',
      in_text: 'true',
      client_id: CLIENT,
      company_id: COMPANY,
      contract_id: CLIENT,
      doc_type: 'contract',
      text_status: 'failed',
      pending_extractions: 'true',
      retention: 'expired',
    });
  });

  it('descarta o que a API recusaria e só busca no texto com termo de busca', () => {
    expect(
      documentQuery({
        ...DOCUMENT_FILTER_DEFAULTS,
        in_text: 'true',
        client_id: 'abc',
        doc_type: 'contrato',
        text_status: 'lido',
        pending_extractions: 'sim',
        retention: 'vencido',
        transaction_id: '123',
      }),
    ).toEqual({});
  });
});

describe('envio', () => {
  const ok = { fileCount: 1, fileSize: 10, companyId: COMPANY, clientId: '', docType: 'contract', issuedAt: '', referenceDate: '' };

  it('explica o que falta para enviar', () => {
    expect(uploadBlocker(ok)).toBeNull();
    expect(uploadBlocker({ ...ok, fileCount: 0 })).toBe('Escolha o arquivo do documento.');
    expect(uploadBlocker({ ...ok, fileCount: 2 })).toBe('Envie um arquivo por documento.');
    expect(uploadBlocker({ ...ok, fileSize: 0 })).toBe('O arquivo está vazio.');
    expect(uploadBlocker({ ...ok, companyId: '' })).toBe('Escolha a empresa ou o cliente dono do documento.');
    expect(uploadBlocker({ ...ok, companyId: '', clientId: CLIENT })).toBeNull();
    expect(uploadBlocker({ ...ok, docType: '' })).toBe('Escolha o tipo de documento.');
    expect(uploadBlocker({ ...ok, issuedAt: '2026-02-30' })).toBe('Data de emissão inválida.');
    expect(uploadBlocker({ ...ok, referenceDate: '01/02/2026' })).toBe('Data de competência inválida.');
  });

  it('monta o multipart só com o que foi informado; empresa tem precedência sobre cliente', () => {
    const file = new File(['conteúdo'], 'contrato.pdf');
    const form = buildUploadForm({
      file, companyId: COMPANY, clientId: CLIENT, docType: 'contract', title: ' Contrato Alfa ', notes: '',
      issuedAt: '2026-03-01', referenceDate: '', financialAccountId: '',
    });
    expect([...form.keys()].sort()).toEqual(['company_id', 'doc_type', 'file', 'issued_at', 'title']);
    expect(form.get('title')).toBe('Contrato Alfa');
    expect((form.get('file') as File).name).toBe('contrato.pdf');

    const noCompany = buildUploadForm({
      file, companyId: '', clientId: CLIENT, docType: 'other', title: '', notes: '', issuedAt: '', referenceDate: '',
      financialAccountId: '',
    });
    expect(noCompany.get('client_id')).toBe(CLIENT);
    expect(noCompany.has('company_id')).toBe(false);
  });

  it('lê o documento existente do 409 de duplicata', () => {
    const conflict = new HttpErrorResponse({ status: 409, error: { duplicate_of: { id: 'd9', title: 'Contrato', version: 2 } } });
    expect(duplicateOf(conflict)).toEqual({ id: 'd9', title: 'Contrato', version: 2 });
    expect(duplicateOf(new HttpErrorResponse({ status: 409, error: { detail: 'outro conflito' } }))).toBeNull();
    expect(duplicateOf(new HttpErrorResponse({ status: 422, error: { duplicate_of: { id: 'd9', title: 't', version: 1 } } }))).toBeNull();
    expect(duplicateOf(new Error('x'))).toBeNull();
  });
});

describe('valores extraídos', () => {
  it('formata decimal exato sem ponto flutuante e sem arredondar', () => {
    expect(formatExactDecimal('2.49000000')).toBe('2,49');
    expect(formatExactDecimal('0.00000001')).toBe('0,00000001');
    expect(formatExactDecimal('1234567.50000000')).toBe('1.234.567,5');
    expect(formatExactDecimal('10.00000000')).toBe('10');
    expect(formatExactDecimal('0.00000000')).toBe('0');
    expect(formatExactDecimal('-0.50')).toBe('-0,5');
    // Valor que um double não representa: precisa sair igual ao que chegou.
    expect(formatExactDecimal('0.10000001')).toBe('0,10000001');
    expect(formatExactDecimal(null)).toBeNull();
    expect(formatExactDecimal('abc')).toBeNull();
  });

  it('mostra o valor conforme a unidade', () => {
    expect(extractionValue(extraction({ unit: 'percent', value_rate: '2.49000000' }))).toBe('2,49%');
    expect(extractionValue(extraction({ unit: 'percent_per_month', value_rate: '1.00000000' }))).toBe('1% ao mês');
    expect(extractionValue(extraction({ unit: 'percent_per_day', value_rate: '0.03300000' }))).toBe('0,033% ao dia');
    expect(extractionValue(extraction({ unit: 'currency', value_amount: '0.390000', value_currency: 'BRL' }))).toBe('BRL 0,39');
    expect(extractionValue(extraction({ unit: 'days', value_quantity: 30 }))).toBe('30 dias');
    expect(extractionValue(extraction({ unit: 'business_days', value_quantity: 1 }))).toBe('1 dia útil');
    expect(extractionValue(extraction({ unit: 'months', value_quantity: 12 }))).toBe('12 meses');
    expect(extractionValue(extraction({ unit: 'date', value_date: '2026-03-01' }))).toBe('01/03/2026');
  });

  it('valor ausente é ausente, nunca zero', () => {
    expect(extractionValue(extraction({ unit: 'percent', value_rate: null }))).toBeNull();
    expect(extractionValue(extraction({ unit: 'currency', value_amount: null }))).toBeNull();
    expect(extractionValue(extraction({ unit: 'days', value_quantity: null }))).toBeNull();
    expect(extractionValue(extraction({ unit: 'text' }))).toBeNull();
    // Zero informado é zero de verdade.
    expect(extractionValue(extraction({ unit: 'days', value_quantity: 0 }))).toBe('0 dias');
    expect(extractionValue(extraction({ unit: 'percent', value_rate: '0.00000000' }))).toBe('0%');
  });

  it('mostra a confiança como percentual', () => {
    expect(confidenceLabel('0.7500')).toBe('75%');
    expect(confidenceLabel('1.0000')).toBe('100%');
    expect(confidenceLabel('0.6000')).toBe('60%');
    expect(confidenceLabel('0.0000')).toBe('0%');
    expect(confidenceLabel('0.555')).toBe('56%');
    expect(confidenceLabel(null)).toBeNull();
    expect(confidenceLabel('')).toBeNull();
  });
});

describe('highlightSegments', () => {
  it('destaca o termo na posição informada', () => {
    const text = 'A taxa é de 2,49% ao mês.';
    const mark = extraction({ char_start: 12, char_end: 17, matched_text: '2,49%' });
    const segments = highlightSegments(text, [mark], 1);
    expect(segments.map((s) => s.text)).toEqual(['A taxa é de ', '2,49%', ' ao mês.']);
    expect(segments[1].extraction).toBe(mark);
    expect(segments.map((s) => s.text).join('')).toBe(text);
  });

  it('conta pontos de código, não unidades UTF-16', () => {
    // "😀" ocupa duas unidades UTF-16 e um ponto de código: a API conta um.
    const text = '😀😀 multa de 2%';
    const start = Array.from(text).indexOf('2');
    const segments = highlightSegments(text, [extraction({ char_start: start, char_end: start + 2 })], 1);
    expect(segments[1].text).toBe('2%');
    expect(segments.map((s) => s.text).join('')).toBe(text);
  });

  it('ignora extração de outra página, rejeitada, sem posição ou fora do texto', () => {
    const text = 'juros de 1%';
    const segments = highlightSegments(
      text,
      [
        extraction({ id: 'a', page_number: 2, char_start: 9, char_end: 11 }),
        extraction({ id: 'b', status: 'rejected', char_start: 9, char_end: 11 }),
        extraction({ id: 'c', excerpt_located: false, char_start: null, char_end: null }),
        extraction({ id: 'd', char_start: 9, char_end: 99 }),
        extraction({ id: 'e', char_start: 5, char_end: 5 }),
      ],
      1,
    );
    expect(segments).toEqual([{ text, extraction: null }]);
  });

  it('em sobreposição fica o destaque que começa antes, e o texto nunca é duplicado', () => {
    const text = 'multa de 2% sobre o débito';
    const segments = highlightSegments(
      text,
      [
        extraction({ id: 'dentro', char_start: 9, char_end: 11 }),
        extraction({ id: 'fora', char_start: 0, char_end: 11 }),
        extraction({ id: 'depois', char_start: 20, char_end: 26 }),
      ],
      1,
    );
    expect(segments.map((s) => s.extraction?.id ?? null)).toEqual(['fora', null, 'depois']);
    expect(segments.map((s) => s.text).join('')).toBe(text);
  });

  it('texto vazio produz um segmento vazio', () => {
    expect(highlightSegments('', [], 1)).toEqual([{ text: '', extraction: null }]);
  });
});

describe('validação humana', () => {
  it('oferece só as decisões que o estado admite', () => {
    expect(decisionsFor({ status: 'suggested', in_use: false })).toEqual(['confirm', 'reject']);
    expect(decisionsFor({ status: 'confirmed', in_use: false })).toEqual(['revert']);
    expect(decisionsFor({ status: 'rejected', in_use: false })).toEqual(['revert']);
    expect(decisionsFor({ status: 'confirmed', in_use: true })).toEqual([]);
  });

  it('rejeitar e reverter exigem motivo', () => {
    const base = { note: '', fromOcr: false, confirmOcr: false };
    expect(reviewBlocker({ ...base, decision: 'confirm' })).toBeNull();
    expect(reviewBlocker({ ...base, decision: 'reject' })).toBe('Informe o motivo da rejeição.');
    expect(reviewBlocker({ ...base, decision: 'revert', note: '   ' })).toBe('Informe o motivo da reversão.');
    expect(reviewBlocker({ ...base, decision: 'reject', note: 'Valor de outra cláusula' })).toBeNull();
  });

  it('valor de OCR só é confirmado com a conferência marcada (BR-014)', () => {
    const base = { decision: 'confirm' as const, note: '', fromOcr: true };
    expect(reviewBlocker({ ...base, confirmOcr: false })).toContain('OCR');
    expect(reviewBlocker({ ...base, confirmOcr: true })).toBeNull();
    expect(reviewBody({ ...base, confirmOcr: true })).toEqual({ decision: 'confirm', note: '', confirm_ocr: true });
    // A conferência só acompanha a confirmação.
    expect(reviewBody({ decision: 'reject', note: ' errado ', fromOcr: true, confirmOcr: true })).toEqual({
      decision: 'reject', note: 'errado', confirm_ocr: false,
    });
  });
});

describe('extração manual', () => {
  const draft: ManualDraft = {
    version: 2, textReady: true, pageNumber: '3', excerpt: ' taxa de 2,49% ', matchedText: '2,49%', kind: 'percentage',
    unit: 'percent', amount: null, currency: 'BRL', rate: '2,49', quantity: '', date: '',
  };

  it('lê percentual digitado sem ponto flutuante', () => {
    expect(parseRateInput('2,49')).toBe('2.49');
    expect(parseRateInput(' 2.49 % ')).toBe('2.49');
    expect(parseRateInput('0,00000001')).toBe('0.00000001');
    expect(parseRateInput('100')).toBe('100');
    expect(parseRateInput('')).toBeNull();
    expect(parseRateInput('-1')).toBeUndefined();
    expect(parseRateInput('1,234,5')).toBeUndefined();
    expect(parseRateInput('0,123456789')).toBeUndefined();
    expect(parseRateInput('dois')).toBeUndefined();
  });

  it('cada unidade pede um valor', () => {
    expect(valueFieldOf('currency')).toBe('amount');
    expect(valueFieldOf('percent_per_year')).toBe('rate');
    expect(valueFieldOf('business_days')).toBe('quantity');
    expect(valueFieldOf('date')).toBe('date');
    expect(valueFieldOf('text')).toBe('none');
    expect(valueFieldOf('')).toBe('none');
  });

  it('envia só o valor da unidade; os demais vão nulos', () => {
    expect(manualErrors(draft)).toEqual({});
    expect(manualBody(draft)).toEqual({
      version: 2, page_number: 3, excerpt: 'taxa de 2,49%', matched_text: '2,49%', kind: 'percentage', unit: 'percent',
      value_amount: null, value_currency: null, value_rate: '2.49', value_quantity: null, value_date: null,
    });
    const money = { ...draft, unit: 'currency', amount: '0.390000', currency: 'brl', rate: '9' };
    expect(manualBody(money)).toMatchObject({ value_amount: '0.390000', value_currency: 'BRL', value_rate: null });
    const days = { ...draft, unit: 'days', quantity: '30', rate: '9' };
    expect(manualBody(days)).toMatchObject({ value_quantity: 30, value_rate: null, value_amount: null });
    const text = { ...draft, unit: 'text', kind: 'cancellation' };
    expect(manualBody(text)).toMatchObject({ value_rate: null, value_quantity: null, value_date: null, value_amount: null });
  });

  it('aponta os campos que faltam', () => {
    expect(manualErrors({ ...draft, excerpt: ' ', kind: '', unit: '' })).toEqual({
      excerpt: 'Transcreva o trecho do documento.', kind: 'Escolha o tipo de informação.', unit: 'Escolha a unidade.',
    });
    expect(manualErrors({ ...draft, rate: '' })['value_rate']).toBe('Informe o percentual.');
    expect(manualErrors({ ...draft, rate: '2,4,9' })['value_rate']).toContain('inválido');
    expect(manualErrors({ ...draft, unit: 'currency' })['value_amount']).toBe('Informe o valor.');
    expect(manualErrors({ ...draft, unit: 'currency', amount: '1.000000', currency: 'R$' })['value_currency']).toBeDefined();
    expect(manualErrors({ ...draft, unit: 'months', quantity: '1,5' })['value_quantity']).toBeDefined();
    expect(manualErrors({ ...draft, unit: 'date', date: '' })['value_date']).toBe('Informe a data.');
    expect(manualErrors({ ...draft, pageNumber: '0' })['page_number']).toBe('Página inválida.');
  });

  it('com texto lido a página é obrigatória; sem texto, a transcrição dispensa a página', () => {
    expect(manualErrors({ ...draft, pageNumber: '' })['page_number']).toBe('Informe a página em que o trecho está.');
    const transcription = { ...draft, textReady: false, pageNumber: '' };
    expect(manualErrors(transcription)).toEqual({});
    expect(manualBody(transcription).page_number).toBeNull();
  });

  it('lê os códigos crus por campo de um 422', () => {
    const error = new HttpErrorResponse({
      status: 422,
      error: { errors: [{ field: 'excerpt', code: 'excerpt_not_found' }, { field: 'excerpt', code: 'outro' }, { code: 'sem_campo' }] },
    });
    expect(fieldCodes(error)).toEqual({ excerpt: 'excerpt_not_found' });
    expect(fieldCodes(null)).toEqual({});
  });
});

describe('estados', () => {
  it('sabe quando a leitura está em andamento e quando dá para reprocessar', () => {
    expect(isReading(version({ text_status: 'pending' }))).toBe(true);
    expect(isReading(version({ text_status: 'processing' }))).toBe(true);
    expect(isReading(version({ text_status: 'ready' }))).toBe(false);
    expect(isReading(null)).toBe(false);
    expect(canReprocess(version({ text_status: 'failed' }))).toBe(true);
    expect(canReprocess(version({ text_status: 'ready' }))).toBe(true);
    expect(canReprocess(version({ text_status: 'pending' }))).toBe(false);
    expect(canReprocess(version({ text_status: 'purged', content_purged_at: '2026-01-01T00:00:00Z' }))).toBe(false);
    expect(canReprocess(null)).toBe(false);
  });

  it('explica o estado da leitura com o motivo do servidor', () => {
    expect(textStatusDetail(version({ text_status: 'failed', text_failure: 'OCR indisponível nesta instalação.' }))).toBe(
      'OCR indisponível nesta instalação.',
    );
    expect(textStatusDetail(version({ text_status: 'ready', ocr_applied: true }))).toContain('OCR');
    expect(textStatusDetail(version({ text_status: 'ready' }))).toContain('camada de texto');
    expect(textStatusDetail(version({ text_status: 'unsupported' }))).toContain('original está guardado');
    expect(textStatusDetail(version({ text_status: 'novo_estado' }))).toBe('novo_estado');
  });

  it('descreve a retenção sem inventar prazo', () => {
    const retention = { basis: 'fiscal', until: null, expired: false, active_link: false, legal_basis: 'CTN-173', explanation: '' };
    expect(retentionView({ retention, purged_at: null })).toEqual({ label: 'Prazo de guarda ainda não calculável', accent: 'neutral' });
    expect(retentionView({ retention: { ...retention, until: '2031-12-31' }, purged_at: null }).label).toBe(
      'Guarda obrigatória até 31/12/2031',
    );
    expect(retentionView({ retention: { ...retention, until: '2020-12-31', expired: true }, purged_at: null }).label).toBe(
      'Prazo vencido em 31/12/2020',
    );
    expect(
      retentionView({ retention: { ...retention, until: '2020-12-31', expired: true, active_link: true }, purged_at: null }).label,
    ).toContain('vínculo ativo');
    expect(retentionView({ retention, purged_at: '2026-01-01T00:00:00Z' }).label).toBe('Conteúdo expurgado');
  });

  it('resume as extrações com o que aguarda validação primeiro', () => {
    expect(extractionSummary({ extraction_counts: { suggested: 0, confirmed: 0, rejected: 3 } })).toBe('');
    expect(extractionSummary({ extraction_counts: { suggested: 4, confirmed: 2, rejected: 0 } })).toBe('4 a validar · 2 confirmada(s)');
  });
});

describe('edição de metadados', () => {
  const doc = {
    title: 'Contrato Alfa', doc_type: 'contract', notes: null, issued_at: '2026-03-01', reference_date: null,
  } as LibraryDocument;

  it('envia só o que mudou; campo esvaziado vai como null', () => {
    const before = metadataDraftOf(doc);
    expect(before).toEqual({ title: 'Contrato Alfa', docType: 'contract', notes: '', issuedAt: '2026-03-01', referenceDate: '' });
    expect(metadataPatch(before, before)).toEqual({});
    expect(metadataPatch(before, { ...before, title: ' Contrato Alfa assinado ', issuedAt: '', referenceDate: '2026-03-01' })).toEqual({
      title: 'Contrato Alfa assinado', issued_at: null, reference_date: '2026-03-01',
    });
    expect(metadataPatch({ ...before, notes: 'x' }, { ...before, notes: '  ' })).toEqual({ notes: null });
    expect(metadataPatch(before, { ...before, docType: 'amendment' })).toEqual({ doc_type: 'amendment' });
  });
});
