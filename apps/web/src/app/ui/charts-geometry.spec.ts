import { describe, expect, it } from 'vitest';

import {
  ChartSeries,
  chartExtent,
  formatAxisTick,
  hasKnownValue,
  knownRuns,
  labelStep,
  niceScale,
  position,
  seriesNumbers,
  stackOffsets,
  stackedExtent,
  styleIndex,
  valueAt,
} from './charts-geometry';

const serie = (values: (string | null)[]): ChartSeries => ({ key: 's', label: 'Série', values });

describe('charts-geometry · leitura de valores', () => {
  it('trata posição ausente e texto inválido como desconhecido, nunca como zero', () => {
    const s = serie(['10.500000', null, 'abc']);
    expect(valueAt(s, 0)).toBe('10.500000');
    expect(valueAt(s, 1)).toBeNull();
    expect(valueAt(s, 2)).toBeNull();
    expect(valueAt(s, 9)).toBeNull();
    expect(seriesNumbers(s, 4)).toEqual([10.5, null, null, null]);
  });

  it('detecta série vazia e série só com desconhecidos', () => {
    expect(hasKnownValue([], 3)).toBe(false);
    expect(hasKnownValue([serie([])], 3)).toBe(false);
    expect(hasKnownValue([serie([null, null])], 2)).toBe(false);
    expect(hasKnownValue([serie([null, '0.000000'])], 2)).toBe(true);
    expect(hasKnownValue([serie(['5'])], 0)).toBe(false);
  });
});

describe('charts-geometry · domínio', () => {
  it('devolve null quando não há ponto conhecido', () => {
    expect(chartExtent([], true)).toBeNull();
    expect(chartExtent([null, null], true)).toBeNull();
  });

  it('ancora no zero quando pedido e ignora lacunas', () => {
    expect(chartExtent([5, null, 12], true)).toEqual({ min: 0, max: 12 });
    expect(chartExtent([5, null, 12], false)).toEqual({ min: 5, max: 12 });
  });

  it('inclui negativos no domínio', () => {
    expect(chartExtent([-40, 10, null], true)).toEqual({ min: -40, max: 10 });
    expect(chartExtent([-40, -10], true)).toEqual({ min: -40, max: 0 });
  });
});

describe('charts-geometry · empilhamento', () => {
  it('empilha positivos para cima e negativos para baixo', () => {
    expect(stackOffsets([10, -4, 5, -1])).toEqual([
      { from: 0, to: 10 },
      { from: 0, to: -4 },
      { from: 10, to: 15 },
      { from: -4, to: -5 },
    ]);
  });

  it('não empilha valor desconhecido como zero: a posição fica vazia', () => {
    expect(stackOffsets([10, null, 5])).toEqual([{ from: 0, to: 10 }, null, { from: 10, to: 15 }]);
  });

  it('calcula o domínio da pilha por categoria', () => {
    const matrix = [
      [10, null, -3],
      [20, 7, -2],
    ];
    expect(stackedExtent(matrix, 3)).toEqual({ min: -5, max: 30 });
    expect(stackedExtent([[null], [null]], 1)).toBeNull();
  });
});

describe('charts-geometry · escala e marcas', () => {
  it('gera marcas redondas cobrindo o domínio', () => {
    const scale = niceScale(0, 9731.05);
    expect(scale.min).toBe(0);
    expect(scale.max).toBe(10000);
    expect(scale.ticks).toEqual([
      '0.000000',
      '2000.000000',
      '4000.000000',
      '6000.000000',
      '8000.000000',
      '10000.000000',
    ]);
    expect(scale.tickScale).toBe(0);
  });

  it('cobre negativos com uma marca exatamente no zero', () => {
    const scale = niceScale(-412, 1284.3);
    expect(scale.min).toBeLessThanOrEqual(-412);
    expect(scale.max).toBeGreaterThanOrEqual(1284.3);
    expect(scale.ticks).toContain('0.000000');
    expect(scale.ticks[0]).toBe('-500.000000');
  });

  it('usa centavos quando o passo é fracionário', () => {
    const scale = niceScale(0, 1.2);
    expect(scale.ticks).toEqual(['0.000000', '0.250000', '0.500000', '0.750000', '1.000000', '1.250000']);
    expect(scale.tickScale).toBe(2);
  });

  it('desce às 6 casas para valores mínimos', () => {
    const scale = niceScale(0, 0.000004);
    expect(scale.ticks[0]).toBe('0.000000');
    expect(scale.ticks[scale.ticks.length - 1]).toBe('0.000004');
    expect(scale.tickScale).toBe(6);
  });

  it('abre o domínio degenerado para o eixo ter altura', () => {
    const zero = niceScale(0, 0);
    expect(zero.max).toBeGreaterThan(zero.min);
    const flat = niceScale(0, 500);
    expect(flat.ticks[flat.ticks.length - 1]).toBe('500.000000');
  });

  it('mantém marcas exatas em valores acima de Number.MAX_SAFE_INTEGER', () => {
    const scale = niceScale(0, 99999999999999.99);
    expect(scale.ticks).toEqual([
      '0.000000',
      '20000000000000.000000',
      '40000000000000.000000',
      '60000000000000.000000',
      '80000000000000.000000',
      '100000000000000.000000',
    ]);
  });

  it('projeta o domínio no intervalo de pixels, com eixo Y invertido', () => {
    const extent = { min: -50, max: 150 };
    expect(position(-50, extent, 200, 0)).toBe(200);
    expect(position(150, extent, 200, 0)).toBe(0);
    expect(position(0, extent, 200, 0)).toBe(150);
    expect(position(7, { min: 3, max: 3 }, 200, 0)).toBe(200);
  });
});

describe('charts-geometry · lacunas e rótulos', () => {
  it('quebra a linha em cada valor desconhecido', () => {
    expect(knownRuns([1, 2, null, 4, null, null, 7, 8])).toEqual([[0, 1], [3], [6, 7]]);
    expect(knownRuns([null, null])).toEqual([]);
    expect(knownRuns([])).toEqual([]);
  });

  it('espaça os rótulos do eixo X conforme a largura da faixa', () => {
    expect(labelStep(80)).toBe(1);
    expect(labelStep(20)).toBe(3);
    expect(labelStep(0)).toBe(1);
  });

  it('formata marcas em pt-BR na escala do passo', () => {
    expect(formatAxisTick('2000.000000', 0)).toBe('2.000');
    expect(formatAxisTick('0.250000', 2)).toBe('0,25');
    expect(formatAxisTick('-500.000000', 0)).toBe('-500');
  });

  it('abrevia só quando a abreviação é exata', () => {
    expect(formatAxisTick('2000.000000', 0, true)).toBe('2 mil');
    expect(formatAxisTick('1500000.000000', 0, true)).toBe('1,5 mi');
    expect(formatAxisTick('-2250000000.000000', 0, true)).toBe('-2,25 bi');
    expect(formatAxisTick('1234567.000000', 0, true)).toBe('1.234.567');
    expect(formatAxisTick('500.000000', 0, true)).toBe('500');
  });

  it('cicla seis estilos de série', () => {
    expect([0, 5, 6, 13].map(styleIndex)).toEqual([0, 5, 0, 1]);
  });
});
