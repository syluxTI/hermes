import { Route } from '@angular/router';
import { describe, expect, it } from 'vitest';

import { routes } from '../../app.routes';
import { SETTINGS_TABS, moduleRoutes, PLATFORM_MODULES } from '../../core/modules/modules.registry';

const byPath = (path: string): Route => {
  const found = routes.find((route) => route.path === path);
  if (!found) {
    throw new Error(`rota não registrada: ${path}`);
  }
  return found;
};

describe('rotas legais', () => {
  it('deixa as três páginas públicas sem nenhum guarda', () => {
    for (const path of ['termos', 'privacidade', 'cookies']) {
      const route = byPath(path);
      expect(route.canActivate, path).toBeUndefined();
      expect(route.canMatch, path).toBeUndefined();
      expect(route.loadComponent, path).toBeTypeOf('function');
    }
  });

  it('informa a cada página pública qual documento carregar', () => {
    expect(byPath('termos').data).toEqual({ slug: 'termos' });
    expect(byPath('privacidade').data).toEqual({ slug: 'privacidade' });
    expect(byPath('cookies').data).toEqual({ slug: 'cookies' });
  });

  it('protege o passo de aceite com autenticação e o isenta do próprio portão', () => {
    const gate = byPath('aceite-legal');
    expect(gate.canActivate).toHaveLength(1);
    expect(gate.data).toEqual({ legalGate: true });
  });

  it('registra a tela de privacidade como subvisão de Configurações', () => {
    expect(SETTINGS_TABS.map((tab) => tab.route)).toEqual([
      '/configuracoes',
      '/configuracoes/credenciais',
      '/configuracoes/privacidade',
    ]);

    const tab = SETTINGS_TABS.find((item) => item.route === '/configuracoes/privacidade');
    expect(tab?.label).toBe('Privacidade e cookies');
    expect(tab?.permission ?? null).toBeNull();

    const settings = PLATFORM_MODULES.find((module) => module.key === 'settings');
    expect(moduleRoutes(settings!)).toContain('/configuracoes/privacidade');
  });

  it('liga a rota autenticada da tela de privacidade sem exigir permissão de administração', () => {
    const route = byPath('configuracoes/privacidade');
    expect(route.canActivate).toHaveLength(1);
    expect(route.data).toBeUndefined();
  });
});
