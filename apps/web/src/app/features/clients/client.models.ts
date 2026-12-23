import { ApiProblem } from '../../core/api';
import { AccentState, HxOption, isValidCnpj } from '../../ui';
import { charCount, directionLabel, optionalText } from './shared';

/** Contratos de `services/api/internal/tenancy` (clients.go, overview.go, validate.go). */

export interface Contact {
  name: string;
  role: string | null;
  email: string | null;
  phone: string | null;
}

export interface Client {
  id: string;
  legal_name: string;
  trade_name: string | null;
  tax_id: string;
  status: string;
  onboarded_at: string | null;
  contacts: Contact[];
  notes: string | null;
  created_at: string;
  updated_at: string;
}

export interface KeyCount {
  key: string;
  count: number;
}

export interface TransactionTotal {
  currency: string;
  direction: string;
  status: string;
  count: number;
  gross_amount: string;
}

export interface MovementTotal {
  currency: string;
  direction: string;
  count: number;
  amount: string;
}

export interface ClientOverview {
  client: Client;
  companies: { total: number; by_status: KeyCount[] };
  financial_accounts: { total: number; by_kind: KeyCount[] };
  ingestions: { total: number; by_status: KeyCount[] };
  transactions: {
    count: number;
    first_occurred_at: string | null;
    last_occurred_at: string | null;
    totals: TransactionTotal[];
  };
  movements: {
    count: number;
    first_occurred_at: string | null;
    last_occurred_at: string | null;
    totals: MovementTotal[];
  };
}

const CLIENT_STATUS: Readonly<Record<string, { label: string; state: AccentState }>> = {
  active: { label: 'Ativo', state: 'ok' },
  onboarding: { label: 'Em implantação', state: 'cold' },
  suspended: { label: 'Suspenso', state: 'warn' },
  archived: { label: 'Arquivado', state: 'neutral' },
};

export const CLIENT_STATUS_OPTIONS: readonly HxOption[] = Object.entries(CLIENT_STATUS).map(([value, item]) => ({
  value,
  label: item.label,
}));

export function clientStatusLabel(status: string): string {
  return CLIENT_STATUS[status]?.label ?? status;
}

export function clientStatusState(status: string): AccentState {
  return CLIENT_STATUS[status]?.state ?? 'neutral';
}

const TRANSACTION_STATUS: Readonly<Record<string, string>> = {
  pending: 'Pendente',
  settled: 'Liquidada',
  canceled: 'Cancelada',
  refunded: 'Reembolsada',
  disputed: 'Contestada',
};

export function transactionStatusLabel(status: string): string {
  return TRANSACTION_STATUS[status] ?? status;
}

const INGESTION_STATUS: Readonly<Record<string, string>> = {
  uploaded: 'Enviada',
  parsing: 'Em leitura',
  awaiting_mapping: 'Aguardando mapeamento',
  validating: 'Em validação',
  staged: 'Pronta para importar',
  imported: 'Importada',
  rejected: 'Rejeitada',
  failed: 'Falhou',
  discarded: 'Descartada',
};

export function ingestionStatusLabel(status: string): string {
  return INGESTION_STATUS[status] ?? status;
}

/* ---------- Formulário ---------- */

export interface ContactDraft {
  name: string;
  role: string;
  email: string;
  phone: string;
}

export interface ClientDraft {
  legalName: string;
  tradeName: string;
  taxId: string;
  contacts: readonly ContactDraft[];
  notes: string;
}

export const MAX_CONTACTS = 50;

export function clientDraftOf(client: Client): ClientDraft {
  return {
    legalName: client.legal_name,
    tradeName: client.trade_name ?? '',
    taxId: client.tax_id,
    contacts: client.contacts.map((c) => ({
      name: c.name,
      role: c.role ?? '',
      email: c.email ?? '',
      phone: c.phone ?? '',
    })),
    notes: client.notes ?? '',
  };
}

function isBlankContact(contact: ContactDraft): boolean {
  return [contact.name, contact.role, contact.email, contact.phone].every((text) => text.trim() === '');
}

/** Mesma regra do backend: de 8 a 15 dígitos; aceita `+` inicial, espaço, parênteses, hífen e ponto. */
export function isValidPhone(value: string): boolean {
  if (!/^\+?[0-9 ().-]*$/.test(value)) {
    return false;
  }
  const digits = value.replace(/\D/g, '').length;
  return digits >= 8 && digits <= 15;
}

const EMAIL = /^[^\s@<>(),;:"]+@[^\s@<>(),;:"]+\.[^\s@<>(),;:"]+$/;

/**
 * Validação de tela, com as mesmas chaves de campo que a API usa em `errors[].field`
 * (`legal_name`, `tax_id`, `contacts[0].email`…). Linha de contato totalmente vazia é ignorada.
 */
export function clientDraftErrors(draft: ClientDraft, editing: boolean): Record<string, string> {
  const errors: Record<string, string> = {};
  const legalName = draft.legalName.trim();
  if (legalName === '') {
    errors['legal_name'] = 'Informe a razão social.';
  } else if (charCount(legalName) > 300) {
    errors['legal_name'] = 'A razão social aceita até 300 caracteres.';
  }
  if (!editing) {
    if (draft.taxId === '') {
      errors['tax_id'] = 'Informe o CNPJ.';
    } else if (!isValidCnpj(draft.taxId)) {
      errors['tax_id'] = 'CNPJ inválido.';
    }
  }
  const contacts = draft.contacts.filter((c) => !isBlankContact(c));
  if (contacts.length > MAX_CONTACTS) {
    errors['contacts'] = `São aceitos no máximo ${MAX_CONTACTS} contatos.`;
  }
  draft.contacts.forEach((contact, index) => {
    if (isBlankContact(contact)) {
      return;
    }
    const field = `contacts[${index}]`;
    const name = contact.name.trim();
    if (name === '') {
      errors[`${field}.name`] = 'Informe o nome do contato.';
    } else if (charCount(name) > 200) {
      errors[`${field}.name`] = 'O nome aceita até 200 caracteres.';
    }
    if (charCount(contact.role.trim()) > 120) {
      errors[`${field}.role`] = 'A função aceita até 120 caracteres.';
    }
    const email = contact.email.trim();
    if (email !== '' && (!EMAIL.test(email) || email.length > 254)) {
      errors[`${field}.email`] = 'E-mail inválido.';
    }
    const phone = contact.phone.trim();
    if (phone !== '' && !isValidPhone(phone)) {
      errors[`${field}.phone`] = 'O telefone deve ter de 8 a 15 dígitos.';
    }
  });
  return errors;
}

function contactsBody(drafts: readonly ContactDraft[]): Contact[] {
  return drafts
    .filter((c) => !isBlankContact(c))
    .map((c) => ({
      name: c.name.trim(),
      role: optionalText(c.role),
      email: optionalText(c.email),
      phone: optionalText(c.phone),
    }));
}

/**
 * A API devolve os erros de contato pelo índice do corpo enviado, que não conta as linhas vazias
 * descartadas. Devolve, para cada linha do formulário, o índice correspondente no corpo (ou `null`).
 */
export function contactBodyIndexes(drafts: readonly ContactDraft[]): (number | null)[] {
  let next = 0;
  return drafts.map((c) => (isBlankContact(c) ? null : next++));
}

export interface ClientCreateBody {
  legal_name: string;
  trade_name: string | null;
  tax_id: string;
  contacts: Contact[];
  notes: string | null;
}

export function clientCreateBody(draft: ClientDraft): ClientCreateBody {
  return {
    legal_name: draft.legalName.trim(),
    trade_name: optionalText(draft.tradeName),
    tax_id: draft.taxId,
    contacts: contactsBody(draft.contacts),
    notes: optionalText(draft.notes),
  };
}

export type ClientPatchBody = Partial<Omit<ClientCreateBody, 'tax_id'>>;

/**
 * Corpo do PATCH: só o que mudou. Campo opcional esvaziado vai como `null` (limpa no servidor).
 * O CNPJ do cliente é imutável e nunca é enviado.
 */
export function clientPatchBody(original: Client, draft: ClientDraft): ClientPatchBody {
  const next = clientCreateBody(draft);
  const patch: ClientPatchBody = {};
  if (next.legal_name !== original.legal_name) {
    patch.legal_name = next.legal_name;
  }
  if (next.trade_name !== original.trade_name) {
    patch.trade_name = next.trade_name;
  }
  if (next.notes !== original.notes) {
    patch.notes = next.notes;
  }
  const same =
    next.contacts.length === original.contacts.length &&
    next.contacts.every((c, i) => {
      const o = original.contacts[i];
      // A API guarda o e-mail em minúsculas; a caixa não conta como alteração.
      return (
        c.name === o.name &&
        c.role === o.role &&
        (c.email?.toLowerCase() ?? null) === o.email &&
        c.phone === o.phone
      );
    });
  if (!same) {
    patch.contacts = next.contacts;
  }
  return patch;
}

/* ---------- Erros de escrita ---------- */

export interface WriteFailure {
  /** Mensagens por campo, prontas para o formulário. */
  readonly fields: Readonly<Record<string, string>>;
  /** Mensagem geral; `null` quando os campos já dizem tudo. */
  readonly message: string | null;
}

export const DUPLICATE_TAX_ID =
  'Já existe um cadastro ativo com este CNPJ. Localize o cadastro existente em vez de criar outro.';

export const RESTRICTED_SCOPE =
  'Seu acesso é restrito a uma carteira de clientes. A política de isolamento do banco só permite criar, ' +
  'alterar ou excluir cliente a quem tem acesso irrestrito à carteira. Peça a alteração a um administrador.';

/** Traduz a falha de escrita em cliente/empresa para o que a pessoa precisa saber. */
export function writeFailure(problem: ApiProblem, unrestrictedScope: boolean): WriteFailure {
  if (problem.status === 409) {
    return { fields: { tax_id: DUPLICATE_TAX_ID }, message: null };
  }
  if (problem.status === 403) {
    return { fields: {}, message: unrestrictedScope ? problem.detail : RESTRICTED_SCOPE };
  }
  if (Object.keys(problem.fields).length > 0) {
    return { fields: problem.fields, message: 'Revise os campos destacados.' };
  }
  return { fields: {}, message: problem.detail };
}

/* ---------- Visão 360° ---------- */

export interface TotalRow {
  readonly key: string;
  readonly currency: string;
  readonly direction: string;
  readonly directionLabel: string;
  readonly status: string | null;
  readonly statusLabel: string | null;
  readonly count: number;
  /** String decimal exatamente como a API devolveu. */
  readonly amount: string;
}

/**
 * Uma linha por (moeda, sentido, situação), exatamente como a API devolve. Nada é somado aqui:
 * moedas e situações diferentes não cabem num número único (BR-002).
 */
export function transactionTotalRows(totals: readonly TransactionTotal[]): TotalRow[] {
  return totals.map((t) => ({
    key: `${t.currency}|${t.direction}|${t.status}`,
    currency: t.currency,
    direction: t.direction,
    directionLabel: directionLabel(t.direction),
    status: t.status,
    statusLabel: transactionStatusLabel(t.status),
    count: t.count,
    amount: t.gross_amount,
  }));
}

/** Uma linha por (moeda, sentido), como a API devolve. */
export function movementTotalRows(totals: readonly MovementTotal[]): TotalRow[] {
  return totals.map((t) => ({
    key: `${t.currency}|${t.direction}`,
    currency: t.currency,
    direction: t.direction,
    directionLabel: directionLabel(t.direction),
    status: null,
    statusLabel: null,
    count: t.count,
    amount: t.amount,
  }));
}

export interface ClientDimension {
  readonly label: string;
  readonly route: string;
  readonly linkLabel: string;
  readonly permission: string;
  readonly params: Readonly<Record<string, string>>;
  readonly note: string;
  readonly caveat: string | null;
}

export const CLIENT_DIMENSIONS: readonly ClientDimension[] = [
  {
    label: 'Integrações',
    route: '/integracoes',
    linkLabel: 'Ver integrações',
    permission: 'integrations.read',
    params: {},
    note: 'Conexões com bancos, gateways e adquirentes, com o estado de cada uma.',
    caveat: null,
  },
  {
    label: 'Auditorias',
    route: '/auditorias',
    linkLabel: 'Ver auditorias',
    permission: 'audits.read',
    params: {},
    note: 'Auditorias do cliente, com estado, período e totais por moeda.',
    caveat: null,
  },
  {
    label: 'Ocorrências',
    route: '/auditorias',
    linkLabel: 'Ver ocorrências',
    permission: 'audits.read',
    params: {},
    note: 'Achados e contestações ficam na tela de auditorias.',
    caveat:
      'A lista de achados é por auditoria: escolha uma auditoria na tela para vê-los. ' +
      'As contestações já chegam recortadas por este cliente.',
  },
  {
    label: 'Histórico de recuperação',
    route: '/vazamento',
    linkLabel: 'Ver recuperações',
    permission: 'leakage.read',
    params: { stage: 'recovered' },
    note: 'Achados de vazamento no estágio "Recuperado", com o valor comprovadamente recebido.',
    caveat: null,
  },
  {
    label: 'Contratos',
    route: '/contratos',
    linkLabel: 'Ver contratos',
    permission: 'contracts.read',
    params: {},
    note: 'Contratos, aditivos e cláusulas versionadas do cliente.',
    caveat: null,
  },
  {
    label: 'Documentos',
    route: '/documentos',
    linkLabel: 'Ver documentos',
    permission: 'documents.read',
    params: {},
    note: 'Biblioteca documental do cliente, com o texto extraído e as referências de cada extração.',
    caveat: null,
  },
];

export function clientDimensionParams(dimension: ClientDimension, clientId: string): Record<string, string> {
  return { client_id: clientId, ...dimension.params };
}
