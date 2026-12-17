import { Component, computed, inject } from '@angular/core';

import { AuthService } from '../../core/auth/auth.service';

interface ModuleStatus {
  name: string;
  phase: string;
  available: boolean;
}

@Component({
  selector: 'app-overview',
  templateUrl: './overview.html',
  styleUrl: './overview.css',
})
export class Overview {
  private readonly auth = inject(AuthService);

  readonly principal = this.auth.principal;
  readonly scopeLabel = computed(() => {
    const current = this.principal();
    if (!current) {
      return '';
    }
    return current.unrestricted_scope
      ? 'Acesso a todos os clientes'
      : `Carteira restrita a ${current.client_ids.length} cliente(s)`;
  });

  readonly modules: ModuleStatus[] = [
    { name: 'Clientes', phase: 'Fase 2', available: true },
    { name: 'Usuários e permissões', phase: 'Fase 2', available: true },
    { name: 'Empresas', phase: 'Fase 4', available: false },
    { name: 'Contas financeiras', phase: 'Fase 4', available: false },
    { name: 'Importação de dados', phase: 'Fase 4', available: false },
    { name: 'Integrações', phase: 'Fase 5', available: false },
    { name: 'Conciliação', phase: 'Fase 6', available: false },
    { name: 'Auditorias', phase: 'Fase 7', available: false },
    { name: 'Taxas e cobranças', phase: 'Fase 7', available: false },
    { name: 'Vazamento de receita', phase: 'Fase 7', available: false },
    { name: 'Contratos', phase: 'Fase 8', available: false },
    { name: 'Documentos', phase: 'Fase 8', available: false },
    { name: 'Inteligência tributária', phase: 'Fase 8', available: false },
    { name: 'Relatórios', phase: 'Fase 4', available: false },
    { name: 'Tarefas', phase: 'Fase 4', available: false },
    { name: 'Notificações', phase: 'Fase 4', available: false },
    { name: 'Logs', phase: 'Fase 4', available: false },
    { name: 'Configurações', phase: 'Fase 4', available: false },
  ];
}
