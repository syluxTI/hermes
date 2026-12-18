import { HttpClient } from '@angular/common/http';
import { Component, computed, inject, signal } from '@angular/core';

import { API_BASE_URL } from '../../core/api/api.config';
import { AuthService } from '../../core/auth/auth.service';
import {
  HxCard,
  HxColumn,
  HxConfirm,
  HxDataTable,
  HxPageHeader,
  HxStatus,
  ToastService,
} from '../../ui';

interface UserRow {
  id: string;
  email: string;
  full_name: string;
  status: string;
  mfa_enabled: boolean;
  last_login_at: string | null;
  created_at: string;
}

interface Role {
  key: string;
  name: string;
  requires_mfa: boolean;
}

interface Collection<T> {
  data: T[] | null;
}

@Component({
  selector: 'app-users',
  imports: [HxPageHeader, HxCard, HxDataTable, HxStatus, HxConfirm],
  templateUrl: './users.html',
  styleUrl: './users.css',
})
export class Users {
  private readonly http = inject(HttpClient);
  private readonly auth = inject(AuthService);
  private readonly toast = inject(ToastService);

  readonly users = signal<UserRow[]>([]);
  readonly roles = signal<Role[]>([]);
  readonly loading = signal(true);
  readonly error = signal<string | null>(null);
  readonly pendingStatus = signal<UserRow | null>(null);

  readonly canManage = computed(() => (this.auth.principal()?.permissions ?? []).includes('users.manage'));

  readonly columns: readonly HxColumn<UserRow>[] = [
    { key: 'full_name', label: 'Nome', sortable: true, value: (u) => u.full_name },
    { key: 'email', label: 'E-mail', sortable: true, value: (u) => u.email },
    { key: 'status', label: 'Situação', sortable: true, value: (u) => this.statusLabel(u.status) },
    { key: 'mfa', label: 'MFA', value: (u) => (u.mfa_enabled ? 'ativo' : 'não matriculado') },
    {
      key: 'last_login_at',
      label: 'Último acesso',
      align: 'right',
      sortable: true,
      value: (u) => this.formatDate(u.last_login_at),
    },
  ];

  readonly rowKey = (user: UserRow): string => user.id;

  constructor() {
    this.load();
  }

  load(): void {
    this.loading.set(true);
    this.error.set(null);
    this.http.get<Collection<UserRow>>(`${API_BASE_URL}/users`).subscribe({
      next: (response) => {
        this.users.set(response.data ?? []);
        this.loading.set(false);
      },
      error: () => {
        this.error.set('Não foi possível carregar os usuários.');
        this.loading.set(false);
      },
    });
    this.http.get<Collection<Role>>(`${API_BASE_URL}/roles`).subscribe({
      next: (response) => this.roles.set(response.data ?? []),
      error: () => this.roles.set([]),
    });
  }

  askStatusChange(user: UserRow): void {
    this.pendingStatus.set(user);
  }

  confirmStatusChange(): void {
    const user = this.pendingStatus();
    if (!user) {
      return;
    }
    const next = user.status === 'active' ? 'suspended' : 'active';
    this.http.post(`${API_BASE_URL}/users/${user.id}/status`, { status: next }).subscribe({
      next: () => {
        this.toast.push(`Situação de ${user.full_name} alterada para ${this.statusLabel(next)}.`, 'ok');
        this.pendingStatus.set(null);
        this.load();
      },
      error: () => {
        this.toast.push('Não foi possível alterar a situação.', 'hot');
        this.pendingStatus.set(null);
      },
    });
  }

  statusLabel(status: string): string {
    const map: Record<string, string> = {
      active: 'ativo',
      suspended: 'suspenso',
      invited: 'convidado',
      disabled: 'desativado',
    };
    return map[status] ?? status;
  }

  statusState(status: string): 'ok' | 'warn' | 'neutral' {
    if (status === 'active') {
      return 'ok';
    }
    return status === 'suspended' || status === 'disabled' ? 'warn' : 'neutral';
  }

  formatDate(value: string | null): string {
    if (!value) {
      return 'nunca';
    }
    return new Date(value).toLocaleString('pt-BR', { dateStyle: 'short', timeStyle: 'short' });
  }
}
