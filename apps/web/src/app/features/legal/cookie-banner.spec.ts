import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { CookieConsent, CookieState } from '../../core/legal/legal.models';
import { LegalService } from '../../core/legal/legal.service';
import { THEME_STORAGE_KEY, ThemeService } from '../../core/theme/theme.service';
import { CookieBanner } from './cookie-banner';

const STATE: CookieState = {
  policy_version: '2026-12-23',
  policy_sha256: 'a'.repeat(64),
  needs_decision: true,
  consent: null,
  categories: [
    {
      key: 'necessary',
      label: 'Estritamente necessários',
      description: 'Sem estes itens não há sessão autenticada.',
      optional: false,
      effect: 'Não podem ser recusados aqui. Bloqueá-los pelo navegador impede a autenticação.',
      items: [
        {
          name: 'hermes_refresh',
          storage: 'cookie',
          category: 'necessary',
          purpose: 'Mantém a sessão autenticada.',
          duration: '7 dias',
          essential: true,
          why: 'Recusá-lo equivale a não conseguir usar o sistema.',
        },
      ],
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

function consentOf(decision: CookieConsent['decision'], preferences: boolean): CookieConsent {
  return {
    id: '11111111-1111-4111-8111-111111111111',
    visitor_id: '22222222-2222-4222-8222-222222222222',
    user_id: null,
    policy_version: '2026-12-23',
    decision,
    necessary: true,
    preferences,
    recorded_at: '2026-12-23T12:00:00Z',
    superseded_at: null,
    ip: '203.0.113.7',
    user_agent: 'teste',
  };
}

describe('CookieBanner · aviso de cookies', () => {
  let fixture: ComponentFixture<CookieBanner>;
  let http: HttpTestingController;
  let legal: LegalService;
  let themes: ThemeService;

  const el = (): HTMLElement => fixture.nativeElement as HTMLElement;
  const banner = (): HTMLElement | null => el().querySelector('section.banner');
  const buttons = (): HTMLButtonElement[] => Array.from(el().querySelectorAll('button'));
  const button = (text: string): HTMLButtonElement => {
    const found = buttons().find((b) => (b.textContent ?? '').trim().startsWith(text));
    if (!found) {
      throw new Error(`botão não encontrado: ${text}. Existentes: ${buttons().map((b) => b.textContent?.trim())}`);
    }
    return found;
  };

  beforeEach(async () => {
    localStorage.clear();
    TestBed.configureTestingModule({
      providers: [provideHttpClient(), provideHttpClientTesting(), provideRouter([])],
    });
    http = TestBed.inject(HttpTestingController);
    legal = TestBed.inject(LegalService);
    themes = TestBed.inject(ThemeService);
    fixture = TestBed.createComponent(CookieBanner);
    await fixture.whenStable();
  });

  afterEach(() => {
    http.verify();
    localStorage.clear();
  });

  async function load(state: CookieState = STATE): Promise<void> {
    legal.loadCookieState();
    const request = http.expectOne('/api/v1/legal/cookies');
    expect(request.request.withCredentials).toBe(true);
    request.flush(state);
    await fixture.whenStable();
  }

  it('não aparece enquanto a API não disser que falta decidir', async () => {
    expect(banner()).toBeNull();

    await load({ ...STATE, needs_decision: false, consent: consentOf('accepted_all', true) });

    expect(banner()).toBeNull();
  });

  it('aparece com os três caminhos quando falta decidir', async () => {
    await load();

    expect(banner()).not.toBeNull();
    const labels = buttons().map((b) => (b.textContent ?? '').trim());
    expect(labels).toEqual(['Aceitar tudo', 'Recusar o que é opcional', 'Escolher categoria por categoria']);
  });

  it('não é um diálogo modal: não cobre a página nem prende o foco', async () => {
    await load();

    expect(el().querySelector('[aria-modal]')).toBeNull();
    expect(el().querySelector('.scrim')).toBeNull();
    expect(banner()?.getAttribute('role')).toBe('region');
    expect(banner()?.getAttribute('aria-label')).toBe('Aviso de cookies');
  });

  it('leva às páginas legais sem exigir decisão antes', async () => {
    await load();

    const links = Array.from(el().querySelectorAll('a')).map((a) => a.getAttribute('href'));
    expect(links).toEqual(['/cookies', '/privacidade', '/termos']);
  });

  it('aceitar tudo envia accepted_all com preferências e volta a gravar o tema', async () => {
    await load();

    button('Aceitar tudo').click();
    const request = http.expectOne('/api/v1/legal/cookies/consent');
    expect(request.request.method).toBe('PUT');
    expect(request.request.body).toEqual({ decision: 'accepted_all', preferences: true });
    request.flush(consentOf('accepted_all', true));
    await fixture.whenStable();

    expect(banner()).toBeNull();
    expect(themes.remembered()).toBe(true);
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe(themes.theme());
  });

  it('recusar o opcional envia rejected_optional e apaga o tema gravado', async () => {
    localStorage.setItem(THEME_STORAGE_KEY, 'ink');
    await load();

    button('Recusar o que é opcional').click();
    const request = http.expectOne('/api/v1/legal/cookies/consent');
    expect(request.request.body).toEqual({ decision: 'rejected_optional', preferences: false });
    request.flush(consentOf('rejected_optional', false));
    await fixture.whenStable();

    expect(banner()).toBeNull();
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBeNull();
    expect(themes.remembered()).toBe(false);
  });

  it('no detalhe mostra a categoria necessária travada, marcada e com o motivo vindo da API', async () => {
    await load();
    button('Escolher categoria por categoria').click();
    await fixture.whenStable();

    const toggles = Array.from(el().querySelectorAll<HTMLInputElement>('.toggle input'));
    expect(toggles).toHaveLength(2);
    expect(toggles[0].disabled).toBe(true);
    expect(toggles[0].checked).toBe(true);
    expect(toggles[1].disabled).toBe(false);
    expect(toggles[1].checked).toBe(false);

    const text = el().textContent ?? '';
    expect(text).toContain('Não podem ser recusados aqui. Bloqueá-los pelo navegador impede a autenticação.');
    expect(text).toContain('Recusá-lo equivale a não conseguir usar o sistema.');
    expect(text).toContain('Ao recusar, o tema deixa de ser gravado e o valor já gravado é apagado na hora.');
  });

  it('no detalhe lista cada item com nome, finalidade e duração', async () => {
    await load();
    button('Escolher categoria por categoria').click();
    await fixture.whenStable();

    const headers = Array.from(el().querySelectorAll('thead th')).map((th) => (th.textContent ?? '').trim());
    expect(headers).toEqual(['Item', 'Onde', 'Para que serve', 'Duração', 'Item', 'Onde', 'Para que serve', 'Duração']);

    const rows = Array.from(el().querySelectorAll('tbody tr')).map((tr) =>
      Array.from(tr.querySelectorAll('th, td')).map((cell) => (cell.textContent ?? '').replace(/\s+/g, ' ').trim()),
    );
    expect(rows[0][0]).toBe('hermes_refresh');
    expect(rows[0][1]).toBe('Cookie');
    expect(rows[0][2]).toContain('Mantém a sessão autenticada.');
    expect(rows[0][3]).toBe('7 dias');
    expect(rows[1][0]).toBe('hermes_theme');
    expect(rows[1][1]).toBe('Armazenamento local');
    expect(rows[1][3]).toBe('Até ser removido pelo usuário');
  });

  it('salvar a escolha categoria por categoria envia custom com o que foi marcado', async () => {
    await load();
    button('Escolher categoria por categoria').click();
    await fixture.whenStable();

    const optional = Array.from(el().querySelectorAll<HTMLInputElement>('.toggle input'))[1];
    optional.checked = true;
    optional.dispatchEvent(new Event('change'));
    await fixture.whenStable();

    button('Salvar minha escolha').click();
    const request = http.expectOne('/api/v1/legal/cookies/consent');
    expect(request.request.body).toEqual({ decision: 'custom', preferences: true });
    request.flush(consentOf('custom', true));
    await fixture.whenStable();

    expect(banner()).toBeNull();
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe(themes.theme());
  });

  it('mantém o aviso e explica a falha quando o registro é recusado', async () => {
    await load();

    button('Aceitar tudo').click();
    http.expectOne('/api/v1/legal/cookies/consent').flush(
      { type: 'https://hermes.sylux.com/errors/unprocessable', title: 'Dados inválidos', status: 422, detail: 'Decisão de cookies inválida' },
      { status: 422, statusText: 'Unprocessable Entity' },
    );
    await fixture.whenStable();

    expect(banner()).not.toBeNull();
    expect(el().querySelector('[role="alert"]')?.textContent).toContain('Decisão de cookies inválida');
  });
});
