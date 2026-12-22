import { describe, expect, it } from 'vitest';

import { changedOnly, diffKindLabel, diffValues, formatDiffValue, summarizeDiff } from './log-diff';

describe('diffValues', () => {
  it('classifica campos alterados, adicionados, removidos e iguais', () => {
    const rows = diffValues(
      { name: 'Loja A', status: 'active', notes: 'x' },
      { name: 'Loja B', status: 'active', tax_regime: 'simples' },
    );
    expect(rows).toEqual([
      { path: 'name', kind: 'changed', before: 'Loja A', after: 'Loja B' },
      { path: 'status', kind: 'unchanged', before: 'active', after: 'active' },
      { path: 'notes', kind: 'removed', before: 'x', after: null },
      { path: 'tax_regime', kind: 'added', before: null, after: 'simples' },
    ]);
    expect(summarizeDiff(rows)).toEqual({ added: 1, removed: 1, changed: 1, unchanged: 1 });
    expect(changedOnly(rows).map((r) => r.path)).toEqual(['name', 'notes', 'tax_regime']);
  });

  it('desce em objetos aninhados e usa caminho pontuado', () => {
    const rows = diffValues(
      { address: { city: 'Recife', zip: '50000-000', geo: { lat: '1' } } },
      { address: { city: 'Olinda', zip: '50000-000', geo: { lat: '1', lng: '2' } } },
    );
    expect(rows).toEqual([
      { path: 'address.city', kind: 'changed', before: 'Recife', after: 'Olinda' },
      { path: 'address.zip', kind: 'unchanged', before: '50000-000', after: '50000-000' },
      { path: 'address.geo.lat', kind: 'unchanged', before: '1', after: '1' },
      { path: 'address.geo.lng', kind: 'added', before: null, after: '2' },
    ]);
  });

  it('compara arrays posição a posição, inclusive de objetos', () => {
    const rows = diffValues(
      { contacts: [{ email: 'a@x.test' }, { email: 'b@x.test' }], tags: ['a', 'b', 'c'] },
      { contacts: [{ email: 'a@x.test' }], tags: ['a', 'z', 'c', 'd'] },
    );
    expect(rows).toEqual([
      { path: 'contacts[0].email', kind: 'unchanged', before: 'a@x.test', after: 'a@x.test' },
      { path: 'contacts[1].email', kind: 'removed', before: 'b@x.test', after: null },
      { path: 'tags[0]', kind: 'unchanged', before: 'a', after: 'a' },
      { path: 'tags[1]', kind: 'changed', before: 'b', after: 'z' },
      { path: 'tags[2]', kind: 'unchanged', before: 'c', after: 'c' },
      { path: 'tags[3]', kind: 'added', before: null, after: 'd' },
    ]);
  });

  it('trata null interno como valor: null → valor é alteração, chave ausente é remoção', () => {
    expect(diffValues({ fee: null }, { fee: '1.500000' })).toEqual([
      { path: 'fee', kind: 'changed', before: 'null', after: '1.500000' },
    ]);
    expect(diffValues({ fee: '1.500000' }, { fee: null })).toEqual([
      { path: 'fee', kind: 'changed', before: '1.500000', after: 'null' },
    ]);
    expect(diffValues({ fee: null }, { fee: null })).toEqual([{ path: 'fee', kind: 'unchanged', before: 'null', after: 'null' }]);
    expect(diffValues({ fee: null }, {})).toEqual([{ path: 'fee', kind: 'removed', before: 'null', after: null }]);
    expect(diffValues({}, { fee: null })).toEqual([{ path: 'fee', kind: 'added', before: null, after: 'null' }]);
  });

  it('before nulo na raiz é criação: tudo adicionado, com folhas expandidas', () => {
    const rows = diffValues(null, { id: 'x', contacts: [{ email: 'a@x.test' }], meta: {} });
    expect(rows).toEqual([
      { path: 'id', kind: 'added', before: null, after: 'x' },
      { path: 'contacts[0].email', kind: 'added', before: null, after: 'a@x.test' },
      { path: 'meta', kind: 'added', before: null, after: '{}' },
    ]);
  });

  it('after nulo na raiz é exclusão: tudo removido', () => {
    expect(diffValues({ id: 'x', n: 3, ok: true }, null)).toEqual([
      { path: 'id', kind: 'removed', before: 'x', after: null },
      { path: 'n', kind: 'removed', before: '3', after: null },
      { path: 'ok', kind: 'removed', before: 'true', after: null },
    ]);
    expect(diffValues(null, null)).toEqual([]);
    expect(diffValues(undefined, undefined)).toEqual([]);
  });

  it('mudança de forma (escalar ↔ objeto/array) é uma alteração só, com o JSON de cada lado', () => {
    expect(diffValues({ v: 'a' }, { v: { x: 1 } })).toEqual([{ path: 'v', kind: 'changed', before: 'a', after: '{"x":1}' }]);
    expect(diffValues({ v: [1, 2] }, { v: { x: 1 } })).toEqual([
      { path: 'v', kind: 'changed', before: '[1,2]', after: '{"x":1}' },
    ]);
  });

  it('objeto removido por inteiro expande as folhas removidas', () => {
    expect(diffValues({ a: { b: 1, c: [2] } }, {})).toEqual([
      { path: 'a.b', kind: 'removed', before: '1', after: null },
      { path: 'a.c[0]', kind: 'removed', before: '2', after: null },
    ]);
  });

  it('raiz escalar e contêineres vazios', () => {
    expect(diffValues('a', 'b')).toEqual([{ path: '', kind: 'changed', before: 'a', after: 'b' }]);
    expect(diffValues({}, {})).toEqual([{ path: '', kind: 'unchanged', before: '{}', after: '{}' }]);
    expect(diffValues({ l: [] }, { l: [] })).toEqual([{ path: 'l', kind: 'unchanged', before: '[]', after: '[]' }]);
  });

  it('o formato de settings.updated mostra valor e motivo', () => {
    expect(diffValues({ value: '0.90' }, { value: '0.95', reason: 'ajuste' })).toEqual([
      { path: 'value', kind: 'changed', before: '0.90', after: '0.95' },
      { path: 'reason', kind: 'added', before: null, after: 'ajuste' },
    ]);
  });

  it('não confunde tipos: "1" e 1 são diferentes; string vazia é visível', () => {
    expect(diffValues({ n: '1', s: '' }, { n: 1, s: '' })).toEqual([
      { path: 'n', kind: 'changed', before: '1', after: '1' },
      { path: 's', kind: 'unchanged', before: '""', after: '""' },
    ]);
    expect(formatDiffValue(false)).toBe('false');
    expect(formatDiffValue(null)).toBe('null');
  });

  it('rotula os tipos de mudança', () => {
    expect(['added', 'removed', 'changed', 'unchanged'].map((k) => diffKindLabel(k as 'added'))).toEqual([
      'adicionado',
      'removido',
      'alterado',
      'igual',
    ]);
  });
});
