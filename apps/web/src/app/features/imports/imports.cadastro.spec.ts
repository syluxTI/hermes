import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { describe, expect, it } from 'vitest';

import { AuthService } from '../../core/auth/auth.service';
import { ImportButton } from './import-button';
import {
  CADASTRAL_TARGETS,
  INGESTION_TARGETS,
  commitMessage,
  describeDuplicate,
  entityFacts,
  entityLabel,
  entityRoute,
  entitySummary,
  isCadastralTarget,
  isEntityRecord,
  MappingContext,
  MappingDraft,
  requiredFields,
  resultLinks,
  targetLabel,
  uploadBlocker,
  validateMapping,
} from './imports.logic';
import { EntityRecord, FieldInfo, IngestionTarget, Normalized } from './imports.models';

const BASE_DRAFT: MappingDraft = {
  table: 0,
  headerRow: 0,
  columns: {},
  amountMode: 'signed',
  dateFormat: '',
  decimalStyle: '',
  defaultCurrency: '',
  defaultKind: '',
  timezone: '',
  skipRows: [],
};

function draftOf(columns: Record<string, number>, patch: Partial<MappingDraft> = {}): MappingDraft {
  return { ...BASE_DRAFT, columns, ...patch };
}

const CLIENT_FIELDS: readonly FieldInfo[] = [
  { key: 'legal_name', label: 'Razão social', required: true },
  { key: 'tax_id', label: 'CNPJ', required: true },
  { key: 'contact_name', label: 'Contato: nome', required: false },
  { key: 'contact_email', label: 'Contato: e-mail', required: false },
];

const ACCOUNT_FIELDS: readonly FieldInfo[] = [
  { key: 'account_kind', label: 'Tipo de conta', required: true },
  { key: 'display_name', label: 'Nome da conta', required: true },
  { key: 'institution_name', label: 'Instituição', required: true },
  { key: 'opening_balance', label: 'Saldo inicial', required: false },
  { key: 'opening_balance_date', label: 'Data do saldo inicial', required: false },
];

function context(target: IngestionTarget, fields: readonly FieldInfo[]): MappingContext {
  return { target, fields, columnCount: 6, ambiguousDate: false, ambiguousDecimal: false };
}

describe('destinos de cadastro', () => {
  it('a cadeia cadastral entra no catálogo de destinos sem apagar os financeiros', () => {
    expect(CADASTRAL_TARGETS).toEqual(['clients', 'companies', 'financial_accounts']);
    expect(INGESTION_TARGETS).toContain('bank_statement');
    expect(INGESTION_TARGETS).toContain('transactions');
    expect(INGESTION_TARGETS).toHaveLength(5);
  });

  it('cada destino tem rótulo em português', () => {
    expect(targetLabel('clients')).toBe('Clientes');
    expect(targetLabel('companies')).toBe('Empresas');
    expect(targetLabel('financial_accounts')).toBe('Contas financeiras');
  });

  it('só os destinos de cadastro são cadastrais', () => {
    for (const target of CADASTRAL_TARGETS) {
      expect(isCadastralTarget(target)).toBe(true);
    }
    expect(isCadastralTarget('transactions')).toBe(false);
    expect(isCadastralTarget('bank_statement')).toBe(false);
  });
});

describe('uploadBlocker com destino de cadastro', () => {
  it('aceita os destinos de cadastro e continua exigindo empresa e arquivo', () => {
    expect(uploadBlocker({ target: 'clients', companyId: '', accountId: '', fileCount: 1 })).toContain('empresa');
    expect(uploadBlocker({ target: 'clients', companyId: 'c1', accountId: '', fileCount: 0 })).toContain('arquivo');
    expect(uploadBlocker({ target: 'clients', companyId: 'c1', accountId: '', fileCount: 1 })).toBeNull();
    expect(uploadBlocker({ target: 'companies', companyId: 'c1', accountId: '', fileCount: 1 })).toBeNull();
    expect(uploadBlocker({ target: 'financial_accounts', companyId: 'c1', accountId: '', fileCount: 1 })).toBeNull();
  });

  it('recusa OFX em qualquer destino que não seja extrato', () => {
    const draft = { companyId: 'c1', accountId: '', fileCount: 1, fileNames: ['extrato.ofx'] };
    expect(uploadBlocker({ ...draft, target: 'clients' })).toContain('OFX');
    expect(uploadBlocker({ ...draft, target: 'companies' })).toContain('OFX');
    expect(uploadBlocker({ ...draft, target: 'financial_accounts' })).toContain('OFX');
    expect(uploadBlocker({ ...draft, target: 'bank_statement', accountId: 'a1' })).toBeNull();
  });

  it('destino desconhecido continua bloqueado', () => {
    expect(uploadBlocker({ target: 'usuarios', companyId: 'c1', accountId: '', fileCount: 1 })).toContain('destino');
  });
});

describe('validateMapping no destino de cadastro', () => {
  it('não pede data nem valor, só os obrigatórios da entidade', () => {
    const problems = validateMapping(draftOf({ legal_name: 0 }), context('clients', CLIENT_FIELDS));
    expect(problems.map((problem) => problem.field)).toEqual(['tax_id']);
  });

  it('aceita o mapeamento completo sem coluna de valor', () => {
    expect(validateMapping(draftOf({ legal_name: 0, tax_id: 1 }), context('clients', CLIENT_FIELDS))).toEqual([]);
  });

  it('exige o nome do contato para importar e-mail de contato', () => {
    const problems = validateMapping(
      draftOf({ legal_name: 0, tax_id: 1, contact_email: 2 }),
      context('clients', CLIENT_FIELDS),
    );
    expect(problems.some((problem) => problem.field === 'contact_name')).toBe(true);
  });

  it('o tipo da conta pode vir da coluna ou do padrão, nunca de presunção', () => {
    const columns = { display_name: 0, institution_name: 1 };
    const semTipo = validateMapping(draftOf(columns), context('financial_accounts', ACCOUNT_FIELDS));
    expect(semTipo.some((problem) => problem.field === 'account_kind')).toBe(true);

    const comPadrao = validateMapping(
      draftOf(columns, { defaultKind: 'bank_account' }),
      context('financial_accounts', ACCOUNT_FIELDS),
    );
    expect(comPadrao).toEqual([]);

    const padraoInvalido = validateMapping(
      draftOf(columns, { defaultKind: 'inventado' }),
      context('financial_accounts', ACCOUNT_FIELDS),
    );
    expect(padraoInvalido.some((problem) => problem.field === 'default_kind')).toBe(true);
  });

  it('saldo inicial e data do saldo andam juntos', () => {
    const problems = validateMapping(
      draftOf({ display_name: 0, institution_name: 1, opening_balance: 2 }, { defaultKind: 'bank_account' }),
      context('financial_accounts', ACCOUNT_FIELDS),
    );
    expect(problems.some((problem) => problem.field === 'opening_balance')).toBe(true);
  });

  it('o tipo com padrão escolhido deixa de ser obrigatório na marcação da tela', () => {
    const columns = { display_name: 0, institution_name: 1 };
    expect(requiredFields(draftOf(columns), context('financial_accounts', ACCOUNT_FIELDS))).toContain('account_kind');
    expect(
      requiredFields(draftOf(columns, { defaultKind: 'bank_account' }), context('financial_accounts', ACCOUNT_FIELDS)),
    ).not.toContain('account_kind');
  });
});

describe('linha de cadastro em conferência', () => {
  const record: EntityRecord = {
    target: 'companies',
    values: {
      legal_name: 'Padaria Aurora Ltda',
      tax_id: '11222333000181',
      tax_regime: 'undefined',
      address_city: 'São Paulo',
    },
  };

  it('distingue o registro de cadastro do financeiro', () => {
    expect(isEntityRecord(record)).toBe(true);
    const financial = { target: 'transactions', amount: '10', direction: 'inflow' } as unknown as Normalized;
    expect(isEntityRecord(financial)).toBe(false);
  });

  it('resume a linha com nome, documento e enquadramento', () => {
    const summary = entitySummary(record);
    expect(summary.title).toBe('Padaria Aurora Ltda');
    expect(summary.detail).toContain('11.222.333/0001-81');
    expect(summary.detail).toContain('Enquadramento indefinido');
  });

  it('lista os campos interpretados com os rótulos do destino', () => {
    const facts = entityFacts(record, (field) => (field === 'legal_name' ? 'Razão social' : field));
    expect(facts[0]).toEqual({ label: 'Razão social', value: 'Padaria Aurora Ltda', mono: false });
    expect(facts.some((fact) => fact.value === '11.222.333/0001-81')).toBe(true);
  });

  it('marca como cifrado o campo sensível e nunca mostra o valor em claro', () => {
    const account: EntityRecord = {
      target: 'financial_accounts',
      values: { display_name: 'Conta movimento', account_number: '****56-7' },
      sealed: { account_number: 'a1b2' },
    };
    const facts = entityFacts(account, (field) => field);
    const number = facts.find((fact) => fact.value === '****56-7');
    expect(number?.label).toContain('cifrado');
    expect(facts.some((fact) => fact.value === 'a1b2')).toBe(false);
  });
});

describe('duplicidade e destino do cadastro', () => {
  it('a duplicata de cadastro aponta a tela do registro existente', () => {
    const view = describeDuplicate({ kind: 'company', id: 'e1' });
    expect(view.text).toContain('empresa');
    expect(view.route).toEqual(['/empresas', 'e1']);
  });

  it('cliente e conta têm rota e rótulo próprios', () => {
    expect(entityRoute('client', 'x')).toEqual(['/clientes', 'x']);
    expect(entityRoute('financial_account', 'x')).toEqual(['/contas', 'x']);
    expect(entityRoute('transaction', 'x')).toBeNull();
    expect(entityLabel('client')).toBe('cliente');
    expect(entityLabel('financial_account')).toBe('conta financeira');
  });

  it('a confirmação diz em que cadastro as linhas entram', () => {
    const plan = { promote: 2, skippedInvalid: 0, skippedDuplicates: 0, skippedWarnings: 0, pending: 0, total: 2 };
    expect(commitMessage(plan, 'clients')).toContain('clientes');
    expect(commitMessage(plan, 'companies')).toContain('empresas');
    expect(commitMessage(plan, 'financial_accounts')).toContain('contas financeiras');
  });

  it('o resultado leva de volta à tela do cadastro', () => {
    expect(resultLinks({ id: 'i1', target: 'clients' })).toEqual([
      { label: 'Ver clientes', route: ['/clientes'], query: null },
    ]);
  });
});

function setup(permissions: readonly string[], inputs: Record<string, string>): ComponentFixture<ImportButton> {
  TestBed.configureTestingModule({
    providers: [
      provideRouter([{ path: '**', children: [] }]),
      {
        provide: AuthService,
        useValue: { principal: signal({ permissions }), can: (p: string) => permissions.includes(p) },
      },
    ],
  });
  const fixture = TestBed.createComponent(ImportButton);
  for (const [name, value] of Object.entries(inputs)) {
    fixture.componentRef.setInput(name, value);
  }
  fixture.detectChanges();
  return fixture;
}

describe('ImportButton', () => {
  const host = (fixture: ComponentFixture<ImportButton>): HTMLElement => fixture.nativeElement as HTMLElement;

  it('não aparece sem a permissão de importar', () => {
    const fixture = setup(['clients.write'], { target: 'clients', returnTo: 'clientes' });
    expect(host(fixture).querySelector('a, button')).toBeNull();
  });

  it('não aparece sem a permissão de escrita da entidade de destino', () => {
    const fixture = setup(['ingestion.import'], { target: 'clients', returnTo: 'clientes' });
    expect(host(fixture).querySelector('a, button')).toBeNull();
  });

  it('com as duas permissões leva ao assistente com o destino e o caminho de volta', () => {
    const fixture = setup(['ingestion.import', 'clients.write'], { target: 'clients', returnTo: 'clientes' });
    const link = host(fixture).querySelector('a');
    expect(link).not.toBeNull();
    const href = link?.getAttribute('href') ?? '';
    expect(href).toContain('/importacao');
    expect(href).toContain('target=clients');
    expect(href).toContain('voltar=clientes');
    expect(href).toContain('abrir=1');
  });

  it('desabilitado explica o motivo e não navega', () => {
    const fixture = setup(['ingestion.import', 'accounts.write'], {
      target: 'financial_accounts',
      blockedReason: 'Cadastre ao menos uma empresa antes de importar contas financeiras.',
    });
    expect(host(fixture).querySelector('a')).toBeNull();
    expect(host(fixture).querySelector('button')?.hasAttribute('disabled')).toBe(true);
    expect(host(fixture).textContent).toContain('Cadastre ao menos uma empresa');
  });

  it('a empresa escolhida na tela de origem vai junto', () => {
    const fixture = setup(['ingestion.import', 'accounts.write'], {
      target: 'financial_accounts',
      companyId: 'emp-1',
    });
    expect(host(fixture).querySelector('a')?.getAttribute('href')).toContain('company_id=emp-1');
  });
});
