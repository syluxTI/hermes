import { describe, expect, it } from 'vitest';

import { countActiveFilters, filterParams, filterQueryPatch, nextIndex, readFilters } from './navigation';

const defaults = { q: '', status: '', direction: 'all', sort: '-occurred_at' };

describe('núcleo de routeFilters', () => {
  it('lê os query params e assume o padrão para chave ausente', () => {
    const query: Record<string, string> = { q: 'pix', status: 'staged', alheio: 'x' };
    const value = readFilters(defaults, (key) => query[key] ?? null);
    expect(value).toEqual({ q: 'pix', status: 'staged', direction: 'all', sort: '-occurred_at' });
  });

  it('manda à API só valores não vazios, incluindo padrões não vazios', () => {
    expect(filterParams({ ...defaults, q: '  pix ' })).toEqual({
      q: 'pix',
      direction: 'all',
      sort: '-occurred_at',
    });
    expect(filterParams({ q: '', status: '   ' })).toEqual({});
  });

  it('conta apenas o que difere do padrão e respeita as chaves ignoradas', () => {
    expect(countActiveFilters(defaults, defaults)).toBe(0);
    const value = { ...defaults, q: 'pix', direction: 'inflow', sort: 'amount' };
    expect(countActiveFilters(value, defaults)).toBe(3);
    expect(countActiveFilters(value, defaults, ['sort'])).toBe(2);
  });

  it('remove da URL a chave vazia ou igual ao padrão', () => {
    const value = { ...defaults, q: 'pix', status: ' ', direction: 'all' };
    expect(filterQueryPatch(value, defaults)).toEqual({
      q: 'pix',
      status: null,
      direction: null,
      sort: null,
    });
  });

  it('limpar filtros apaga todas as chaves conhecidas', () => {
    expect(Object.values(filterQueryPatch(defaults, defaults)).every((v) => v === null)).toBe(true);
  });
});

describe('nextIndex', () => {
  it('circula com as setas do eixo', () => {
    expect(nextIndex('ArrowRight', 0, 3, 'horizontal')).toBe(1);
    expect(nextIndex('ArrowRight', 2, 3, 'horizontal')).toBe(0);
    expect(nextIndex('ArrowLeft', 0, 3, 'horizontal')).toBe(2);
    expect(nextIndex('ArrowDown', 1, 3, 'vertical')).toBe(2);
    expect(nextIndex('ArrowUp', 0, 3, 'vertical')).toBe(2);
  });

  it('vai aos extremos com Home e End', () => {
    expect(nextIndex('Home', 2, 3, 'vertical')).toBe(0);
    expect(nextIndex('End', 0, 3, 'horizontal')).toBe(2);
  });

  it('sem item focado, entra pelo início ou pelo fim', () => {
    expect(nextIndex('ArrowDown', -1, 3, 'vertical')).toBe(0);
    expect(nextIndex('ArrowUp', -1, 3, 'vertical')).toBe(2);
  });

  it('ignora tecla de outro eixo, tecla comum e lista vazia', () => {
    expect(nextIndex('ArrowDown', 0, 3, 'horizontal')).toBeNull();
    expect(nextIndex('a', 0, 3, 'vertical')).toBeNull();
    expect(nextIndex('ArrowDown', 0, 0, 'vertical')).toBeNull();
  });
});
