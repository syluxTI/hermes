import { Injectable, computed, signal } from '@angular/core';

export type Theme = 'paper' | 'ink';

export const THEME_STORAGE_KEY = 'hermes_theme';

const LEGACY_STORAGE_KEY = 'hermes.theme';

export type ThemePersistence = 'undecided' | 'allowed' | 'refused';

@Injectable({ providedIn: 'root' })
export class ThemeService {
  private readonly current = signal<Theme>(this.resolveInitial());
  private readonly persistence = signal<ThemePersistence>('undecided');

  readonly theme = this.current.asReadonly();

  readonly persists = this.persistence.asReadonly();
  readonly remembered = computed(() => this.persistence() === 'allowed');

  constructor() {
    this.apply(this.current());
    this.watchSystem();
  }

  toggle(): void {
    this.set(this.current() === 'paper' ? 'ink' : 'paper');
  }

  set(theme: Theme): void {
    this.current.set(theme);
    this.apply(theme);
    if (this.persistence() === 'allowed') {
      this.write(theme);
    }
  }

  setPreferencesAllowed(allowed: boolean): void {
    this.persistence.set(allowed ? 'allowed' : 'refused');
    if (allowed) {
      this.write(this.current());
      return;
    }
    this.forget();
    const system = this.fromSystem();
    this.current.set(system);
    this.apply(system);
  }

  private watchSystem(): void {
    if (typeof matchMedia !== 'function') {
      return;
    }
    const query = matchMedia('(prefers-color-scheme: dark)');
    if (typeof query.addEventListener !== 'function') {
      return;
    }
    query.addEventListener('change', (event) => {
      if (this.persistence() === 'allowed') {
        return;
      }
      const theme: Theme = event.matches ? 'ink' : 'paper';
      this.current.set(theme);
      this.apply(theme);
    });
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
    return this.readStored() ?? this.fromSystem();
  }

  private fromSystem(): Theme {
    if (typeof matchMedia === 'function' && matchMedia('(prefers-color-scheme: dark)').matches) {
      return 'ink';
    }
    return 'paper';
  }

  private write(theme: Theme): void {
    try {
      localStorage.setItem(THEME_STORAGE_KEY, theme);
    } catch {
      return;
    }
  }

  private forget(): void {
    try {
      localStorage.removeItem(THEME_STORAGE_KEY);
      localStorage.removeItem(LEGACY_STORAGE_KEY);
    } catch {
      return;
    }
  }

  private readStored(): Theme | null {
    try {
      const value = localStorage.getItem(THEME_STORAGE_KEY) ?? localStorage.getItem(LEGACY_STORAGE_KEY);
      return value === 'paper' || value === 'ink' ? value : null;
    } catch {
      return null;
    }
  }
}
