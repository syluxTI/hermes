import { HttpErrorResponse, HttpInterceptorFn } from '@angular/common/http';
import { Injector, inject } from '@angular/core';
import { Router } from '@angular/router';
import { catchError, throwError } from 'rxjs';

import { LegalService } from '../legal/legal.service';
import { ToastService } from '../../ui/toast';
import { API_BASE_URL } from './api.config';
import { SILENT_ERRORS } from './api.service';
import { problemOf } from './problem';

const WINDOW_MS = 4000;
let lastForbiddenAt = 0;

export const LEGAL_GATE_ROUTE = '/aceite-legal';

export const LEGAL_ACCEPTANCE_REQUIRED = 'legal_acceptance_required';

/**
 * Tratamento global de erro de API. Fica por fora do `authInterceptor`, portanto só vê o erro
 * definitivo (depois da tentativa de renovar a sessão). O 401 irrecuperável já é tratado lá
 * (limpa a sessão e volta ao login); aqui só o 403 vira aviso, uma vez por rajada.
 */
export const apiErrorInterceptor: HttpInterceptorFn = (request, next) => {
  const toast = inject(ToastService);
  const router = inject(Router);
  const injector = inject(Injector);

  return next(request).pipe(
    catchError((error: unknown) => {
      if (!(error instanceof HttpErrorResponse) || error.status !== 403 || !request.url.startsWith(API_BASE_URL)) {
        return throwError(() => error);
      }

      const problem = problemOf(error);

      if (problem.code === LEGAL_ACCEPTANCE_REQUIRED) {
        injector.get(LegalService).invalidatePending();
        if (router.url.split('?')[0] !== LEGAL_GATE_ROUTE) {
          toast.push(problem.detail, 'warn');
          void router.navigate([LEGAL_GATE_ROUTE]);
        }
        return throwError(() => error);
      }

      if (!request.context.get(SILENT_ERRORS)) {
        const now = Date.now();
        if (now - lastForbiddenAt > WINDOW_MS) {
          lastForbiddenAt = now;
          toast.push(`Sem permissão. ${problem.detail}`, 'warn');
        }
      }
      return throwError(() => error);
    }),
  );
};
