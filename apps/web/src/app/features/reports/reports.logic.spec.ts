import { Observable, Subject, firstValueFrom, of, toArray } from 'rxjs';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { ApiProblem } from '../../core/api';
import {
  Report,
  canDelete,
  canDownload,
  deleteFailure,
  downloadFailure,
  exportFieldErrors,
  isExpired,
  isPending,
  pollReport,
  reportPeriod,
  reportStatusState,
} from './reports.logic';

const report = (over: Partial<Report>): Report =>
  ({
    id: 'r-1',
    status: 'ready',
    download_available: true,
    expires_at: '2026-06-10T12:00:00Z',
    requested_by: { id: 'u-1', full_name: 'Autora' },
    period_start: null,
    period_end: null,
    ...over,
  }) as Report;

const problem = (status: number, detail: string): ApiProblem => ({ status, detail, title: '', fields: {}, codes: {}, requestId: null }) as unknown as ApiProblem;

describe('sondagem do relatório', () => {
  afterEach(() => vi.useRealTimers());

  it('consulta até sair de queued/running e emite a leitura final', async () => {
    const sequence = ['queued', 'running', 'running', 'ready', 'ready'];
    let calls = 0;
    const load = (): Observable<Report> => of(report({ status: sequence[calls++] }));
    const seen = await firstValueFrom(pollReport(load, 1).pipe(toArray()));
    expect(seen.map((r) => r.status)).toEqual(['queued', 'running', 'running', 'ready']);
    expect(calls).toBe(4);
  });

  it('para em failed e em expired', async () => {
    for (const final of ['failed', 'expired']) {
      const sequence = ['queued', final, 'ready'];
      let calls = 0;
      const seen = await firstValueFrom(pollReport(() => of(report({ status: sequence[calls++] })), 1).pipe(toArray()));
      expect(seen.map((r) => r.status)).toEqual(['queued', final]);
    }
  });

  it('respeita o intervalo e não dispara nova leitura enquanto a anterior não respondeu', () => {
    vi.useFakeTimers();
    const pending: Subject<Report>[] = [];
    const seen: string[] = [];
    let done = false;
    pollReport(() => {
      const subject = new Subject<Report>();
      pending.push(subject);
      return subject;
    }, 1000).subscribe({ next: (r) => seen.push(r.status), complete: () => (done = true) });

    vi.advanceTimersByTime(0);
    expect(pending.length).toBe(1);
    vi.advanceTimersByTime(3500);
    // Três tiques passaram, mas a primeira leitura ainda não voltou.
    expect(pending.length).toBe(1);
    pending[0].next(report({ status: 'running' }));
    pending[0].complete();
    vi.advanceTimersByTime(1000);
    expect(pending.length).toBe(2);
    pending[1].next(report({ status: 'ready' }));
    expect(seen).toEqual(['running', 'ready']);
    expect(done).toBe(true);
    vi.advanceTimersByTime(5000);
    expect(pending.length).toBe(2);
  });

  it('só queued e running são pendentes', () => {
    expect(['queued', 'running', 'ready', 'failed', 'expired', ''].map(isPending)).toEqual([true, true, false, false, false, false]);
  });
});

describe('ações do relatório', () => {
  const now = new Date('2026-06-01T00:00:00Z');

  it('download só para pronto, com arquivo e dentro da validade', () => {
    expect(canDownload(report({}), now)).toBe(true);
    expect(canDownload(report({ status: 'running' }), now)).toBe(false);
    expect(canDownload(report({ download_available: false }), now)).toBe(false);
    expect(canDownload(report({ expires_at: '2026-05-31T23:59:59Z' }), now)).toBe(false);
    expect(canDownload(report({ status: 'expired' }), now)).toBe(false);
  });

  it('expiração considera a situação e o relógio', () => {
    expect(isExpired(report({ expires_at: null }), now)).toBe(false);
    expect(isExpired(report({ status: 'expired', expires_at: null }), now)).toBe(true);
    expect(isExpired(report({ expires_at: '2026-06-01T00:00:00Z' }), now)).toBe(true);
  });

  it('excluir é do autor ou de escopo irrestrito', () => {
    const r = report({});
    expect(canDelete(r, { user_id: 'u-1', unrestricted_scope: false })).toBe(true);
    expect(canDelete(r, { user_id: 'u-2', unrestricted_scope: false })).toBe(false);
    expect(canDelete(r, { user_id: 'u-2', unrestricted_scope: true })).toBe(true);
    expect(canDelete(r, null)).toBe(false);
  });

  it('explica 410, 409 e 403', () => {
    expect(downloadFailure(problem(410, 'O relatório expirou.'))).toContain('O relatório expirou. O histórico continua');
    expect(downloadFailure(problem(409, 'x'))).toContain('ainda não está pronto');
    expect(downloadFailure(problem(403, 'x'))).toContain('reports.export');
    expect(downloadFailure(problem(500, 'Falha interna.'))).toBe('Falha interna.');
    expect(deleteFailure(problem(403, 'x'))).toContain('Somente quem solicitou');
  });

  it('estado visual por situação', () => {
    expect(['ready', 'failed', 'queued', 'running', 'expired'].map(reportStatusState)).toEqual(['ok', 'hot', 'cold', 'cold', 'neutral']);
  });

  it('período ausente é dito, não inventado', () => {
    expect(reportPeriod(report({}))).toBe('Sem recorte de período');
    expect(reportPeriod(report({ period_start: '2026-01-01', period_end: '2026-01-31' }))).toBe('01/01/2026 a 31/01/2026');
  });

  it('erros de POST /exports perdem o prefixo filters.', () => {
    expect(exportFieldErrors({ 'filters.q': 'não aceito', format: 'inválido' })).toEqual({ q: 'não aceito', format: 'inválido' });
  });
});
