import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  Poller,
  TASK_FILTER_DEFAULTS,
  Task,
  allowedActions,
  attemptsLabel,
  attemptsLeft,
  conflictMessage,
  formatDuration,
  hasActiveTasks,
  parseStatuses,
  planRefresh,
  queueLabel,
  sameQuery,
  scheduleInfo,
  stateExplanation,
  statusLabel,
  statusState,
  summarizeError,
  taskDuration,
  taskQuery,
  taskTypeLabel,
  toggleStatus,
} from './tasks.model';

const NOW = Date.parse('2026-12-22T15:00:00Z');

function task(patch: Partial<Task> = {}): Task {
  return {
    id: '00000000-0000-4000-8000-000000000001',
    client_id: null,
    client_name: null,
    queue: 'ingestion',
    task_type: 'ingestion.parse',
    status: 'queued',
    attempts: 0,
    max_attempts: 5,
    last_error: null,
    scheduled_for: '2026-12-22T14:00:00Z',
    started_at: null,
    finished_at: null,
    assigned_to: null,
    due_date: null,
    priority: 100,
    created_at: '2026-12-22T14:00:00Z',
    updated_at: '2026-12-22T14:00:00Z',
    ...patch,
  };
}

describe('rótulos de tarefa', () => {
  it('traduz os tipos conhecidos e devolve o código para os demais', () => {
    expect(taskTypeLabel('ingestion.parse')).toBe('Leitura de arquivo importado');
    expect(taskTypeLabel('ingestion.validate')).toBe('Validação de importação');
    expect(taskTypeLabel('reports.generate')).toBe('Geração de relatório');
    expect(taskTypeLabel('reconciliation.match')).toBe('reconciliation.match');
  });

  it('traduz fila e situação com fallback para o código', () => {
    expect(queueLabel('ingestion')).toBe('Importação');
    expect(queueLabel('outra')).toBe('outra');
    expect(statusLabel('dead_letter')).toBe('Fila morta');
    expect(statusLabel('paused')).toBe('paused');
    expect(statusState('dead_letter')).toBe('hot');
    expect(statusState('succeeded')).toBe('ok');
    expect(statusState('paused')).toBe('neutral');
  });

  it('mostra tentativas como n/máx e calcula as restantes sem ficar negativo', () => {
    expect(attemptsLabel(task({ attempts: 2, max_attempts: 5 }))).toBe('2/5');
    expect(attemptsLeft(task({ attempts: 2, max_attempts: 5 }))).toBe(3);
    expect(attemptsLeft(task({ attempts: 7, max_attempts: 5 }))).toBe(0);
  });
});

describe('scheduleInfo: o que scheduled_for significa em cada estado', () => {
  it('em running nunca exibe scheduled_for (é o vencimento da trava do worker)', () => {
    const info = scheduleInfo(
      task({ status: 'running', scheduled_for: '2026-12-22T15:05:00Z', started_at: '2026-12-22T14:58:00Z', attempts: 1 }),
      NOW,
    );
    expect(info.kind).toBe('running');
    expect(info.text).toBe('Em execução desde 22/12/2026 11:58');
    expect(info.text).not.toContain('12:05');
  });

  it('em running sem started_at informa só o estado', () => {
    expect(scheduleInfo(task({ status: 'running', started_at: null }), NOW).text).toBe('Em execução');
  });

  it('em queued com data futura e tentativa anterior é a próxima tentativa', () => {
    const info = scheduleInfo(task({ status: 'queued', attempts: 2, scheduled_for: '2026-12-22T15:10:00Z' }), NOW);
    expect(info).toEqual({ kind: 'retry', text: 'Nova tentativa em 22/12/2026 12:10' });
  });

  it('em queued com data futura e nenhuma tentativa é um agendamento', () => {
    const info = scheduleInfo(task({ status: 'queued', attempts: 0, scheduled_for: '2026-12-23T03:00:00Z' }), NOW);
    expect(info).toEqual({ kind: 'scheduled', text: 'Agendada para 23/12/2026 00:00' });
  });

  it('em queued com data passada está aguardando worker', () => {
    expect(scheduleInfo(task({ status: 'queued' }), NOW).kind).toBe('waiting');
  });

  it('em estados finais não diz nada', () => {
    for (const status of ['succeeded', 'failed', 'dead_letter']) {
      expect(scheduleInfo(task({ status, scheduled_for: '2027-01-01T00:00:00Z' }), NOW)).toEqual({ kind: 'none', text: null });
    }
  });
});

describe('explicação do estado', () => {
  it('explica a fila morta com as tentativas consumidas', () => {
    const text = stateExplanation(task({ status: 'dead_letter', attempts: 5, max_attempts: 5 }));
    expect(text).toContain('Fila morta');
    expect(text).toContain('5 de 5');
    expect(text).toContain('reprocessar');
  });

  it('informa quantas tentativas restam na fila', () => {
    expect(stateExplanation(task({ status: 'queued', attempts: 0, max_attempts: 5 }))).toContain('5 tentativas restantes de 5');
    expect(stateExplanation(task({ status: 'queued', attempts: 4, max_attempts: 5 }))).toContain('1 tentativa restante de 5');
    expect(stateExplanation(task({ status: 'queued', attempts: 4, max_attempts: 5 }))).toContain('falhar 4 vezes');
  });
});

describe('ações permitidas por estado e permissão', () => {
  it('reprocessar só de failed e dead_letter; cancelar só de queued', () => {
    expect(allowedActions(task({ status: 'failed' }), true)).toEqual({ retry: true, cancel: false });
    expect(allowedActions(task({ status: 'dead_letter' }), true)).toEqual({ retry: true, cancel: false });
    expect(allowedActions(task({ status: 'queued' }), true)).toEqual({ retry: false, cancel: true });
    expect(allowedActions(task({ status: 'running' }), true)).toEqual({ retry: false, cancel: false });
    expect(allowedActions(task({ status: 'succeeded' }), true)).toEqual({ retry: false, cancel: false });
  });

  it('sem tasks.manage nenhuma ação é oferecida', () => {
    for (const status of ['queued', 'running', 'succeeded', 'failed', 'dead_letter']) {
      expect(allowedActions(task({ status }), false)).toEqual({ retry: false, cancel: false });
    }
  });

  it('explica o 409 de cada ação com a situação atual', () => {
    expect(conflictMessage('cancel', 'running')).toContain('Situação atual: em execução.');
    expect(conflictMessage('retry', 'queued')).toContain('Não foi possível reprocessar');
    expect(conflictMessage('retry', null)).not.toContain('Situação atual');
  });
});

describe('duração e erro', () => {
  it('formata durações', () => {
    expect(formatDuration(0.4)).toBe('< 1 s');
    expect(formatDuration(42)).toBe('42 s');
    expect(formatDuration(185)).toBe('3 min 05 s');
    expect(formatDuration(7800)).toBe('2 h 10 min');
    expect(formatDuration(3 * 86400 + 4 * 3600)).toBe('3 d 4 h');
    expect(formatDuration(null)).toBe('—');
    expect(formatDuration(-1)).toBe('—');
  });

  it('calcula a duração concluída, a parcial em execução e nenhuma quando não começou', () => {
    expect(taskDuration(task({ status: 'succeeded', started_at: '2026-12-22T14:00:00Z', finished_at: '2026-12-22T14:00:42Z' }), NOW)).toBe('42 s');
    expect(taskDuration(task({ status: 'running', started_at: '2026-12-22T14:58:00Z' }), NOW)).toBe('2 min 00 s…');
    expect(taskDuration(task({ status: 'queued' }), NOW)).toBe('—');
    expect(taskDuration(task({ status: 'failed', started_at: null, finished_at: '2026-12-22T14:10:00Z' }), NOW)).toBe('—');
  });

  it('resume o erro em uma linha', () => {
    expect(summarizeError(null)).toBe('');
    expect(summarizeError('falha\n  na linha 3')).toBe('falha na linha 3');
    expect(summarizeError('x'.repeat(200), 20)).toHaveLength(20);
    expect(summarizeError('x'.repeat(200), 20).endsWith('…')).toBe(true);
  });
});

describe('filtros ↔ query string', () => {
  it('sem filtro não manda parâmetro', () => {
    expect(taskQuery(TASK_FILTER_DEFAULTS)).toEqual({});
  });

  it('manda os filtros com os nomes da API e ignora a tarefa aberta', () => {
    expect(
      taskQuery({
        queue: ' ingestion ',
        status: 'failed,dead_letter',
        task_type: 'ingestion.parse',
        client_id: '3f0e7a52-9c1d-4b7e-8a11-0d5f6c2b9e10',
        assigned_to_me: 'true',
        date_from: '2026-12-01',
        date_to: '2026-12-22',
        open: '3f0e7a52-9c1d-4b7e-8a11-0d5f6c2b9e11',
      }),
    ).toEqual({
      queue: 'ingestion',
      status: 'failed,dead_letter',
      task_type: 'ingestion.parse',
      client_id: '3f0e7a52-9c1d-4b7e-8a11-0d5f6c2b9e10',
      assigned_to_me: 'true',
      date_from: '2026-12-01',
      date_to: '2026-12-22',
    });
  });

  it('descarta o que a API recusaria com 422', () => {
    expect(
      taskQuery({
        ...TASK_FILTER_DEFAULTS,
        status: 'paused,queued,queued',
        client_id: 'abc',
        assigned_to_me: 'sim',
        date_from: '2026-02-30',
        date_to: '22/12/2026',
      }),
    ).toEqual({ status: 'queued' });
  });

  it('período invertido não é enviado', () => {
    expect(taskQuery({ ...TASK_FILTER_DEFAULTS, date_from: '2026-12-22', date_to: '2026-12-01' })).toEqual({});
  });

  it('liga e desliga situações mantendo a ordem do ciclo de vida', () => {
    expect(parseStatuses('dead_letter, queued,x')).toEqual(['queued', 'dead_letter']);
    expect(toggleStatus('', 'failed')).toBe('failed');
    expect(toggleStatus('failed', 'queued')).toBe('queued,failed');
    expect(toggleStatus('queued,failed', 'queued')).toBe('failed');
    expect(toggleStatus('failed', 'failed')).toBe('');
  });

  it('compara consultas por valor', () => {
    expect(sameQuery({ a: '1' }, { a: '1' })).toBe(true);
    expect(sameQuery({ a: '1' }, { a: '2' })).toBe(false);
    expect(sameQuery({ a: '1' }, { a: '1', b: '2' })).toBe(false);
  });
});

describe('atualização automática', () => {
  it('só há o que sondar com tarefa na fila ou em execução', () => {
    expect(hasActiveTasks([])).toBe(false);
    expect(hasActiveTasks([task({ status: 'succeeded' }), task({ status: 'dead_letter' }), task({ status: 'failed' })])).toBe(false);
    expect(hasActiveTasks([task({ status: 'succeeded' }), task({ status: 'running' })])).toBe(true);
    expect(hasActiveTasks([task({ status: 'queued' })])).toBe(true);
  });

  it('concilia a releitura: substitui, remove o que saiu do filtro e detecta tarefa nova', () => {
    const a = task({ id: 'a', created_at: '2026-12-22T14:03:00Z' });
    const b = task({ id: 'b', created_at: '2026-12-22T14:02:00Z' });
    const c = task({ id: 'c', created_at: '2026-12-22T14:01:00Z' });
    const aDone = { ...a, status: 'succeeded' };
    const fresh = task({ id: 'n', created_at: '2026-12-22T14:04:00Z' });

    // Resposta completa (menos itens que o limite): o que não veio deixou de corresponder ao filtro.
    const complete = planRefresh([a, b, c], [fresh, aDone, c], 50);
    expect(complete.replace.map((t) => t.id)).toEqual(['a', 'c']);
    expect(complete.replace[0].status).toBe('succeeded');
    expect(complete.remove).toEqual(['b']);
    expect(complete.prepend.map((t) => t.id)).toEqual(['n']);

    // Resposta cheia: só cobre até o seu último item; o que é mais antigo fica como está.
    const partial = planRefresh([a, b, c], [aDone, b], 2);
    expect(partial.remove).toEqual([]);
    const partialGap = planRefresh([a, b, c], [aDone, c], 2);
    expect(partialGap.remove).toEqual(['b']);
  });

  describe('Poller', () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    it('sonda enquanto ativo e para quando não há mais tarefa pendente', () => {
      const tick = vi.fn();
      const poller = new Poller({ intervalMs: 10_000, isVisible: () => true, tick });

      poller.sync(false);
      vi.advanceTimersByTime(30_000);
      expect(tick).not.toHaveBeenCalled();
      expect(poller.running).toBe(false);

      poller.sync(true);
      poller.sync(true); // não arma um segundo temporizador
      vi.advanceTimersByTime(25_000);
      expect(tick).toHaveBeenCalledTimes(2);
      expect(poller.running).toBe(true);

      poller.sync(false);
      vi.advanceTimersByTime(60_000);
      expect(tick).toHaveBeenCalledTimes(2);
      expect(poller.running).toBe(false);
    });

    it('não dispara requisição com a aba oculta', () => {
      const tick = vi.fn();
      let visible = false;
      const poller = new Poller({ intervalMs: 10_000, isVisible: () => visible, tick });
      poller.sync(true);
      vi.advanceTimersByTime(30_000);
      expect(tick).not.toHaveBeenCalled();
      visible = true;
      vi.advanceTimersByTime(10_000);
      expect(tick).toHaveBeenCalledTimes(1);
      poller.stop();
      vi.advanceTimersByTime(30_000);
      expect(tick).toHaveBeenCalledTimes(1);
    });
  });
});
