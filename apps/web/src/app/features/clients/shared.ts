import { computed, signal } from '@angular/core';
import { EMPTY, Observable, defer, expand, reduce } from 'rxjs';

import { ApiProblem, ApiService, Collection, Query } from '../../core/api';

/** Apoio comum às telas de cadastro (clientes, empresas e contas financeiras). */

export interface AllPages<T> {
  readonly items: readonly T[];
  /** `true` quando o servidor ainda tinha páginas além do limite percorrido. */
  readonly truncated: boolean;
}

const LOOKUP_PAGE_SIZE = 200;

/**
 * Percorre o cursor de uma coleção até o fim (ou até `maxPages`), para alimentar seletores.
 * Nunca finge que a lista está completa: `truncated` informa quando sobrou página.
 */
export function fetchAll<T>(api: ApiService, path: string, query: Query = {}, maxPages = 5): Observable<AllPages<T>> {
  return defer(() => {
    let pages = 0;
    const page = (cursor?: string): Observable<Collection<T>> =>
      api.get<Collection<T>>(path, { ...query, limit: LOOKUP_PAGE_SIZE, cursor });
    return page().pipe(
      expand((response) => {
        pages += 1;
        const next = response.page?.next_cursor;
        return response.page?.has_more && next && pages < maxPages ? page(next) : EMPTY;
      }),
      reduce<Collection<T>, AllPages<T>>(
        (all, response) => ({
          items: [...all.items, ...response.data],
          truncated: response.page?.has_more ?? false,
        }),
        { items: [], truncated: false },
      ),
    );
  });
}

/** Texto opcional: aparado, ou `null` quando vazio (a API grava `NULL`, nunca texto vazio). */
export function optionalText(value: string): string | null {
  const text = value.trim();
  return text === '' ? null : text;
}

export function charCount(value: string): number {
  return Array.from(value).length;
}

/**
 * Troca os valores técnicos de situação que o backend cita nas recusas (409) pelos rótulos que a
 * tela exibe. O restante do texto é o motivo apurado pelo servidor, mantido como veio.
 */
export function explainBlocked(detail: string): string {
  return detail
    .replace('altere o status para inactive ou archived', 'altere a situação para "Inativa" ou "Arquivada"')
    .replace('altere o status para archived', 'altere a situação para "Arquivado"')
    .replace('altere o status para closed', 'altere a situação para "Encerrada"');
}

/** Estado comum de um formulário: envio em curso, primeira tentativa feita e erro da API. */
export class FormState {
  readonly saving = signal(false);
  readonly submitted = signal(false);
  readonly problem = signal<ApiProblem | null>(null);

  readonly hasFieldErrors = computed(() => Object.keys(this.problem()?.fields ?? {}).length > 0);

  /** Erro da API tem precedência; erro de tela só aparece depois da primeira tentativa de envio. */
  fieldError(field: string, local?: string | null): string | null {
    return this.problem()?.fields[field] ?? (this.submitted() ? (local ?? null) : null);
  }

  /** Marca a tentativa e diz se o envio pode seguir. */
  begin(valid: boolean): boolean {
    this.submitted.set(true);
    if (!valid || this.saving()) {
      return false;
    }
    this.saving.set(true);
    this.problem.set(null);
    return true;
  }

  fail(problem: ApiProblem): void {
    this.saving.set(false);
    this.problem.set(problem);
  }
}

/** Dimensão da visão do cliente que depende de uma fase ainda não entregue. */
export interface UnavailableDimension {
  readonly label: string;
  readonly phase: number;
  readonly reason: string;
}

export const DIRECTION_LABELS: Readonly<Record<string, string>> = {
  inflow: 'Entrada',
  outflow: 'Saída',
};

export function directionLabel(direction: string): string {
  return DIRECTION_LABELS[direction] ?? direction;
}
