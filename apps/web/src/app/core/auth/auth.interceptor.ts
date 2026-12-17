import { HttpErrorResponse, HttpInterceptorFn } from '@angular/common/http';
import { inject } from '@angular/core';
import { Router } from '@angular/router';
import { catchError, switchMap, throwError } from 'rxjs';

import { API_BASE_URL } from '../api/api.config';
import { AuthService } from './auth.service';

const publicPaths = ['/auth/login', '/auth/refresh', '/auth/mfa/verify', '/auth/mfa/setup/'];

function isPublic(url: string): boolean {
  return publicPaths.some((path) => url.includes(`${API_BASE_URL}${path}`));
}

export const authInterceptor: HttpInterceptorFn = (request, next) => {
  const auth = inject(AuthService);
  const router = inject(Router);
  const token = auth.accessToken();

  const authorized =
    token && !isPublic(request.url)
      ? request.clone({ setHeaders: { Authorization: `Bearer ${token}` }, withCredentials: true })
      : request;

  return next(authorized).pipe(
    catchError((error: HttpErrorResponse) => {
      if (error.status !== 401 || isPublic(request.url)) {
        return throwError(() => error);
      }
      return auth.refresh().pipe(
        switchMap((response) => {
          if (!response) {
            auth.clear();
            void router.navigate(['/entrar']);
            return throwError(() => error);
          }
          return next(
            request.clone({
              setHeaders: { Authorization: `Bearer ${response.access_token}` },
              withCredentials: true,
            }),
          );
        }),
      );
    }),
  );
};
