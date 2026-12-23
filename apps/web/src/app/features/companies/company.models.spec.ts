import { describe, expect, it } from 'vitest';

import { filterParams, filterQueryPatch, readFilters } from '../../ui';
import { COMPANY_FILTER_DEFAULTS } from './companies';
import {
  Company,
  CompanyDraft,
  EMPTY_ADDRESS_DRAFT,
  TAX_REGIME_OPTIONS,
  UNDEFINED_REGIME,
  addressLine,
  cleanCnae,
  companyCreateBody,
  companyDraftErrors,
  companyDraftOf,
  companyPatchBody,
  formatCnae,
  formatPostalCode,
  isValidCnae,
  isValidPostalCode,
  taxRegimeLabel,
} from './company.models';

const CNPJ = '11222333000181';

const company: Company = {
  id: 'e1',
  client_id: 'c1',
  legal_name: 'Aurora Matriz Ltda',
  trade_name: 'Aurora',
  tax_id: CNPJ,
  tax_regime: 'undefined',
  main_activity_cnae: '1091102',
  address: {
    street: 'Rua das Flores',
    number: '10',
    complement: null,
    district: null,
    city: 'São Paulo',
    state: 'SP',
    postal_code: '01310100',
  },
  status: 'active',
  created_at: '2026-12-01T12:00:00Z',
  updated_at: '2026-12-01T12:00:00Z',
};

function draft(patch: Partial<CompanyDraft> = {}): CompanyDraft {
  return {
    clientId: 'c1',
    legalName: 'Aurora Matriz Ltda',
    tradeName: '',
    taxId: CNPJ,
    taxRegime: UNDEFINED_REGIME,
    cnae: '',
    status: 'active',
    address: { ...EMPTY_ADDRESS_DRAFT },
    reason: '',
    ...patch,
  };
}

describe('empresa · formatos', () => {
  it('CNAE aceita máscara e tem 7 dígitos', () => {
    expect(cleanCnae('6201-5/01')).toBe('6201501');
    expect(isValidCnae('6201-5/01')).toBe(true);
    expect(isValidCnae('6201501')).toBe(true);
    expect(isValidCnae('62015')).toBe(false);
    expect(isValidCnae('6201-5/0A')).toBe(false);
    expect(formatCnae('6201501')).toBe('6201-5/01');
    expect(formatCnae(null)).toBeNull();
  });

  it('CEP tem 8 dígitos, com ou sem máscara', () => {
    expect(isValidPostalCode('01310-100')).toBe(true);
    expect(isValidPostalCode('0131010')).toBe(false);
    expect(formatPostalCode('01310100')).toBe('01310-100');
  });

  it('endereço em uma linha; nada informado é null', () => {
    expect(addressLine(company.address)).toBe('Rua das Flores, 10 · São Paulo/SP · 01310-100');
    expect(
      addressLine({ street: null, number: null, complement: null, district: null, city: null, state: null, postal_code: null }),
    ).toBeNull();
  });

  it('regime nasce "Não definido" e é a primeira opção', () => {
    expect(TAX_REGIME_OPTIONS[0]).toEqual({ value: 'undefined', label: 'Não definido' });
    expect(taxRegimeLabel('undefined')).toBe('Não definido');
    expect(taxRegimeLabel('lucro_real')).toBe('Lucro Real');
  });
});

describe('empresa · validação de tela', () => {
  it('criação exige cliente, razão social e CNPJ válido', () => {
    const errors = companyDraftErrors(draft({ clientId: '', legalName: '', taxId: '123' }), null);
    expect(Object.keys(errors).sort()).toEqual(['client_id', 'legal_name', 'tax_id']);
    expect(companyDraftErrors(draft(), null)).toEqual({});
  });

  it('valida CNAE, UF e CEP com as chaves da API', () => {
    const errors = companyDraftErrors(
      draft({ cnae: '123', address: { ...EMPTY_ADDRESS_DRAFT, state: 'XX', postalCode: '123' } }),
      null,
    );
    expect(Object.keys(errors).sort()).toEqual(['address.postal_code', 'address.state', 'main_activity_cnae']);
    expect(
      companyDraftErrors(draft({ cnae: '6201-5/01', address: { ...EMPTY_ADDRESS_DRAFT, state: 'sp', postalCode: '01310-100' } }), null),
    ).toEqual({});
  });

  it('mudar o regime na edição exige o motivo', () => {
    const changed = { ...companyDraftOf(company), taxRegime: 'lucro_real' };
    expect(companyDraftErrors(changed, company)['reason']).toContain('motivo');
    expect(companyDraftErrors({ ...changed, reason: 'Contrato social de 2026' }, company)).toEqual({});
    // Sem mudança de regime, o motivo não é exigido; na criação também não.
    expect(companyDraftErrors(companyDraftOf(company), company)).toEqual({});
    expect(companyDraftErrors(draft({ taxRegime: 'lucro_real' }), null)).toEqual({});
  });
});

describe('empresa · formulário → corpo', () => {
  it('criação: regime não informado vai como undefined, opcionais vazios como null, CNAE e CEP sem máscara', () => {
    const body = companyCreateBody(
      draft({ cnae: '6201-5/01', address: { ...EMPTY_ADDRESS_DRAFT, state: 'sp', postalCode: '01310-100', city: ' São Paulo ' } }),
    );
    expect(body).toEqual({
      legal_name: 'Aurora Matriz Ltda',
      trade_name: null,
      tax_id: CNPJ,
      tax_regime: 'undefined',
      main_activity_cnae: '6201501',
      address: {
        street: null,
        number: null,
        complement: null,
        district: null,
        city: 'São Paulo',
        state: 'SP',
        postal_code: '01310100',
      },
      status: 'active',
    });
    expect('client_id' in body).toBe(false);
  });

  it('PATCH sem alteração é vazio (a máscara exibida não conta como mudança)', () => {
    expect(companyPatchBody(company, companyDraftOf(company))).toEqual({});
  });

  it('PATCH limpa opcional com null e substitui o endereço inteiro', () => {
    const base = companyDraftOf(company);
    const patch = companyPatchBody(company, {
      ...base,
      tradeName: '',
      cnae: '',
      address: { ...base.address, number: '' },
    });
    expect(patch).toEqual({
      trade_name: null,
      main_activity_cnae: null,
      address: { ...company.address, number: null },
    });
  });

  it('PATCH de regime leva o motivo; sem mudança de regime o motivo não vai', () => {
    const base = companyDraftOf(company);
    expect(companyPatchBody(company, { ...base, taxRegime: 'simples_nacional', reason: '  Opção no e-CAC  ' })).toEqual({
      tax_regime: 'simples_nacional',
      reason: 'Opção no e-CAC',
    });
    expect(companyPatchBody(company, { ...base, status: 'inactive', reason: 'sobra' })).toEqual({ status: 'inactive' });
  });
});

describe('empresa · filtros ↔ query string', () => {
  it('lê client_id, situação e busca da URL e devolve só os preenchidos', () => {
    const value = readFilters(COMPANY_FILTER_DEFAULTS, (key) => ({ client_id: 'c1', status: 'active' })[key] ?? null);
    expect(value).toEqual({ q: '', client_id: 'c1', status: 'active' });
    expect(filterParams(value)).toEqual({ client_id: 'c1', status: 'active' });
    expect(filterQueryPatch(value, COMPANY_FILTER_DEFAULTS)).toEqual({ q: null, client_id: 'c1', status: 'active' });
  });
});
