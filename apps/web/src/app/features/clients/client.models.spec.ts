import { firstValueFrom, of } from 'rxjs';
import { describe, expect, it } from 'vitest';

import { routes } from '../../app.routes';
import { ApiProblem, ApiService, Collection } from '../../core/api';
import { filterParams, filterQueryPatch, readFilters } from '../../ui';
import { CONTRACT_FILTER_DEFAULTS } from '../contracts/contract.models';
import { DOCUMENT_FILTER_DEFAULTS } from '../documents/documents.models';
import { FILTER_DEFAULTS } from '../leakage/leakage.logic';
import { clientActions, statusConfirmMessage } from './client-detail';
import {
  CLIENT_DIMENSIONS,
  Client,
  ClientDraft,
  DUPLICATE_TAX_ID,
  MovementTotal,
  RESTRICTED_SCOPE,
  TransactionTotal,
  clientCreateBody,
  clientDimensionParams,
  clientDraftErrors,
  clientDraftOf,
  clientPatchBody,
  contactBodyIndexes,
  isValidPhone,
  movementTotalRows,
  transactionTotalRows,
  writeFailure,
} from './client.models';
import { CLIENT_FILTER_DEFAULTS, clientsEmptyMessage, scopeNote } from './clients';
import { explainBlocked, fetchAll, optionalText } from './shared';

// CNPJ com dígitos verificadores válidos: numérico e alfanumérico (exemplo público da Receita).
const CNPJ = '11222333000181';
const CNPJ_ALFA = '12ABC34501DE35';

const client: Client = {
  id: 'c1',
  legal_name: 'Padaria Aurora Ltda',
  trade_name: 'Aurora',
  tax_id: CNPJ,
  status: 'active',
  onboarded_at: null,
  contacts: [{ name: 'Ana', role: 'Financeiro', email: 'ana@aurora.test', phone: null }],
  notes: 'Atende só pela manhã',
  created_at: '2026-12-01T12:00:00Z',
  updated_at: '2026-12-01T12:00:00Z',
};

function draft(patch: Partial<ClientDraft> = {}): ClientDraft {
  return { legalName: 'Padaria Aurora Ltda', tradeName: '', taxId: CNPJ, contacts: [], notes: '', ...patch };
}

function problem(patch: Partial<ApiProblem>): ApiProblem {
  return { status: 422, title: 't', detail: 'detalhe do servidor', fields: {}, codes: [], requestId: null, ...patch };
}

describe('cliente · formulário → corpo', () => {
  it('cria com opcionais vazios como null e descarta linha de contato em branco', () => {
    const body = clientCreateBody(
      draft({
        legalName: '  Padaria Aurora Ltda  ',
        tradeName: '   ',
        contacts: [
          { name: '', role: '', email: '', phone: '' },
          { name: ' Ana ', role: '', email: 'ana@aurora.test', phone: '' },
        ],
      }),
    );
    expect(body).toEqual({
      legal_name: 'Padaria Aurora Ltda',
      trade_name: null,
      tax_id: CNPJ,
      contacts: [{ name: 'Ana', role: null, email: 'ana@aurora.test', phone: null }],
      notes: null,
    });
  });

  it('PATCH sem alteração é vazio e nunca leva o CNPJ', () => {
    const patch = clientPatchBody(client, clientDraftOf(client));
    expect(patch).toEqual({});
    expect('tax_id' in patch).toBe(false);
  });

  it('PATCH envia só o que mudou e null para limpar opcional', () => {
    const patch = clientPatchBody(client, { ...clientDraftOf(client), tradeName: '', notes: ' ', legalName: 'Aurora Pães Ltda' });
    expect(patch).toEqual({ legal_name: 'Aurora Pães Ltda', trade_name: null, notes: null });
  });

  it('PATCH reenvia a lista inteira de contatos quando um contato muda, e ignora só a caixa do e-mail', () => {
    const same = clientDraftOf(client);
    expect(clientPatchBody(client, { ...same, contacts: [{ ...same.contacts[0], email: 'ANA@aurora.test' }] })).toEqual({});
    const changed = clientPatchBody(client, { ...same, contacts: [] });
    expect(changed).toEqual({ contacts: [] });
  });

  it('mapeia o índice da linha do formulário para o índice do corpo', () => {
    const blank = { name: '', role: '', email: '', phone: '' };
    expect(contactBodyIndexes([blank, { ...blank, name: 'A' }, blank, { ...blank, email: 'x@y.z' }])).toEqual([null, 0, null, 1]);
  });

  it('optionalText apara e devolve null para vazio', () => {
    expect(optionalText('  a ')).toBe('a');
    expect(optionalText('   ')).toBeNull();
  });
});

describe('cliente · validação de tela', () => {
  it('aceita CNPJ numérico e alfanumérico', () => {
    expect(clientDraftErrors(draft(), false)).toEqual({});
    expect(clientDraftErrors(draft({ taxId: CNPJ_ALFA }), false)).toEqual({});
  });

  it('exige razão social e CNPJ válido na criação', () => {
    const errors = clientDraftErrors(draft({ legalName: ' ', taxId: '11222333000182' }), false);
    expect(errors['legal_name']).toBe('Informe a razão social.');
    expect(errors['tax_id']).toBe('CNPJ inválido.');
    expect(clientDraftErrors(draft({ taxId: '' }), false)['tax_id']).toBe('Informe o CNPJ.');
  });

  it('não valida o CNPJ na edição (é imutável)', () => {
    expect(clientDraftErrors(draft({ taxId: 'qualquer' }), true)).toEqual({});
  });

  it('valida contatos com as chaves de campo da API e ignora linha em branco', () => {
    const errors = clientDraftErrors(
      draft({
        contacts: [
          { name: '', role: '', email: '', phone: '' },
          { name: '', role: 'Sócio', email: 'sem-arroba', phone: '123' },
        ],
      }),
      false,
    );
    expect(Object.keys(errors).sort()).toEqual(['contacts[1].email', 'contacts[1].name', 'contacts[1].phone']);
  });

  it('telefone segue a regra do backend', () => {
    expect(isValidPhone('+55 (11) 98888-7777')).toBe(true);
    expect(isValidPhone('1234567')).toBe(false);
    expect(isValidPhone('11 9888 ramal 2')).toBe(false);
    expect(isValidPhone('1234567890123456')).toBe(false);
  });
});

describe('cliente · falhas de escrita', () => {
  it('409 vira mensagem clara no campo CNPJ', () => {
    expect(writeFailure(problem({ status: 409 }), true)).toEqual({ fields: { tax_id: DUPLICATE_TAX_ID }, message: null });
  });

  it('403 com carteira restrita explica a política do banco; com irrestrita mantém o texto do servidor', () => {
    expect(writeFailure(problem({ status: 403 }), false).message).toBe(RESTRICTED_SCOPE);
    expect(writeFailure(problem({ status: 403, detail: 'Sem a permissão clients.write' }), true).message).toBe(
      'Sem a permissão clients.write',
    );
  });

  it('422 repassa os erros por campo', () => {
    const failure = writeFailure(problem({ fields: { legal_name: 'Campo obrigatório.' } }), true);
    expect(failure.fields).toEqual({ legal_name: 'Campo obrigatório.' });
    expect(failure.message).toBe('Revise os campos destacados.');
  });

  it('sem campos, mostra o detalhe do servidor', () => {
    expect(writeFailure(problem({ status: 500 }), true).message).toBe('detalhe do servidor');
  });

  it('troca os valores técnicos de situação nas recusas', () => {
    expect(explainBlocked('Cliente não pode ser excluído(a): há 2 empresa(s) ativa(s) vinculada(s). Para encerrar o relacionamento preservando o histórico, altere o status para archived.'))
      .toContain('altere a situação para "Arquivado"');
    expect(explainBlocked('X. Para desativá-la preservando o histórico, altere o status para inactive ou archived.'))
      .toContain('"Inativa" ou "Arquivada"');
    expect(explainBlocked('Y. Para encerrá-la preservando o histórico, altere o status para closed.')).toContain('"Encerrada"');
    expect(explainBlocked('texto qualquer')).toBe('texto qualquer');
  });
});

describe('cliente · visão 360°', () => {
  const totals: TransactionTotal[] = [
    { currency: 'BRL', direction: 'inflow', status: 'pending', count: 2, gross_amount: '100.500000' },
    { currency: 'BRL', direction: 'inflow', status: 'settled', count: 3, gross_amount: '900.000000' },
    { currency: 'BRL', direction: 'outflow', status: 'settled', count: 1, gross_amount: '50.000000' },
    { currency: 'USD', direction: 'inflow', status: 'settled', count: 1, gross_amount: '10.000000' },
  ];

  it('mantém uma linha por moeda, sentido e situação, sem somar nada', () => {
    const rows = transactionTotalRows(totals);
    expect(rows).toHaveLength(totals.length);
    expect(rows.map((r) => r.amount)).toEqual(totals.map((t) => t.gross_amount));
    expect(rows.map((r) => r.count)).toEqual([2, 3, 1, 1]);
    expect(new Set(rows.map((r) => r.key)).size).toBe(totals.length);
    expect(rows[0]).toMatchObject({ currency: 'BRL', directionLabel: 'Entrada', statusLabel: 'Pendente' });
    expect(rows[3]).toMatchObject({ currency: 'USD', statusLabel: 'Liquidada' });
  });

  it('movimentações: uma linha por moeda e sentido', () => {
    const movements: MovementTotal[] = [
      { currency: 'BRL', direction: 'inflow', count: 4, amount: '10.000000' },
      { currency: 'BRL', direction: 'outflow', count: 2, amount: '7.000000' },
      { currency: 'EUR', direction: 'outflow', count: 1, amount: '3.000000' },
    ];
    const rows = movementTotalRows(movements);
    expect(rows.map((r) => `${r.currency} ${r.directionLabel} ${r.amount}`)).toEqual([
      'BRL Entrada 10.000000',
      'BRL Saída 7.000000',
      'EUR Saída 3.000000',
    ]);
    expect(rows.every((r) => r.status === null)).toBe(true);
  });

  it('sem totais não há linha (nem zero inventado)', () => {
    expect(transactionTotalRows([])).toEqual([]);
    expect(movementTotalRows([])).toEqual([]);
  });

  it('as outras dimensões apontam para telas construídas, sem falar em fase pendente', () => {
    expect(CLIENT_DIMENSIONS.map((d) => d.label)).toEqual([
      'Integrações', 'Auditorias', 'Ocorrências', 'Histórico de recuperação', 'Contratos', 'Documentos',
    ]);
    const built = routes.flatMap((route) => (typeof route.path === 'string' ? [`/${route.path}`] : []));
    for (const dimension of CLIENT_DIMENSIONS) {
      expect(built).toContain(dimension.route);
      expect(dimension.permission).toMatch(/\.read$/);
      expect(dimension.note).not.toBe('');
      expect(dimension.linkLabel).not.toBe('');
      expect(`${dimension.note} ${dimension.caveat ?? ''}`).not.toMatch(/[Ff]ase \d/);
    }
  });

  it('o atalho leva o recorte por cliente e os filtros próprios da dimensão', () => {
    const integrations = CLIENT_DIMENSIONS[0];
    expect(clientDimensionParams(integrations, 'c1')).toEqual({ client_id: 'c1' });
    const recovery = CLIENT_DIMENSIONS.find((d) => d.label === 'Histórico de recuperação');
    expect(clientDimensionParams(recovery!, 'c1')).toEqual({ client_id: 'c1', stage: 'recovered' });
  });

  it('cada destino aceita o recorte por cliente no filtro da própria tela', () => {
    const defaults: Readonly<Record<string, Readonly<Record<string, string>>>> = {
      '/vazamento': FILTER_DEFAULTS,
      '/contratos': CONTRACT_FILTER_DEFAULTS,
      '/documentos': DOCUMENT_FILTER_DEFAULTS,
    };
    for (const dimension of CLIENT_DIMENSIONS) {
      const filters = defaults[dimension.route];
      if (!filters) {
        continue;
      }
      expect(Object.keys(filters)).toContain('client_id');
      for (const key of Object.keys(dimension.params)) {
        expect(Object.keys(filters)).toContain(key);
      }
    }
  });

  it('ações: uma por situação diferente da atual, mais a exclusão', () => {
    const actions = clientActions('active');
    expect(actions.map((a) => a.key)).toEqual(['status:onboarding', 'status:suspended', 'status:archived', 'delete']);
    expect(actions.find((a) => a.key === 'status:archived')?.label).toBe('Arquivar cliente');
    expect(actions.find((a) => a.key === 'delete')).toMatchObject({ danger: true, permission: 'clients.delete' });
    expect(clientActions('archived').some((a) => a.key === 'status:archived')).toBe(false);
  });

  it('a confirmação de arquivar explica que o histórico é preservado', () => {
    expect(statusConfirmMessage(client, 'archived')).toContain('preservados');
    expect(statusConfirmMessage(client, 'suspended')).toContain('"Ativo" para "Suspenso"');
  });
});

describe('cliente · lista', () => {
  it('nota de escopo distingue carteira restrita de irrestrita', () => {
    expect(scopeNote(true)).toContain('não possui restrição');
    expect(scopeNote(false)).toContain('restrita');
  });

  it('estado vazio diz o motivo', () => {
    expect(clientsEmptyMessage(true, true)).toContain('filtros');
    expect(clientsEmptyMessage(false, true)).toContain('cadastrado');
    expect(clientsEmptyMessage(false, false)).toContain('carteira');
  });

  it('filtros ↔ query string', () => {
    const fromUrl = readFilters(CLIENT_FILTER_DEFAULTS, (key) => ({ q: 'aurora', status: 'active' })[key] ?? null);
    expect(fromUrl).toEqual({ q: 'aurora', status: 'active' });
    expect(filterParams(fromUrl)).toEqual({ q: 'aurora', status: 'active' });
    expect(filterParams(readFilters(CLIENT_FILTER_DEFAULTS, () => null))).toEqual({});
    expect(filterQueryPatch({ q: '', status: 'archived' }, CLIENT_FILTER_DEFAULTS)).toEqual({ q: null, status: 'archived' });
  });
});

describe('fetchAll', () => {
  function apiWith(pages: Collection<{ id: string }>[]): { api: ApiService; calls: unknown[] } {
    const calls: unknown[] = [];
    let index = 0;
    const api = {
      get: (_path: string, query: unknown) => {
        calls.push(query);
        return of(pages[index++]);
      },
    } as unknown as ApiService;
    return { api, calls };
  }

  it('segue o cursor até o fim', async () => {
    const { api, calls } = apiWith([
      { data: [{ id: 'a' }], page: { has_more: true, next_cursor: 'c1' } },
      { data: [{ id: 'b' }], page: { has_more: false } },
    ]);
    const all = await firstValueFrom(fetchAll<{ id: string }>(api, '/clients', { status: 'active' }));
    expect(all.items.map((i) => i.id)).toEqual(['a', 'b']);
    expect(all.truncated).toBe(false);
    expect(calls).toEqual([
      { status: 'active', limit: 200, cursor: undefined },
      { status: 'active', limit: 200, cursor: 'c1' },
    ]);
  });

  it('para no limite de páginas e avisa que há mais', async () => {
    const { api, calls } = apiWith([
      { data: [{ id: 'a' }], page: { has_more: true, next_cursor: 'c1' } },
      { data: [{ id: 'b' }], page: { has_more: true, next_cursor: 'c2' } },
      { data: [{ id: 'c' }], page: { has_more: false } },
    ]);
    const all = await firstValueFrom(fetchAll<{ id: string }>(api, '/clients', {}, 2));
    expect(all.items).toHaveLength(2);
    expect(all.truncated).toBe(true);
    expect(calls).toHaveLength(2);
  });
});
