import { HttpErrorResponse } from '@angular/common/http';
import { Injectable, computed, inject, signal } from '@angular/core';

import { Collection } from '../api/api.models';
import { ApiService } from '../api/api.service';

interface NotificationsMeta {
  unread_count?: number;
}

const POLL_MS = 60_000;
const MIN_GAP_MS = 5_000;
const MAX_BACKOFF_MS = 10 * 60_000;
const UNAVAILABLE_TTL_MS = 5 * 60_000;
const UNAVAILABLE_KEY = 'hermes.notifications.unavailable';

function readUnavailableUntil(): number {
  try {
    const until = Number(sessionStorage.getItem(UNAVAILABLE_KEY));
    return Number.isFinite(until) ? until : 0;
  } catch {
    return 0;
  }
}

function writeUnavailableUntil(until: number): void {
  try {
    sessionStorage.setItem(UNAVAILABLE_KEY, String(until));
  } catch {
    return;
  }
}

/** Próxima espera após falhas consecutivas: 1 min, 2 min, 4 min… até 10 min. */
export function backoffDelay(failures: number): number {
  return Math.min(MAX_BACKOFF_MS, POLL_MS * 2 ** Math.max(0, failures - 1));
}

/** Rótulo do contador: `null` esconde (zero, desconhecido), acima de 99 vira `99+`. */
export function unreadLabel(count: number | null): string | null {
  if (count === null || !Number.isFinite(count) || count <= 0) {
    return null;
  }
  return count > 99 ? '99+' : String(Math.trunc(count));
}

/**
 * Contador de notificações não lidas do sino.
 *
 * Falha é silenciosa por desenho: o contador some (desconhecido não é zero) e nada é exibido.
 * Rota inexistente (404/405/501) desliga a sondagem por 5 minutos, inclusive entre recargas da
 * aba (marca em `sessionStorage`); outras falhas recuam exponencialmente. Assim o erro de rede
 * não se repete no console enquanto o backend não expõe a rota.
 */
@Injectable({ providedIn: 'root' })
export class NotificationsService {
  private readonly api = inject(ApiService);

  private readonly count = signal<number | null>(null);
  private timer: ReturnType<typeof setInterval> | null = null;
  private lastAttempt = 0;
  private notBefore = 0;
  private failures = 0;
  private unavailableUntil = readUnavailableUntil();
  private inFlight = false;

  /** Não lidas; `null` quando ainda não se sabe ou a consulta falhou. */
  readonly unread = this.count.asReadonly();
  readonly label = computed(() => unreadLabel(this.count()));

  private readonly onVisibility = (): void => {
    if (document.visibilityState === 'visible' && Date.now() - this.lastAttempt >= POLL_MS) {
      this.refresh();
    }
  };

  start(): void {
    if (this.timer !== null) {
      return;
    }
    this.refresh(true);
    this.timer = setInterval(() => {
      if (document.visibilityState === 'visible') {
        this.refresh();
      }
    }, POLL_MS);
    document.addEventListener('visibilitychange', this.onVisibility);
  }

  stop(): void {
    if (this.timer !== null) {
      clearInterval(this.timer);
      this.timer = null;
    }
    document.removeEventListener('visibilitychange', this.onVisibility);
    this.count.set(null);
    this.failures = 0;
    this.notBefore = 0;
    this.lastAttempt = 0;
  }

  /**
   * Atualiza o contador. `force` ignora o intervalo mínimo e o recuo (use depois de marcar como
   * lida); nunca ignora a pausa da rota declarada inexistente.
   */
  refresh(force = false): void {
    const now = Date.now();
    if (now < this.unavailableUntil || this.inFlight) {
      return;
    }
    if (!force && (now - this.lastAttempt < MIN_GAP_MS || now < this.notBefore)) {
      return;
    }
    this.lastAttempt = now;
    this.inFlight = true;
    this.api
      .get<Collection<unknown, NotificationsMeta>>('/notifications', { unread: true, limit: 1 }, { silent: true })
      .subscribe({
        next: (response) => {
          this.inFlight = false;
          this.failures = 0;
          this.notBefore = 0;
          const value = response?.meta?.unread_count;
          this.count.set(typeof value === 'number' ? value : null);
        },
        error: (error: unknown) => {
          this.inFlight = false;
          this.count.set(null);
          const status = error instanceof HttpErrorResponse ? error.status : 0;
          if (status === 404 || status === 405 || status === 501) {
            this.unavailableUntil = Date.now() + UNAVAILABLE_TTL_MS;
            writeUnavailableUntil(this.unavailableUntil);
            return;
          }
          this.failures++;
          this.notBefore = Date.now() + backoffDelay(this.failures);
        },
      });
  }
}
