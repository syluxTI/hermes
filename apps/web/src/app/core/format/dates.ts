/**
 * Datas para exibição e envio. O produto opera no fuso `America/Sao_Paulo`: instantes (RFC 3339,
 * UTC) são convertidos para ele ao exibir; datas civis (`AAAA-MM-DD`) não têm fuso e são
 * reformatadas como texto, sem passar por `Date` (evita o deslocamento de um dia).
 */

export const APP_TIME_ZONE = 'America/Sao_Paulo';

const CIVIL = /^(\d{4})-(\d{2})-(\d{2})$/;
const MONTH = /^(\d{4})-(\d{2})$/;
const MONTHS = ['jan', 'fev', 'mar', 'abr', 'mai', 'jun', 'jul', 'ago', 'set', 'out', 'nov', 'dez'];

const dateFormat = new Intl.DateTimeFormat('pt-BR', {
  timeZone: APP_TIME_ZONE,
  day: '2-digit',
  month: '2-digit',
  year: 'numeric',
});

const dateTimeFormat = new Intl.DateTimeFormat('pt-BR', {
  timeZone: APP_TIME_ZONE,
  day: '2-digit',
  month: '2-digit',
  year: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
  hourCycle: 'h23',
});

const timeFormat = new Intl.DateTimeFormat('pt-BR', {
  timeZone: APP_TIME_ZONE,
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hourCycle: 'h23',
});

const civilParts = new Intl.DateTimeFormat('en-CA', {
  timeZone: APP_TIME_ZONE,
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
});

export type DateInput = string | Date | null | undefined;

function toDate(value: DateInput): Date | null {
  if (value === null || value === undefined || value === '') {
    return null;
  }
  const date = value instanceof Date ? value : new Date(value);
  return Number.isNaN(date.getTime()) ? null : date;
}

/** `true` para uma data civil real no formato `AAAA-MM-DD` (rejeita 2026-02-30). */
export function isCivilDate(value: string | null | undefined): value is string {
  const match = typeof value === 'string' ? CIVIL.exec(value) : null;
  if (!match) {
    return false;
  }
  const [year, month, day] = [Number(match[1]), Number(match[2]), Number(match[3])];
  const probe = new Date(Date.UTC(year, month - 1, day));
  return probe.getUTCFullYear() === year && probe.getUTCMonth() === month - 1 && probe.getUTCDate() === day;
}

/** `dd/mm/aaaa`. Aceita data civil ou instante RFC 3339. Ausente ou inválido → travessão. */
export function formatDate(value: DateInput, unknown = '—'): string {
  if (typeof value === 'string') {
    const match = CIVIL.exec(value);
    if (match) {
      return `${match[3]}/${match[2]}/${match[1]}`;
    }
  }
  const date = toDate(value);
  return date ? dateFormat.format(date) : unknown;
}

/** `dd/mm/aaaa hh:mm` no fuso de São Paulo. */
export function formatDateTime(value: DateInput, unknown = '—'): string {
  const date = toDate(value);
  return date ? dateTimeFormat.format(date).replace(',', '') : unknown;
}

/** `hh:mm:ss` no fuso de São Paulo (linhas de log). */
export function formatTime(value: DateInput, unknown = '—'): string {
  const date = toDate(value);
  return date ? timeFormat.format(date) : unknown;
}

/** Competência `AAAA-MM` (ou data civil) → `nov/2026`, para eixos e rótulos. */
export function formatMonth(value: string | null | undefined, unknown = '—'): string {
  const match = typeof value === 'string' ? (MONTH.exec(value) ?? CIVIL.exec(value)) : null;
  if (!match) {
    return unknown;
  }
  const index = Number(match[2]) - 1;
  return index >= 0 && index < 12 ? `${MONTHS[index]}/${match[1]}` : unknown;
}

/**
 * Tempo relativo curto: `agora`, `há 3 min`, `há 2 h`, `há 5 dias`, `em 4 min`. Acima de 30 dias
 * devolve a data absoluta. `now` é injetável para teste.
 */
export function formatRelative(value: DateInput, now: Date = new Date(), unknown = '—'): string {
  const date = toDate(value);
  if (!date) {
    return unknown;
  }
  const diff = now.getTime() - date.getTime();
  const past = diff >= 0;
  const seconds = Math.floor(Math.abs(diff) / 1000);
  if (seconds < 45) {
    return 'agora';
  }
  const wrap = (amount: string): string => (past ? `há ${amount}` : `em ${amount}`);
  const minutes = Math.max(1, Math.floor(seconds / 60));
  if (minutes < 60) {
    return wrap(`${minutes} min`);
  }
  const hours = Math.floor(minutes / 60);
  if (hours < 24) {
    return wrap(`${hours} h`);
  }
  const days = Math.floor(hours / 24);
  if (days <= 30) {
    return wrap(days === 1 ? '1 dia' : `${days} dias`);
  }
  return formatDate(date);
}

/** Instante → data civil `AAAA-MM-DD` no fuso de São Paulo (formato de envio à API). */
export function toCivilDate(value: Date): string {
  return civilParts.format(value);
}

/** Hoje, em São Paulo, como `AAAA-MM-DD`. */
export function todayCivil(now: Date = new Date()): string {
  return toCivilDate(now);
}

/** Soma dias a uma data civil, em aritmética de calendário pura. `null` se a entrada é inválida. */
export function addCivilDays(value: string, days: number): string | null {
  if (!isCivilDate(value)) {
    return null;
  }
  const [year, month, day] = value.split('-').map(Number);
  const date = new Date(Date.UTC(year, month - 1, day + days));
  return date.toISOString().slice(0, 10);
}
