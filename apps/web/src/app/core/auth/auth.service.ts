import { HttpClient } from '@angular/common/http';
import { Injectable, computed, inject, signal } from '@angular/core';
import { Router } from '@angular/router';
import { Observable, catchError, of, tap, throwError } from 'rxjs';

import { API_BASE_URL } from '../api/api.config';
import {
  EnrollResponse,
  LoginResponse,
  Principal,
  TokenResponse,
  isMfaChallenge,
  isMfaSetupChallenge,
} from './auth.models';

@Injectable({ providedIn: 'root' })
export class AuthService {
  private readonly http = inject(HttpClient);
  private readonly router = inject(Router);

  private readonly token = signal<string | null>(null);
  private readonly profile = signal<Principal | null>(null);
  private readonly bootstrapped = signal(false);

  readonly principal = this.profile.asReadonly();
  readonly isAuthenticated = computed(() => this.token() !== null);
  readonly isBootstrapped = this.bootstrapped.asReadonly();

  accessToken(): string | null {
    return this.token();
  }

  can(permission: string): boolean {
    return this.profile()?.permissions.includes(permission) ?? false;
  }

  login(email: string, password: string): Observable<LoginResponse> {
    return this.http
      .post<LoginResponse>(`${API_BASE_URL}/auth/login`, { email, password }, { withCredentials: true })
      .pipe(tap((response) => this.consume(response)));
  }

  verifyMfa(mfaToken: string, code: string): Observable<LoginResponse> {
    return this.http
      .post<LoginResponse>(
        `${API_BASE_URL}/auth/mfa/verify`,
        { mfa_token: mfaToken, code },
        { withCredentials: true },
      )
      .pipe(tap((response) => this.consume(response)));
  }

  enrollWithSetupToken(setupToken: string): Observable<EnrollResponse> {
    return this.http.post<EnrollResponse>(
      `${API_BASE_URL}/auth/mfa/setup/enroll`,
      { setup_token: setupToken },
      { withCredentials: true },
    );
  }

  activateWithSetupToken(setupToken: string, code: string): Observable<LoginResponse> {
    return this.http
      .post<LoginResponse>(
        `${API_BASE_URL}/auth/mfa/setup/activate`,
        { setup_token: setupToken, code },
        { withCredentials: true },
      )
      .pipe(tap((response) => this.consume(response)));
  }

  refresh(): Observable<TokenResponse | null> {
    return this.http
      .post<TokenResponse>(`${API_BASE_URL}/auth/refresh`, {}, { withCredentials: true })
      .pipe(
        tap((response) => this.token.set(response.access_token)),
        catchError(() => {
          this.token.set(null);
          return of(null);
        }),
      );
  }

  loadPrincipal(): Observable<Principal | null> {
    if (!this.token()) {
      return of(null);
    }
    return this.http.get<Principal>(`${API_BASE_URL}/auth/me`).pipe(
      tap((principal) => this.profile.set(principal)),
      catchError((error) => {
        this.profile.set(null);
        return throwError(() => error);
      }),
    );
  }

  async bootstrap(): Promise<void> {
    if (this.bootstrapped()) {
      return;
    }
    const token = await this.refresh().toPromise();
    if (token) {
      await this.loadPrincipal().toPromise();
    }
    this.bootstrapped.set(true);
  }

  logout(): void {
    this.http
      .post(`${API_BASE_URL}/auth/logout`, {}, { withCredentials: true })
      .pipe(catchError(() => of(null)))
      .subscribe(() => {
        this.clear();
        void this.router.navigate(['/entrar']);
      });
  }

  clear(): void {
    this.token.set(null);
    this.profile.set(null);
  }

  private consume(response: LoginResponse): void {
    if (isMfaChallenge(response) || isMfaSetupChallenge(response)) {
      return;
    }
    this.token.set(response.access_token);
  }
}
