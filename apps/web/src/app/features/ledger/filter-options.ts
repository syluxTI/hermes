/**
 * Opções reais dos filtros (`GET /dashboard/filters`): clientes, empresas, contas e moedas no
 * escopo de quem consulta. Compartilhado pelas telas do razão, pelo dashboard e pelos relatórios.
 */
import { catchError, map, of } from 'rxjs';

import { ApiResource, ApiService, Collection, apiResource } from '../../core/api';
import { HxOption, formatDate } from '../../ui';
import { NameLookup } from './ledger.filters';
import { BankStatement } from './ledger.models';

export interface FilterOptions {
  clients: { id: string; name: string }[];
  companies: { id: string; client_id: string; name: string }[];
  accounts: {
    id: string;
    client_id: string;
    company_id: string;
    name: string;
    institution_name: string;
    kind: string;
    currency: string;
  }[];
  currencies: string[];
  date_range: { min: string | null; max: string | null };
  kinds: { key: string; label: string }[];
  statuses: { key: string; label: string }[];
  directions: { key: string; label: string }[];
  reconciliation_statuses: { key: string; label: string }[];
  source_kinds: { key: string; label: string }[];
  granularities: { key: string; label: string }[];
  timezone: string;
}

/**
 * Recurso das opções de filtro. Carrega uma vez: as listas dependentes são estreitadas na tela.
 * Falha aqui não gera aviso global — os filtros apenas ficam sem opções.
 */
export function filterOptionsResource(api: ApiService, enabled: () => boolean = () => true): ApiResource<FilterOptions> {
  return apiResource({
    params: () => (enabled() ? true : undefined),
    load: () => api.get<FilterOptions>('/dashboard/filters', undefined, { silent: true }),
  });
}

/** Garante que o valor atual do filtro tenha uma opção, mesmo que a lista não o traga (link antigo, fora do escopo). */
export function withCurrent(options: readonly HxOption[], current: string, label?: string): readonly HxOption[] {
  if (current === '' || options.some((option) => option.value === current)) {
    return options;
  }
  return [...options, { value: current, label: label ?? `${current.slice(0, 8)}… (não listado)` }];
}

export function clientOptions(options: FilterOptions | undefined, current = ''): readonly HxOption[] {
  return withCurrent((options?.clients ?? []).map((c) => ({ value: c.id, label: c.name })), current);
}

export function companyOptions(options: FilterOptions | undefined, clientId: string, current = ''): readonly HxOption[] {
  const list = (options?.companies ?? []).filter((c) => clientId === '' || c.client_id === clientId);
  return withCurrent(list.map((c) => ({ value: c.id, label: c.name })), current);
}

export function accountOptions(
  options: FilterOptions | undefined,
  clientId: string,
  companyId: string,
  current = '',
): readonly HxOption[] {
  const list = (options?.accounts ?? []).filter(
    (a) => (clientId === '' || a.client_id === clientId) && (companyId === '' || a.company_id === companyId),
  );
  return withCurrent(list.map((a) => ({ value: a.id, label: `${a.name} · ${a.institution_name}` })), current);
}

export function currencyOptions(options: FilterOptions | undefined, current = ''): readonly HxOption[] {
  return withCurrent((options?.currencies ?? []).map((c) => ({ value: c, label: c })), current, current);
}

/** Nome de exibição de cliente, empresa e conta a partir das opções carregadas. */
export function nameLookup(
  options: FilterOptions | undefined,
  extra: Readonly<Record<string, readonly HxOption[]>> = {},
): NameLookup {
  return (key, id) => {
    if (key === 'client_id') {
      return options?.clients.find((c) => c.id === id)?.name ?? null;
    }
    if (key === 'company_id') {
      return options?.companies.find((c) => c.id === id)?.name ?? null;
    }
    if (key === 'financial_account_id') {
      const account = options?.accounts.find((a) => a.id === id);
      return account ? `${account.name} · ${account.institution_name}` : null;
    }
    return extra[key]?.find((option) => option.value === id)?.label ?? null;
  };
}

interface IngestionOption {
  id: string;
  file_name: string;
  status: string;
  created_at: string;
}

/**
 * Importações para o filtro "Importação". Sem permissão de leitura, ou se a rota não responder,
 * a lista fica vazia e o filtro continua aceitando o identificador que veio no link.
 */
export function ingestionOptionsResource(api: ApiService, allowed: () => boolean): ApiResource<readonly HxOption[]> {
  return apiResource({
    params: () => (allowed() ? true : undefined),
    load: () =>
      api
        .get<Collection<IngestionOption>>('/ingestions', { limit: 100 }, { silent: true })
        .pipe(
          catchError(() => of({ data: [] as IngestionOption[] })),
          map((page): readonly HxOption[] =>
            (page.data ?? []).map((item) => ({
              value: item.id,
              label: `${item.file_name} · ${formatDate(item.created_at)}`,
            })),
          ),
        ),
  });
}

export function statementLabel(statement: BankStatement): string {
  const account = statement.financial_account?.display_name ?? 'Conta não identificada';
  const period =
    statement.period_start || statement.period_end
      ? `${formatDate(statement.period_start)} a ${formatDate(statement.period_end)}`
      : 'período não informado';
  return `${account} · ${period}`;
}
