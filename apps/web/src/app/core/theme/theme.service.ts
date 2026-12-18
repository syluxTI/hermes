import { Injectable, signal } from '@angular/core';

export type Theme = 'paper' | 'ink';

const STORAGE_KEY = 'hermes.theme';

@Injectable({ providedIn: 'root' })
export class ThemeService {
  private readonly current = signal<Theme>(this.resolveInitial());

  readonly theme = this.current.asReadonly();

  constructor() {
    this.apply(this.current());
  }

  toggle(): void {
    this.set(this.current() === 'paper' ? 'ink' : 'paper');
  }

  set(theme: Theme): void {
    this.current.set(theme);
    this.apply(theme);
    try {
      localStorage.setItem(STORAGE_KEY, theme);
    } catch {
      return;
    }
  }

  private apply(theme: Theme): void {
    const root = document.documentElement;
    if (theme === 'ink') {
      root.setAttribute('data-theme', 'ink');
    } else {
      root.removeAttribute('data-theme');
    }
    root.style.colorScheme = theme === 'ink' ? 'dark' : 'light';
  }

  private resolveInitial(): Theme {
    const stored = this.readStored();
    if (stored) {
      return stored;
    }
    if (typeof matchMedia === 'function' && matchMedia('(prefers-color-scheme: dark)').matches) {
      return 'ink';
    }
    return 'paper';
  }

  private readStored(): Theme | null {
    try {
      const value = localStorage.getItem(STORAGE_KEY);
      return value === 'paper' || value === 'ink' ? value : null;
    } catch {
      return null;
    }
  }
}
