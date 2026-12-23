/**
 * Comparação campo a campo entre o `before` e o `after` de um registro da trilha de auditoria.
 * Função pura: recebe os dois JSON já decodificados e devolve uma linha por campo folha.
 */

export type DiffKind = 'added' | 'removed' | 'changed' | 'unchanged';

export interface DiffRow {
  /** Caminho do campo: `address.city`, `contacts[0].email`. Vazio quando o valor raiz é escalar. */
  readonly path: string;
  readonly kind: DiffKind;
  /** Texto do valor anterior; `null` quando o campo não existia. */
  readonly before: string | null;
  /** Texto do valor novo; `null` quando o campo deixou de existir. */
  readonly after: string | null;
}

export interface DiffSummary {
  readonly added: number;
  readonly removed: number;
  readonly changed: number;
  readonly unchanged: number;
}

type Json = unknown;

function isObject(value: Json): value is Record<string, Json> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isContainer(value: Json): value is Record<string, Json> | Json[] {
  return typeof value === 'object' && value !== null;
}

function isEmptyContainer(value: Json): boolean {
  return Array.isArray(value) ? value.length === 0 : isObject(value) && Object.keys(value).length === 0;
}

/** Texto de exibição de um valor folha. String vai como está; o resto, na grafia JSON. */
export function formatDiffValue(value: Json): string {
  if (typeof value === 'string') {
    return value === '' ? '""' : value;
  }
  if (value === undefined) {
    return '';
  }
  return JSON.stringify(value);
}

function join(path: string, key: string | number): string {
  if (typeof key === 'number') {
    return `${path}[${key}]`;
  }
  return path === '' ? key : `${path}.${key}`;
}

function deepEqual(a: Json, b: Json): boolean {
  if (a === b) {
    return true;
  }
  if (Array.isArray(a) && Array.isArray(b)) {
    return a.length === b.length && a.every((item, index) => deepEqual(item, b[index]));
  }
  if (isObject(a) && isObject(b)) {
    const keys = Object.keys(a);
    return keys.length === Object.keys(b).length && keys.every((key) => key in b && deepEqual(a[key], b[key]));
  }
  return false;
}

/** Uma linha por folha de um lado só (campo que só existe antes, ou só depois). */
function expand(path: string, value: Json, kind: 'added' | 'removed', out: DiffRow[]): void {
  if (isContainer(value) && !isEmptyContainer(value)) {
    if (Array.isArray(value)) {
      value.forEach((item, index) => expand(join(path, index), item, kind, out));
    } else {
      for (const key of Object.keys(value)) {
        expand(join(path, key), value[key], kind, out);
      }
    }
    return;
  }
  const text = formatDiffValue(value);
  out.push(kind === 'added' ? { path, kind, before: null, after: text } : { path, kind, before: text, after: null });
}

function walk(path: string, before: Json, after: Json, hasBefore: boolean, hasAfter: boolean, out: DiffRow[]): void {
  if (!hasBefore && !hasAfter) {
    return;
  }
  if (!hasBefore) {
    expand(path, after, 'added', out);
    return;
  }
  if (!hasAfter) {
    expand(path, before, 'removed', out);
    return;
  }
  if (isObject(before) && isObject(after)) {
    const keys = [...Object.keys(before), ...Object.keys(after).filter((key) => !(key in before))];
    if (keys.length === 0) {
      out.push({ path, kind: 'unchanged', before: '{}', after: '{}' });
    }
    for (const key of keys) {
      walk(join(path, key), before[key], after[key], key in before, key in after, out);
    }
    return;
  }
  if (Array.isArray(before) && Array.isArray(after)) {
    const length = Math.max(before.length, after.length);
    if (length === 0) {
      out.push({ path, kind: 'unchanged', before: '[]', after: '[]' });
    }
    // Arrays são comparados posição a posição: inserir no meio aparece como alteração das posições seguintes.
    for (let index = 0; index < length; index++) {
      walk(join(path, index), before[index], after[index], index < before.length, index < after.length, out);
    }
    return;
  }
  out.push({
    path,
    kind: deepEqual(before, after) ? 'unchanged' : 'changed',
    before: formatDiffValue(before),
    after: formatDiffValue(after),
  });
}

/**
 * Diferença entre dois valores JSON. `null`/`undefined` na raiz significa "não havia registro"
 * (criação quando falta o `before`, exclusão quando falta o `after`); `null` dentro do documento é
 * um valor como outro qualquer: `{a: null}` → `{a: 1}` é alteração, e `{a: null}` → `{}` é remoção.
 */
export function diffValues(before: Json, after: Json): DiffRow[] {
  const out: DiffRow[] = [];
  walk('', before, after, before !== null && before !== undefined, after !== null && after !== undefined, out);
  return out;
}

export function summarizeDiff(rows: readonly DiffRow[]): DiffSummary {
  const summary = { added: 0, removed: 0, changed: 0, unchanged: 0 };
  for (const row of rows) {
    summary[row.kind]++;
  }
  return summary;
}

export function changedOnly(rows: readonly DiffRow[]): DiffRow[] {
  return rows.filter((row) => row.kind !== 'unchanged');
}

const KIND_LABELS: Readonly<Record<DiffKind, string>> = {
  added: 'adicionado',
  removed: 'removido',
  changed: 'alterado',
  unchanged: 'igual',
};

export function diffKindLabel(kind: DiffKind): string {
  return KIND_LABELS[kind];
}
