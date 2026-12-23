import { describe, expect, it } from 'vitest';

import {
  addCivilDays,
  formatDate,
  formatDateTime,
  formatMonth,
  formatRelative,
  formatTime,
  isCivilDate,
  toCivilDate,
} from './dates';
import { formatBytes, formatCount, formatRatio } from './numbers';
import {
  cleanTaxId,
  formatTaxId,
  isValidCnpj,
  isValidCpf,
  isValidTaxId,
  maskTaxId,
  taxIdKind,
} from './tax-id';

describe('datas', () => {
  it('reformata data civil sem deslocar o dia', () => {
    expect(formatDate('2026-12-01')).toBe('01/12/2026');
    expect(formatDate('2026-01-31')).toBe('31/01/2026');
  });

  it('exibe instantes no fuso de São Paulo', () => {
    expect(formatDate('2026-12-02T01:30:00Z')).toBe('01/12/2026');
    expect(formatDateTime('2026-12-02T01:30:00Z')).toBe('01/12/2026 22:30');
    expect(formatDateTime('2026-07-15T15:04:05Z')).toBe('15/07/2026 12:04');
    expect(formatTime('2026-07-15T15:04:05Z')).toBe('12:04:05');
  });

  it('devolve travessão para ausente ou inválido', () => {
    expect(formatDate(null)).toBe('—');
    expect(formatDate('')).toBe('—');
    expect(formatDateTime('não é data')).toBe('—');
    expect(formatDateTime(undefined, 'nunca')).toBe('nunca');
  });

  it('formata competência', () => {
    expect(formatMonth('2026-11')).toBe('nov/2026');
    expect(formatMonth('2026-01-15')).toBe('jan/2026');
    expect(formatMonth('2026-13')).toBe('—');
    expect(formatMonth(null)).toBe('—');
  });

  it('descreve tempo relativo', () => {
    const now = new Date('2026-12-22T12:00:00Z');
    expect(formatRelative('2026-12-22T11:59:40Z', now)).toBe('agora');
    expect(formatRelative('2026-12-22T11:57:00Z', now)).toBe('há 3 min');
    expect(formatRelative('2026-12-22T10:00:00Z', now)).toBe('há 2 h');
    expect(formatRelative('2026-12-21T11:00:00Z', now)).toBe('há 1 dia');
    expect(formatRelative('2026-12-17T12:00:00Z', now)).toBe('há 5 dias');
    expect(formatRelative('2026-12-22T12:04:00Z', now)).toBe('em 4 min');
    expect(formatRelative('2026-10-01T12:00:00Z', now)).toBe('01/10/2026');
    expect(formatRelative(null, now)).toBe('—');
  });

  it('gera data civil de envio no fuso de São Paulo', () => {
    expect(toCivilDate(new Date('2026-12-02T01:30:00Z'))).toBe('2026-12-01');
    expect(toCivilDate(new Date('2026-12-02T03:00:00Z'))).toBe('2026-12-02');
  });

  it('valida e soma datas civis', () => {
    expect(isCivilDate('2026-02-28')).toBe(true);
    expect(isCivilDate('2026-02-30')).toBe(false);
    expect(isCivilDate('28/02/2026')).toBe(false);
    expect(isCivilDate(null)).toBe(false);
    expect(addCivilDays('2026-12-31', 1)).toBe('2027-01-01');
    expect(addCivilDays('2028-03-01', -1)).toBe('2028-02-29');
    expect(addCivilDays('x', 1)).toBeNull();
  });
});

describe('CPF e CNPJ', () => {
  it('valida CPF pelos dígitos verificadores', () => {
    expect(isValidCpf('529.982.247-25')).toBe(true);
    expect(isValidCpf('52998224725')).toBe(true);
    expect(isValidCpf('529.982.247-26')).toBe(false);
    expect(isValidCpf('111.111.111-11')).toBe(false);
    expect(isValidCpf('123')).toBe(false);
  });

  it('valida CNPJ numérico', () => {
    expect(isValidCnpj('11.222.333/0001-81')).toBe(true);
    expect(isValidCnpj('11222333000181')).toBe(true);
    expect(isValidCnpj('11.222.333/0001-82')).toBe(false);
    expect(isValidCnpj('00.000.000/0000-00')).toBe(false);
  });

  it('valida CNPJ alfanumérico (valor do caractere = ASCII − 48)', () => {
    expect(isValidCnpj('12.ABC.345/01DE-35')).toBe(true);
    expect(isValidCnpj('12abc34501de35')).toBe(true);
    expect(isValidCnpj('12.ABC.345/01DE-36')).toBe(false);
    expect(isValidCnpj('12.ABD.345/01DE-35')).toBe(false);
    expect(isValidCnpj('12.ABC.345/01DE-3A')).toBe(false);
  });

  it('identifica o tipo e valida de forma unificada', () => {
    expect(taxIdKind('529.982.247-25')).toBe('cpf');
    expect(taxIdKind('12.ABC.345/01DE-35')).toBe('cnpj');
    expect(taxIdKind('123')).toBeNull();
    expect(isValidTaxId('529.982.247-25')).toBe(true);
    expect(isValidTaxId('12.ABC.345/01DE-35')).toBe(true);
    expect(isValidTaxId('')).toBe(false);
    expect(isValidTaxId(null)).toBe(false);
  });

  it('formata documento completo e preserva o que não reconhece', () => {
    expect(formatTaxId('52998224725')).toBe('529.982.247-25');
    expect(formatTaxId('11222333000181')).toBe('11.222.333/0001-81');
    expect(formatTaxId('12abc34501de35')).toBe('12.ABC.345/01DE-35');
    expect(formatTaxId('12345')).toBe('12345');
    expect(formatTaxId(null)).toBe('—');
    expect(cleanTaxId(' 12.abc.345/01de-35 ')).toBe('12ABC34501DE35');
  });

  it('mascara durante a digitação', () => {
    expect(maskTaxId('5299')).toBe('529.9');
    expect(maskTaxId('52998224725')).toBe('529.982.247-25');
    expect(maskTaxId('112223330001')).toBe('11.222.333/0001');
    expect(maskTaxId('12ABC34501DE35XX')).toBe('12.ABC.345/01DE-35');
    expect(maskTaxId('12A')).toBe('12.A');
    expect(maskTaxId('1122233300018199', 'cnpj')).toBe('11.222.333/0001-81');
    expect(maskTaxId('529982247259999', 'cpf')).toBe('529.982.247-25');
  });
});

describe('números', () => {
  it('formata tamanho de arquivo', () => {
    expect(formatBytes(0)).toBe('0 B');
    expect(formatBytes(1023)).toBe('1023 B');
    expect(formatBytes(1536)).toBe('1,5 KB');
    expect(formatBytes(5 * 1024 * 1024)).toBe('5,0 MB');
    expect(formatBytes(250 * 1024 * 1024)).toBe('250 MB');
    expect(formatBytes(null)).toBe('—');
    expect(formatBytes(-1)).toBe('—');
  });

  it('formata contagem e razão', () => {
    expect(formatCount(12345)).toBe('12.345');
    expect(formatCount(0)).toBe('0');
    expect(formatCount(null)).toBe('—');
    expect(formatRatio('0.9312')).toBe('93,1%');
    expect(formatRatio(null)).toBe('—');
  });
});
