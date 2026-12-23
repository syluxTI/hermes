import { HttpEventType, provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { UploadEvent } from '../../core/api';
import { ImportsApi, buildUploadForm, issuesOf } from './imports.api';
import { CommitAttempts } from './imports.logic';
import { IngestionResult, Mapping } from './imports.models';

const BASE = '/api/v1';

describe('ImportsApi · contrato HTTP da ingestão', () => {
  let api: ImportsApi;
  let http: HttpTestingController;

  beforeEach(() => {
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    api = TestBed.inject(ImportsApi);
    http = TestBed.inject(HttpTestingController);
  });

  afterEach(() => http.verify());

  it('GET /ingestions com filtros, limite e cursor; vazios não vão na query', () => {
    api.list({ client_id: 'cli', company_id: '', status: 'staged', target: 'transactions', q: 'extrato' }, 'abc').subscribe();
    const req = http.expectOne((r) => r.url === `${BASE}/ingestions`);
    expect(req.request.method).toBe('GET');
    expect(req.request.params.keys().sort()).toEqual(['client_id', 'cursor', 'limit', 'q', 'status', 'target']);
    expect(req.request.params.get('client_id')).toBe('cli');
    expect(req.request.params.get('status')).toBe('staged');
    expect(req.request.params.get('target')).toBe('transactions');
    expect(req.request.params.get('q')).toBe('extrato');
    expect(req.request.params.get('cursor')).toBe('abc');
    expect(req.request.params.get('limit')).toBe('50');
    req.flush({ data: [], page: { has_more: false } });
  });

  it('GET /ingestions sem cursor na primeira página', () => {
    api.list({}, null).subscribe();
    const req = http.expectOne((r) => r.url === `${BASE}/ingestions`);
    expect(req.request.params.keys()).toEqual(['limit']);
    req.flush({ data: [] });
  });

  it('GET /ingestions/{id}', () => {
    api.get('ing-1').subscribe();
    const req = http.expectOne(`${BASE}/ingestions/ing-1`);
    expect(req.request.method).toBe('GET');
    req.flush({});
  });

  it('POST /ingestions multipart: company_id, target, financial_account_id e campo repetido "files" na ordem', () => {
    const a = new File(['a'], 'a.ofx');
    const b = new File(['bb'], 'b.ofx');
    const events: UploadEvent<IngestionResult[]>[] = [];
    api.upload({ target: 'bank_statement', companyId: 'com-1', accountId: 'acc-1', files: [a, b] }).subscribe((e) => events.push(e));

    const req = http.expectOne(`${BASE}/ingestions`);
    expect(req.request.method).toBe('POST');
    expect(req.request.reportProgress).toBe(true);
    // O navegador é quem define o Content-Type com o boundary.
    expect(req.request.headers.has('Content-Type')).toBe(false);
    const form = req.request.body as FormData;
    expect(form).toBeInstanceOf(FormData);
    expect(form.get('company_id')).toBe('com-1');
    expect(form.get('target')).toBe('bank_statement');
    expect(form.get('financial_account_id')).toBe('acc-1');
    expect((form.getAll('files') as File[]).map((f) => f.name)).toEqual(['a.ofx', 'b.ofx']);

    req.event({ type: HttpEventType.UploadProgress, loaded: 1, total: 4 });
    const results: IngestionResult[] = [
      { file_name: 'a.ofx', outcome: 'accepted', ingestion: null, duplicate_of: null, reason: null },
      { file_name: 'b.ofx', outcome: 'rejected', ingestion: null, duplicate_of: null, reason: 'Arquivo vazio.' },
    ];
    req.flush({ data: results }, { status: 201, statusText: 'Created' });

    expect(events[0]).toEqual({ kind: 'progress', loaded: 1, total: 4, percent: 25 });
    expect(events[events.length - 1]).toEqual({ kind: 'done', body: results });
  });

  it('POST /ingestions para transações não envia conta financeira', () => {
    const form = buildUploadForm({ target: 'transactions', companyId: 'com-1', accountId: '', files: [new File(['x'], 'v.csv')] });
    expect(form.has('financial_account_id')).toBe(false);
    expect(form.get('target')).toBe('transactions');
    expect(form.getAll('files')).toHaveLength(1);
  });

  it('upload com data nula devolve lista vazia, nunca nulo', () => {
    let done: IngestionResult[] | undefined;
    api.upload({ target: 'transactions', companyId: 'c', files: [new File(['x'], 'v.csv')] }).subscribe((e) => {
      if (e.kind === 'done') {
        done = e.body;
      }
    });
    http.expectOne(`${BASE}/ingestions`).flush({ data: null }, { status: 201, statusText: 'Created' });
    expect(done).toEqual([]);
  });

  it('GET /ingestions/{id}/preview', () => {
    api.preview('ing-1').subscribe();
    const req = http.expectOne(`${BASE}/ingestions/ing-1/preview`);
    expect(req.request.method).toBe('GET');
    req.flush({});
  });

  it('PUT /ingestions/{id}/mapping com o Mapping como corpo, sem embrulho', () => {
    const mapping: Mapping = {
      table: 0,
      header_row: 0,
      columns: { occurred_at: 0, amount: 2 },
      amount_mode: 'signed',
      date_format: 'dmy',
      skip_rows: [10],
    };
    api.saveMapping('ing-1', mapping).subscribe();
    const req = http.expectOne(`${BASE}/ingestions/ing-1/mapping`);
    expect(req.request.method).toBe('PUT');
    expect(req.request.body).toEqual(mapping);
    req.flush({});
  });

  it('422 do mapeamento: preserva a mensagem do backend por campo', () => {
    let failure: unknown;
    api.saveMapping('ing-1', { table: 0, header_row: 0, columns: {}, amount_mode: 'signed' }).subscribe({
      error: (e: unknown) => (failure = e),
    });
    http.expectOne(`${BASE}/ingestions/ing-1/mapping`).flush(
      {
        type: 'https://hermes/errors/validation_failed',
        title: 'Validação falhou',
        status: 422,
        detail: 'O mapeamento de colunas tem problemas',
        errors: [
          { field: 'occurred_at', code: 'required', message: 'Falta indicar a coluna de "Data do lançamento".' },
          { field: 'amount', code: 'required' },
        ],
      },
      { status: 422, statusText: 'Unprocessable Entity' },
    );
    expect(issuesOf(failure)).toEqual([
      { field: 'occurred_at', code: 'required', message: 'Falta indicar a coluna de "Data do lançamento".' },
      { field: 'amount', code: 'required', message: '' },
    ]);
    expect(issuesOf(new Error('x'))).toEqual([]);
  });

  it('POST /ingestions/{id}/validate', () => {
    api.validate('ing-1').subscribe();
    const req = http.expectOne(`${BASE}/ingestions/ing-1/validate`);
    expect(req.request.method).toBe('POST');
    expect(req.request.headers.has('Idempotency-Key')).toBe(false);
    req.flush({}, { status: 202, statusText: 'Accepted' });
  });

  it('GET /ingestions/{id}/staging com validation_status, limite e cursor', () => {
    api.staging('ing-1', { validation_status: 'invalid' }, 'cur').subscribe();
    const filtered = http.expectOne((r) => r.url === `${BASE}/ingestions/ing-1/staging`);
    expect(filtered.request.method).toBe('GET');
    expect(filtered.request.params.get('validation_status')).toBe('invalid');
    expect(filtered.request.params.get('cursor')).toBe('cur');
    expect(filtered.request.params.get('limit')).toBe('50');
    filtered.flush({ data: [], summary: { valid: 0, warning: 0, invalid: 0, duplicate: 0, pending: 0, total: 0 } });

    api.staging('ing-1', { validation_status: '' }, null).subscribe();
    const all = http.expectOne((r) => r.url === `${BASE}/ingestions/ing-1/staging`);
    expect(all.request.params.keys()).toEqual(['limit']);
    all.flush({ data: [] });
  });

  it('POST /ingestions/{id}/commit com corpo exato e Idempotency-Key', () => {
    api.commit('ing-1', { confirm_ocr: true, include_warnings: false }, 'chave-1').subscribe();
    const req = http.expectOne(`${BASE}/ingestions/ing-1/commit`);
    expect(req.request.method).toBe('POST');
    expect(req.request.body).toEqual({ confirm_ocr: true, include_warnings: false });
    expect(req.request.headers.get('Idempotency-Key')).toBe('chave-1');
    req.flush({});
  });

  it('reenvio do commit após falha de rede repete a mesma Idempotency-Key e o mesmo corpo', () => {
    let n = 0;
    const attempts = new CommitAttempts(() => `chave-${++n}`);
    const first = attempts.begin({ confirm_ocr: false, include_warnings: true });

    let status = -1;
    api.commit('ing-1', first.body, first.key).subscribe({ error: (e: { status: number }) => (status = e.status) });
    const lost = http.expectOne(`${BASE}/ingestions/ing-1/commit`);
    lost.error(new ProgressEvent('error'));
    expect(status).toBe(0);
    expect(attempts.settle(status)).toBe(true);

    const again = attempts.retry();
    expect(again).not.toBeNull();
    api.commit('ing-1', again!.body, again!.key).subscribe();
    const retried = http.expectOne(`${BASE}/ingestions/ing-1/commit`);
    expect(retried.request.headers.get('Idempotency-Key')).toBe(lost.request.headers.get('Idempotency-Key'));
    expect(retried.request.headers.get('Idempotency-Key')).toBe('chave-1');
    expect(retried.request.body).toEqual(lost.request.body);
    retried.flush({});
    attempts.settle(200);

    const next = attempts.begin({ confirm_ocr: false, include_warnings: true });
    api.commit('ing-1', next.body, next.key).subscribe();
    const fresh = http.expectOne(`${BASE}/ingestions/ing-1/commit`);
    expect(fresh.request.headers.get('Idempotency-Key')).toBe('chave-2');
    fresh.flush({});
  });

  it('POST /ingestions/{id}/reprocess', () => {
    api.reprocess('ing-1').subscribe();
    const req = http.expectOne(`${BASE}/ingestions/ing-1/reprocess`);
    expect(req.request.method).toBe('POST');
    req.flush({}, { status: 202, statusText: 'Accepted' });
  });

  it('DELETE /ingestions/{id}', () => {
    let done = false;
    api.discard('ing-1').subscribe(() => (done = true));
    const req = http.expectOne(`${BASE}/ingestions/ing-1`);
    expect(req.request.method).toBe('DELETE');
    req.flush(null, { status: 204, statusText: 'No Content' });
    expect(done).toBe(true);
  });

  it('POST /exports de staging_records com ingestion_id e, se houver, o filtro de situação da tela', () => {
    api.exportStaging('ing-1', 'csv').subscribe();
    const all = http.expectOne(`${BASE}/exports`);
    expect(all.request.method).toBe('POST');
    expect(all.request.body).toEqual({ type: 'staging_records', format: 'csv', filters: { ingestion_id: 'ing-1' } });
    all.flush({}, { status: 202, statusText: 'Accepted' });

    api.exportStaging('ing-1', 'xlsx', 'invalid').subscribe();
    const filtered = http.expectOne(`${BASE}/exports`);
    expect(filtered.request.body).toEqual({
      type: 'staging_records',
      format: 'xlsx',
      filters: { ingestion_id: 'ing-1', validation_status: 'invalid' },
    });
    filtered.flush({}, { status: 202, statusText: 'Accepted' });
  });

  it('GET /exports/{id} e GET /exports/{id}/download', () => {
    api.exportStatus('rep-1').subscribe();
    const status = http.expectOne(`${BASE}/exports/rep-1`);
    expect(status.request.method).toBe('GET');
    status.flush({});

    api.downloadExport('rep-1', 'conferencia.csv').subscribe({ error: () => undefined });
    const download = http.expectOne(`${BASE}/exports/rep-1/download`);
    expect(download.request.method).toBe('GET');
    expect(download.request.responseType).toBe('blob');
    download.flush(new Blob(['x']), { status: 500, statusText: 'erro' });
  });

  it('cadastros: empresas e contas filtradas, com limite', () => {
    api.companies({ client_id: 'cli' }).subscribe();
    const companies = http.expectOne((r) => r.url === `${BASE}/companies`);
    expect(companies.request.params.get('client_id')).toBe('cli');
    expect(companies.request.params.get('limit')).toBe('200');
    companies.flush({ data: [] });

    api.accounts({ company_id: 'com' }).subscribe();
    const accounts = http.expectOne((r) => r.url === `${BASE}/financial-accounts`);
    expect(accounts.request.params.get('company_id')).toBe('com');
    accounts.flush({ data: [] });

    api.clients().subscribe();
    http.expectOne((r) => r.url === `${BASE}/clients`).flush({ data: [] });
    api.company('com').subscribe();
    http.expectOne(`${BASE}/companies/com`).flush({});
    api.account('acc').subscribe();
    http.expectOne(`${BASE}/financial-accounts/acc`).flush({});
  });
});
