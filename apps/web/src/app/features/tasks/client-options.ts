import { Signal, inject, signal } from '@angular/core';

import { ApiService, Collection } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { HxOption } from '../../ui';

interface ClientRef {
  id: string;
  legal_name: string;
  trade_name: string | null;
}

export interface ClientOptions {
  readonly options: Signal<readonly HxOption[]>;
  readonly loading: Signal<boolean>;
  /** `false` quando o papel não lista clientes ou a consulta falhou: o filtro por cliente não é oferecido. */
  readonly available: Signal<boolean>;
  /** A lista veio cortada no limite da API (200): pode faltar cliente no seletor. */
  readonly partial: Signal<boolean>;
}

/**
 * Opções do filtro "Cliente" das telas de operação. Só consulta `/clients` para quem tem
 * `clients.read`; a falha é silenciosa porque o filtro é acessório. Use em contexto de injeção.
 */
export function clientOptions(): ClientOptions {
  const api = inject(ApiService);
  const auth = inject(AuthService);
  const options = signal<readonly HxOption[]>([]);
  const loading = signal(false);
  const available = signal(false);
  const partial = signal(false);

  if (auth.can('clients.read')) {
    loading.set(true);
    api.get<Collection<ClientRef>>('/clients', { limit: 200 }, { silent: true }).subscribe({
      next: (response) => {
        options.set((response.data ?? []).map((client) => ({ value: client.id, label: client.trade_name || client.legal_name })));
        partial.set(Boolean(response.page?.has_more));
        available.set(true);
        loading.set(false);
      },
      error: () => {
        available.set(false);
        loading.set(false);
      },
    });
  }

  return { options, loading, available, partial };
}
