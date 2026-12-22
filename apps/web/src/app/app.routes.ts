import { Routes } from '@angular/router';

import { authGuard, guestGuard } from './core/auth/auth.guard';

export const routes: Routes = [
  { path: '', pathMatch: 'full', redirectTo: 'visao-geral' },
  {
    path: 'entrar',
    canActivate: [guestGuard],
    loadComponent: () => import('./features/login/login').then((m) => m.Login),
  },
  {
    path: 'visao-geral',
    canActivate: [authGuard],
    loadComponent: () => import('./features/overview/overview').then((m) => m.Overview),
  },
  {
    path: 'clientes',
    canActivate: [authGuard],
    data: { permission: 'clients.read' },
    loadComponent: () => import('./features/clients/clients').then((m) => m.Clients),
  },
  {
    path: 'clientes/:id',
    canActivate: [authGuard],
    data: { permission: 'clients.read' },
    loadComponent: () => import('./features/clients/client-detail').then((m) => m.ClientDetail),
  },
  {
    path: 'empresas',
    canActivate: [authGuard],
    data: { permission: 'companies.read' },
    loadComponent: () => import('./features/companies/companies').then((m) => m.Companies),
  },
  {
    path: 'empresas/:id',
    canActivate: [authGuard],
    data: { permission: 'companies.read' },
    loadComponent: () => import('./features/companies/company-detail').then((m) => m.CompanyDetail),
  },
  {
    path: 'contas',
    canActivate: [authGuard],
    data: { permission: 'accounts.read' },
    loadComponent: () => import('./features/accounts/accounts').then((m) => m.Accounts),
  },
  {
    path: 'contas/:id',
    canActivate: [authGuard],
    data: { permission: 'accounts.read' },
    loadComponent: () => import('./features/accounts/account-detail').then((m) => m.AccountDetail),
  },
  {
    path: 'transacoes',
    canActivate: [authGuard],
    data: { permission: 'transactions.read' },
    loadComponent: () => import('./features/ledger/transactions').then((m) => m.Transactions),
  },
  {
    path: 'transacoes/:id',
    canActivate: [authGuard],
    data: { permission: 'transactions.read' },
    loadComponent: () => import('./features/ledger/transaction-detail').then((m) => m.TransactionDetail),
  },
  {
    path: 'movimentacoes',
    canActivate: [authGuard],
    data: { permission: 'transactions.read' },
    loadComponent: () => import('./features/ledger/movements').then((m) => m.Movements),
  },
  {
    path: 'extratos',
    canActivate: [authGuard],
    data: { permission: 'transactions.read' },
    loadComponent: () => import('./features/ledger/statements').then((m) => m.Statements),
  },
  {
    path: 'extratos/:id',
    canActivate: [authGuard],
    data: { permission: 'transactions.read' },
    loadComponent: () => import('./features/ledger/statement-detail').then((m) => m.StatementDetail),
  },
  {
    path: 'importacao',
    canActivate: [authGuard],
    data: { permission: 'ingestion.read' },
    loadComponent: () => import('./features/imports/imports').then((m) => m.Imports),
  },
  {
    path: 'importacao/:id',
    canActivate: [authGuard],
    data: { permission: 'ingestion.read' },
    loadComponent: () => import('./features/imports/import-detail').then((m) => m.ImportDetail),
  },
  {
    path: 'relatorios',
    canActivate: [authGuard],
    data: { permission: 'reports.read' },
    loadComponent: () => import('./features/reports/reports').then((m) => m.Reports),
  },
  {
    path: 'tarefas',
    canActivate: [authGuard],
    data: { permission: 'tasks.read' },
    loadComponent: () => import('./features/tasks/tasks').then((m) => m.Tasks),
  },
  {
    path: 'notificacoes',
    canActivate: [authGuard],
    loadComponent: () => import('./features/notifications/notifications').then((m) => m.Notifications),
  },
  {
    path: 'logs',
    canActivate: [authGuard],
    data: { permission: 'logs.read' },
    loadComponent: () => import('./features/logs/logs').then((m) => m.Logs),
  },
  {
    path: 'configuracoes',
    canActivate: [authGuard],
    data: { permission: 'settings.read' },
    loadComponent: () => import('./features/settings/settings').then((m) => m.Settings),
  },
  {
    path: 'usuarios',
    canActivate: [authGuard],
    data: { permission: 'users.read' },
    loadComponent: () => import('./features/users/users').then((m) => m.Users),
  },
  {
    path: 'catalogo',
    canActivate: [authGuard],
    loadComponent: () => import('./features/catalog/catalog').then((m) => m.Catalog),
  },
  {
    path: 'sem-permissao',
    loadComponent: () => import('./features/forbidden/forbidden').then((m) => m.Forbidden),
  },
  { path: '**', redirectTo: 'visao-geral' },
];
