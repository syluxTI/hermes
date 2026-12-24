import { Injectable, computed, inject, signal } from '@angular/core';
import { Observable, firstValueFrom, tap } from 'rxjs';

import { ApiProblem, ApiService, Collection, problemOf } from '../api';
import { ThemeService } from '../theme/theme.service';
import {
  AcceptanceContext,
  AcceptanceState,
  CookieConsent,
  CookieDecision,
  CookieState,
  LegalAcceptance,
  LegalDocument,
  LegalKind,
  LegalPending,
  LegalSlug,
} from './legal.models';

@Injectable({ providedIn: 'root' })
export class LegalService {
  private readonly api = inject(ApiService);
  private readonly themes = inject(ThemeService);

  private readonly cookies = signal<CookieState | null>(null);
  private readonly cookiesProblem = signal<ApiProblem | null>(null);
  private readonly cookiesLoading = signal(false);
  private readonly pending = signal<readonly LegalPending[] | null>(null);
  private inFlight: Promise<readonly LegalPending[]> | null = null;

  readonly cookieState = this.cookies.asReadonly();
  readonly cookieProblem = this.cookiesProblem.asReadonly();
  readonly cookieLoading = this.cookiesLoading.asReadonly();

  readonly needsCookieDecision = computed(() => this.cookies()?.needs_decision === true);
  readonly consent = computed<CookieConsent | null>(() => this.cookies()?.consent ?? null);
  readonly pendingAcceptances = computed<readonly LegalPending[]>(() => this.pending() ?? []);
  readonly hasPendingAcceptance = computed(() => this.pendingAcceptances().length > 0);

  loadCookieState(): void {
    if (this.cookiesLoading()) {
      return;
    }
    this.cookiesLoading.set(true);
    this.cookiesProblem.set(null);
    this.api.get<CookieState>('/legal/cookies', undefined, { silent: true, credentials: true }).subscribe({
      next: (state) => {
        this.cookiesLoading.set(false);
        this.adopt(state);
      },
      error: (error: unknown) => {
        this.cookiesLoading.set(false);
        this.cookiesProblem.set(problemOf(error));
      },
    });
  }

  recordConsent(decision: CookieDecision, preferences: boolean): Observable<CookieConsent> {
    return this.api
      .put<CookieConsent>('/legal/cookies/consent', { decision, preferences }, { silent: true, credentials: true })
      .pipe(
        tap((consent) => {
          const state = this.cookies();
          if (state) {
            this.adopt({ ...state, consent, needs_decision: false });
            return;
          }
          this.themes.setPreferencesAllowed(consent.preferences);
        }),
      );
  }

  consentHistory(): Observable<Collection<CookieConsent>> {
    return this.api.get<Collection<CookieConsent>>('/legal/cookies/history', undefined, { credentials: true });
  }

  documents(): Observable<Collection<LegalDocument>> {
    return this.api.get<Collection<LegalDocument>>('/legal/documents', undefined, { silent: true });
  }

  document(slug: LegalSlug): Observable<LegalDocument> {
    return this.api.get<LegalDocument>(`/legal/documents/${slug}`, undefined, { silent: true });
  }

  acceptances(): Observable<AcceptanceState> {
    return this.api.get<AcceptanceState>('/legal/acceptances/me', undefined, { silent: true });
  }

  accept(
    document: { readonly kind: LegalKind; readonly version: string; readonly content_sha256: string },
    context: AcceptanceContext,
  ): Observable<LegalAcceptance> {
    return this.api.post<LegalAcceptance>(
      '/legal/acceptances',
      {
        kind: document.kind,
        version: document.version,
        content_sha256: document.content_sha256,
        context,
      },
      { silent: true },
    );
  }

  ensurePending(): Promise<readonly LegalPending[]> {
    const known = this.pending();
    if (known) {
      return Promise.resolve(known);
    }
    if (!this.inFlight) {
      this.inFlight = firstValueFrom(this.acceptances())
        .then(
          (state) => {
            const list = state.pending ?? [];
            this.pending.set(list);
            return list;
          },
          () => [] as readonly LegalPending[],
        )
        .finally(() => {
          this.inFlight = null;
        });
    }
    return this.inFlight;
  }

  setPending(list: readonly LegalPending[]): void {
    this.inFlight = null;
    this.pending.set(list);
  }

  invalidatePending(): void {
    this.inFlight = null;
    this.pending.set(null);
  }

  private adopt(state: CookieState): void {
    this.cookies.set(state);
    const consent = state.consent;
    if (consent) {
      this.themes.setPreferencesAllowed(consent.preferences);
    }
  }
}
