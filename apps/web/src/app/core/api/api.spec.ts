import { HttpErrorResponse, HttpHeaders, provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { Subject, of, throwError } from 'rxjs';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { Collection } from './api.models';
import { ApiService, UploadEvent, buildParams, filenameFromDisposition, newIdempotencyKey } from './api.service';
import { cursorList } from './cursor-list';
import { fieldMessage, problemOf } from './problem';

describe('buildParams', () => {
  it('descarta nulo, indefinido e vazio; serializa array por vírgula', () => {
    const params = buildParams({
      q: 'pix',
      empty: '',
      none: null,
      missing: undefined,
      status: ['settled', 'pending'],
      vazio: [],
      limit: 50,
      zero: 0,
      flag: false,
    });
    expect(params.keys().sort()).toEqual(['flag', 'limit', 'q', 'status', 'zero']);
    expect(params.get('status')).toBe('settled,pending');
    expect(params.get('limit')).toBe('50');
    expect(params.get('zero')).toBe('0');
    expect(params.get('flag')).toBe('false');
  });

  it('aceita ausência de query', () => {
    expect(buildParams().keys()).toEqual([]);
  });
});

describe('filenameFromDisposition', () => {
  it('lê filename simples, entre aspas e estendido', () => {
    expect(filenameFromDisposition('attachment; filename="transacoes.csv"')).toBe('transacoes.csv');
    expect(filenameFromDisposition('attachment; filename=relatorio.pdf')).toBe('relatorio.pdf');
    expect(
      filenameFromDisposition(`attachment; filename="transacoes.csv"; filename*=UTF-8''transa%C3%A7%C3%B5es.csv`),
    ).toBe('transações.csv');
  });

  it('devolve nulo quando o servidor não nomeia', () => {
    expect(filenameFromDisposition(null)).toBeNull();
    expect(filenameFromDisposition('inline')).toBeNull();
  });
});

describe('newIdempotencyKey', () => {
  it('gera UUID distinto a cada chamada', () => {
    const a = newIdempotencyKey();
    const b = newIdempotencyKey();
    expect(a).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/);
    expect(a).not.toBe(b);
  });
});

describe('problemOf', () => {
  it('prefere o detail do backend e traduz os erros de campo', () => {
    const problem = problemOf(
      new HttpErrorResponse({
        status: 422,
        error: {
          type: 'about:blank',
          title: 'Dados inválidos',
          status: 422,
          detail: 'A data final é anterior à inicial.',
          request_id: 'req-1',
          errors: [
            { field: 'date_to', code: 'before_date_from' },
            { field: 'amount', code: 'invalid_amount' },
            { field: 'amount', code: 'required' },
            { field: 'x', code: 'codigo_novo' },
          ],
        },
      }),
    );
    expect(problem.status).toBe(422);
    expect(problem.detail).toBe('A data final é anterior à inicial.');
    expect(problem.requestId).toBe('req-1');
    expect(problem.fields['date_to']).toBe(fieldMessage('before_date_from'));
    expect(problem.fields['amount']).toBe('Valor monetário inválido.');
    expect(problem.fields['x']).toBe('Valor recusado (codigo_novo).');
    expect(problem.codes).toEqual(['before_date_from', 'invalid_amount', 'required', 'codigo_novo']);
  });

  it('usa mensagens padrão em português quando não há corpo', () => {
    const detailOf = (status: number): string => problemOf(new HttpErrorResponse({ status })).detail;
    expect(problemOf(new HttpErrorResponse({ status: 0 })).title).toBe('Sem conexão');
    expect(detailOf(401)).toContain('sessão');
    expect(detailOf(403)).toContain('permissão');
    expect(detailOf(404)).toContain('escopo');
    expect(detailOf(409)).toContain('estado atual');
    expect(detailOf(422)).toContain('campos');
    expect(detailOf(429)).toContain('Limite');
    expect(detailOf(500)).toContain('servidor');
    expect(detailOf(503)).toContain('servidor');
  });

  it('lê o request id do cabeçalho e tolera corpo não JSON', () => {
    const problem = problemOf(
      new HttpErrorResponse({
        status: 502,
        error: '<html>Bad Gateway</html>',
        headers: new HttpHeaders({ 'X-Request-Id': 'req-9' }),
      }),
    );
    expect(problem.requestId).toBe('req-9');
    expect(problem.fields).toEqual({});
  });

  it('não quebra com erro que não é HTTP', () => {
    expect(problemOf(new Error('x')).status).toBe(0);
    expect(problemOf(null).detail).toContain('inesperado');
  });
});

interface Row {
  id: string;
}

function page(ids: string[], next?: string): Collection<Row, { total: number }> {
  return {
    data: ids.map((id) => ({ id })),
    page: { has_more: next !== undefined, next_cursor: next },
    meta: { total: 99 },
  };
}

describe('cursorList', () => {
  it('carrega, pagina e nunca duplica itens', () => {
    const calls: (string | null)[] = [];
    const list = cursorList<Row, { q: string }, { total: number }>((_params, cursor) => {
      calls.push(cursor);
      return of(cursor === null ? page(['a', 'b'], 'c1') : page(['b', 'c']));
    });

    expect(list.loaded()).toBe(false);
    list.reload({ q: 'x' });
    expect(list.items().map((r) => r.id)).toEqual(['a', 'b']);
    expect(list.hasMore()).toBe(true);
    expect(list.meta()).toEqual({ total: 99 });
    expect(list.loaded()).toBe(true);

    list.loadMore();
    expect(list.items().map((r) => r.id)).toEqual(['a', 'b', 'c']);
    expect(list.hasMore()).toBe(false);

    list.loadMore();
    expect(calls).toEqual([null, 'c1']);
  });

  it('cancela a requisição anterior ao recarregar', () => {
    const first = new Subject<Collection<Row>>();
    const second = new Subject<Collection<Row>>();
    const queue = [first, second];
    const seen: string[] = [];
    const list = cursorList<Row, { q: string }>((params) => {
      seen.push(params.q);
      return queue.shift()!;
    });

    list.reload({ q: 'um' });
    expect(list.loading()).toBe(true);
    list.reload({ q: 'dois' });
    expect(first.observed).toBe(false);

    first.next(page(['velho']));
    expect(list.items()).toEqual([]);

    second.next(page(['novo']));
    expect(list.items().map((r) => r.id)).toEqual(['novo']);
    expect(list.loading()).toBe(false);
    expect(seen).toEqual(['um', 'dois']);
  });

  it('expõe erro de primeira página e de página seguinte separadamente', () => {
    let step = 0;
    const list = cursorList<Row, object>(() => {
      step++;
      if (step === 1) {
        return throwError(() => new HttpErrorResponse({ status: 500 }));
      }
      if (step === 2) {
        return of(page(['a'], 'c1'));
      }
      return throwError(() => new HttpErrorResponse({ status: 0 }));
    });

    list.reload({});
    expect(list.error()?.status).toBe(500);
    expect(list.isEmpty()).toBe(false);

    list.reload();
    expect(list.error()).toBeNull();
    expect(list.items()).toHaveLength(1);

    list.loadMore();
    expect(list.moreError()?.title).toBe('Sem conexão');
    expect(list.items()).toHaveLength(1);
    expect(list.loadingMore()).toBe(false);
  });

  it('distingue vazio de não carregado e permite ajustar itens', () => {
    const list = cursorList<Row, object>(() => of(page([])));
    expect(list.isEmpty()).toBe(false);
    list.reload({});
    expect(list.isEmpty()).toBe(true);

    const filled = cursorList<Row & { n?: number }, object>(() => of(page(['a', 'b'])));
    filled.reload({});
    filled.replace({ id: 'a', n: 2 });
    expect(filled.items()[0]).toEqual({ id: 'a', n: 2 });
    filled.remove('b');
    expect(filled.items().map((r) => r.id)).toEqual(['a']);
  });
});

describe('ApiService', () => {
  let api: ApiService;
  let http: HttpTestingController;

  beforeEach(() => {
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    api = TestBed.inject(ApiService);
    http = TestBed.inject(HttpTestingController);
  });

  afterEach(() => http.verify());

  it('monta a URL relativa à base e a query', () => {
    api.get('/transactions', { status: ['a', 'b'], q: '', limit: 50 }).subscribe();
    const request = http.expectOne((r) => r.url === '/api/v1/transactions');
    expect(request.request.params.toString()).toBe('status=a,b&limit=50');
    request.flush({ data: [] });
  });

  it('envia Idempotency-Key gerada ou informada', () => {
    api.post('/ingestions/1/commit', { confirm_ocr: true }, { idempotencyKey: true }).subscribe();
    const generated = http.expectOne('/api/v1/ingestions/1/commit');
    expect(generated.request.headers.get('Idempotency-Key')).toMatch(/^[0-9a-f-]{36}$/);
    generated.flush({});

    api.post('/ingestions/1/commit', {}, { idempotencyKey: 'chave-fixa' }).subscribe();
    const fixed = http.expectOne('/api/v1/ingestions/1/commit');
    expect(fixed.request.headers.get('Idempotency-Key')).toBe('chave-fixa');
    fixed.flush({});
  });

  it('relata progresso de upload e o corpo final', () => {
    const events: UploadEvent<{ ok: boolean }>[] = [];
    api.upload<{ ok: boolean }>('/ingestions', new FormData()).subscribe((event) => events.push(event));
    const request = http.expectOne('/api/v1/ingestions');
    expect(request.request.reportProgress).toBe(true);
    request.event({ type: 1, loaded: 50, total: 200 });
    request.flush({ ok: true });
    expect(events).toEqual([
      { kind: 'progress', loaded: 50, total: 200, percent: 25 },
      { kind: 'done', body: { ok: true } },
    ]);
  });

  it('baixa arquivo lendo o nome do Content-Disposition', () => {
    let name: string | null = '';
    api.download('/transactions/export', { format: 'csv' }).subscribe((file) => (name = file.filename));
    const request = http.expectOne((r) => r.url === '/api/v1/transactions/export');
    expect(request.request.responseType).toBe('blob');
    request.flush(new Blob(['a;b']), {
      headers: { 'Content-Disposition': 'attachment; filename="transacoes-2026-12.csv"' },
    });
    expect(name).toBe('transacoes-2026-12.csv');
  });

  it('reconverte erro em Blob para que o detail do backend seja lido', async () => {
    const failure = new Promise<unknown>((resolve) => {
      api.download('/reports/1/download').subscribe({ error: resolve });
    });
    const request = http.expectOne('/api/v1/reports/1/download');
    request.flush(new Blob([JSON.stringify({ title: 'Conflito', status: 409, detail: 'Relatório ainda em geração.' })]), {
      status: 409,
      statusText: 'Conflict',
    });
    expect(problemOf(await failure).detail).toBe('Relatório ainda em geração.');
  });
});
