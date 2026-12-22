/**
 * Aritmética decimal exata para dinheiro (BR-001).
 *
 * O valor trafega como string decimal com ponto (`"1234.560000"`). Internamente cada valor vira
 * um `bigint` de unidades na escala 6 (1 unidade = 0,000001), de modo que soma, subtração e
 * comparação nunca passam por `number`. `null`/`undefined` significa "desconhecido" (BR-005) e se
 * propaga: desconhecido + qualquer coisa = desconhecido. Nunca vira zero.
 */

export const DECIMAL_SCALE = 6;

const UNIT = 10n ** BigInt(DECIMAL_SCALE);
const PATTERN = /^[+-]?\d+(\.\d{1,6})?$/;

export const UNKNOWN_MARK = '—';
export const UNKNOWN_TITLE = 'Valor desconhecido: não informado pela origem';

export type MaybeDecimal = string | null | undefined;

/** `true` quando a string é um decimal aceito: sinal opcional, dígitos e até 6 casas após o ponto. */
export function isDecimal(raw: MaybeDecimal): raw is string {
  return typeof raw === 'string' && PATTERN.test(raw.trim());
}

/**
 * Converte a string decimal em unidades inteiras na escala 6.
 * Devolve `null` para desconhecido (`null`, `undefined`, vazio) e para texto que não é decimal válido.
 */
export function parseDecimal(raw: MaybeDecimal): bigint | null {
  if (!isDecimal(raw)) {
    return null;
  }
  const text = raw.trim();
  const negative = text.startsWith('-');
  const unsigned = text.replace(/^[+-]/, '');
  const [whole, fraction = ''] = unsigned.split('.');
  const units = BigInt(whole) * UNIT + BigInt(fraction.padEnd(DECIMAL_SCALE, '0'));
  return negative ? -units : units;
}

/** Forma canônica com 6 casas (`"-1234.560000"`), a mesma que a API devolve. */
export function decimalFromUnits(units: bigint): string {
  const negative = units < 0n;
  const abs = negative ? -units : units;
  const whole = abs / UNIT;
  const fraction = (abs % UNIT).toString().padStart(DECIMAL_SCALE, '0');
  return `${negative ? '-' : ''}${whole}.${fraction}`;
}

/** Normaliza para a forma canônica de 6 casas; `null` se desconhecido ou inválido. */
export function normalizeDecimal(raw: MaybeDecimal): string | null {
  const units = parseDecimal(raw);
  return units === null ? null : decimalFromUnits(units);
}

export function addDecimal(a: MaybeDecimal, b: MaybeDecimal): string | null {
  const x = parseDecimal(a);
  const y = parseDecimal(b);
  return x === null || y === null ? null : decimalFromUnits(x + y);
}

export function subDecimal(a: MaybeDecimal, b: MaybeDecimal): string | null {
  const x = parseDecimal(a);
  const y = parseDecimal(b);
  return x === null || y === null ? null : decimalFromUnits(x - y);
}

/**
 * Soma uma lista. Lista vazia devolve `null` (nada apurado não é zero); qualquer parcela
 * desconhecida torna o total desconhecido. Quem soma deve garantir que a moeda é a mesma (BR-002).
 */
export function sumDecimals(values: readonly MaybeDecimal[]): string | null {
  if (values.length === 0) {
    return null;
  }
  let total = 0n;
  for (const value of values) {
    const units = parseDecimal(value);
    if (units === null) {
      return null;
    }
    total += units;
  }
  return decimalFromUnits(total);
}

/** -1, 0 ou 1; `null` quando algum lado é desconhecido (desconhecido não é comparável). */
export function compareDecimal(a: MaybeDecimal, b: MaybeDecimal): -1 | 0 | 1 | null {
  const x = parseDecimal(a);
  const y = parseDecimal(b);
  if (x === null || y === null) {
    return null;
  }
  return x < y ? -1 : x > y ? 1 : 0;
}

/** `true` só para zero apurado. Desconhecido devolve `false`: não é zero. */
export function isZeroDecimal(value: MaybeDecimal): boolean {
  return parseDecimal(value) === 0n;
}

export function isNegativeDecimal(value: MaybeDecimal): boolean {
  const units = parseDecimal(value);
  return units !== null && units < 0n;
}

export function negateDecimal(value: MaybeDecimal): string | null {
  const units = parseDecimal(value);
  return units === null ? null : decimalFromUnits(-units);
}

export function absDecimal(value: MaybeDecimal): string | null {
  const units = parseDecimal(value);
  return units === null ? null : decimalFromUnits(units < 0n ? -units : units);
}

function roundUnits(units: bigint, scale: number): { negative: boolean; scaled: bigint } {
  const places = Math.max(0, Math.min(DECIMAL_SCALE, Math.trunc(scale)));
  const divisor = 10n ** BigInt(DECIMAL_SCALE - places);
  const abs = units < 0n ? -units : units;
  let scaled = abs / divisor;
  if ((abs % divisor) * 2n >= divisor) {
    scaled += 1n;
  }
  return { negative: units < 0n && scaled !== 0n, scaled };
}

export interface MoneyFormatOptions {
  /** Casas exibidas, de 0 a 6. Padrão 2 (BR-003). Use 6 para o valor integral armazenado. */
  readonly scale?: number;
  /** Código ISO da moeda, anteposto ao número (`"BRL 1.234,56"`). Omitido por padrão. */
  readonly currency?: string | null;
  /** `always` antepõe `+` a valores positivos (variações). */
  readonly sign?: 'auto' | 'always';
  /** Texto para valor desconhecido. Padrão: travessão. */
  readonly unknown?: string;
}

/**
 * Formata para exibição em pt-BR (`1.234,56`).
 *
 * Arredondamento: **meio para cima na magnitude** (meio afasta de zero: `0.005` → `0,01`,
 * `-0.005` → `-0,01`), aplicado **somente aqui, na apresentação** (BR-003). O valor armazenado e
 * toda conta intermediária continuam com 6 casas. Desconhecido ou inválido devolve o travessão,
 * nunca `0,00`.
 */
export function formatMoney(value: MaybeDecimal, options: MoneyFormatOptions = {}): string {
  const units = parseDecimal(value);
  if (units === null) {
    return options.unknown ?? UNKNOWN_MARK;
  }
  const scale = Math.max(0, Math.min(DECIMAL_SCALE, Math.trunc(options.scale ?? 2)));
  const { negative, scaled } = roundUnits(units, scale);
  const digits = scaled.toString().padStart(scale + 1, '0');
  const whole = digits.slice(0, digits.length - scale).replace(/\B(?=(\d{3})+(?!\d))/g, '.');
  const body = scale > 0 ? `${whole},${digits.slice(digits.length - scale)}` : whole;
  const sign = negative ? '-' : options.sign === 'always' && scaled !== 0n ? '+' : '';
  return `${options.currency ? `${options.currency} ` : ''}${sign}${body}`;
}

/** Atalho para as 6 casas armazenadas, sem arredondar nada. */
export function formatMoneyFull(value: MaybeDecimal, currency?: string | null): string {
  return formatMoney(value, { scale: DECIMAL_SCALE, currency });
}

/**
 * Participação percentual de `part` em `total`, exata, já formatada em pt-BR (`"32,5%"`).
 * `null` se algum lado é desconhecido ou se o total é zero (não há proporção a exibir).
 */
export function percentOf(part: MaybeDecimal, total: MaybeDecimal, scale = 1): string | null {
  const p = parseDecimal(part);
  const t = parseDecimal(total);
  if (p === null || t === null || t === 0n) {
    return null;
  }
  const places = Math.max(0, Math.min(4, Math.trunc(scale)));
  const factor = 100n * 10n ** BigInt(places);
  const negative = p < 0n !== t < 0n && p !== 0n;
  const num = (p < 0n ? -p : p) * factor;
  const den = t < 0n ? -t : t;
  const rounded = (num * 2n + den) / (den * 2n);
  const digits = rounded.toString().padStart(places + 1, '0');
  const whole = digits.slice(0, digits.length - places);
  const body = places > 0 ? `${whole},${digits.slice(digits.length - places)}` : whole;
  return `${negative && rounded !== 0n ? '-' : ''}${body}%`;
}

/**
 * Lê o que a pessoa digitou em pt-BR (`"1.234,56"`, `"-12,5"`, `"1234"`) e devolve a string
 * decimal canônica com ponto e 6 casas, sem passar por `number`.
 * Vazio devolve `null` (desconhecido); texto inválido devolve `undefined`.
 */
export function parseMoneyInput(text: string): string | null | undefined {
  const trimmed = text.replace(/\s|R\$/g, '');
  if (trimmed === '') {
    return null;
  }
  if (!/^[+-]?(\d{1,3}(\.\d{3})+|\d+)(,\d{1,6})?$/.test(trimmed)) {
    return undefined;
  }
  return normalizeDecimal(trimmed.replace(/\./g, '').replace(',', '.'));
}

/** Valor canônico → texto editável em pt-BR, sem zeros de preenchimento além de 2 casas. */
export function toMoneyInput(value: MaybeDecimal): string {
  const units = parseDecimal(value);
  if (units === null) {
    return '';
  }
  const canonical = decimalFromUnits(units);
  const [whole, fraction] = canonical.split('.');
  const trimmed = fraction.replace(/0+$/, '').padEnd(2, '0');
  return `${whole},${trimmed}`;
}

/**
 * Converte para `number` **exclusivamente para geometria de gráfico** (altura de barra, posição
 * de ponto em pixels). O resultado é aproximado e não pode ser somado, comparado como valor
 * financeiro nem exibido. Desconhecido devolve `null`: o gráfico deixa a lacuna, não desenha zero.
 */
export function toChartNumber(value: MaybeDecimal): number | null {
  const units = parseDecimal(value);
  if (units === null) {
    return null;
  }
  return Number(units / UNIT) + Number(units % UNIT) / Number(UNIT);
}
