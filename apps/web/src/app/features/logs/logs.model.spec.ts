import { describe, expect, it } from 'vitest';

import {
  LOG_FILTER_DEFAULTS,
  actionLabel,
  actionOptions,
  actorLabel,
  entityLabel,
  isKnownAction,
  logQuery,
  trailLink,
} from './logs.model';

describe('rótulos da trilha', () => {
  it('traduz ações conhecidas e devolve o código das demais', () => {
    expect(actionLabel('settings.updated')).toBe('Configuração alterada');
    expect(actionLabel('tasks.retried')).toBe('Tarefa reprocessada');
    expect(actionLabel('auth.login_failed')).toBe('Tentativa de login recusada');
    expect(actionLabel('ingestion.algo_novo')).toBe('ingestion.algo_novo');
    expect(isKnownAction('ingestion.algo_novo')).toBe(false);
  });

  it('traduz o tipo de entidade com fallback', () => {
    expect(entityLabel('instance_setting')).toBe('Configuração');
    expect(entityLabel('transaction')).toBe('Transação');
    expect(entityLabel('raw_record')).toBe('raw_record');
  });

  it('mostra o nome do usuário, ou o tipo do ator quando não é usuário', () => {
    expect(actorLabel({ actor_name: 'Ana Lima', actor_type: 'user' })).toBe('Ana Lima');
    expect(actorLabel({ actor_name: null, actor_type: 'system' })).toBe('Sistema');
    expect(actorLabel({ actor_name: null, actor_type: 'worker' })).toBe('Worker');
    expect(actorLabel({ actor_name: null, actor_type: 'integration' })).toBe('Integração');
    expect(actorLabel({ actor_name: null, actor_type: 'ai' })).toBe('IA');
    expect(actorLabel({ actor_name: null, actor_type: 'user' })).toBe('Usuário');
    expect(actorLabel({ actor_name: 'Ana Lima', actor_type: 'system' })).toBe('Sistema (Ana Lima)');
    expect(actorLabel({ actor_name: null, actor_type: 'robo' })).toBe('robo');
  });

  it('oferece a área inteira (prefixo) e cada ação', () => {
    const options = actionOptions();
    const values = options.map((o) => o.value);
    expect(values).toContain('auth.');
    expect(values).toContain('auth.login');
    expect(values).toContain('settings.updated');
    expect(new Set(values).size).toBe(values.length);
    expect(values.indexOf('auth.')).toBeLessThan(values.indexOf('auth.login'));
  });
});

describe('filtros ↔ query string', () => {
  it('sem filtro não manda nada', () => {
    expect(logQuery(LOG_FILTER_DEFAULTS)).toEqual({});
  });

  it('aceita o deep-link de trilha de um registro', () => {
    const link = trailLink('transaction', '3f0e7a52-9c1d-4b7e-8a11-0d5f6c2b9e10');
    expect(logQuery({ ...LOG_FILTER_DEFAULTS, ...link })).toEqual({
      entity_type: 'transaction',
      entity_id: '3f0e7a52-9c1d-4b7e-8a11-0d5f6c2b9e10',
    });
  });

  it('entity_id não precisa ser UUID (chave de configuração)', () => {
    expect(
      logQuery({ ...LOG_FILTER_DEFAULTS, entity_type: 'instance_setting', entity_id: 'reports.expiration_days' }),
    ).toEqual({ entity_type: 'instance_setting', entity_id: 'reports.expiration_days' });
  });

  it('manda todos os filtros com os nomes da API e ignora o registro aberto', () => {
    expect(
      logQuery({
        entity_type: 'client',
        entity_id: ' abc ',
        actor_user_id: '3f0e7a52-9c1d-4b7e-8a11-0d5f6c2b9e10',
        action: 'clients.',
        client_id: '3f0e7a52-9c1d-4b7e-8a11-0d5f6c2b9e11',
        date_from: '2026-12-01',
        date_to: '2026-12-22',
        open: '3f0e7a52-9c1d-4b7e-8a11-0d5f6c2b9e12',
      }),
    ).toEqual({
      entity_type: 'client',
      entity_id: 'abc',
      actor_user_id: '3f0e7a52-9c1d-4b7e-8a11-0d5f6c2b9e10',
      action: 'clients.',
      client_id: '3f0e7a52-9c1d-4b7e-8a11-0d5f6c2b9e11',
      date_from: '2026-12-01',
      date_to: '2026-12-22',
    });
  });

  it('descarta UUID malformado, data inválida e período invertido', () => {
    expect(
      logQuery({ ...LOG_FILTER_DEFAULTS, actor_user_id: 'ana', client_id: '123', date_from: '2026-13-01', date_to: 'x' }),
    ).toEqual({});
    expect(logQuery({ ...LOG_FILTER_DEFAULTS, date_from: '2026-12-22', date_to: '2026-12-01' })).toEqual({});
  });
});
