import { HttpErrorResponse } from '@angular/common/http';
import { Signal, computed } from '@angular/core';
import { rxResource } from '@angular/core/rxjs-interop';
import { Observable } from 'rxjs';

import { ApiProblem } from './api.models';
import { problemOf } from './problem';

export interface ApiResource<T> {
  /** Valor carregado; `undefined` enquanto não há resposta (ou após erro). */
  readonly value: Signal<T | undefined>;
  readonly loading: Signal<boolean>;
  readonly error: Signal<ApiProblem | null>;
  /** Refaz a requisição com os parâmetros atuais. */
  reload(): void;
  /** Substitui o valor localmente (ex.: resposta de um PUT), sem nova requisição. */
  set(value: T): void;
}

export interface ApiResourceOptions<T, P> {
  /**
   * Parâmetros reativos (lidos como Signals). Sempre que mudam, o recurso recarrega e a requisição
   * anterior é cancelada. Devolver `undefined` deixa o recurso ocioso (ex.: id ainda não resolvido).
   */
  readonly params: () => P | undefined;
  readonly load: (params: P) => Observable<T>;
}

function unwrap(error: unknown): unknown {
  if (error instanceof HttpErrorResponse) {
    return error;
  }
  const cause = (error as { cause?: unknown } | null | undefined)?.cause;
  return cause instanceof HttpErrorResponse ? cause : error;
}

/**
 * Recurso único com estados, sobre o `rxResource` do Angular (API estável desde a versão 22).
 * Precisa de contexto de injeção (inicializador de campo ou construtor).
 *
 * ```ts
 * readonly id = input.required<string>();
 * readonly account = apiResource({
 *   params: () => this.id(),
 *   load: (id) => this.api.get<Account>(`/financial-accounts/${id}`),
 * });
 * ```
 */
export function apiResource<T, P>(options: ApiResourceOptions<T, P>): ApiResource<T> {
  const ref = rxResource<T, P | undefined>({
    params: options.params,
    stream: ({ params }) => options.load(params as P),
  });

  return {
    value: computed(() => (ref.hasValue() ? (ref.value() as T) : undefined)),
    loading: computed(() => ref.isLoading()),
    error: computed(() => {
      const failure = ref.error();
      return failure ? problemOf(unwrap(failure)) : null;
    }),
    reload: () => {
      ref.reload();
    },
    set: (value) => ref.set(value),
  };
}
