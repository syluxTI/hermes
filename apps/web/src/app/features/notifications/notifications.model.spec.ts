import { describe, expect, it } from 'vitest';

import {
  NOTIFICATION_FILTER_DEFAULTS,
  dayLabel,
  groupByDay,
  linkTarget,
  notificationQuery,
  severityLabel,
  severityState,
  unreadAfterMark,
  unreadSummary,
} from './notifications.model';

describe('agrupamento por dia no fuso de São Paulo', () => {
  // 22/12/2026 12:00 em São Paulo (UTC-3).
  const now = new Date('2026-12-22T15:00:00Z');

  it('usa o dia civil de São Paulo, não o de UTC', () => {
    const groups = groupByDay(
      [
        { id: 'a', created_at: '2026-12-22T14:00:00Z' }, // 22/12 11:00
        { id: 'b', created_at: '2026-12-22T03:00:00Z' }, // 22/12 00:00
        { id: 'c', created_at: '2026-12-22T02:59:59Z' }, // 21/12 23:59:59 — em UTC já seria dia 22
        { id: 'd', created_at: '2026-12-21T03:00:00Z' }, // 21/12 00:00
        { id: 'e', created_at: '2026-12-21T01:30:00Z' }, // 20/12 22:30
      ],
      now,
    );
    expect(groups.map((g) => g.day)).toEqual(['2026-12-22', '2026-12-21', '2026-12-20']);
    expect(groups.map((g) => g.label)).toEqual(['Hoje', 'Ontem', '20/12/2026']);
    expect(groups.map((g) => g.items.map((i) => i.id))).toEqual([['a', 'b'], ['c', 'd'], ['e']]);
  });

  it('"hoje" também segue São Paulo perto da meia-noite UTC', () => {
    // 01:00 UTC do dia 23 ainda é 22/12 22:00 em São Paulo.
    const late = new Date('2026-12-23T01:00:00Z');
    const groups = groupByDay([{ created_at: '2026-12-23T00:30:00Z' }, { created_at: '2026-12-22T02:00:00Z' }], late);
    expect(groups.map((g) => g.label)).toEqual(['Hoje', 'Ontem']);
  });

  it('preserva a ordem recebida e não quebra com data inválida ou lista vazia', () => {
    expect(groupByDay([], now)).toEqual([]);
    const groups = groupByDay([{ created_at: 'x' }, { created_at: '2026-12-22T14:00:00Z' }], now);
    expect(groups.map((g) => g.label)).toEqual(['Data desconhecida', 'Hoje']);
  });

  it('rotula ontem atravessando mês e ano', () => {
    expect(dayLabel('2026-12-31', '2027-01-01')).toBe('Ontem');
    expect(dayLabel('2026-02-28', '2026-03-01')).toBe('Ontem');
    expect(dayLabel('2026-12-30', '2027-01-01')).toBe('30/12/2026');
  });
});

describe('filtros ↔ query string', () => {
  it('sem filtro não manda nada', () => {
    expect(notificationQuery(NOTIFICATION_FILTER_DEFAULTS)).toEqual({});
  });

  it('manda unread e severity com os valores que a API aceita', () => {
    expect(notificationQuery({ unread: 'true', severity: 'critical' })).toEqual({ unread: 'true', severity: 'critical' });
  });

  it('descarta valores que a API recusaria', () => {
    expect(notificationQuery({ unread: 'sim', severity: 'urgente' })).toEqual({});
    expect(notificationQuery({ unread: 'false', severity: ' warning ' })).toEqual({ severity: 'warning' });
  });
});

describe('severidade', () => {
  it('mapeia rótulo e cor de token, com fallback', () => {
    expect(severityLabel('critical')).toBe('Crítica');
    expect(severityState('critical')).toBe('hot');
    expect(severityState('warning')).toBe('warn');
    expect(severityState('info')).toBe('cold');
    expect(severityLabel('x')).toBe('x');
    expect(severityState('x')).toBe('neutral');
  });
});

describe('link da notificação', () => {
  it('caminho interno vira rota com query params e fragmento', () => {
    expect(linkTarget('/importacoes/abc?aba=staging&x=1#linha-3')).toEqual({
      kind: 'internal',
      path: '/importacoes/abc',
      queryParams: { aba: 'staging', x: '1' },
      fragment: 'linha-3',
    });
    expect(linkTarget('/tarefas')).toEqual({ kind: 'internal', path: '/tarefas', queryParams: {}, fragment: null });
  });

  it('http(s) é externo; outros esquemas e vazio não viram link', () => {
    expect(linkTarget('https://exemplo.test/x')).toEqual({ kind: 'external', href: 'https://exemplo.test/x' });
    expect(linkTarget('javascript:alert(1)')).toBeNull();
    expect(linkTarget('//evil.test/x')).toBeNull();
    expect(linkTarget('  ')).toBeNull();
    expect(linkTarget(null)).toBeNull();
  });
});

describe('contador de não lidas', () => {
  it('só diminui quando a notificação estava não lida (marcar é idempotente)', () => {
    expect(unreadAfterMark(3, true)).toBe(2);
    expect(unreadAfterMark(3, false)).toBe(3);
    expect(unreadAfterMark(0, true)).toBe(0);
    expect(unreadAfterMark(null, true)).toBeNull();
  });

  it('descreve o total sem transformar desconhecido em zero', () => {
    expect(unreadSummary(null)).toBe('Contagem de não lidas indisponível');
    expect(unreadSummary(0)).toBe('Nenhuma não lida');
    expect(unreadSummary(1)).toBe('1 não lida');
    expect(unreadSummary(12)).toBe('12 não lidas');
  });
});
