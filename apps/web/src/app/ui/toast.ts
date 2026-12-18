import { ChangeDetectionStrategy, Component, Injectable, inject, signal } from '@angular/core';

import type { AccentState } from './values';

export interface Toast {
  readonly id: number;
  readonly message: string;
  readonly state: AccentState;
}

@Injectable({ providedIn: 'root' })
export class ToastService {
  private readonly items = signal<readonly Toast[]>([]);
  private seq = 0;

  readonly toasts = this.items.asReadonly();

  push(message: string, state: AccentState = 'neutral', ttl = 5000): void {
    const id = ++this.seq;
    this.items.update((list) => [...list, { id, message, state }]);
    setTimeout(() => this.dismiss(id), ttl);
  }

  dismiss(id: number): void {
    this.items.update((list) => list.filter((t) => t.id !== id));
  }
}

@Component({
  selector: 'hx-toast-host',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @for (toast of toasts(); track toast.id) {
      <div class="toast" role="status">
        <span class="dot" [class]="toast.state"></span>
        <span class="text">{{ toast.message }}</span>
        <button type="button" class="circular" (click)="dismiss(toast.id)" aria-label="Dispensar">×</button>
      </div>
    }
  `,
  styles: `
    :host {
      position: fixed;
      right: var(--s-5);
      bottom: var(--s-5);
      z-index: var(--z-toast);
      display: flex;
      flex-direction: column;
      gap: var(--s-2);
      pointer-events: none;
    }

    .toast {
      pointer-events: auto;
      display: flex;
      align-items: center;
      gap: var(--s-3);
      padding: 12px 12px 12px 16px;
      min-width: 260px;
      background: var(--glass);
      border: 1px solid var(--line);
      border-radius: var(--r-pill);
      box-shadow: inset 0 1px 0 var(--glass-edge), var(--shadow);
      backdrop-filter: var(--glass-blur);
      -webkit-backdrop-filter: var(--glass-blur);
      animation: hx-toast-in 0.45s var(--ease);
    }

    .text {
      flex: 1;
      font-size: 13px;
      color: var(--fg-body);
    }

    @keyframes hx-toast-in {
      from {
        opacity: 0;
        transform: translateY(10px);
      }
    }
  `,
})
export class HxToastHost {
  private readonly service = inject(ToastService);

  readonly toasts = this.service.toasts;

  dismiss(id: number): void {
    this.service.dismiss(id);
  }
}
