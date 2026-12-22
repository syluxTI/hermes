import { describe, expect, it } from 'vitest';

import {
  AUTO_KEY,
  FLOOR_KEY,
  Setting,
  apiErrorsByKey,
  buildPatch,
  consistencyErrors,
  groupSettings,
  initialDrafts,
  isAtDefault,
  isModified,
  lastChangeLabel,
  normalizeDecimalText,
  pendingChanges,
  rangeHint,
  settingText,
  validateDrafts,
  validateSetting,
} from './settings.model';

function setting(patch: Partial<Setting>): Setting {
  return {
    key: 'k',
    value: '',
    type: 'text',
    label: 'Rótulo',
    description: '',
    group: 'instance',
    read_only: false,
    default: '',
    min: null,
    max: null,
    is_default: false,
    updated_at: null,
    updated_by: null,
    updated_by_id: null,
    ...patch,
  };
}

const floor = setting({ key: FLOOR_KEY, type: 'decimal', group: 'reconciliation', value: '0.70', default: '0.70', min: '0', max: '1' });
const auto = setting({ key: AUTO_KEY, type: 'decimal', group: 'reconciliation', value: '0.90', default: '0.90', min: '0', max: '1' });
const days = setting({ key: 'reconciliation.date_window_days', type: 'integer', group: 'reconciliation', value: 3, default: 3, min: '0', max: '60' });
const name = setting({ key: 'instance.name', type: 'text', value: 'LF Gestão Financeira', default: 'LF Gestão Financeira', min: '1', max: '120' });
const tenancy = setting({ key: 'instance.tenancy', type: 'text', value: 'single', default: 'single', read_only: true });
const tolerance = setting({
  key: 'reconciliation.amount_tolerance_absolute', type: 'decimal', group: 'reconciliation', value: '0.01', default: '0.01', min: '0', max: '1000000',
});
const all = [name, tenancy, tolerance, days, auto, floor];

describe('valor como texto', () => {
  it('decimal permanece a string exata que a API mandou', () => {
    expect(settingText('0.90')).toBe('0.90');
    expect(settingText('0.0001')).toBe('0.0001');
    expect(settingText(30)).toBe('30');
    expect(settingText(null)).toBe('');
    expect(initialDrafts([floor, days])).toEqual({ [FLOOR_KEY]: '0.70', 'reconciliation.date_window_days': '3' });
  });

  it('aceita vírgula na digitação e normaliza para ponto, sem mexer em mais nada', () => {
    expect(normalizeDecimalText(' 0,85 ')).toBe('0.85');
    expect(normalizeDecimalText('0.850')).toBe('0.850');
    expect(normalizeDecimalText('1.000,50')).toBe('1.000,50');
  });
});

describe('validação por tipo e faixa', () => {
  it('decimal: formato de string, sem float, até 6 casas', () => {
    expect(validateSetting(auto, '0.95')).toBeNull();
    expect(validateSetting(auto, '0,95')).toBeNull();
    expect(validateSetting(auto, '1')).toBeNull();
    expect(validateSetting(auto, '0.123456')).toBeNull();
    expect(validateSetting(auto, '0.1234567')).toContain('6 casas');
    expect(validateSetting(auto, '-0.5')).toContain('decimal');
    expect(validateSetting(auto, '1e-1')).toContain('decimal');
    expect(validateSetting(auto, 'abc')).toContain('decimal');
    expect(validateSetting(auto, '.5')).toContain('decimal');
    expect(validateSetting(auto, '')).toBe('Informe um valor decimal.');
  });

  it('decimal: faixa comparada como decimal exato, bordas inclusivas', () => {
    expect(validateSetting(auto, '0')).toBeNull();
    expect(validateSetting(auto, '1.000000')).toBeNull();
    expect(validateSetting(auto, '1.000001')).toBe('Deve ser no máximo 1.');
    expect(validateSetting(tolerance, '1000000')).toBeNull();
    expect(validateSetting(tolerance, '1000000.000001')).toBe('Deve ser no máximo 1000000.');
    // 0.1 + 0.2 em float não é 0.3; aqui a comparação é exata.
    expect(validateSetting(setting({ type: 'decimal', min: '0.3', max: '0.3' }), '0.300000')).toBeNull();
    expect(validateSetting(setting({ type: 'decimal', min: '0.3', max: '1' }), '0.299999')).toBe('Deve ser no mínimo 0.3.');
  });

  it('inteiro: só dígitos e dentro da faixa', () => {
    expect(validateSetting(days, '0')).toBeNull();
    expect(validateSetting(days, '60')).toBeNull();
    expect(validateSetting(days, '61')).toBe('Deve ser no máximo 60.');
    expect(validateSetting(days, '3.5')).toContain('inteiro');
    expect(validateSetting(days, '3,0')).toContain('inteiro');
    expect(validateSetting(days, '-1')).toContain('inteiro');
    expect(validateSetting(days, '')).toBe('Informe um número inteiro.');
    expect(validateSetting(setting({ type: 'integer', min: '10', max: '500' }), '9')).toBe('Deve ser no mínimo 10.');
  });

  it('texto: comprimento em caracteres, depois de aparar', () => {
    expect(validateSetting(name, 'LF')).toBeNull();
    expect(validateSetting(name, '   ')).toBe('Informe um texto.');
    expect(validateSetting(name, 'x'.repeat(120))).toBeNull();
    expect(validateSetting(name, 'x'.repeat(121))).toBe('Use no máximo 120 caracteres.');
    expect(validateSetting(name, 'ç'.repeat(120))).toBeNull();
  });

  it('descreve a faixa', () => {
    expect(rangeHint(auto)).toBe('Faixa aceita: 0 a 1');
    expect(rangeHint(name)).toBe('Entre 1 e 120 caracteres');
    expect(rangeHint(tenancy)).toBeNull();
  });
});

describe('modificado e padrão', () => {
  it('compara o texto que seria enviado com o vigente', () => {
    expect(isModified(auto, '0.90')).toBe(false);
    expect(isModified(auto, ' 0,90 ')).toBe(false);
    expect(isModified(auto, '0.9')).toBe(true); // o backend também grava: o JSON difere
    expect(isModified(days, '3')).toBe(false);
    expect(isModified(days, '4')).toBe(true);
    expect(isModified(auto, undefined)).toBe(false);
    expect(isModified(tenancy, 'multi')).toBe(false); // somente leitura nunca entra no envio
  });

  it('reconhece valor igual ao padrão pelo valor, não pela existência de linha gravada', () => {
    expect(isAtDefault(auto)).toBe(true);
    expect(isAtDefault({ ...auto, value: '0.95' })).toBe(false);
    expect(isAtDefault(days)).toBe(true);
  });
});

describe('regra de consistência entre as confianças', () => {
  it('piso deve ser menor que a confiança automática; erro só nas chaves modificadas', () => {
    expect(consistencyErrors(all, initialDrafts(all))).toEqual({});
    const raised = { ...initialDrafts(all), [FLOOR_KEY]: '0.95' };
    expect(Object.keys(consistencyErrors(all, raised))).toEqual([FLOOR_KEY]);
    expect(consistencyErrors(all, raised)[FLOOR_KEY]).toContain('(0.95)');
    expect(consistencyErrors(all, raised)[FLOOR_KEY]).toContain('(0.90)');

    const equal = { ...initialDrafts(all), [AUTO_KEY]: '0.70' };
    expect(Object.keys(consistencyErrors(all, equal))).toEqual([AUTO_KEY]);

    const both = { ...initialDrafts(all), [FLOOR_KEY]: '0.8', [AUTO_KEY]: '0.8' };
    expect(Object.keys(consistencyErrors(all, both)).sort()).toEqual([AUTO_KEY, FLOOR_KEY].sort());

    const fine = { ...initialDrafts(all), [FLOOR_KEY]: '0.899999' };
    expect(consistencyErrors(all, fine)).toEqual({});
  });

  it('compara como decimal, não como texto: 0.9 < 0.10 seria falso em texto e é falso em decimal', () => {
    const drafts = { ...initialDrafts(all), [FLOOR_KEY]: '0.9', [AUTO_KEY]: '0.10' };
    expect(Object.keys(consistencyErrors(all, drafts))).toHaveLength(2);
    const ok = { ...initialDrafts(all), [FLOOR_KEY]: '0.09', [AUTO_KEY]: '0.1' };
    expect(consistencyErrors(all, ok)).toEqual({});
  });

  it('não avalia enquanto um dos valores é inválido (o erro de formato já aparece)', () => {
    const drafts = { ...initialDrafts(all), [FLOOR_KEY]: 'abc' };
    expect(consistencyErrors(all, drafts)).toEqual({});
    expect(validateDrafts(all, drafts)[FLOOR_KEY]).toContain('decimal');
  });

  it('validateDrafts junta tipo, faixa e consistência só do que mudou', () => {
    expect(validateDrafts(all, initialDrafts(all))).toEqual({});
    const drafts = { ...initialDrafts(all), [FLOOR_KEY]: '0.95', 'reconciliation.date_window_days': '99' };
    const errors = validateDrafts(all, drafts);
    expect(Object.keys(errors).sort()).toEqual([FLOOR_KEY, 'reconciliation.date_window_days'].sort());
  });
});

describe('corpo do PATCH', () => {
  it('leva só o que mudou, decimal como string e inteiro como número', () => {
    const drafts = {
      ...initialDrafts(all),
      [AUTO_KEY]: '0,95',
      'reconciliation.date_window_days': '5',
      'instance.name': '  LF Gestão  ',
      'instance.tenancy': 'multi',
    };
    const body = buildPatch(all, drafts, '  ajuste trimestral ');
    expect(body).toEqual({
      values: { [AUTO_KEY]: '0.95', 'reconciliation.date_window_days': 5, 'instance.name': 'LF Gestão' },
      reason: 'ajuste trimestral',
    });
    expect(typeof body.values[AUTO_KEY]).toBe('string');
    expect(JSON.stringify(body)).toContain('"reconciliation.auto_match_confidence":"0.95"');
    expect(JSON.stringify(body)).toContain('"reconciliation.date_window_days":5');
  });

  it('sem alteração, values fica vazio', () => {
    expect(buildPatch(all, initialDrafts(all), 'x').values).toEqual({});
  });

  it('restaurar padrão envia o valor padrão', () => {
    const custom = { ...auto, value: '0.95' };
    const drafts = { [AUTO_KEY]: settingText(custom.default) };
    expect(buildPatch([custom], drafts, 'volta ao padrão')).toEqual({ values: { [AUTO_KEY]: '0.90' }, reason: 'volta ao padrão' });
  });

  it('lista de → para de cada chave para a confirmação', () => {
    const drafts = { ...initialDrafts(all), [AUTO_KEY]: '0.95', 'reconciliation.date_window_days': '5' };
    expect(pendingChanges(all, drafts)).toEqual([
      { key: 'reconciliation.date_window_days', label: 'Rótulo', from: '3', to: '5' },
      { key: AUTO_KEY, label: 'Rótulo', from: '0.90', to: '0.95' },
    ]);
  });
});

describe('apoio de exibição', () => {
  it('agrupa na ordem do catálogo com título legível e fallback', () => {
    const groups = groupSettings([name, auto, tenancy, setting({ key: 'x.y', group: 'novo' })]);
    expect(groups.map((g) => [g.group, g.label, g.items.map((i) => i.key)])).toEqual([
      ['instance', 'Instância', ['instance.name', 'instance.tenancy']],
      ['reconciliation', 'Conciliação', [AUTO_KEY]],
      ['novo', 'novo', ['x.y']],
    ]);
  });

  it('mapeia os erros por chave do PATCH (errors[].field = chave)', () => {
    const body = {
      detail: 'x',
      errors: [
        { field: AUTO_KEY, code: 'out_of_range' },
        { field: FLOOR_KEY, code: 'inconsistent' },
        { field: 'reason', code: 'required' },
        { field: 'k', code: 'novo_codigo' },
        { field: AUTO_KEY, code: 'invalid_value' },
        { code: 'sem_campo' },
      ],
    };
    const errors = apiErrorsByKey(body);
    expect(errors[AUTO_KEY]).toBe('Valor fora da faixa permitida.');
    expect(errors[FLOOR_KEY]).toContain('piso de revisão');
    expect(errors['reason']).toBe('Campo obrigatório.');
    expect(errors['k']).toBe('Valor recusado (novo_codigo).');
    expect(Object.keys(errors)).toHaveLength(4);
    expect(apiErrorsByKey(null)).toEqual({});
    expect(apiErrorsByKey({ errors: 'x' })).toEqual({});
  });

  it('descreve a última alteração sem inventar autor', () => {
    const at = (value: string): string => `[${value}]`;
    expect(lastChangeLabel({ updated_at: null, updated_by: null }, at)).toContain('Nunca alterada');
    expect(lastChangeLabel({ updated_at: '2026-12-01T10:00:00Z', updated_by: null }, at)).toContain('sem autor registrado');
    expect(lastChangeLabel({ updated_at: '2026-12-01T10:00:00Z', updated_by: 'Ana Lima' }, at)).toBe(
      'Alterada por Ana Lima em [2026-12-01T10:00:00Z].',
    );
  });
});
