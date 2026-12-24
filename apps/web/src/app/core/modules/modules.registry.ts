export type ModulePhase = 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9;

/** Subvisão de um módulo: rota própria exibida como aba dentro do módulo que a contém. */
export interface ModuleSubview {
  readonly label: string;
  readonly route: string;
  /** Permissão da subvisão quando difere da do módulo; `null`/ausente herda a do módulo. */
  readonly permission?: string | null;
}

export interface PlatformModule {
  readonly key: string;
  readonly name: string;
  /** Nome curto para a pílula de navegação, quando o nome completo não cabe. */
  readonly navName?: string;
  readonly route: string | null;
  readonly permission: string | null;
  readonly phase: ModulePhase;
  readonly group: 'operação' | 'dados' | 'inteligência' | 'fundamentação' | 'administração';
  /** Módulo primário: aparece na pílula de navegação. Os demais ficam no acesso "Módulos". */
  readonly primary: boolean;
  /** Rotas irmãs que pertencem ao módulo (abas). A nav trata todas como o mesmo módulo ativo. */
  readonly subviews?: readonly ModuleSubview[];
}

/** Abas das telas de dados do núcleo financeiro. Use com `<hx-tabs [tabs]="LEDGER_TABS" />`. */
export const LEDGER_TABS: readonly ModuleSubview[] = [
  { label: 'Contas', route: '/contas' },
  { label: 'Transações', route: '/transacoes' },
  { label: 'Movimentações', route: '/movimentacoes' },
  { label: 'Extratos', route: '/extratos' },
];

export const SETTINGS_TABS: readonly ModuleSubview[] = [
  { label: 'Parâmetros', route: '/configuracoes' },
  { label: 'Credenciais', route: '/configuracoes/credenciais', permission: 'credentials.read' },
  { label: 'Privacidade e cookies', route: '/configuracoes/privacidade' },
];

export const PLATFORM_MODULES: readonly PlatformModule[] = [
  {
    key: 'overview',
    name: 'Visão geral',
    route: '/visao-geral',
    permission: null,
    phase: 2,
    group: 'operação',
    primary: true,
  },
  {
    key: 'clients',
    name: 'Clientes',
    route: '/clientes',
    permission: 'clients.read',
    phase: 2,
    group: 'operação',
    primary: true,
  },
  {
    key: 'companies',
    name: 'Empresas',
    route: '/empresas',
    permission: 'companies.read',
    phase: 4,
    group: 'operação',
    primary: false,
  },
  {
    key: 'accounts',
    name: 'Contas financeiras',
    navName: 'Contas',
    route: '/contas',
    permission: 'accounts.read',
    phase: 4,
    group: 'dados',
    primary: true,
    subviews: LEDGER_TABS,
  },
  {
    key: 'integrations',
    name: 'Integrações',
    route: '/integracoes',
    permission: 'integrations.read',
    phase: 5,
    group: 'dados',
    primary: false,
  },
  {
    key: 'imports',
    name: 'Importação de dados',
    navName: 'Importação',
    route: '/importacao',
    permission: 'ingestion.read',
    phase: 4,
    group: 'dados',
    primary: true,
  },
  {
    key: 'reconciliation',
    name: 'Conciliação',
    route: '/conciliacao',
    permission: 'reconciliation.read',
    phase: 6,
    group: 'inteligência',
    primary: false,
  },
  {
    key: 'audits',
    name: 'Auditorias',
    route: '/auditorias',
    permission: 'audits.read',
    phase: 7,
    group: 'inteligência',
    primary: false,
  },
  {
    key: 'fees',
    name: 'Taxas e cobranças',
    route: '/taxas',
    permission: 'fees.read',
    phase: 7,
    group: 'inteligência',
    primary: false,
  },
  {
    key: 'leakage',
    name: 'Vazamento de receita',
    route: '/vazamento',
    permission: 'leakage.read',
    phase: 7,
    group: 'inteligência',
    primary: false,
  },
  {
    key: 'contracts',
    name: 'Contratos',
    route: '/contratos',
    permission: 'contracts.read',
    phase: 8,
    group: 'fundamentação',
    primary: false,
  },
  {
    key: 'documents',
    name: 'Documentos',
    route: '/documentos',
    permission: 'documents.read',
    phase: 8,
    group: 'fundamentação',
    primary: false,
  },
  {
    key: 'tax',
    name: 'Inteligência tributária',
    route: '/tributacao',
    permission: 'tax.read',
    phase: 8,
    group: 'fundamentação',
    primary: false,
  },
  {
    key: 'reports',
    name: 'Relatórios',
    route: '/relatorios',
    permission: 'reports.read',
    phase: 4,
    group: 'fundamentação',
    primary: true,
  },
  {
    key: 'tasks',
    name: 'Tarefas',
    route: '/tarefas',
    permission: 'tasks.read',
    phase: 4,
    group: 'operação',
    primary: false,
  },
  {
    key: 'notifications',
    name: 'Notificações',
    route: '/notificacoes',
    permission: null,
    phase: 4,
    group: 'operação',
    primary: false,
  },
  {
    key: 'users',
    name: 'Usuários e permissões',
    route: '/usuarios',
    permission: 'users.read',
    phase: 3,
    group: 'administração',
    primary: false,
  },
  {
    key: 'logs',
    name: 'Logs',
    route: '/logs',
    permission: 'logs.read',
    phase: 4,
    group: 'administração',
    primary: false,
  },
  {
    key: 'settings',
    name: 'Configurações',
    route: '/configuracoes',
    permission: 'settings.read',
    phase: 4,
    group: 'administração',
    primary: false,
    subviews: SETTINGS_TABS,
  },
];

export function isModuleAvailable(module: PlatformModule): boolean {
  return module.route !== null;
}

/** Todas as rotas que pertencem ao módulo: a principal e as subvisões. */
export function moduleRoutes(module: PlatformModule): readonly string[] {
  const routes = module.route === null ? [] : [module.route];
  for (const view of module.subviews ?? []) {
    if (!routes.includes(view.route)) {
      routes.push(view.route);
    }
  }
  return routes;
}

function pathOf(url: string): string {
  const path = url.split(/[?#]/)[0];
  return path.length > 1 && path.endsWith('/') ? path.slice(0, -1) : path;
}

/** `true` se a URL está dentro do módulo (rota principal, subvisão ou rota filha de qualquer uma). */
export function isModuleActive(module: PlatformModule, url: string): boolean {
  const path = pathOf(url);
  return moduleRoutes(module).some((route) => path === route || path.startsWith(`${route}/`));
}

/** Módulo dono da URL atual, ou `null` (ex.: catálogo, sem-permissão). */
export function moduleForUrl(url: string): PlatformModule | null {
  return PLATFORM_MODULES.find((module) => isModuleActive(module, url)) ?? null;
}
