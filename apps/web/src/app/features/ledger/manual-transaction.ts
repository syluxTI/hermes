/**
 * Lançamento manual (`POST /transactions`) e edição de classificação (`PATCH /transactions/:id`):
 * validação de tela e montagem do corpo. Funções puras.
 */
import { APP_TIME_ZONE, absDecimal, compareDecimal, isCivilDate, subDecimal } from '../../ui';
import { Transaction } from './ledger.models';

export interface ManualTransactionForm {
  company_id: string;
  financial_account_id: string;
  direction: string;
  kind: string;
  status: string;
  /** String decimal; `null` = campo vazio. */
  gross_amount: string | null;
  net_amount: string | null;
  fee_amount: string | null;
  tax_amount: string | null;
  discount_amount: string | null;
  currency: string;
  /** Data e hora locais de São Paulo, como o `datetime-local` entrega (`AAAA-MM-DDTHH:mm`). */
  occurred_at: string;
  settled_at: string;
  competence_date: string;
  counterparty_name: string;
  counterparty_tax_id: string;
  description: string;
  installment_number: string;
  installment_total: string;
  external_reference: string;
  justification: string;
}

export function emptyManualForm(): ManualTransactionForm {
  return {
    company_id: '',
    financial_account_id: '',
    direction: '',
    kind: 'other',
    status: 'pending',
    gross_amount: null,
    net_amount: null,
    fee_amount: null,
    tax_amount: null,
    discount_amount: null,
    currency: 'BRL',
    occurred_at: '',
    settled_at: '',
    competence_date: '',
    counterparty_name: '',
    counterparty_tax_id: '',
    description: '',
    installment_number: '',
    installment_total: '',
    external_reference: '',
    justification: '',
  };
}

const LOCAL_DATETIME = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?$/;

const zoneParts = new Intl.DateTimeFormat('en-CA', {
  timeZone: APP_TIME_ZONE,
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hourCycle: 'h23',
});

function wallClockAsUtc(instant: number): number {
  const parts: Record<string, number> = {};
  for (const part of zoneParts.formatToParts(new Date(instant))) {
    if (part.type !== 'literal') {
      parts[part.type] = Number(part.value);
    }
  }
  return Date.UTC(parts['year'], parts['month'] - 1, parts['day'], parts['hour'], parts['minute'], parts['second']);
}

/**
 * Data e hora digitadas no fuso da instância (São Paulo) → instante RFC 3339 em UTC.
 * O deslocamento é o do fuso naquela data, não o do navegador de quem digita.
 */
export function localToInstant(local: string): string | null {
  const match = LOCAL_DATETIME.exec(local.trim());
  if (!match) {
    return null;
  }
  const [year, month, day, hour, minute, second] = [1, 2, 3, 4, 5, 6].map((i) => Number(match[i] ?? '0'));
  const wall = Date.UTC(year, month - 1, day, hour, minute, second);
  if (Number.isNaN(wall) || new Date(wall).getUTCDate() !== day || hour > 23 || minute > 59 || second > 59) {
    return null;
  }
  const offset = wallClockAsUtc(wall) - wall;
  let instant = wall - offset;
  // Segunda passada: perto de uma mudança de horário o deslocamento do palpite pode não ser o do instante real.
  instant = wall - (wallClockAsUtc(instant) - instant);
  return new Date(instant).toISOString().replace('.000Z', 'Z');
}

function positiveInt(text: string): number | null | undefined {
  const trimmed = text.trim();
  if (trimmed === '') {
    return null;
  }
  if (!/^\d{1,4}$/.test(trimmed) || Number(trimmed) < 1) {
    return undefined;
  }
  return Number(trimmed);
}

/** Tolerância da identidade líquido = bruto − taxas − impostos − descontos (a mesma do backend). */
export const IDENTITY_TOLERANCE = '0.010000';

export interface IdentityCheck {
  /** Líquido esperado a partir dos demais valores; `null` se algum componente é desconhecido. */
  readonly expectedNet: string | null;
  readonly difference: string | null;
  readonly mismatch: boolean;
}

/**
 * Confere a identidade BR-004 só quando líquido, taxa, imposto e desconto foram todos informados —
 * com qualquer um desconhecido não há o que conferir, e nada é presumido como zero.
 */
export function checkIdentity(form: Pick<ManualTransactionForm, 'gross_amount' | 'net_amount' | 'fee_amount' | 'tax_amount' | 'discount_amount'>): IdentityCheck {
  const expectedNet = subDecimal(subDecimal(subDecimal(form.gross_amount, form.fee_amount), form.tax_amount), form.discount_amount);
  const difference = subDecimal(form.net_amount, expectedNet);
  return {
    expectedNet,
    difference,
    mismatch: difference !== null && compareDecimal(absDecimal(difference), IDENTITY_TOLERANCE) === 1,
  };
}

export type FormErrors = Record<string, string>;

/** Validação de tela do lançamento manual. O backend continua sendo a autoridade. */
export function validateManual(form: ManualTransactionForm): FormErrors {
  const errors: FormErrors = {};
  if (form.company_id === '') {
    errors['company_id'] = 'Escolha a empresa.';
  }
  if (form.direction !== 'inflow' && form.direction !== 'outflow') {
    errors['direction'] = 'Escolha se é entrada ou saída.';
  }
  if (form.gross_amount === null) {
    errors['gross_amount'] = 'Informe o valor bruto.';
  }
  if (!/^[A-Z]{3}$/.test(form.currency.trim())) {
    errors['currency'] = 'Use o código de três letras da moeda (ex.: BRL).';
  }
  if (form.occurred_at.trim() === '') {
    errors['occurred_at'] = 'Informe a data e a hora da ocorrência.';
  } else if (localToInstant(form.occurred_at) === null) {
    errors['occurred_at'] = 'Data e hora inválidas.';
  }
  if (form.settled_at.trim() !== '' && localToInstant(form.settled_at) === null) {
    errors['settled_at'] = 'Data e hora inválidas.';
  }
  if (form.competence_date.trim() !== '' && !isCivilDate(form.competence_date.trim())) {
    errors['competence_date'] = 'Data inválida.';
  }
  const number = positiveInt(form.installment_number);
  const total = positiveInt(form.installment_total);
  if (number === undefined) {
    errors['installment_number'] = 'Use um número inteiro a partir de 1.';
  }
  if (total === undefined) {
    errors['installment_total'] = 'Use um número inteiro a partir de 1.';
  } else if (total !== null && number === null) {
    errors['installment_total'] = 'O total de parcelas exige o número da parcela.';
  } else if (typeof total === 'number' && typeof number === 'number' && total < number) {
    errors['installment_total'] = 'O total não pode ser menor que o número da parcela.';
  }
  if (form.justification.trim() === '') {
    errors['justification'] = 'A justificativa é obrigatória em lançamento manual.';
  } else if (form.justification.trim().length > 1000) {
    errors['justification'] = 'A justificativa deve ter no máximo 1000 caracteres.';
  }
  const identity = checkIdentity(form);
  if (identity.mismatch) {
    errors['net_amount'] =
      'Os valores não fecham: o líquido deve ser igual a bruto − taxas − impostos − descontos. ' +
      'Corrija os valores ou deixe em branco o que for desconhecido.';
  }
  return errors;
}

function putText(body: Record<string, unknown>, key: string, text: string): void {
  const trimmed = text.trim();
  if (trimmed !== '') {
    body[key] = trimmed;
  }
}

/**
 * Corpo de `POST /transactions`. Campo opcional vazio fica **ausente** (desconhecido): nunca vai
 * `"0"` nem texto vazio. Valores seguem como string decimal, do jeito que o campo de dinheiro entrega.
 * A mesma entrada gera sempre o mesmo corpo — é o que faz a chave de idempotência valer no reenvio.
 */
export function buildManualBody(form: ManualTransactionForm): Record<string, unknown> {
  const body: Record<string, unknown> = {
    company_id: form.company_id,
    direction: form.direction,
    kind: form.kind || 'other',
    status: form.status || 'pending',
    gross_amount: form.gross_amount,
    currency: form.currency.trim().toUpperCase(),
    occurred_at: localToInstant(form.occurred_at),
    description: form.description.trim(),
    justification: form.justification.trim(),
  };
  putText(body, 'financial_account_id', form.financial_account_id);
  for (const key of ['net_amount', 'fee_amount', 'tax_amount', 'discount_amount'] as const) {
    if (form[key] !== null) {
      body[key] = form[key];
    }
  }
  const settled = form.settled_at.trim() === '' ? null : localToInstant(form.settled_at);
  if (settled !== null) {
    body['settled_at'] = settled;
  }
  putText(body, 'competence_date', form.competence_date);
  putText(body, 'counterparty_name', form.counterparty_name);
  putText(body, 'counterparty_tax_id', form.counterparty_tax_id);
  putText(body, 'external_reference', form.external_reference);
  const number = positiveInt(form.installment_number);
  const total = positiveInt(form.installment_total);
  if (typeof number === 'number') {
    body['installment_number'] = number;
  }
  if (typeof total === 'number') {
    body['installment_total'] = total;
  }
  return body;
}

export interface IdempotencySession {
  /** Chave da operação em curso: a mesma em todo reenvio até a confirmação de sucesso. */
  current(): string;
  /** Chame só depois de o servidor confirmar o registro: a próxima operação é outra, com outra chave. */
  complete(): void;
}

/**
 * Política da chave de idempotência do lançamento manual: nasce quando o formulário abre, é
 * reutilizada em todo reenvio (falha de rede, erro de validação, clique repetido) e só é trocada
 * depois de um sucesso confirmado. Assim uma resposta perdida nunca vira lançamento em dobro.
 */
export function idempotencySession(generate: () => string): IdempotencySession {
  let key = generate();
  return {
    current: () => key,
    complete: () => {
      key = generate();
    },
  };
}

export interface ClassificationForm {
  kind: string;
  status: string;
  competence_date: string;
  description: string;
  counterparty_name: string;
  counterparty_tax_id: string;
  external_reference: string;
  installment_number: string;
  installment_total: string;
  financial_account_id: string;
  reason: string;
}

export function classificationOf(t: Transaction): ClassificationForm {
  return {
    kind: t.kind,
    status: t.status,
    competence_date: t.competence_date,
    description: t.description,
    counterparty_name: t.counterparty_name ?? '',
    counterparty_tax_id: t.counterparty_tax_id ?? '',
    external_reference: t.external_reference ?? '',
    installment_number: t.installment_number === null ? '' : String(t.installment_number),
    installment_total: t.installment_total === null ? '' : String(t.installment_total),
    financial_account_id: t.financial_account_id ?? '',
    reason: '',
  };
}

export function validateClassification(form: ClassificationForm, original: Transaction): FormErrors {
  const errors: FormErrors = {};
  if (form.competence_date.trim() === '' || !isCivilDate(form.competence_date.trim())) {
    errors['competence_date'] = 'Informe uma data de competência válida.';
  }
  const number = positiveInt(form.installment_number);
  const total = positiveInt(form.installment_total);
  if (number === undefined) {
    errors['installment_number'] = 'Use um número inteiro a partir de 1.';
  }
  if (total === undefined) {
    errors['installment_total'] = 'Use um número inteiro a partir de 1.';
  } else if (total !== null && number === null) {
    errors['installment_total'] = 'O total de parcelas exige o número da parcela.';
  } else if (typeof total === 'number' && typeof number === 'number' && total < number) {
    errors['installment_total'] = 'O total não pode ser menor que o número da parcela.';
  }
  if (form.reason.trim() === '') {
    errors['reason'] = 'Informe o motivo da alteração.';
  }
  if (Object.keys(errors).length === 0 && Object.keys(classificationChanges(form, original)).length === 0) {
    errors['reason'] = 'Nenhum campo foi alterado.';
  }
  return errors;
}

/**
 * Só os campos de classificação que mudaram. Texto e parcela esvaziados vão como `null` (limpar).
 * Valores, moeda, sentido e datas de ocorrência não existem aqui: o PATCH os recusa como imutáveis.
 */
export function classificationChanges(form: ClassificationForm, original: Transaction): Record<string, unknown> {
  const before = classificationOf(original);
  const out: Record<string, unknown> = {};
  for (const key of ['kind', 'status', 'competence_date', 'description'] as const) {
    if (form[key].trim() !== before[key].trim()) {
      out[key] = form[key].trim();
    }
  }
  for (const key of ['counterparty_name', 'counterparty_tax_id', 'external_reference', 'financial_account_id'] as const) {
    if (form[key].trim() !== before[key].trim()) {
      out[key] = form[key].trim() === '' ? null : form[key].trim();
    }
  }
  for (const key of ['installment_number', 'installment_total'] as const) {
    if (form[key].trim() !== before[key].trim()) {
      const value = positiveInt(form[key]);
      out[key] = typeof value === 'number' ? value : null;
    }
  }
  return out;
}

export function buildPatchBody(form: ClassificationForm, original: Transaction): Record<string, unknown> {
  return { ...classificationChanges(form, original), reason: form.reason.trim() };
}

const CODE_MESSAGES: Readonly<Record<string, string>> = {
  inconsistent_installments: 'Parcelas incoerentes: o total exige o número da parcela e não pode ser menor que ele.',
  must_be_decimal_string: 'O valor precisa ser um decimal em texto.',
  must_be_string: 'O valor precisa ser texto.',
  unknown_field: 'Campo não aceito pela API.',
  immutable: 'Campo imutável: não pode ser alterado depois do lançamento.',
};

/**
 * Erros por campo de uma resposta 422 do razão, com os códigos próprios do domínio explicados.
 * `identity_mismatch` usa o `detail` do backend, que traz o líquido esperado e a diferença.
 * `fallback` são as mensagens genéricas de `problemOf(error).fields`.
 */
export function ledgerFieldErrors(error: unknown, detail: string, fallback: Readonly<Record<string, string>>): FormErrors {
  const out: FormErrors = { ...fallback };
  const body = (error as { error?: { errors?: unknown } } | null)?.error;
  const items = Array.isArray(body?.errors) ? (body.errors as { field?: unknown; code?: unknown }[]) : [];
  for (const item of items) {
    if (typeof item.field !== 'string' || typeof item.code !== 'string') {
      continue;
    }
    if (item.code === 'identity_mismatch') {
      out[item.field] = detail;
    } else if (item.code in CODE_MESSAGES) {
      out[item.field] = CODE_MESSAGES[item.code];
    }
  }
  return out;
}
