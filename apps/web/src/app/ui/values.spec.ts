import { describe, expect, it } from 'vitest';

import { formatDecimalString } from './values';

describe('formatDecimalString', () => {
  it('agrupa milhar com ponto e separa decimal com vírgula', () => {
    expect(formatDecimalString('1284.30', 2)).toBe('1.284,30');
    expect(formatDecimalString('9731.05', 2)).toBe('9.731,05');
    expect(formatDecimalString('100', 2)).toBe('100,00');
  });

  it('preserva o sinal negativo', () => {
    expect(formatDecimalString('-412.00', 2)).toBe('-412,00');
    expect(formatDecimalString('-1234567.89', 2)).toBe('-1.234.567,89');
  });

  it('trunca sem arredondar, preservando a escala pedida', () => {
    expect(formatDecimalString('10.999999', 2)).toBe('10,99');
    expect(formatDecimalString('10.1', 6)).toBe('10,100000');
  });

  it('não perde precisão em valores grandes que estourariam um float', () => {
    expect(formatDecimalString('9007199254740993.01', 2)).toBe('9.007.199.254.740.993,01');
  });

  it('preenche casas ausentes com zero', () => {
    expect(formatDecimalString('7', 2)).toBe('7,00');
    expect(formatDecimalString('7.5', 2)).toBe('7,50');
  });

  it('aceita escala zero', () => {
    expect(formatDecimalString('1284.99', 0)).toBe('1.284');
  });

  it('devolve travessão para entrada vazia', () => {
    expect(formatDecimalString('', 2)).toBe('—');
    expect(formatDecimalString('   ', 2)).toBe('—');
  });
});
