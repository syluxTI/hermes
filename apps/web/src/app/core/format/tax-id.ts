/**
 * CPF e CNPJ. O CNPJ aceita o formato alfanumérico vigente desde julho de 2026: 12 posições
 * A–Z/0–9 seguidas de 2 dígitos verificadores numéricos. O cálculo é o mesmo módulo 11 de sempre,
 * com o valor de cada caractere igual ao seu código ASCII menos 48 (`'0'`→0 … `'9'`→9, `'A'`→17).
 */

export type TaxIdKind = 'cpf' | 'cnpj';

/** Remove máscara e espaços e põe em maiúsculas. Mantém só A–Z e 0–9. */
export function cleanTaxId(raw: string | null | undefined): string {
  return (raw ?? '').toUpperCase().replace(/[^0-9A-Z]/g, '');
}

function allSame(text: string): boolean {
  return /^(.)\1+$/.test(text);
}

function mod11(values: readonly number[], weights: readonly number[]): number {
  const sum = values.reduce((acc, value, index) => acc + value * weights[index], 0);
  const rest = sum % 11;
  return rest < 2 ? 0 : 11 - rest;
}

export function isValidCpf(raw: string | null | undefined): boolean {
  const cpf = cleanTaxId(raw);
  if (!/^\d{11}$/.test(cpf) || allSame(cpf)) {
    return false;
  }
  const digits = Array.from(cpf, Number);
  const first = mod11(digits.slice(0, 9), [10, 9, 8, 7, 6, 5, 4, 3, 2]);
  const second = mod11(digits.slice(0, 10), [11, 10, 9, 8, 7, 6, 5, 4, 3, 2]);
  return digits[9] === first && digits[10] === second;
}

const CNPJ_WEIGHTS_1 = [5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2];
const CNPJ_WEIGHTS_2 = [6, 5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2];

export function isValidCnpj(raw: string | null | undefined): boolean {
  const cnpj = cleanTaxId(raw);
  if (!/^[0-9A-Z]{12}\d{2}$/.test(cnpj) || allSame(cnpj)) {
    return false;
  }
  const values = Array.from(cnpj, (char) => char.charCodeAt(0) - 48);
  const first = mod11(values.slice(0, 12), CNPJ_WEIGHTS_1);
  const second = mod11(values.slice(0, 13), CNPJ_WEIGHTS_2);
  return values[12] === first && values[13] === second;
}

/** Tipo pelo comprimento do valor limpo; `null` se não tem 11 nem 14 posições. */
export function taxIdKind(raw: string | null | undefined): TaxIdKind | null {
  const clean = cleanTaxId(raw);
  if (clean.length === 11 && /^\d+$/.test(clean)) {
    return 'cpf';
  }
  return clean.length === 14 ? 'cnpj' : null;
}

export function isValidTaxId(raw: string | null | undefined): boolean {
  const kind = taxIdKind(raw);
  return kind === 'cpf' ? isValidCpf(raw) : kind === 'cnpj' ? isValidCnpj(raw) : false;
}

function applyMask(clean: string, kind: TaxIdKind): string {
  const cuts = kind === 'cpf' ? [3, 6, 9] : [2, 5, 8, 12];
  const marks = kind === 'cpf' ? ['.', '.', '-'] : ['.', '.', '/', '-'];
  let out = '';
  for (let i = 0; i < clean.length; i++) {
    const cut = cuts.indexOf(i);
    if (cut !== -1) {
      out += marks[cut];
    }
    out += clean[i];
  }
  return out;
}

/**
 * Máscara progressiva para digitação. Com `kind` fixa o formato; sem ele, trata como CPF até 11
 * dígitos numéricos e como CNPJ a partir daí (ou assim que aparecer uma letra).
 */
export function maskTaxId(raw: string, kind?: TaxIdKind): string {
  const clean = cleanTaxId(raw);
  const resolved: TaxIdKind = kind ?? (clean.length <= 11 && /^\d*$/.test(clean) ? 'cpf' : 'cnpj');
  const limited = resolved === 'cpf' ? clean.replace(/\D/g, '').slice(0, 11) : clean.slice(0, 14);
  return applyMask(limited, resolved);
}

/**
 * Exibição de um documento completo: `123.456.789-09` ou `12.ABC.345/01DE-35`.
 * Valor de tamanho inesperado é devolvido como veio; ausente → travessão.
 */
export function formatTaxId(raw: string | null | undefined, unknown = '—'): string {
  if (raw === null || raw === undefined || raw.trim() === '') {
    return unknown;
  }
  const kind = taxIdKind(raw);
  return kind ? applyMask(cleanTaxId(raw), kind) : raw;
}
