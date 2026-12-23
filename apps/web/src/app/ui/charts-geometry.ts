/**
 * Geometria dos gráficos: funções puras, sem Angular.
 *
 * Os valores chegam como string decimal e só viram `number` aqui, via `toChartNumber`, para
 * calcular posição em pixels. Rótulos de eixo são gerados em `bigint` (múltiplos exatos do passo)
 * e devolvidos como string decimal, de modo que nenhum texto exibido nasce de um `float`.
 */
import { decimalFromUnits, formatMoney, isDecimal, parseDecimal, toChartNumber } from '../core/format';

/** Valor de um ponto: string decimal ou `null` (desconhecido → lacuna, nunca zero). */
export type ChartValue = string | null;

export interface ChartSeries {
  readonly key: string;
  readonly label: string;
  /** Um valor por categoria, na mesma ordem de `categories`. Posição ausente conta como desconhecida. */
  readonly values: readonly ChartValue[];
}

export interface ChartExtent {
  readonly min: number;
  readonly max: number;
}

export interface ChartScale extends ChartExtent {
  /** Marcas do eixo como string decimal canônica, em ordem crescente. */
  readonly ticks: readonly string[];
  /** Casas necessárias para exibir as marcas sem perder nem inventar precisão. */
  readonly tickScale: 0 | 2 | 6;
}

/** Valor da série na categoria `index`; texto que não é decimal válido conta como desconhecido. */
export function valueAt(series: ChartSeries, index: number): ChartValue {
  const raw = series.values[index];
  return isDecimal(raw) ? raw : null;
}

/** Valores da série como números de geometria, ajustados ao total de categorias. */
export function seriesNumbers(series: ChartSeries, length: number): (number | null)[] {
  return Array.from({ length }, (_, index) => toChartNumber(valueAt(series, index)));
}

/** `true` se existe ao menos um ponto conhecido. Sem isso o gráfico mostra estado vazio. */
export function hasKnownValue(series: readonly ChartSeries[], length: number): boolean {
  return series.some((s) => Array.from({ length }, (_, i) => valueAt(s, i)).some((v) => v !== null));
}

/** Menor e maior valor conhecidos; `null` se não há nenhum. `includeZero` ancora o domínio no zero. */
export function chartExtent(values: readonly (number | null)[], includeZero: boolean): ChartExtent | null {
  const known = values.filter((v): v is number => v !== null);
  if (known.length === 0) {
    return null;
  }
  const base = includeZero ? [...known, 0] : known;
  return { min: Math.min(...base), max: Math.max(...base) };
}

export interface StackSlice {
  readonly from: number;
  readonly to: number;
}

/**
 * Empilha os valores de uma categoria: positivos sobem a partir do zero, negativos descem.
 * Desconhecido devolve `null` na posição e não ocupa espaço (não é empilhado como zero).
 */
export function stackOffsets(values: readonly (number | null)[]): (StackSlice | null)[] {
  let up = 0;
  let down = 0;
  return values.map((value) => {
    if (value === null) {
      return null;
    }
    if (value >= 0) {
      const slice = { from: up, to: up + value };
      up = slice.to;
      return slice;
    }
    const slice = { from: down, to: down + value };
    down = slice.to;
    return slice;
  });
}

/** Domínio de um gráfico empilhado. `matrix[série][categoria]`. */
export function stackedExtent(matrix: readonly (readonly (number | null)[])[], length: number): ChartExtent | null {
  const edges: (number | null)[] = [];
  for (let index = 0; index < length; index++) {
    for (const slice of stackOffsets(matrix.map((row) => row[index] ?? null))) {
      if (slice) {
        edges.push(slice.to);
      }
    }
  }
  return chartExtent(edges, true);
}

const NICE: readonly (readonly [number, bigint])[] = [
  [1, 10n],
  [2, 20n],
  [2.5, 25n],
  [5, 50n],
  [10, 100n],
];

/**
 * Escala com marcas "redondas" (passo 1, 2, 2,5 ou 5 × 10ⁿ) cobrindo `[min, max]`.
 * O passo é montado em unidades inteiras de 0,000001 e cada marca é um múltiplo exato dele.
 * Domínio degenerado (`min === max`) é aberto em um passo para o eixo ter altura.
 */
export function niceScale(min: number, max: number, target = 5): ChartScale {
  const span = max - min || Math.abs(max) || 1;
  const raw = span / Math.max(1, target);
  const exponent = Math.floor(Math.log10(raw));
  const fraction = raw / 10 ** exponent;
  const tenths = (NICE.find(([limit]) => fraction <= limit + 1e-9) ?? NICE[NICE.length - 1])[1];

  // passo = tenths × 10^(exponent − 1); em unidades de 1e-6: tenths × 10^(exponent + 5)
  const power = exponent + 5;
  let stepUnits = power >= 0 ? tenths * 10n ** BigInt(power) : tenths / 10n ** BigInt(-power);
  if (stepUnits < 1n) {
    stepUnits = 1n;
  }
  const step = Number(stepUnits) / 1e6;

  const first = BigInt(Math.floor(min / step + 1e-9));
  let last = BigInt(Math.ceil(max / step - 1e-9));
  if (last <= first) {
    last = first + 1n;
  }

  const ticks: string[] = [];
  for (let k = first; k <= last; k++) {
    ticks.push(decimalFromUnits(k * stepUnits));
  }
  const tickScale = stepUnits % 1_000_000n === 0n ? 0 : stepUnits % 10_000n === 0n ? 2 : 6;
  return { min: Number(first) * step, max: Number(last) * step, ticks, tickScale };
}

/** Projeta `value` do domínio para o intervalo de pixels `[start, end]`. */
export function position(value: number, extent: ChartExtent, start: number, end: number): number {
  const span = extent.max - extent.min;
  if (span === 0) {
    return start;
  }
  return start + ((value - extent.min) / span) * (end - start);
}

/** Índices consecutivos com valor conhecido. Cada trecho vira um segmento; a lacuna quebra a linha. */
export function knownRuns(values: readonly (number | null)[]): number[][] {
  const runs: number[][] = [];
  let current: number[] = [];
  values.forEach((value, index) => {
    if (value === null) {
      if (current.length > 0) {
        runs.push(current);
        current = [];
      }
      return;
    }
    current.push(index);
  });
  if (current.length > 0) {
    runs.push(current);
  }
  return runs;
}

/** De quantos em quantos rótulos do eixo X exibir para não sobrepor (`1` = todos). */
export function labelStep(bandWidth: number, minGap = 56): number {
  return bandWidth <= 0 ? 1 : Math.max(1, Math.ceil(minGap / bandWidth));
}

const COMPACT: readonly (readonly [bigint, string])[] = [
  [10n ** 15n, 'bi'],
  [10n ** 12n, 'mi'],
  [10n ** 9n, 'mil'],
];

/**
 * Rótulo de uma marca do eixo. Com `compact`, abrevia em mil/mi/bi **somente** quando a marca é
 * exata em até 2 casas na unidade abreviada (`1.500.000` → `1,5 mi`); caso contrário mantém o
 * número inteiro, sem arredondar.
 */
export function formatAxisTick(tick: string, tickScale: number, compact = false): string {
  const units = parseDecimal(tick);
  if (units === null) {
    return formatMoney(null);
  }
  if (compact) {
    const abs = units < 0n ? -units : units;
    for (const [threshold, suffix] of COMPACT) {
      const cent = threshold / 100n;
      if (abs >= threshold && abs % cent === 0n) {
        const hundredths = units / cent;
        const scale = hundredths % 100n === 0n ? 0 : hundredths % 10n === 0n ? 1 : 2;
        return `${formatMoney(decimalFromUnits(hundredths * 10_000n), { scale })} ${suffix}`;
      }
    }
  }
  return formatMoney(tick, { scale: tickScale });
}

/** Índice de estilo de série (0 a 5): escada de opacidade primeiro, depois traço e hachura. */
export function styleIndex(seriesIndex: number): number {
  return seriesIndex % 6;
}
