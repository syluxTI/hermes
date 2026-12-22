const integerFormat = new Intl.NumberFormat('pt-BR', { maximumFractionDigits: 0 });

/** Contagem inteira em pt-BR (`12.345`). Ausente → travessão; nunca vira zero. */
export function formatCount(value: number | null | undefined, unknown = '—'): string {
  return typeof value === 'number' && Number.isFinite(value) ? integerFormat.format(value) : unknown;
}

const UNITS = ['B', 'KB', 'MB', 'GB', 'TB'];

/** Tamanho de arquivo legível em base 1024 (`1,5 MB`). Ausente ou negativo → travessão. */
export function formatBytes(bytes: number | null | undefined, unknown = '—'): string {
  if (typeof bytes !== 'number' || !Number.isFinite(bytes) || bytes < 0) {
    return unknown;
  }
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < UNITS.length - 1) {
    value /= 1024;
    unit++;
  }
  const digits = unit === 0 || value >= 100 ? 0 : 1;
  return `${value.toFixed(digits).replace('.', ',')} ${UNITS[unit]}`;
}

/** Razão 0..1 (ex.: confiança de OCR vinda como string `"0.9312"`) → `93,1%`. */
export function formatRatio(value: string | number | null | undefined, digits = 1, unknown = '—'): string {
  if (value === null || value === undefined || value === '') {
    return unknown;
  }
  const ratio = typeof value === 'number' ? value : Number(value);
  return Number.isFinite(ratio) ? `${(ratio * 100).toFixed(digits).replace('.', ',')}%` : unknown;
}
