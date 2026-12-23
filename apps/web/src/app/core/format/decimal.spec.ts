import { describe, expect, it } from 'vitest';

import {
  absDecimal,
  addDecimal,
  compareDecimal,
  decimalFromUnits,
  formatMoney,
  formatMoneyFull,
  isDecimal,
  isNegativeDecimal,
  isZeroDecimal,
  negateDecimal,
  normalizeDecimal,
  parseDecimal,
  parseMoneyInput,
  percentOf,
  subDecimal,
  sumDecimals,
  toChartNumber,
  toMoneyInput,
} from './decimal';

describe('parseDecimal', () => {
  it('converte para unidades na escala 6', () => {
    expect(parseDecimal('1')).toBe(1_000_000n);
    expect(parseDecimal('0.000001')).toBe(1n);
    expect(parseDecimal('-0.000001')).toBe(-1n);
    expect(parseDecimal('1234.56')).toBe(1_234_560_000n);
    expect(parseDecimal(' +7.5 ')).toBe(7_500_000n);
  });

  it('preserva o maior valor de NUMERIC(20,6)', () => {
    expect(parseDecimal('99999999999999.999999')).toBe(99_999_999_999_999_999_999n);
    expect(decimalFromUnits(99_999_999_999_999_999_999n)).toBe('99999999999999.999999');
  });

  it('trata ausência e texto inválido como desconhecido, nunca como zero', () => {
    for (const raw of [null, undefined, '', '   ', 'abc', '1,5', '1.2.3', '.5', '1.', '1e3', '0.0000001']) {
      expect(parseDecimal(raw)).toBeNull();
    }
    expect(isDecimal('0')).toBe(true);
    expect(isDecimal('NaN')).toBe(false);
  });

  it('normaliza para a forma canônica', () => {
    expect(normalizeDecimal('7')).toBe('7.000000');
    expect(normalizeDecimal('-0')).toBe('0.000000');
    expect(normalizeDecimal('007.10')).toBe('7.100000');
    expect(normalizeDecimal(null)).toBeNull();
  });
});

describe('aritmética exata', () => {
  it('soma 0.1 dez vezes e obtém exatamente 1.000000', () => {
    let total: string | null = '0';
    for (let i = 0; i < 10; i++) {
      total = addDecimal(total, '0.1');
    }
    expect(total).toBe('1.000000');
    expect(sumDecimals(Array.from({ length: 10 }, () => '0.1'))).toBe('1.000000');
  });

  it('não perde precisão acima de Number.MAX_SAFE_INTEGER', () => {
    expect(addDecimal('9007199254740993.000001', '0.000001')).toBe('9007199254740993.000002');
    expect(subDecimal('99999999999999.999999', '0.000001')).toBe('99999999999999.999998');
    expect(compareDecimal('9007199254740993', '9007199254740992')).toBe(1);
  });

  it('opera com negativos', () => {
    expect(addDecimal('-10.5', '4.25')).toBe('-6.250000');
    expect(subDecimal('1', '2.000001')).toBe('-1.000001');
    expect(negateDecimal('-3.2')).toBe('3.200000');
    expect(negateDecimal('0')).toBe('0.000000');
    expect(absDecimal('-0.000001')).toBe('0.000001');
    expect(isNegativeDecimal('-0.000001')).toBe(true);
    expect(isNegativeDecimal('0')).toBe(false);
  });

  it('compara', () => {
    expect(compareDecimal('1.10', '1.1')).toBe(0);
    expect(compareDecimal('-1', '0.000001')).toBe(-1);
    expect(compareDecimal('2', '10')).toBe(-1);
  });

  it('propaga o desconhecido em vez de tratá-lo como zero', () => {
    expect(addDecimal('10', null)).toBeNull();
    expect(subDecimal(undefined, '1')).toBeNull();
    expect(sumDecimals(['1', null, '2'])).toBeNull();
    expect(sumDecimals([])).toBeNull();
    expect(compareDecimal(null, '0')).toBeNull();
    expect(negateDecimal(null)).toBeNull();
    expect(absDecimal(undefined)).toBeNull();
  });

  it('distingue zero apurado de desconhecido', () => {
    expect(isZeroDecimal('0.000000')).toBe(true);
    expect(isZeroDecimal('-0')).toBe(true);
    expect(isZeroDecimal('0.000001')).toBe(false);
    expect(isZeroDecimal(null)).toBe(false);
    expect(isZeroDecimal('')).toBe(false);
  });
});

describe('formatMoney', () => {
  it('usa 2 casas, ponto de milhar e vírgula decimal', () => {
    expect(formatMoney('1284.30')).toBe('1.284,30');
    expect(formatMoney('100')).toBe('100,00');
    expect(formatMoney('0')).toBe('0,00');
    expect(formatMoney('-1234567.89')).toBe('-1.234.567,89');
  });

  it('arredonda meio para cima na magnitude, só na exibição', () => {
    expect(formatMoney('0.005')).toBe('0,01');
    expect(formatMoney('0.004999')).toBe('0,00');
    expect(formatMoney('10.995')).toBe('11,00');
    expect(formatMoney('-0.005')).toBe('-0,01');
    expect(formatMoney('-9731.056')).toBe('-9.731,06');
    expect(formatMoney('999.995')).toBe('1.000,00');
    expect(formatMoney('1.5', { scale: 0 })).toBe('2');
  });

  it('não exibe sinal em valor que arredonda para zero', () => {
    expect(formatMoney('-0.000001')).toBe('0,00');
    expect(formatMoney('0.000001')).toBe('0,00');
  });

  it('exibe as 6 casas armazenadas sem arredondar', () => {
    expect(formatMoney('0.000001', { scale: 6 })).toBe('0,000001');
    expect(formatMoneyFull('99999999999999.999999')).toBe('99.999.999.999.999,999999');
    expect(formatMoneyFull('1.5', 'BRL')).toBe('BRL 1,500000');
  });

  it('formata os extremos sem perder dígitos', () => {
    expect(formatMoney('99999999999999.999999')).toBe('100.000.000.000.000,00');
    expect(formatMoney('9007199254740993.01')).toBe('9.007.199.254.740.993,01');
  });

  it('renderiza desconhecido como travessão, nunca como 0,00', () => {
    expect(formatMoney(null)).toBe('—');
    expect(formatMoney(undefined)).toBe('—');
    expect(formatMoney('')).toBe('—');
    expect(formatMoney('abc')).toBe('—');
    expect(formatMoney(null, { unknown: 'não informado' })).toBe('não informado');
  });

  it('aceita moeda e sinal explícito', () => {
    expect(formatMoney('12.5', { currency: 'USD' })).toBe('USD 12,50');
    expect(formatMoney('12.5', { sign: 'always' })).toBe('+12,50');
    expect(formatMoney('-12.5', { sign: 'always' })).toBe('-12,50');
    expect(formatMoney('0', { sign: 'always' })).toBe('0,00');
  });
});

describe('percentOf', () => {
  it('calcula a participação exata', () => {
    expect(percentOf('1', '3')).toBe('33,3%');
    expect(percentOf('2', '3', 2)).toBe('66,67%');
    expect(percentOf('50', '200', 0)).toBe('25%');
    expect(percentOf('-50', '200')).toBe('-25,0%');
  });

  it('não inventa proporção sem total', () => {
    expect(percentOf('1', '0')).toBeNull();
    expect(percentOf(null, '10')).toBeNull();
    expect(percentOf('1', null)).toBeNull();
  });
});

describe('entrada de valor em pt-BR', () => {
  it('produz decimal com ponto sem passar por float', () => {
    expect(parseMoneyInput('1.234,56')).toBe('1234.560000');
    expect(parseMoneyInput('1234,5')).toBe('1234.500000');
    expect(parseMoneyInput('R$ 0,10')).toBe('0.100000');
    expect(parseMoneyInput('-12')).toBe('-12.000000');
    expect(parseMoneyInput('9.007.199.254.740.993,01')).toBe('9007199254740993.010000');
    expect(parseMoneyInput('0,000001')).toBe('0.000001');
  });

  it('distingue vazio (desconhecido) de inválido', () => {
    expect(parseMoneyInput('')).toBeNull();
    expect(parseMoneyInput('   ')).toBeNull();
    expect(parseMoneyInput('12,3,4')).toBeUndefined();
    expect(parseMoneyInput('1.23,45')).toBeUndefined();
    expect(parseMoneyInput('abc')).toBeUndefined();
    expect(parseMoneyInput('1,2345678')).toBeUndefined();
  });

  it('devolve o valor canônico ao campo', () => {
    expect(toMoneyInput('1234.560000')).toBe('1234,56');
    expect(toMoneyInput('0.000001')).toBe('0,000001');
    expect(toMoneyInput('7')).toBe('7,00');
    expect(toMoneyInput(null)).toBe('');
  });
});

describe('toChartNumber', () => {
  it('serve à geometria e mantém a lacuna do desconhecido', () => {
    expect(toChartNumber('1234.5')).toBe(1234.5);
    expect(toChartNumber('-0.25')).toBe(-0.25);
    expect(toChartNumber(null)).toBeNull();
    expect(toChartNumber('abc')).toBeNull();
  });
});
