import {
  HttpClient,
  HttpContext,
  HttpContextToken,
  HttpErrorResponse,
  HttpEventType,
  HttpHeaders,
  HttpParams,
  HttpResponse,
} from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { Observable, catchError, filter, from, map, switchMap, tap, throwError } from 'rxjs';

import { API_BASE_URL } from './api.config';

export type QueryValue = string | number | boolean | null | undefined | readonly (string | number)[];
export type Query = Readonly<Record<string, QueryValue>>;

/** Marca a requisição para que o tratamento global não exiba toast em caso de erro. */
export const SILENT_ERRORS = new HttpContextToken<boolean>(() => false);

export interface ApiOptions {
  readonly query?: Query;
  /** `true` gera uma chave nova; uma string reaproveita a chave (repetição segura da mesma operação). */
  readonly idempotencyKey?: string | true;
  readonly headers?: Readonly<Record<string, string>>;
  /** Suprime o toast global de erro (403). Use em sondagens de fundo. */
  readonly silent?: boolean;
  readonly credentials?: boolean;
}

export type UploadEvent<T> =
  | { readonly kind: 'progress'; readonly loaded: number; readonly total: number | null; readonly percent: number | null }
  | { readonly kind: 'done'; readonly body: T };

export interface DownloadedFile {
  readonly blob: Blob;
  /** Nome vindo de `Content-Disposition`; `null` se o servidor não informou. */
  readonly filename: string | null;
  readonly contentType: string | null;
}

/** Chave de idempotência para o cabeçalho `Idempotency-Key`. */
export function newIdempotencyKey(): string {
  return crypto.randomUUID();
}

/**
 * Monta a query string: descarta `null`, `undefined`, string vazia e array vazio; serializa
 * array separando por vírgula; booleano vira `true`/`false`.
 */
export function buildParams(query?: Query): HttpParams {
  let params = new HttpParams();
  if (!query) {
    return params;
  }
  for (const [key, value] of Object.entries(query)) {
    if (value === null || value === undefined) {
      continue;
    }
    if (Array.isArray(value)) {
      const parts = (value as readonly (string | number)[]).map(String).filter((part) => part !== '');
      if (parts.length > 0) {
        params = params.set(key, parts.join(','));
      }
      continue;
    }
    const text = String(value);
    if (text !== '') {
      params = params.set(key, text);
    }
  }
  return params;
}

/** Extrai o nome do arquivo de `Content-Disposition` (`filename*=UTF-8''…` tem precedência). */
export function filenameFromDisposition(header: string | null | undefined): string | null {
  if (!header) {
    return null;
  }
  const extended = /filename\*\s*=\s*(?:UTF-8|utf-8)''([^;]+)/.exec(header);
  if (extended) {
    try {
      return decodeURIComponent(extended[1].trim().replace(/^"|"$/g, ''));
    } catch {
      return extended[1].trim();
    }
  }
  const quoted = /filename\s*=\s*"((?:[^"\\]|\\.)*)"/.exec(header);
  if (quoted) {
    return quoted[1].replace(/\\(.)/g, '$1');
  }
  const bare = /filename\s*=\s*([^;]+)/.exec(header);
  return bare ? bare[1].trim() : null;
}

/** Dispara o salvamento de um Blob pelo navegador. */
export function saveBlob(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  link.rel = 'noopener';
  document.body.appendChild(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

/** Camada fina sobre `HttpClient`: caminhos relativos a `API_BASE_URL`, sem regra de negócio. */
@Injectable({ providedIn: 'root' })
export class ApiService {
  private readonly http = inject(HttpClient);

  url(path: string): string {
    return `${API_BASE_URL}${path.startsWith('/') ? path : `/${path}`}`;
  }

  get<T>(path: string, query?: Query, options: Omit<ApiOptions, 'query'> = {}): Observable<T> {
    return this.http.get<T>(this.url(path), this.build({ ...options, query }));
  }

  post<T>(path: string, body: unknown = {}, options: ApiOptions = {}): Observable<T> {
    return this.http.post<T>(this.url(path), body, this.build(options));
  }

  put<T>(path: string, body: unknown = {}, options: ApiOptions = {}): Observable<T> {
    return this.http.put<T>(this.url(path), body, this.build(options));
  }

  patch<T>(path: string, body: unknown = {}, options: ApiOptions = {}): Observable<T> {
    return this.http.patch<T>(this.url(path), body, this.build(options));
  }

  delete<T = void>(path: string, options: ApiOptions = {}): Observable<T> {
    return this.http.delete<T>(this.url(path), this.build(options));
  }

  /**
   * Envio multipart com progresso. Emite `progress` enquanto sobe e `done` com o corpo da resposta.
   * Não defina `Content-Type`: o navegador gera o boundary a partir do `FormData`.
   */
  upload<T>(path: string, form: FormData, options: ApiOptions = {}): Observable<UploadEvent<T>> {
    return this.http
      .post<T>(this.url(path), form, { ...this.build(options), observe: 'events', reportProgress: true })
      .pipe(
        filter((event) => event.type === HttpEventType.UploadProgress || event.type === HttpEventType.Response),
        map((event): UploadEvent<T> => {
          if (event.type === HttpEventType.UploadProgress) {
            const total = event.total ?? null;
            return {
              kind: 'progress',
              loaded: event.loaded,
              total,
              percent: total ? Math.min(100, Math.round((event.loaded / total) * 100)) : null,
            };
          }
          return { kind: 'done', body: (event as HttpResponse<T>).body as T };
        }),
      );
  }

  /**
   * Baixa um arquivo como Blob (exportações), lendo o nome de `Content-Disposition`.
   * Erro com corpo JSON (RFC 7807) é reconvertido para que `problemOf` leia o `detail`.
   */
  download(
    path: string,
    query?: Query,
    options: Omit<ApiOptions, 'query'> & { readonly method?: 'GET' | 'POST'; readonly body?: unknown } = {},
  ): Observable<DownloadedFile> {
    const built = this.build({ ...options, query });
    return this.http
      .request(options.method ?? 'GET', this.url(path), {
        ...built,
        body: options.body,
        observe: 'response',
        responseType: 'blob',
      })
      .pipe(
        map((response) => ({
          blob: response.body ?? new Blob(),
          filename: filenameFromDisposition(response.headers.get('Content-Disposition')),
          contentType: response.headers.get('Content-Type'),
        })),
        catchError((error: unknown) => this.unwrapBlobError(error)),
      );
  }

  /** Baixa e salva no navegador. `fallbackName` só é usado se o servidor não nomear o arquivo. */
  downloadAndSave(
    path: string,
    query: Query | undefined,
    fallbackName: string,
    options: Omit<ApiOptions, 'query'> & { readonly method?: 'GET' | 'POST'; readonly body?: unknown } = {},
  ): Observable<DownloadedFile> {
    return this.download(path, query, options).pipe(tap((file) => saveBlob(file.blob, file.filename ?? fallbackName)));
  }

  private build(options: ApiOptions): {
    headers: HttpHeaders;
    params: HttpParams;
    context: HttpContext;
    withCredentials: boolean;
  } {
    let headers = new HttpHeaders(options.headers ? { ...options.headers } : {});
    if (options.idempotencyKey) {
      headers = headers.set(
        'Idempotency-Key',
        options.idempotencyKey === true ? newIdempotencyKey() : options.idempotencyKey,
      );
    }
    return {
      headers,
      params: buildParams(options.query),
      context: new HttpContext().set(SILENT_ERRORS, options.silent ?? false),
      withCredentials: options.credentials ?? false,
    };
  }

  private unwrapBlobError(error: unknown): Observable<never> {
    if (!(error instanceof HttpErrorResponse) || !(error.error instanceof Blob)) {
      return throwError(() => error);
    }
    const source = error;
    return from((source.error as Blob).text()).pipe(
      switchMap((text) => {
        let body: unknown = null;
        try {
          body = JSON.parse(text);
        } catch {
          body = null;
        }
        return throwError(
          () =>
            new HttpErrorResponse({
              error: body,
              headers: source.headers,
              status: source.status,
              statusText: source.statusText,
              url: source.url ?? undefined,
            }),
        );
      }),
    );
  }
}
