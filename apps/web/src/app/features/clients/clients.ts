import { HttpClient } from '@angular/common/http';
import { Component, inject, signal } from '@angular/core';

import { API_BASE_URL } from '../../core/api/api.config';
import { AuthService } from '../../core/auth/auth.service';

interface Client {
  id: string;
  legal_name: string;
  trade_name: string | null;
  tax_id: string;
  status: string;
  created_at: string;
}

interface ClientCollection {
  data: Client[] | null;
}

@Component({
  selector: 'app-clients',
  templateUrl: './clients.html',
  styleUrl: './clients.css',
})
export class Clients {
  private readonly http = inject(HttpClient);
  private readonly auth = inject(AuthService);

  readonly clients = signal<Client[]>([]);
  readonly loading = signal(true);
  readonly error = signal<string | null>(null);
  readonly scopeNote = signal('');

  constructor() {
    const principal = this.auth.principal();
    this.scopeNote.set(
      principal?.unrestricted_scope
        ? 'Listagem completa: seu papel não possui restrição de carteira.'
        : 'Listagem restrita pela política de isolamento do banco à sua carteira.',
    );
    this.load();
  }

  load(): void {
    this.loading.set(true);
    this.http.get<ClientCollection>(`${API_BASE_URL}/clients`).subscribe({
      next: (response) => {
        this.clients.set(response.data ?? []);
        this.loading.set(false);
      },
      error: () => {
        this.error.set('Não foi possível carregar os clientes.');
        this.loading.set(false);
      },
    });
  }

  formatTaxId(value: string): string {
    if (value.length !== 14) {
      return value;
    }
    return `${value.slice(0, 2)}.${value.slice(2, 5)}.${value.slice(5, 8)}/${value.slice(8, 12)}-${value.slice(12)}`;
  }
}
