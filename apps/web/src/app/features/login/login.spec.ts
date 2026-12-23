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

describe('Login · migração para a biblioteca de componentes', () => {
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

  async function settle(): Promise<void> {
    await fixture.whenStable();
    fixture.detectChanges();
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
    expect(host().querySelector('section.surface')).toBeNull();
    expect(host().querySelector('hx-stepper')).not.toBeNull();
    expect(host().querySelectorAll('label.field').length).toBe(2);
    expect(fixture.componentInstance.steps()).toEqual(['Credenciais', 'Segundo fator']);
    expect(fixture.componentInstance.stepIndex()).toBe(0);
  });

  it('mantém o campo nativo dentro do rótulo flutuante, de onde vem o tratamento de :-webkit-autofill', () => {
    const email = fieldInput('E-mail corporativo');
    expect(email.closest('label.field')).not.toBeNull();
    expect(email.getAttribute('autocomplete')).toBe('username');
    expect(email.getAttribute('placeholder')).toBe(' ');
    expect(fieldInput('Senha').type).toBe('password');
  });

  it('falha de credencial aparece no estado de erro da biblioteca, não em classe global', async () => {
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
    expect(error).not.toBeNull();
    expect(error!.getAttribute('role')).toBe('alert');
    expect(error!.textContent).toContain('Não foi possível entrar');
    expect(error!.textContent).toContain('E-mail ou senha incorretos.');
    expect(host().querySelector('p.alert')).toBeNull();
  });

  it('matrícula de MFA: esqueleto enquanto o segredo não chega, depois cópia do segredo e ativação', async () => {
    type('E-mail corporativo', 'ana@lf.com.br');
    type('Senha', 'segredo');
    await settle();
    submit();
    http.expectOne(LOGIN_URL).flush({ mfa_setup_required: true, setup_token: 'st-1' });
    await settle();

    expect(fixture.componentInstance.step()).toBe('setup');
    expect(fixture.componentInstance.steps()).toEqual(['Credenciais', 'Matrícula do MFA']);
    expect(fixture.componentInstance.stepIndex()).toBe(1);
    expect(host().querySelector('hx-skeleton')).not.toBeNull();
    expect(host().querySelector('hx-copy')).toBeNull();

    http.expectOne(ENROLL_URL).flush({
      secret: 'JBSWY3DPEHPK3PXP',
      otpauth_url: 'otpauth://totp/Hermes',
      recovery_codes: ['aaa-111', 'bbb-222'],
    });
    await settle();

    expect(host().querySelector('hx-skeleton')).toBeNull();
    expect(host().querySelector('hx-copy')?.textContent).toContain('JBSWY3DPEHPK3PXP');
    expect(host().querySelectorAll('ul.codes li').length).toBe(2);

    type('Código de 6 dígitos', '123456');
    await settle();
    submit();
    const activate = http.expectOne(ACTIVATE_URL);
    expect(activate.request.body).toEqual({ setup_token: 'st-1', code: '123456' });
    activate.flush({ access_token: 'tok', token_type: 'Bearer', expires_in: 900 });
    await settle();
    http.expectOne(ME_URL).flush({
      user_id: 'u1',
      email: 'ana@lf.com.br',
      full_name: 'Ana',
      status: 'active',
      mfa_enabled: true,
      roles: [],
      permissions: [],
      client_ids: [],
      unrestricted_scope: true,
    });
    await settle();
  });

  it('matrícula que falha devolve a pessoa às credenciais com o erro explicado', async () => {
    type('E-mail corporativo', 'ana@lf.com.br');
    type('Senha', 'segredo');
    await settle();
    submit();
    http.expectOne(LOGIN_URL).flush({ mfa_setup_required: true, setup_token: 'st-1' });
    await settle();
    http.expectOne(ENROLL_URL).flush(
      { type: 'about:blank', title: 'Token expirado', status: 401, detail: 'A matrícula expirou.' },
      { status: 401, statusText: 'Unauthorized' },
    );
    await settle();

    expect(fixture.componentInstance.step()).toBe('credentials');
    expect(host().querySelector('hx-error')?.textContent).toContain('A matrícula expirou.');
  });

  it('segundo fator: código inválido usa o título do passo e o reenvio funciona', async () => {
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
    http.expectOne(ME_URL).flush({
      user_id: 'u1',
      email: 'ana@lf.com.br',
      full_name: 'Ana',
      status: 'active',
      mfa_enabled: true,
      roles: [],
      permissions: [],
      client_ids: [],
      unrestricted_scope: true,
    });
    await settle();
  });

  it('códigos de recuperação viram um passo próprio no passo a passo', async () => {
    type('E-mail corporativo', 'ana@lf.com.br');
    type('Senha', 'segredo');
    await settle();
    submit();
    http
      .expectOne(LOGIN_URL)
      .flush({ access_token: 'tok', token_type: 'Bearer', expires_in: 900, recovery_codes: ['ccc-333'] });
    await settle();

    expect(fixture.componentInstance.step()).toBe('codes');
    expect(fixture.componentInstance.steps()).toEqual(['Credenciais', 'Códigos de recuperação']);
    expect(host().querySelectorAll('ul.codes li').length).toBe(1);
    expect(host().querySelector('form')).toBeNull();
  });
});
