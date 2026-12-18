export type ModulePhase = 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9;

export interface PlatformModule {
  readonly key: string;
  readonly name: string;
  readonly route: string | null;
  readonly permission: string | null;
  readonly phase: ModulePhase;
  readonly group: 'operação' | 'dados' | 'inteligência' | 'fundamentação' | 'administração';
}

export const PLATFORM_MODULES: readonly PlatformModule[] = [
  {
    key: 'overview',
    name: 'Visão geral',
    route: '/visao-geral',
    permission: null,
    phase: 2,
    group: 'operação',
  },
  {
    key: 'clients',
    name: 'Clientes',
    route: '/clientes',
    permission: 'clients.read',
    phase: 2,
    group: 'operação',
  },
  {
    key: 'companies',
    name: 'Empresas',
    route: null,
    permission: 'companies.read',
    phase: 4,
    group: 'operação',
  },
  {
    key: 'accounts',
    name: 'Contas financeiras',
    route: null,
    permission: 'accounts.read',
    phase: 4,
    group: 'dados',
  },
  {
    key: 'integrations',
    name: 'Integrações',
    route: null,
    permission: 'integrations.read',
    phase: 5,
    group: 'dados',
  },
  {
    key: 'imports',
    name: 'Importação de dados',
    route: null,
    permission: 'imports.read',
    phase: 4,
    group: 'dados',
  },
  {
    key: 'reconciliation',
    name: 'Conciliação',
    route: null,
    permission: 'reconciliation.read',
    phase: 6,
    group: 'inteligência',
  },
  {
    key: 'audits',
    name: 'Auditorias',
    route: null,
    permission: 'audits.read',
    phase: 7,
    group: 'inteligência',
  },
  {
    key: 'fees',
    name: 'Taxas e cobranças',
    route: null,
    permission: 'fees.read',
    phase: 7,
    group: 'inteligência',
  },
  {
    key: 'leakage',
    name: 'Vazamento de receita',
    route: null,
    permission: 'leakage.read',
    phase: 7,
    group: 'inteligência',
  },
  {
    key: 'contracts',
    name: 'Contratos',
    route: null,
    permission: 'contracts.read',
    phase: 8,
    group: 'fundamentação',
  },
  {
    key: 'documents',
    name: 'Documentos',
    route: null,
    permission: 'documents.read',
    phase: 8,
    group: 'fundamentação',
  },
  {
    key: 'tax',
    name: 'Inteligência tributária',
    route: null,
    permission: 'tax.read',
    phase: 8,
    group: 'fundamentação',
  },
  {
    key: 'reports',
    name: 'Relatórios',
    route: null,
    permission: 'reports.read',
    phase: 4,
    group: 'fundamentação',
  },
  {
    key: 'tasks',
    name: 'Tarefas',
    route: null,
    permission: 'tasks.read',
    phase: 4,
    group: 'operação',
  },
  {
    key: 'notifications',
    name: 'Notificações',
    route: null,
    permission: 'notifications.read',
    phase: 4,
    group: 'operação',
  },
  {
    key: 'users',
    name: 'Usuários e permissões',
    route: '/usuarios',
    permission: 'users.read',
    phase: 3,
    group: 'administração',
  },
  {
    key: 'logs',
    name: 'Logs',
    route: null,
    permission: 'logs.read',
    phase: 4,
    group: 'administração',
  },
  {
    key: 'settings',
    name: 'Configurações',
    route: null,
    permission: 'settings.read',
    phase: 4,
    group: 'administração',
  },
];

export function isModuleAvailable(module: PlatformModule): boolean {
  return module.route !== null;
}
