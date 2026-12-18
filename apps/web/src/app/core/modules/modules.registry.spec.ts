import { describe, expect, it } from 'vitest';

import { PLATFORM_MODULES, isModuleAvailable } from './modules.registry';

describe('modules.registry', () => {
  it('declara exatamente os 19 módulos da Seção 23', () => {
    expect(PLATFORM_MODULES).toHaveLength(19);
  });

  it('não repete chave nem rota', () => {
    const keys = PLATFORM_MODULES.map((m) => m.key);
    expect(new Set(keys).size).toBe(keys.length);

    const routes = PLATFORM_MODULES.map((m) => m.route).filter((r): r is string => r !== null);
    expect(new Set(routes).size).toBe(routes.length);
  });

  it('considera disponível apenas o módulo que tem rota construída', () => {
    for (const module of PLATFORM_MODULES) {
      expect(isModuleAvailable(module)).toBe(module.route !== null);
    }
  });

  it('não declara disponível nenhum módulo de fase futura', () => {
    const futurosDisponiveis = PLATFORM_MODULES.filter((m) => m.route !== null && m.phase > 3);
    expect(futurosDisponiveis).toEqual([]);
  });

  it('exige permissão em todo módulo que não seja a visão geral', () => {
    const semPermissao = PLATFORM_MODULES.filter((m) => m.permission === null).map((m) => m.key);
    expect(semPermissao).toEqual(['overview']);
  });
});
