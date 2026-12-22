import { inject } from '@angular/core';

import { ApiService, apiResource } from '../../core/api';
import { formatTaxId } from '../../ui';
import { Lookup, lookupOf } from '../clients/client-lookup';
import { fetchAll } from '../clients/shared';
import { Company } from './company.models';

/**
 * Empresas visíveis no escopo, para seletores. `clientId` restringe a um cliente (vazio = todas);
 * devolver `undefined` deixa o seletor ocioso. Chame em contexto de injeção.
 */
export function companyLookup(clientId: () => string | undefined = () => ''): Lookup {
  const api = inject(ApiService);
  const resource = apiResource({
    params: () => clientId(),
    load: (id: string) => fetchAll<Company>(api, '/companies', { client_id: id }),
  });
  return lookupOf(
    resource,
    (c) => c.id,
    (c) => c.legal_name,
    (c) => `${c.legal_name} · ${formatTaxId(c.tax_id)}`,
  );
}
