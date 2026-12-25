/** Página de uma coleção paginada por cursor opaco (API_SPECIFICATION §1). */
export interface PageInfo {
  next_cursor?: string;
  has_more: boolean;
}

/**
 * Envelope de coleção da API. `data` é sempre array. `meta` e chaves irmãs (ex.: `summary` do
 * staging) variam por rota: informe o tipo em `M`.
 */
export interface Collection<T, M = Record<string, unknown>> {
  data: T[];
  page?: PageInfo;
  meta?: M;
}

export interface ProblemFieldError {
  field: string;
  code: string;
}

/** Corpo de erro RFC 7807 emitido por `internal/platform/httpx`. */
export interface Problem {
  type: string;
  title: string;
  status: number;
  detail?: string;
  request_id?: string;
  errors?: ProblemFieldError[];
}

/** Erro de API já traduzido para exibição. Produzido por `problemOf`. */
export interface ApiProblem {
  /** Status HTTP; `0` quando não houve resposta (sem conexão, CORS, requisição abortada). */
  readonly status: number;
  readonly title: string;
  /** Mensagem pronta para a pessoa: o `detail` do backend quando existe, senão um texto padrão. */
  readonly detail: string;
  /** Mensagem por campo (`errors[].field` → texto em português). */
  readonly fields: Readonly<Record<string, string>>;
  /** Códigos crus de `errors[]`, para decisões de fluxo (ex.: `ocr_unconfirmed`). */
  readonly codes: readonly string[];
  readonly code?: string | null;
  readonly requestId: string | null;
}
