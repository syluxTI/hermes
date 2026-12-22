import { HttpClient, provideHttpClient, withInterceptors } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { API_BASE_URL } from '../api/api.config';
import { authInterceptor } from './auth.interceptor';
import { AuthService } from './auth.service';

// Seção 24 da especificação — "expiração de tokens": o que a aplicação faz quando o token de
// acesso vence no meio do uso (renova uma vez e repete) e quando a sessão inteira venceu.
describe('authInterceptor · expiração de token', () => {
  let client: HttpClient;
  let http: HttpTestingController;
  let auth: AuthService;
  let navigated: unknown[][];

  beforeEach(() => {
    navigated = [];
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(withInterceptors([authInterceptor])),
        provideHttpClientTesting(),
        {
          provide: Router,
          useValue: {
            navigate: (commands: unknown[]) => {
              navigated.push(commands);
              return Promise.resolve(true);
            },
          },
        },
      ],
    });
    client = TestBed.inject(HttpClient);
    http = TestBed.inject(HttpTestingController);
    auth = TestBed.inject(AuthService);
  });

  afterEach(() => http.verify());

  const unauthorized = { status: 401, statusText: 'Unauthorized' };

  it('renova a sessão ao receber 401 e repete a requisição com o token novo', () => {
    let body: unknown = null;
    client.get(`${API_BASE_URL}/transactions`).subscribe((value) => (body = value));

    http.expectOne(`${API_BASE_URL}/transactions`).flush({ code: 'unauthorized' }, unauthorized);
    const refresh = http.expectOne(`${API_BASE_URL}/auth/refresh`);
    expect(refresh.request.withCredentials).toBe(true);
    expect(refresh.request.headers.has('Authorization')).toBe(false);
    refresh.flush({ access_token: 'token-novo', token_type: 'Bearer', expires_in: 900 });

    const retried = http.expectOne(`${API_BASE_URL}/transactions`);
    expect(retried.request.headers.get('Authorization')).toBe('Bearer token-novo');
    retried.flush({ data: [] });

    expect(body).toEqual({ data: [] });
    expect(auth.accessToken()).toBe('token-novo');
    expect(navigated).toEqual([]);
  });

  it('com a sessão vencida, limpa o estado, leva ao login e devolve o erro original', () => {
    let status = 0;
    client.get(`${API_BASE_URL}/transactions`).subscribe({ error: (e) => (status = e.status) });

    http.expectOne(`${API_BASE_URL}/transactions`).flush({ code: 'unauthorized' }, unauthorized);
    http.expectOne(`${API_BASE_URL}/auth/refresh`).flush({ code: 'unauthorized' }, unauthorized);

    expect(status).toBe(401);
    expect(auth.accessToken()).toBeNull();
    expect(navigated).toEqual([['/entrar']]);
    // Nenhuma repetição da requisição original: http.verify() falharia se houvesse.
  });

  it('não tenta renovar quando o 401 vem das rotas públicas de autenticação', () => {
    let status = 0;
    client.post(`${API_BASE_URL}/auth/login`, {}).subscribe({ error: (e) => (status = e.status) });
    http.expectOne(`${API_BASE_URL}/auth/login`).flush({ code: 'unauthorized' }, unauthorized);

    expect(status).toBe(401);
    http.expectNone(`${API_BASE_URL}/auth/refresh`);
    expect(navigated).toEqual([]);
  });

  it('não repete indefinidamente: um segundo 401 depois da renovação chega a quem chamou', () => {
    let status = 0;
    client.get(`${API_BASE_URL}/transactions`).subscribe({ error: (e) => (status = e.status) });

    http.expectOne(`${API_BASE_URL}/transactions`).flush({}, unauthorized);
    http.expectOne(`${API_BASE_URL}/auth/refresh`).flush({ access_token: 'token-novo', token_type: 'Bearer', expires_in: 900 });
    http.expectOne(`${API_BASE_URL}/transactions`).flush({}, unauthorized);

    expect(status).toBe(401);
    http.expectNone(`${API_BASE_URL}/auth/refresh`);
  });
});
