import { TestBed } from '@angular/core/testing';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { THEME_STORAGE_KEY, ThemeService } from './theme.service';

const LEGACY_KEY = 'hermes.theme';

interface FakeQuery {
  matches: boolean;
  readonly listeners: ((event: { matches: boolean }) => void)[];
}

describe('ThemeService · consentimento de preferências', () => {
  let query: FakeQuery;
  let original: typeof matchMedia | undefined;

  function prefersDark(value: boolean): void {
    query.matches = value;
    for (const listener of query.listeners) {
      listener({ matches: value });
    }
  }

  beforeEach(() => {
    localStorage.clear();
    query = { matches: false, listeners: [] };
    original = window.matchMedia;
    Object.defineProperty(window, 'matchMedia', {
      configurable: true,
      writable: true,
      value: () => ({
        get matches() {
          return query.matches;
        },
        media: '(prefers-color-scheme: dark)',
        addEventListener: (_: string, listener: (event: { matches: boolean }) => void) => {
          query.listeners.push(listener);
        },
        removeEventListener: () => undefined,
      }),
    });
    TestBed.configureTestingModule({});
  });

  afterEach(() => {
    Object.defineProperty(window, 'matchMedia', { configurable: true, writable: true, value: original });
    localStorage.clear();
    document.documentElement.removeAttribute('data-theme');
  });

  const service = (): ThemeService => TestBed.inject(ThemeService);

  it('usa a chave nomeada na política de cookies', () => {
    expect(THEME_STORAGE_KEY).toBe('hermes_theme');
  });

  it('não grava nada enquanto não há decisão sobre cookies', () => {
    const themes = service();

    themes.set('ink');

    expect(themes.theme()).toBe('ink');
    expect(themes.remembered()).toBe(false);
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBeNull();
  });

  it('volta a gravar quando as preferências são aceitas', () => {
    const themes = service();
    themes.set('ink');

    themes.setPreferencesAllowed(true);
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe('ink');
    expect(themes.remembered()).toBe(true);

    themes.set('paper');
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe('paper');
  });

  it('na recusa apaga o valor gravado, inclusive o da chave antiga', () => {
    localStorage.setItem(THEME_STORAGE_KEY, 'ink');
    localStorage.setItem(LEGACY_KEY, 'ink');
    const themes = service();
    themes.setPreferencesAllowed(true);

    themes.setPreferencesAllowed(false);

    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBeNull();
    expect(localStorage.getItem(LEGACY_KEY)).toBeNull();
    expect(themes.remembered()).toBe(false);
  });

  it('depois da recusa não grava mais, mesmo trocando o tema', () => {
    const themes = service();
    themes.setPreferencesAllowed(false);

    themes.set('ink');
    themes.toggle();

    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBeNull();
  });

  it('na recusa passa a seguir prefers-color-scheme na hora e nas mudanças seguintes', () => {
    prefersDark(true);
    const themes = service();
    themes.setPreferencesAllowed(true);
    themes.set('paper');
    expect(themes.theme()).toBe('paper');

    themes.setPreferencesAllowed(false);
    expect(themes.theme()).toBe('ink');
    expect(document.documentElement.getAttribute('data-theme')).toBe('ink');

    prefersDark(false);
    expect(themes.theme()).toBe('paper');
    expect(document.documentElement.getAttribute('data-theme')).toBeNull();
  });

  it('com preferências aceitas ignora a mudança do sistema', () => {
    const themes = service();
    themes.setPreferencesAllowed(true);
    themes.set('paper');

    prefersDark(true);

    expect(themes.theme()).toBe('paper');
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe('paper');
  });

  it('lê o valor gravado na chave antiga quando a nova ainda não existe', () => {
    localStorage.setItem(LEGACY_KEY, 'ink');

    expect(service().theme()).toBe('ink');
  });
});
