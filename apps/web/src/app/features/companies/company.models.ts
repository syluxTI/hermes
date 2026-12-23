import { AccentState, HxOption, isValidCnpj } from '../../ui';
import { charCount, optionalText } from '../clients/shared';

/** Contratos de `services/api/internal/tenancy` (companies.go, validate.go). */

export interface Address {
  street: string | null;
  number: string | null;
  complement: string | null;
  district: string | null;
  city: string | null;
  state: string | null;
  postal_code: string | null;
}

export interface Company {
  id: string;
  client_id: string;
  legal_name: string;
  trade_name: string | null;
  tax_id: string;
  tax_regime: string;
  main_activity_cnae: string | null;
  address: Address;
  status: string;
  created_at: string;
  updated_at: string;
}

const COMPANY_STATUS: Readonly<Record<string, { label: string; state: AccentState }>> = {
  active: { label: 'Ativa', state: 'ok' },
  inactive: { label: 'Inativa', state: 'warn' },
  archived: { label: 'Arquivada', state: 'neutral' },
};

export const COMPANY_STATUS_OPTIONS: readonly HxOption[] = Object.entries(COMPANY_STATUS).map(([value, item]) => ({
  value,
  label: item.label,
}));

export function companyStatusLabel(status: string): string {
  return COMPANY_STATUS[status]?.label ?? status;
}

export function companyStatusState(status: string): AccentState {
  return COMPANY_STATUS[status]?.state ?? 'neutral';
}

/** `undefined` é o valor de nascimento: o regime nunca é presumido (Seção 13 da especificação). */
export const UNDEFINED_REGIME = 'undefined';

export const TAX_REGIME_OPTIONS: readonly HxOption[] = [
  { value: UNDEFINED_REGIME, label: 'Não definido' },
  { value: 'simples_nacional', label: 'Simples Nacional' },
  { value: 'lucro_presumido', label: 'Lucro Presumido' },
  { value: 'lucro_real', label: 'Lucro Real' },
];

export function taxRegimeLabel(regime: string): string {
  return TAX_REGIME_OPTIONS.find((o) => o.value === regime)?.label ?? regime;
}

export const REGIME_NEVER_PRESUMED =
  'O regime tributário nunca é presumido: enquanto ninguém o informar com base em documento, permanece "Não definido" ' +
  'e nenhuma análise tributária parte dele.';

export const REGIME_CHANGE_LOGGED =
  'A alteração do regime exige o motivo e fica registrada na trilha de auditoria, com o regime anterior, o novo e a justificativa.';

export const FEDERAL_UNITS: readonly string[] = [
  'AC', 'AL', 'AP', 'AM', 'BA', 'CE', 'DF', 'ES', 'GO', 'MA', 'MT', 'MS', 'MG', 'PA',
  'PB', 'PR', 'PE', 'PI', 'RJ', 'RN', 'RS', 'RO', 'RR', 'SC', 'SP', 'SE', 'TO',
];

export const FEDERAL_UNIT_OPTIONS: readonly HxOption[] = FEDERAL_UNITS.map((uf) => ({ value: uf, label: uf }));

/** Remove a máscara usual do CNAE (`6201-5/01` → `6201501`). Não valida. */
export function cleanCnae(value: string): string {
  return value.replace(/[-/.\s]/g, '');
}

export function isValidCnae(value: string): boolean {
  return /^\d{7}$/.test(cleanCnae(value));
}

/** `6201501` → `6201-5/01`. Valor fora do padrão é devolvido como veio. */
export function formatCnae(value: string | null | undefined): string | null {
  if (!value) {
    return null;
  }
  const code = cleanCnae(value);
  return /^\d{7}$/.test(code) ? `${code.slice(0, 4)}-${code.slice(4, 5)}/${code.slice(5)}` : value;
}

export function cleanPostalCode(value: string): string {
  return value.replace(/[-.\s]/g, '');
}

export function isValidPostalCode(value: string): boolean {
  return /^\d{8}$/.test(cleanPostalCode(value));
}

/** `01310100` → `01310-100`. */
export function formatPostalCode(value: string | null | undefined): string | null {
  if (!value) {
    return null;
  }
  const code = cleanPostalCode(value);
  return /^\d{8}$/.test(code) ? `${code.slice(0, 5)}-${code.slice(5)}` : value;
}

/** Endereço em uma linha; `null` quando nada foi informado (nunca texto inventado). */
export function addressLine(address: Address): string | null {
  const street = [address.street, address.number].filter(Boolean).join(', ');
  const city = [address.city, address.state].filter(Boolean).join('/');
  const parts = [street, address.complement, address.district, city, formatPostalCode(address.postal_code)].filter(
    (part): part is string => !!part,
  );
  return parts.length > 0 ? parts.join(' · ') : null;
}

/* ---------- Formulário ---------- */

export interface AddressDraft {
  street: string;
  number: string;
  complement: string;
  district: string;
  city: string;
  state: string;
  postalCode: string;
}

export interface CompanyDraft {
  /** Só na criação: a empresa nasce dentro de um cliente e não muda de cliente depois. */
  clientId: string;
  legalName: string;
  tradeName: string;
  taxId: string;
  taxRegime: string;
  cnae: string;
  status: string;
  address: AddressDraft;
  /** Justificativa da alteração de regime (só na edição). */
  reason: string;
}

export const EMPTY_ADDRESS_DRAFT: AddressDraft = {
  street: '',
  number: '',
  complement: '',
  district: '',
  city: '',
  state: '',
  postalCode: '',
};

export function companyDraftOf(company: Company): CompanyDraft {
  return {
    clientId: company.client_id,
    legalName: company.legal_name,
    tradeName: company.trade_name ?? '',
    taxId: company.tax_id,
    taxRegime: company.tax_regime,
    cnae: formatCnae(company.main_activity_cnae) ?? '',
    status: company.status,
    address: {
      street: company.address.street ?? '',
      number: company.address.number ?? '',
      complement: company.address.complement ?? '',
      district: company.address.district ?? '',
      city: company.address.city ?? '',
      state: company.address.state ?? '',
      postalCode: formatPostalCode(company.address.postal_code) ?? '',
    },
    reason: '',
  };
}

const ADDRESS_LIMITS: readonly { key: keyof AddressDraft; field: string; label: string; max: number }[] = [
  { key: 'street', field: 'address.street', label: 'O logradouro', max: 200 },
  { key: 'number', field: 'address.number', label: 'O número', max: 20 },
  { key: 'complement', field: 'address.complement', label: 'O complemento', max: 120 },
  { key: 'district', field: 'address.district', label: 'O bairro', max: 120 },
  { key: 'city', field: 'address.city', label: 'A cidade', max: 120 },
];

/** Validação de tela com as chaves de campo da API. `original` presente = edição. */
export function companyDraftErrors(draft: CompanyDraft, original: Company | null): Record<string, string> {
  const errors: Record<string, string> = {};
  if (!original && draft.clientId === '') {
    errors['client_id'] = 'Escolha o cliente ao qual a empresa pertence.';
  }
  const legalName = draft.legalName.trim();
  if (legalName === '') {
    errors['legal_name'] = 'Informe a razão social.';
  } else if (charCount(legalName) > 300) {
    errors['legal_name'] = 'A razão social aceita até 300 caracteres.';
  }
  if (draft.taxId === '') {
    errors['tax_id'] = 'Informe o CNPJ.';
  } else if (!isValidCnpj(draft.taxId)) {
    errors['tax_id'] = 'CNPJ inválido.';
  }
  if (draft.cnae.trim() !== '' && !isValidCnae(draft.cnae)) {
    errors['main_activity_cnae'] = 'O CNAE tem 7 dígitos (ex.: 6201-5/01).';
  }
  for (const limit of ADDRESS_LIMITS) {
    if (charCount(draft.address[limit.key].trim()) > limit.max) {
      errors[limit.field] = `${limit.label} aceita até ${limit.max} caracteres.`;
    }
  }
  const state = draft.address.state.trim().toUpperCase();
  if (state !== '' && !FEDERAL_UNITS.includes(state)) {
    errors['address.state'] = 'Escolha uma UF válida.';
  }
  if (draft.address.postalCode.trim() !== '' && !isValidPostalCode(draft.address.postalCode)) {
    errors['address.postal_code'] = 'O CEP tem 8 dígitos.';
  }
  if (original && draft.taxRegime !== original.tax_regime && draft.reason.trim() === '') {
    errors['reason'] = 'Informe o motivo da alteração do regime tributário.';
  }
  return errors;
}

function addressBody(draft: AddressDraft): Address {
  const state = optionalText(draft.state);
  const postalCode = optionalText(draft.postalCode);
  return {
    street: optionalText(draft.street),
    number: optionalText(draft.number),
    complement: optionalText(draft.complement),
    district: optionalText(draft.district),
    city: optionalText(draft.city),
    state: state ? state.toUpperCase() : null,
    postal_code: postalCode ? cleanPostalCode(postalCode) : null,
  };
}

function cnaeBody(value: string): string | null {
  const text = optionalText(value);
  return text ? cleanCnae(text) : null;
}

export interface CompanyCreateBody {
  legal_name: string;
  trade_name: string | null;
  tax_id: string;
  tax_regime: string;
  main_activity_cnae: string | null;
  address: Address;
  status: string;
}

/** Corpo de `POST /clients/{id}/companies`. O cliente vai no caminho, nunca no corpo. */
export function companyCreateBody(draft: CompanyDraft): CompanyCreateBody {
  return {
    legal_name: draft.legalName.trim(),
    trade_name: optionalText(draft.tradeName),
    tax_id: draft.taxId,
    tax_regime: draft.taxRegime || UNDEFINED_REGIME,
    main_activity_cnae: cnaeBody(draft.cnae),
    address: addressBody(draft.address),
    status: draft.status || 'active',
  };
}

export type CompanyPatchBody = Partial<CompanyCreateBody> & { reason?: string };

const ADDRESS_KEYS: readonly (keyof Address)[] = ['street', 'number', 'complement', 'district', 'city', 'state', 'postal_code'];

/**
 * Corpo do PATCH: só o que mudou; opcional esvaziado vai como `null`. O endereço é substituído
 * inteiro quando qualquer parte muda. `reason` só acompanha a mudança de regime.
 */
export function companyPatchBody(original: Company, draft: CompanyDraft): CompanyPatchBody {
  const next = companyCreateBody(draft);
  const patch: CompanyPatchBody = {};
  if (next.legal_name !== original.legal_name) {
    patch.legal_name = next.legal_name;
  }
  if (next.trade_name !== original.trade_name) {
    patch.trade_name = next.trade_name;
  }
  if (next.tax_id !== original.tax_id) {
    patch.tax_id = next.tax_id;
  }
  if (next.main_activity_cnae !== original.main_activity_cnae) {
    patch.main_activity_cnae = next.main_activity_cnae;
  }
  if (next.status !== original.status) {
    patch.status = next.status;
  }
  if (ADDRESS_KEYS.some((key) => next.address[key] !== (original.address[key] ?? null))) {
    patch.address = next.address;
  }
  if (next.tax_regime !== original.tax_regime) {
    patch.tax_regime = next.tax_regime;
    patch.reason = draft.reason.trim();
  }
  return patch;
}
