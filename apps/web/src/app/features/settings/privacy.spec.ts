import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { AcceptanceState, CookieConsent, CookieState } from '../../core/legal/legal.models';
import { THEME_STORAGE_KEY, ThemeService } from '../../core/theme/theme.service';
import { Privacy } from './privacy';

const COOKIES_URL = '/api/v1/legal/cookies';
const HISTORY_URL = '/api/v1/legal/cookies/history';
const ACCEPTANCES_URL = '/api/v1/legal/acceptances/me';
const CONSENT_URL = '/api/v1/legal/cookies/consent';

function consent(decision: CookieConsent['decision'], preferences: boolean, superseded: string | null = null): CookieConsent {
  return {
    id: `id-${decision}`,
    visitor_id: '22222222-2222-4222-8222-222222222222',
    user_id: null,
    policy_version: '2026-12-23',
    decision,
    necessary: true,
    preferences,
    recorded_at: '2026-12-23T12:00:00Z',
    superseded_at: superseded,
    ip: '203.0.113.7',
    user_agent: 'teste',
  };
}

const STATE: CookieState = {
  policy_version: '2026-12-23',
  policy_sha256: 'a'.repeat(64),
  needs_decision: false,
  consent: consent('accepted_all', true),
  categories: [
    {
      key: 'necessary',
      label: 'Estritamente necessários',
      description: 'Sem estes itens não há sessão autenticada.',
      optional: false,
      effect: 'Não podem ser recusados aqui.',
      items: [],
    },
    {
      key: 'preferences',
      label: 'Preferências',
      description: 'Lembram escolhas de apresentação entre visitas.',
      optional: true,
      effect: 'Ao recusar, o tema deixa de ser gravado e o valor já gravado é apagado na hora.',
      items: [
        {
          name: 'hermes_theme',
          storage: 'local_storage',
          category: 'preferences',
          purpose: 'Lembra o tema escolhido.',
          duration: 'Até ser removido pelo usuário',
          essential: false,
        },
      ],
    },
  ],
};

const ACCEPTANCES: AcceptanceState = {
  pending: [],
  accepted: [
    {
      id: '55555555-5555-4555-8555-555555555555',
      kind: 'terms_of_use',
      kind_label: 'Termos de Uso',
      version: '2026-12-23',
      content_sha256: 'e'.repeat(64),
      context: 'first_access',
      accepted_at: '2026-12-23T13:00:00Z',
      ip: '203.0.113.7',
      user_agent: 'teste',
      current: true,
    },
  ],
};

describe('Privacy · gestão de privacidade e cookies', () => {
  let fixture: ComponentFixture<Privacy>;
  let http: HttpTestingController;
  let themes: ThemeService;

  const el = (): HTMLElement => fixture.nativeElement as HTMLElement;
  const text = (): string => (el().textContent ?? '').replace(/\s+/g, ' ');
  const button = (label: string): HTMLButtonElement => {
    const found = Array.from(el().querySelectorAll<HTMLButtonElement>('button')).find((b) =>
      (b.textContent ?? '').trim().startsWith(label),
    );
    if (!found) {
      throw new Error(`botão não encontrado: ${label}`);
    }
    return found;
  };

  const confirmButton = (label: string): HTMLButtonElement => {
    const modal = el().querySelector('hx-confirm');
    const found = Array.from(modal?.querySelectorAll<HTMLButtonElement>('button') ?? []).find(
      (b) => (b.textContent ?? '').trim() === label,
    );
    if (!found) {
      throw new Error(`botão de confirmação não encontrado: ${label}`);
    }
    return found;
  };

  async function settle(): Promise<void> {
    await fixture.whenStable();
    fixture.detectChanges();
  }

  beforeEach(async () => {
    localStorage.clear();
    TestBed.configureTestingModule({
      providers: [provideHttpClient(), provideHttpClientTesting(), provideRouter([])],
    });
    http = TestBed.inject(HttpTestingController);
    themes = TestBed.inject(ThemeService);
    fixture = TestBed.createComponent(Privacy);
    fixture.detectChanges();

    http.expectOne(COOKIES_URL).flush(STATE);
    http.expectOne(HISTORY_URL).flush({ data: [consent('accepted_all', true), consent('rejected_optional', false, '2026-12-23T12:00:00Z')] });
    http.expectOne(ACCEPTANCES_URL).flush(ACCEPTANCES);
    await settle();
  });

  afterEach(() => {
    http.verify();
    localStorage.clear();
  });

  it('mostra a decisão vigente com a versão da política e o efeito no tema', () => {
    expect(text()).toContain('Aceitou todos os itens');
    expect(text()).toContain('política 2026-12-23');
    expect(text()).toContain('Preferências: aceitas');
    expect(text()).toContain('O tema escolhido está sendo gravado neste navegador.');
  });

  it('deixa claro que mudar de ideia não apaga a manifestação anterior', () => {
    expect(text()).toContain('A anterior não é apagada');
    expect(text()).toContain('Recusou o que é opcional');
    expect(text()).toContain('aposentada em');
    expect(text()).toContain('vigente');
  });

  it('lista os aceites do usuário com versão e hash do texto', () => {
    expect(text()).toContain('Termos de Uso');
    expect(text()).toContain('e'.repeat(64));
    expect(text()).toContain('versão vigente');
    expect(text()).toContain('primeiro acesso');
  });

  it('usa o efeito e a descrição vindos da API, sem texto inventado', () => {
    expect(text()).toContain('Ao recusar, o tema deixa de ser gravado e o valor já gravado é apagado na hora.');
    expect(text()).toContain('Não podem ser recusados aqui.');
  });

  it('trava a categoria necessária e deixa a opcional sob controle do usuário', () => {
    const toggles = Array.from(el().querySelectorAll<HTMLInputElement>('.toggle input'));
    expect(toggles).toHaveLength(2);
    expect(toggles[0].disabled).toBe(false);
    expect(toggles[0].checked).toBe(true);
    expect(toggles[1].disabled).toBe(true);
    expect(toggles[1].checked).toBe(true);
  });

  it('revogar envia withdrawn com preferências desligadas e apaga o tema gravado', async () => {
    localStorage.setItem(THEME_STORAGE_KEY, 'ink');

    button('Revogar consentimento').click();
    await settle();
    expect(text()).toContain('a decisão anterior continuará registrada no histórico');

    confirmButton('Revogar').click();
    const request = http.expectOne(CONSENT_URL);
    expect(request.request.method).toBe('PUT');
    expect(request.request.body).toEqual({ decision: 'withdrawn', preferences: false });
    request.flush(consent('withdrawn', false));
    fixture.detectChanges();

    http.expectOne(HISTORY_URL).flush({ data: [consent('withdrawn', false)] });
    http.expectOne(ACCEPTANCES_URL).flush(ACCEPTANCES);
    await settle();

    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBeNull();
    expect(themes.remembered()).toBe(false);
    expect(text()).toContain('Revogou o consentimento');
    expect(text()).toContain('O tema não está sendo gravado');
  });

  it('desligar preferências grava decisão custom em vez de apagar o histórico', async () => {
    const optional = Array.from(el().querySelectorAll<HTMLInputElement>('.toggle input'))[0];
    optional.checked = false;
    optional.dispatchEvent(new Event('change'));
    await settle();

    const request = http.expectOne(CONSENT_URL);
    expect(request.request.body).toEqual({ decision: 'custom', preferences: false });
    request.flush(consent('custom', false));
    fixture.detectChanges();

    http.expectOne(HISTORY_URL).flush({ data: [consent('custom', false)] });
    http.expectOne(ACCEPTANCES_URL).flush(ACCEPTANCES);
    await settle();

    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBeNull();
  });
});
