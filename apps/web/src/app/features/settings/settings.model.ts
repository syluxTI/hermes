import { compareDecimal } from '../../ui';

/** Item do catálogo como `GET /settings` devolve. Decimal e texto vêm como string JSON; inteiro, como número. */
export interface Setting {
  key: string;
  value: unknown;
  type: string;
  label: string;
  description: string;
  group: string;
  read_only: boolean;
  default: unknown;
  min: string | null;
  max: string | null;
  is_default: boolean;
  updated_at: string | null;
  updated_by: string | null;
  updated_by_id: string | null;
}

export const FLOOR_KEY = 'reconciliation.review_confidence_floor';
export const AUTO_KEY = 'reconciliation.auto_match_confidence';

const GROUP_LABELS: Readonly<Record<string, string>> = {
  instance: 'Instância',
  reconciliation: 'Conciliação',
  ingestion: 'Importação',
  reports: 'Relatórios',
};

export function groupLabel(group: string): string {
  return GROUP_LABELS[group] ?? group;
}

export interface SettingGroup {
  readonly group: string;
  readonly label: string;
  readonly items: Setting[];
}

/** Agrupa preservando a ordem em que a API devolve grupos e itens (é a ordem de exibição do catálogo). */
export function groupSettings(settings: readonly Setting[]): SettingGroup[] {
  const groups: SettingGroup[] = [];
  const index = new Map<string, SettingGroup>();
  for (const setting of settings) {
    let group = index.get(setting.group);
    if (!group) {
      group = { group: setting.group, label: groupLabel(setting.group), items: [] };
      index.set(setting.group, group);
      groups.push(group);
    }
    group.items.push(setting);
  }
  return groups;
}

/**
 * Texto de um valor do catálogo para o campo de edição. Nunca passa por aritmética: string fica
 * como veio, número JSON usa a própria grafia. `null`/ausente vira vazio.
 */
export function settingText(value: unknown): string {
  if (typeof value === 'string') {
    return value;
  }
  if (typeof value === 'number' && Number.isFinite(value)) {
    return String(value);
  }
  return '';
}

const DECIMAL = /^\d{1,14}(\.\d{1,6})?$/;
const INTEGER = /^\d{1,9}$/;

/** Aceita vírgula como separador decimal na digitação e devolve com ponto, como a API exige. */
export function normalizeDecimalText(text: string): string {
  const trimmed = text.trim();
  return /^\d+,\d+$/.test(trimmed) ? trimmed.replace(',', '.') : trimmed;
}

/** Valor do rascunho na forma que seria enviada (texto), sem validar. */
export function normalizedDraft(setting: Pick<Setting, 'type'>, draft: string): string {
  return setting.type === 'decimal' ? normalizeDecimalText(draft) : draft.trim();
}

/** Validação de tela de um item: tipo e faixa, espelhando `normalize` de `settings.go`. */
export function validateSetting(setting: Pick<Setting, 'type' | 'min' | 'max'>, draft: string): string | null {
  const text = normalizedDraft(setting, draft);
  if (setting.type === 'decimal') {
    if (text === '') {
      return 'Informe um valor decimal.';
    }
    if (!DECIMAL.test(text)) {
      return 'Use um número decimal sem sinal, com no máximo 6 casas (ex.: 0.90).';
    }
    if (setting.min !== null && compareDecimal(text, setting.min) === -1) {
      return `Deve ser no mínimo ${setting.min}.`;
    }
    if (setting.max !== null && compareDecimal(text, setting.max) === 1) {
      return `Deve ser no máximo ${setting.max}.`;
    }
    return null;
  }
  if (setting.type === 'integer') {
    if (text === '') {
      return 'Informe um número inteiro.';
    }
    if (!INTEGER.test(text)) {
      return 'Use um número inteiro, sem casas decimais.';
    }
    const value = Number(text);
    if (setting.min !== null && value < Number(setting.min)) {
      return `Deve ser no mínimo ${setting.min}.`;
    }
    if (setting.max !== null && value > Number(setting.max)) {
      return `Deve ser no máximo ${setting.max}.`;
    }
    return null;
  }
  const length = [...text].length;
  if (setting.min !== null && length < Number(setting.min)) {
    return Number(setting.min) <= 1 && length === 0 ? 'Informe um texto.' : `Use ao menos ${setting.min} caracteres.`;
  }
  if (setting.max !== null && length > Number(setting.max)) {
    return `Use no máximo ${setting.max} caracteres.`;
  }
  return null;
}

/** Faixa aceita, em texto, para exibir junto do campo. */
export function rangeHint(setting: Pick<Setting, 'type' | 'min' | 'max'>): string | null {
  if (setting.min === null && setting.max === null) {
    return null;
  }
  if (setting.type === 'text') {
    return `Entre ${setting.min ?? '0'} e ${setting.max ?? '∞'} caracteres`;
  }
  if (setting.min !== null && setting.max !== null) {
    return `Faixa aceita: ${setting.min} a ${setting.max}`;
  }
  return setting.min !== null ? `Mínimo: ${setting.min}` : `Máximo: ${setting.max}`;
}

/**
 * O item foi modificado? Compara o texto que seria enviado com o texto vigente — a mesma regra do
 * backend, que grava quando o JSON difere (`"0.9"` e `"0.90"` são valores distintos para ele).
 */
export function isModified(setting: Setting, draft: string | undefined): boolean {
  if (draft === undefined || setting.read_only) {
    return false;
  }
  return normalizedDraft(setting, draft) !== settingText(setting.value);
}

/** O valor vigente coincide com o padrão do catálogo? */
export function isAtDefault(setting: Pick<Setting, 'value' | 'default'>): boolean {
  return settingText(setting.value) === settingText(setting.default);
}

export type Drafts = Readonly<Record<string, string>>;

export function initialDrafts(settings: readonly Setting[]): Record<string, string> {
  const drafts: Record<string, string> = {};
  for (const setting of settings) {
    drafts[setting.key] = settingText(setting.value);
  }
  return drafts;
}

export function modifiedSettings(settings: readonly Setting[], drafts: Drafts): Setting[] {
  return settings.filter((setting) => isModified(setting, drafts[setting.key]));
}

function effective(settings: readonly Setting[], drafts: Drafts, key: string): string | null {
  const setting = settings.find((item) => item.key === key);
  if (!setting) {
    return null;
  }
  const draft = drafts[key];
  return draft === undefined ? settingText(setting.value) : normalizedDraft(setting, draft);
}

/**
 * Regra de consistência entre as duas confianças: o piso de revisão precisa ser menor que a
 * confiança de conciliação automática. Só é avaliada quando uma das duas foi modificada (como no
 * backend) e ambas são decimais válidos; o erro vai para as chaves modificadas.
 */
export function consistencyErrors(settings: readonly Setting[], drafts: Drafts): Record<string, string> {
  const touched = [FLOOR_KEY, AUTO_KEY].filter((key) => {
    const setting = settings.find((item) => item.key === key);
    return setting !== undefined && isModified(setting, drafts[key]);
  });
  if (touched.length === 0) {
    return {};
  }
  const floor = effective(settings, drafts, FLOOR_KEY);
  const auto = effective(settings, drafts, AUTO_KEY);
  if (floor === null || auto === null || !DECIMAL.test(floor) || !DECIMAL.test(auto)) {
    return {};
  }
  if (compareDecimal(floor, auto) === -1) {
    return {};
  }
  const message = `O piso de revisão (${floor}) deve ser menor que a confiança de conciliação automática (${auto}).`;
  return Object.fromEntries(touched.map((key) => [key, message]));
}

/** Erros de tela por chave (tipo, faixa e consistência), só para itens modificados. */
export function validateDrafts(settings: readonly Setting[], drafts: Drafts): Record<string, string> {
  const errors: Record<string, string> = {};
  for (const setting of modifiedSettings(settings, drafts)) {
    const error = validateSetting(setting, drafts[setting.key]);
    if (error !== null) {
      errors[setting.key] = error;
    }
  }
  const consistency = consistencyErrors(settings, drafts);
  for (const key of Object.keys(consistency)) {
    errors[key] ??= consistency[key];
  }
  return errors;
}

export interface SettingChange {
  readonly key: string;
  readonly label: string;
  readonly from: string;
  readonly to: string;
}

/** De → para de cada chave modificada, para a confirmação. */
export function pendingChanges(settings: readonly Setting[], drafts: Drafts): SettingChange[] {
  return modifiedSettings(settings, drafts).map((setting) => ({
    key: setting.key,
    label: setting.label,
    from: settingText(setting.value),
    to: normalizedDraft(setting, drafts[setting.key]),
  }));
}

export interface SettingsPatch {
  values: Record<string, string | number>;
  reason: string;
}

/**
 * Corpo do `PATCH /settings`: só as chaves modificadas. Decimal segue como string (a API recusa
 * número), inteiro como número JSON, texto como string. Chame depois de validar.
 */
export function buildPatch(settings: readonly Setting[], drafts: Drafts, reason: string): SettingsPatch {
  const values: Record<string, string | number> = {};
  for (const setting of modifiedSettings(settings, drafts)) {
    const text = normalizedDraft(setting, drafts[setting.key]);
    values[setting.key] = setting.type === 'integer' ? Number(text) : text;
  }
  return { values, reason: reason.trim() };
}

const API_CODES: Readonly<Record<string, string>> = {
  required: 'Campo obrigatório.',
  invalid_type: 'Tipo de valor recusado pelo servidor.',
  invalid_value: 'Valor inválido: use ponto como separador e no máximo 6 casas decimais.',
  out_of_range: 'Valor fora da faixa permitida.',
  read_only: 'Configuração somente leitura.',
  unknown_key: 'Configuração desconhecida pelo servidor.',
  inconsistent: 'Inconsistente: o piso de revisão deve ser menor que a confiança de conciliação automática.',
};

/**
 * Erros por chave a partir do corpo RFC 7807 do PATCH (`errors[].field` é a chave da configuração,
 * ou `reason`/`values`). Código desconhecido aparece como veio.
 */
export function apiErrorsByKey(body: unknown): Record<string, string> {
  const errors = (body as { errors?: unknown } | null | undefined)?.errors;
  const out: Record<string, string> = {};
  if (!Array.isArray(errors)) {
    return out;
  }
  for (const item of errors as { field?: unknown; code?: unknown }[]) {
    if (typeof item?.field === 'string' && typeof item.code === 'string' && !(item.field in out)) {
      out[item.field] = API_CODES[item.code] ?? `Valor recusado (${item.code}).`;
    }
  }
  return out;
}

/** Quem alterou por último. Linha semeada na implantação tem data mas não tem autor. */
export function lastChangeLabel(setting: Pick<Setting, 'updated_at' | 'updated_by'>, formatAt: (value: string) => string): string {
  if (!setting.updated_at) {
    return 'Nunca alterada: vale o padrão do catálogo.';
  }
  return setting.updated_by
    ? `Alterada por ${setting.updated_by} em ${formatAt(setting.updated_at)}.`
    : `Definida em ${formatAt(setting.updated_at)}, sem autor registrado (valor de implantação).`;
}
