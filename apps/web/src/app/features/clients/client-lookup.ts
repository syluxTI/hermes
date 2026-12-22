import { Signal, computed, inject } from '@angular/core';

import { ApiProblem, ApiService, apiResource } from '../../core/api';
import { HxOption, formatTaxId } from '../../ui';
import { Client } from './client.models';
import { AllPages, fetchAll } from './shared';

export interface Lookup {
  readonly options: Signal<readonly HxOption[]>;
  /** Nome por id, para colunas que só recebem o identificador. */
  readonly names: Signal<ReadonlyMap<string, string>>;
  readonly loading: Signal<boolean>;
  readonly error: Signal<ApiProblem | null>;
  /** Aviso quando a lista do seletor não coube no limite percorrido. */
  readonly hint: Signal<string | null>;
}

export function lookupOf<T>(
  resource: { value: Signal<AllPages<T> | undefined>; loading: Signal<boolean>; error: Signal<ApiProblem | null> },
  id: (item: T) => string,
  name: (item: T) => string,
  label: (item: T) => string,
): Lookup {
  const items = computed(() => resource.value()?.items ?? []);
  return {
    options: computed(() => items().map((item) => ({ value: id(item), label: label(item) }))),
    names: computed(() => new Map(items().map((item) => [id(item), name(item)]))),
    loading: resource.loading,
    error: resource.error,
    hint: computed(() => {
      const problem = resource.error();
      if (problem) {
        return `Não foi possível carregar a lista: ${problem.detail}`;
      }
      return resource.value()?.truncated
        ? `A lista mostra os primeiros ${items().length} registros em ordem alfabética; há mais no servidor.`
        : null;
    }),
  };
}

/**
 * Clientes visíveis no escopo de quem consulta, para seletores. Chame em contexto de injeção.
 * `enabled` permite não consultar quando a pessoa não tem `clients.read`.
 */
export function clientLookup(enabled: () => boolean = () => true): Lookup {
  const api = inject(ApiService);
  const resource = apiResource({
    params: () => (enabled() ? true : undefined),
    load: () => fetchAll<Client>(api, '/clients'),
  });
  return lookupOf(
    resource,
    (c) => c.id,
    (c) => c.legal_name,
    (c) => `${c.legal_name} · ${formatTaxId(c.tax_id)}`,
  );
}
