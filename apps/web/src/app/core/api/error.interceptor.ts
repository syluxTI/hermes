import { HttpErrorResponse, HttpInterceptorFn } from '@angular/common/http';
import { inject } from '@angular/core';
import { catchError, throwError } from 'rxjs';

import { ToastService } from '../../ui/toast';
import { API_BASE_URL } from './api.config';
import { SILENT_ERRORS } from './api.service';
import { problemOf } from './problem';

const WINDOW_MS = 4000;
let lastForbiddenAt = 0;

/**
 * Tratamento global de erro de API. Fica por fora do `authInterceptor`, portanto só vê o erro
 * definitivo (depois da tentativa de renovar a sessão). O 401 irrecuperável já é tratado lá
 * (limpa a sessão e volta ao login); aqui só o 403 vira aviso, uma vez por rajada.
 */
export const apiErrorInterceptor: HttpInterceptorFn = (request, next) => {
  const toast = inject(ToastService);

  return next(request).pipe(
    catchError((error: unknown) => {
      if (
        error instanceof HttpErrorResponse &&
        error.status === 403 &&
        request.url.startsWith(API_BASE_URL) &&
        !request.context.get(SILENT_ERRORS)
      ) {
        const now = Date.now();
        if (now - lastForbiddenAt > WINDOW_MS) {
          lastForbiddenAt = now;
          toast.push(`Sem permissão. ${problemOf(error).detail}`, 'warn');
        }
      }
      return throwError(() => error);
    }),
  );
};
