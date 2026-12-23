import { describe, expect, it } from 'vitest';

import {
  LEDGER_TABS,
  PLATFORM_MODULES,
  isModuleActive,
  isModuleAvailable,
  moduleForUrl,
  moduleRoutes,
} from './modules.registry';

/** Chaves de `db/migrations/0006_seed_rbac.up.sql` mais `notifications.read` (0012). */
const RBAC_PERMISSIONS = new Set([
  'fees.read',
  'leakage.read',
  'clients.read',
  'clients.write',
  'clients.delete',
  'companies.read',
  'companies.write',
  'accounts.read',
  'accounts.write',
  'integrations.read',
  'integrations.connect',
  'integrations.sync',
  'integrations.write_ops',
  'ingestion.read',
  'ingestion.import',
  'ingestion.commit',
  'transactions.read',
  'transactions.write',
  'reconciliation.read',
  'reconciliation.run',
  'reconciliation.match',
  'reconciliation.approve',
  'audits.read',
  'audits.run',
  'audits.classify',
  'audits.approve',
  'disputes.read',
  'disputes.prepare',
  'disputes.authorize',
  'documents.read',
  'documents.write',
  'contracts.read',
  'contracts.write',
  'contracts.validate',
  'tax.read',
  'tax.write',
  'reports.read',
  'reports.generate',
  'reports.export',
  'tasks.read',
  'tasks.manage',
  'users.read',
  'users.manage',
  'logs.read',
  'settings.read',
  'settings.write',
  'credentials.read',
  'credentials.write',
  'notifications.read',
]);

const byKey = (key: string) => PLATFORM_MODULES.find((m) => m.key === key)!;

describe('modules.registry', () => {
  it('declara exatamente os 19 módulos da Seção 23', () => {
    expect(PLATFORM_MODULES).toHaveLength(19);
  });

  it('não repete chave nem rota, contando as subvisões', () => {
    const keys = PLATFORM_MODULES.map((m) => m.key);
    expect(new Set(keys).size).toBe(keys.length);

    const routes = PLATFORM_MODULES.flatMap((m) => moduleRoutes(m));
    expect(new Set(routes).size).toBe(routes.length);
    for (const route of routes) {
      expect(route).toMatch(/^\/[a-z-]+(\/[a-z-]+)?$/);
    }
  });

  it('considera disponível apenas o módulo que tem rota construída', () => {
    for (const module of PLATFORM_MODULES) {
      expect(isModuleAvailable(module)).toBe(module.route !== null);
    }
  });

  it('liga as rotas de todos os módulos (Fases 4 a 8)', () => {
    const rotas = Object.fromEntries(PLATFORM_MODULES.filter((m) => m.route !== null).map((m) => [m.key, m.route]));
    expect(rotas).toEqual({
      overview: '/visao-geral',
      clients: '/clientes',
      companies: '/empresas',
      accounts: '/contas',
      integrations: '/integracoes',
      imports: '/importacao',
      reconciliation: '/conciliacao',
      audits: '/auditorias',
      fees: '/taxas',
      leakage: '/vazamento',
      contracts: '/contratos',
      documents: '/documentos',
      tax: '/tributacao',
      reports: '/relatorios',
      tasks: '/tarefas',
      notifications: '/notificacoes',
      users: '/usuarios',
      logs: '/logs',
      settings: '/configuracoes',
    });
    expect(PLATFORM_MODULES.filter((m) => m.route === null)).toEqual([]);
  });

  it('só exige, em módulo com rota, permissão que existe no RBAC', () => {
    for (const module of PLATFORM_MODULES.filter((m) => m.route !== null)) {
      if (module.permission !== null) {
        expect(RBAC_PERMISSIONS.has(module.permission), `${module.key}: ${module.permission}`).toBe(true);
      }
    }
    expect(byKey('imports').permission).toBe('ingestion.read');
  });

  it('deixa sem permissão apenas a visão geral e as notificações do próprio usuário', () => {
    const semPermissao = PLATFORM_MODULES.filter((m) => m.permission === null).map((m) => m.key);
    expect(semPermissao).toEqual(['overview', 'notifications']);
  });

  it('marca como primários os cinco módulos da pílula', () => {
    expect(PLATFORM_MODULES.filter((m) => m.primary).map((m) => m.key)).toEqual([
      'overview',
      'clients',
      'accounts',
      'imports',
      'reports',
    ]);
    expect(PLATFORM_MODULES.filter((m) => m.primary && m.route === null)).toEqual([]);
  });

  it('expõe as abas do núcleo financeiro como subvisões de contas', () => {
    expect(LEDGER_TABS.map((t) => t.route)).toEqual(['/contas', '/transacoes', '/movimentacoes', '/extratos']);
    expect(byKey('accounts').subviews).toBe(LEDGER_TABS);
    expect(moduleRoutes(byKey('accounts'))).toEqual(['/contas', '/transacoes', '/movimentacoes', '/extratos']);
  });

  it('trata subrotas como parte do módulo ativo', () => {
    const accounts = byKey('accounts');
    expect(isModuleActive(accounts, '/contas')).toBe(true);
    expect(isModuleActive(accounts, '/transacoes?status=settled')).toBe(true);
    expect(isModuleActive(accounts, '/transacoes/3f1c/origem')).toBe(true);
    expect(isModuleActive(accounts, '/extratos/')).toBe(true);
    expect(isModuleActive(accounts, '/contas-a-pagar')).toBe(false);
    expect(isModuleActive(accounts, '/clientes')).toBe(false);

    expect(moduleForUrl('/movimentacoes#topo')?.key).toBe('accounts');
    expect(moduleForUrl('/importacao/abc')?.key).toBe('imports');
    expect(moduleForUrl('/catalogo')).toBeNull();
  });
});
