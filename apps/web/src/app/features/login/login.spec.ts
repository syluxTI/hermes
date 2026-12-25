import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { Login } from './login';

const LOGIN_URL = `${API_BASE_URL}/auth/login`;
const ENROLL_URL = `${API_BASE_URL}/auth/mfa/setup/enroll`;
const ACTIVATE_URL = `${API_BASE_URL}/auth/mfa/setup/activate`;
const VERIFY_URL = `${API_BASE_URL}/auth/mfa/verify`;
const ME_URL = `${API_BASE_URL}/auth/me`;

const nativeGetContext = HTMLCanvasElement.prototype.getContext;

const PRINCIPAL = {
  user_id: 'u1',
  email: 'ana@lf.com.br',
  full_name: 'Ana',
  status: 'active',
  mfa_enabled: true,
  roles: [],
  permissions: [],
  client_ids: [],
  unrestricted_scope: true,
};

describe('Login · matrícula do autenticador em passos separados', () => {
  let fixture: ComponentFixture<Login>;
  let http: HttpTestingController;

  function host(): HTMLElement {
    return fixture.nativeElement as HTMLElement;
  }

  function fieldInput(label: string): HTMLInputElement {
    const labels = Array.from(host().querySelectorAll<HTMLLabelElement>('label.field'));
    const found = labels.find((el) => el.querySelector('span')?.textContent?.includes(label));
    if (!found) {
      throw new Error(`campo não encontrado: ${label}`);
    }
    return found.querySelector('input')!;
  }

  function type(label: string, value: string): void {
    const input = fieldInput(label);
    input.value = value;
    input.dispatchEvent(new Event('input'));
  }

  function submit(): void {
    host().querySelector('form')!.dispatchEvent(new Event('submit'));
  }

  function button(text: string): HTMLButtonElement {
    const all = Array.from(host().querySelectorAll('button'));
    const found = all.find((el) => el.textContent?.includes(text));
    if (!found) {
      throw new Error(`botão não encontrado: ${text}`);
    }
    return found;
  }

  async function settle(): Promise<void> {
    await fixture.whenStable();
    fixture.detectChanges();
  }

  async function reachInstall(): Promise<void> {
    type('E-mail corporativo', 'ana@lf.com.br');
    type('Senha', 'segredo');
    await settle();
    submit();
    http.expectOne(LOGIN_URL).flush({ mfa_setup_required: true, setup_token: 'st-1' });
    await settle();
  }

  beforeEach(async () => {
    HTMLCanvasElement.prototype.getContext = () => null;
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([{ path: 'visao-geral', children: [] }]),
      ],
    });
    fixture = TestBed.createComponent(Login);
    http = TestBed.inject(HttpTestingController);
    await settle();
  });

  afterEach(() => {
    HTMLCanvasElement.prototype.getContext = nativeGetContext;
    http.verify();
  });

  it('monta o painel com o cartão, o passo a passo e os campos da biblioteca', () => {
    expect(host().querySelector('hx-card.panel')).not.toBeNull();
    expect(host().querySelector('hx-stepper')).not.toBeNull();
    expect(host().querySelectorAll('label.field').length).toBe(2);
    expect(fixture.componentInstance.steps()).toEqual(['Credenciais', 'Segundo fator']);
    expect(fixture.componentInstance.stepIndex()).toBe(0);
  });

  it('falha de credencial aparece no estado de erro da biblioteca', async () => {
    type('E-mail corporativo', 'ana@lf.com.br');
    type('Senha', 'segredo');
    await settle();
    submit();
    http.expectOne(LOGIN_URL).flush(
      { type: 'about:blank', title: 'Credenciais inválidas', status: 401, detail: 'E-mail ou senha incorretos.' },
      { status: 401, statusText: 'Unauthorized' },
    );
    await settle();

    const error = host().querySelector('hx-error');
    expect(error!.getAttribute('role')).toBe('alert');
    expect(error!.textContent).toContain('E-mail ou senha incorretos.');
  });

  it('primeiro passo é instalar o autenticador, dito como obrigatório e com loja para os dois sistemas', async () => {
    await reachInstall();
    http.expectOne(ENROLL_URL).flush({
      secret: 'JBSWY3DPEHPK3PXP',
      otpauth_url: 'otpauth://totp/Hermes',
      recovery_codes: ['aaa-111', 'bbb-222'],
    });
    await settle();

    expect(fixture.componentInstance.step()).toBe('install');
    expect(fixture.componentInstance.steps()).toEqual([
      'Credenciais',
      'Autenticador',
      'Códigos de recuperação',
    ]);
    expect(fixture.componentInstance.stepIndex()).toBe(1);

    expect(host().querySelector('.required')?.textContent).toContain('obrigatório');
    expect(host().querySelectorAll('.apps li').length).toBe(2);

    const lojas = Array.from(host().querySelectorAll<HTMLAnchorElement>('a.store'));
    expect(lojas.length).toBe(4);
    expect(lojas.filter((a) => a.href.includes('apps.apple.com')).length).toBe(2);
    expect(lojas.filter((a) => a.href.includes('play.google.com')).length).toBe(2);
    expect(lojas.every((a) => a.rel.includes('noopener'))).toBe(true);

    expect(host().querySelector('hx-copy')).toBeNull();
    expect(host().querySelectorAll('ul.codes li').length).toBe(0);
  });

  it('a chave só aparece no segundo passo, e ativar leva ao check e depois aos códigos', async () => {
    await reachInstall();
    http.expectOne(ENROLL_URL).flush({
      secret: 'JBSWY3DPEHPK3PXP',
      otpauth_url: 'otpauth://totp/Hermes',
      recovery_codes: ['aaa-111', 'bbb-222'],
    });
    await settle();

    button('Já instalei, continuar').click();
    await settle();

    expect(fixture.componentInstance.step()).toBe('activate');
    expect(host().querySelector('hx-copy')?.textContent).toContain('JBSWY3DPEHPK3PXP');

    const qr = host().querySelector('app-qr-code svg');
    expect(qr).not.toBeNull();
    expect(qr!.querySelector('path')!.getAttribute('d')!.length).toBeGreaterThan(200);
    const mark = qr!.querySelector('g')!;
    expect(mark.getAttribute('transform')).toMatch(/^translate\(/);
    expect(mark.querySelector('path')!.getAttribute('fill')).toBe('#f0eee6');
    expect(host().querySelector('.kind')?.textContent).toContain('TOTP');
    expect(host().querySelector('.kind')?.textContent).toContain('30');

    type('Os 6 dígitos que o aplicativo mostra agora', '123456');
    await settle();
    submit();
    const activate = http.expectOne(ACTIVATE_URL);
    expect(activate.request.body).toEqual({ setup_token: 'st-1', code: '123456' });
    activate.flush({ access_token: 'tok', token_type: 'Bearer', expires_in: 900 });
    await settle();

    expect(fixture.componentInstance.celebrating()).toBe(true);
    expect(host().querySelector('.celebrate')).not.toBeNull();

    await new Promise((resolve) => setTimeout(resolve, 1400));
    await settle();

    expect(fixture.componentInstance.celebrating()).toBe(false);
    expect(fixture.componentInstance.step()).toBe('codes');
    expect(fixture.componentInstance.stepIndex()).toBe(2);
    expect(host().querySelectorAll('ul.codes li').length).toBe(2);
  });

  it('a tela de códigos avisa que aparece uma única vez e oferece os dois formatos', async () => {
    type('E-mail corporativo', 'ana@lf.com.br');
    type('Senha', 'segredo');
    await settle();
    submit();
    http
      .expectOne(LOGIN_URL)
      .flush({ access_token: 'tok', token_type: 'Bearer', expires_in: 900, recovery_codes: ['ccc-333'] });
    await settle();

    expect(fixture.componentInstance.step()).toBe('codes');
    expect(host().querySelector('.once')?.textContent).toContain('uma única vez');
    expect(host().querySelectorAll('ul.codes li').length).toBe(1);

    const baixar = Array.from(host().querySelectorAll('.downloads button'));
    expect(baixar.length).toBe(2);
    expect(baixar.map((b) => b.textContent?.trim())).toEqual(['PDF', 'Excel']);
    expect(host().querySelector('form')).toBeNull();
  });

  it('matrícula que falha devolve a pessoa às credenciais com o erro explicado', async () => {
    await reachInstall();
    http.expectOne(ENROLL_URL).flush(
      { type: 'about:blank', title: 'Token expirado', status: 401, detail: 'A matrícula expirou.' },
      { status: 401, statusText: 'Unauthorized' },
    );
    await settle();

    expect(fixture.componentInstance.step()).toBe('credentials');
    expect(host().querySelector('hx-error')?.textContent).toContain('A matrícula expirou.');
  });

  it('segundo fator de quem já tem autenticador segue em uma tela só', async () => {
    type('E-mail corporativo', 'ana@lf.com.br');
    type('Senha', 'segredo');
    await settle();
    submit();
    http.expectOne(LOGIN_URL).flush({ mfa_required: true, mfa_token: 'mt-1' });
    await settle();

    expect(fixture.componentInstance.step()).toBe('verify');
    expect(fixture.componentInstance.steps()).toEqual(['Credenciais', 'Segundo fator']);

    type('Código', '000000');
    await settle();
    submit();
    http.expectOne(VERIFY_URL).flush(
      { type: 'about:blank', title: 'Código inválido', status: 401, detail: 'Código incorreto ou expirado.' },
      { status: 401, statusText: 'Unauthorized' },
    );
    await settle();
    expect(host().querySelector('hx-error')?.textContent).toContain('Não foi possível confirmar o código');

    submit();
    const retry = http.expectOne(VERIFY_URL);
    expect(retry.request.body).toEqual({ mfa_token: 'mt-1', code: '000000' });
    retry.flush({ access_token: 'tok', token_type: 'Bearer', expires_in: 900 });
    await settle();
    http.expectOne(ME_URL).flush(PRINCIPAL);
    await settle();
  });
});
