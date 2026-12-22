import { DestroyRef, Signal, computed, inject, signal } from '@angular/core';
import { Observable, Subscription } from 'rxjs';

import { ApiProblem, Collection } from './api.models';
import { problemOf } from './problem';

export type CursorFetch<T, P, M> = (params: P, cursor: string | null) => Observable<Collection<T, M>>;

export interface CursorListOptions<T> {
  /** Identidade do item para evitar duplicatas entre páginas. Padrão: a propriedade `id`. */
  readonly key?: (item: T) => string;
}

export interface CursorList<T, P, M> {
  readonly items: Signal<readonly T[]>;
  /** Primeira página em carregamento (lista vazia ou sendo substituída). */
  readonly loading: Signal<boolean>;
  readonly loadingMore: Signal<boolean>;
  /** Falha ao (re)carregar a primeira página. */
  readonly error: Signal<ApiProblem | null>;
  /** Falha ao buscar a página seguinte; os itens já carregados permanecem. */
  readonly moreError: Signal<ApiProblem | null>;
  readonly hasMore: Signal<boolean>;
  /** `meta` da resposta mais recente. */
  readonly meta: Signal<M | null>;
  /** Envelope cru da primeira página (para chaves irmãs de `data`, como `summary`). */
  readonly envelope: Signal<Collection<T, M> | null>;
  /** `true` depois da primeira resposta bem-sucedida: distingue "ainda não carregou" de "vazio". */
  readonly loaded: Signal<boolean>;
  readonly isEmpty: Signal<boolean>;
  /** Recarrega do início. Sem argumento, repete os últimos parâmetros. Cancela a requisição em curso. */
  reload(params?: P): void;
  /** Busca a página seguinte. Ignorado se não há mais páginas ou se já há carga em andamento. */
  loadMore(): void;
  /** Substitui um item já carregado (mesma chave), por exemplo após editar. */
  replace(item: T): void;
  /** Remove um item já carregado pela chave. */
  remove(key: string): void;
  cancel(): void;
}

function defaultKey<T>(item: T): string {
  const id = (item as { id?: unknown } | null)?.id;
  return typeof id === 'string' || typeof id === 'number' ? String(id) : JSON.stringify(item);
}

/**
 * Lista paginada por cursor, em Signals.
 *
 * ```ts
 * readonly list = cursorList<Transaction, Query>((params, cursor) =>
 *   this.api.get<Collection<Transaction>>('/transactions', { ...params, cursor, limit: 50 }));
 * constructor() { this.list.reload({ status: 'settled' }); }
 * ```
 *
 * Em contexto de injeção, a requisição pendente é cancelada quando o dono é destruído.
 */
export function cursorList<T, P = Record<string, unknown>, M = Record<string, unknown>>(
  fetchPage: CursorFetch<T, P, M>,
  options: CursorListOptions<T> = {},
): CursorList<T, P, M> {
  const keyOf = options.key ?? defaultKey;

  const items = signal<readonly T[]>([]);
  const loading = signal(false);
  const loadingMore = signal(false);
  const error = signal<ApiProblem | null>(null);
  const moreError = signal<ApiProblem | null>(null);
  const hasMore = signal(false);
  const meta = signal<M | null>(null);
  const envelope = signal<Collection<T, M> | null>(null);
  const loaded = signal(false);

  let params: P | undefined;
  let cursor: string | null = null;
  let pending: Subscription | null = null;
  let generation = 0;

  const cancel = (): void => {
    pending?.unsubscribe();
    pending = null;
    loading.set(false);
    loadingMore.set(false);
  };

  const applyPage = (page: Collection<T, M>): void => {
    cursor = page.page?.next_cursor ?? null;
    hasMore.set(Boolean(page.page?.has_more) && cursor !== null);
    if (page.meta !== undefined) {
      meta.set(page.meta);
    }
  };

  const reload = (next?: P): void => {
    if (next !== undefined) {
      params = next;
    }
    cancel();
    const current = ++generation;
    cursor = null;
    loading.set(true);
    error.set(null);
    moreError.set(null);
    pending = fetchPage(params as P, null).subscribe({
      next: (page) => {
        if (current !== generation) {
          return;
        }
        const seen = new Set<string>();
        items.set(
          (page.data ?? []).filter((item) => {
            const key = keyOf(item);
            return seen.has(key) ? false : (seen.add(key), true);
          }),
        );
        meta.set(page.meta ?? null);
        envelope.set(page);
        applyPage(page);
        loaded.set(true);
        loading.set(false);
      },
      error: (cause: unknown) => {
        if (current !== generation) {
          return;
        }
        items.set([]);
        hasMore.set(false);
        error.set(problemOf(cause));
        loading.set(false);
      },
    });
  };

  const loadMore = (): void => {
    if (!hasMore() || loading() || loadingMore() || cursor === null) {
      return;
    }
    const current = generation;
    loadingMore.set(true);
    moreError.set(null);
    pending = fetchPage(params as P, cursor).subscribe({
      next: (page) => {
        if (current !== generation) {
          return;
        }
        const seen = new Set(items().map(keyOf));
        const fresh = (page.data ?? []).filter((item) => {
          const key = keyOf(item);
          return seen.has(key) ? false : (seen.add(key), true);
        });
        items.update((list) => [...list, ...fresh]);
        applyPage(page);
        loadingMore.set(false);
      },
      error: (cause: unknown) => {
        if (current !== generation) {
          return;
        }
        moreError.set(problemOf(cause));
        loadingMore.set(false);
      },
    });
  };

  try {
    inject(DestroyRef).onDestroy(() => {
      generation++;
      cancel();
    });
  } catch {
    // Fora de contexto de injeção (teste, uso manual): quem criou chama cancel().
  }

  return {
    items: items.asReadonly(),
    loading: loading.asReadonly(),
    loadingMore: loadingMore.asReadonly(),
    error: error.asReadonly(),
    moreError: moreError.asReadonly(),
    hasMore: hasMore.asReadonly(),
    meta: meta.asReadonly(),
    envelope: envelope.asReadonly(),
    loaded: loaded.asReadonly(),
    isEmpty: computed(() => loaded() && !loading() && error() === null && items().length === 0),
    reload,
    loadMore,
    replace: (item) => {
      const key = keyOf(item);
      items.update((list) => list.map((existing) => (keyOf(existing) === key ? item : existing)));
    },
    remove: (key) => items.update((list) => list.filter((existing) => keyOf(existing) !== key)),
    cancel: () => {
      generation++;
      cancel();
    },
  };
}
