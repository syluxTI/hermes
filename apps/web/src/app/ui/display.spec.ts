import { describe, expect, it } from 'vitest';

import { flattenJson, truncateMiddle } from './display';

describe('truncateMiddle', () => {
  it('mantém o texto que cabe', () => {
    expect(truncateMiddle('abc123', 6)).toBe('abc123');
    expect(truncateMiddle('abc', 12)).toBe('abc');
  });

  it('encurta pelo meio preservando início e fim, no tamanho pedido', () => {
    const hash = '0123456789abcdef0123456789abcdef';
    const short = truncateMiddle(hash, 13);
    expect(short).toBe('012345…abcdef');
    expect(short).toHaveLength(13);
    expect(truncateMiddle(hash, 8)).toBe('0123…def');
  });

  it('não encurta com limite inválido', () => {
    expect(truncateMiddle('abcdefgh', 2)).toBe('abcdefgh');
    expect(truncateMiddle('abcdefgh', Number.NaN)).toBe('abcdefgh');
  });
});

describe('flattenJson', () => {
  const payload = {
    amount: '1234.560000',
    row: 12,
    ok: true,
    note: null,
    cells: ['01/12/2026', 'PIX'],
    vazio: {},
  };

  const allOpen = (): boolean => true;
  const byDepth =
    (limit: number) =>
    (_path: string, depth: number): boolean =>
      depth < limit;

  it('mostra só a raiz quando recolhida', () => {
    const lines = flattenJson(payload, () => false);
    expect(lines).toHaveLength(1);
    expect(lines[0]).toMatchObject({ path: '', kind: 'object', text: '6 campos', count: 6, open: false });
  });

  it('abre até a profundidade pedida', () => {
    const lines = flattenJson(payload, byDepth(1));
    expect(lines.map((l) => l.key)).toEqual([null, 'amount', 'row', 'ok', 'note', 'cells', 'vazio']);
    const cells = lines.find((l) => l.key === 'cells');
    expect(cells).toMatchObject({ kind: 'array', text: '2 itens', count: 2, open: false, depth: 1 });
  });

  it('não converte valores: dinheiro continua string, número continua como veio', () => {
    const lines = flattenJson(payload, allOpen);
    expect(lines.find((l) => l.key === 'amount')).toMatchObject({ kind: 'string', text: '"1234.560000"' });
    expect(lines.find((l) => l.key === 'row')).toMatchObject({ kind: 'number', text: '12' });
    expect(lines.find((l) => l.key === 'ok')).toMatchObject({ kind: 'boolean', text: 'true' });
    expect(lines.find((l) => l.key === 'note')).toMatchObject({ kind: 'null', text: 'null' });
  });

  it('expande arrays com índice como chave e caminho único', () => {
    const lines = flattenJson(payload, allOpen);
    const items = lines.filter((l) => l.path.startsWith('/cells/'));
    expect(items.map((l) => [l.key, l.text, l.depth])).toEqual([
      ['0', '"01/12/2026"', 2],
      ['1', '"PIX"', 2],
    ]);
    expect(new Set(lines.map((l) => l.path)).size).toBe(lines.length);
  });

  it('contêiner vazio não é expansível', () => {
    const vazio = flattenJson(payload, allOpen).find((l) => l.key === 'vazio');
    expect(vazio).toMatchObject({ text: '0 campos', count: 0, open: null });
    expect(flattenJson([], allOpen)[0]).toMatchObject({ kind: 'array', text: '0 itens', open: null });
  });

  it('escapa chaves com barra para não colidir caminhos', () => {
    const lines = flattenJson({ 'a/b': 1, a: { b: 2 } }, allOpen);
    expect(new Set(lines.map((l) => l.path)).size).toBe(lines.length);
  });

  it('trata raiz simples e singular', () => {
    expect(flattenJson('texto', allOpen)).toEqual([
      { path: '', depth: 0, key: null, kind: 'string', text: '"texto"', count: null, open: null },
    ]);
    expect(flattenJson({ a: 1 }, () => false)[0].text).toBe('1 campo');
    expect(flattenJson([1], () => false)[0].text).toBe('1 item');
  });
});
