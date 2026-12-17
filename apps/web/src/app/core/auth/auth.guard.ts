import { inject } from '@angular/core';
import { CanActivateFn, Router } from '@angular/router';

import { AuthService } from './auth.service';

export const authGuard: CanActivateFn = async (route) => {
  const auth = inject(AuthService);
  const router = inject(Router);

  await auth.bootstrap();

  if (!auth.isAuthenticated()) {
    return router.createUrlTree(['/entrar']);
  }

  const required = route.data?.['permission'] as string | undefined;
  if (required && !auth.can(required)) {
    return router.createUrlTree(['/sem-permissao']);
  }
  return true;
};

export const guestGuard: CanActivateFn = async () => {
  const auth = inject(AuthService);
  const router = inject(Router);

  await auth.bootstrap();

  if (auth.isAuthenticated()) {
    return router.createUrlTree(['/visao-geral']);
  }
  return true;
};
