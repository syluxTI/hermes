import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { NotificationsService, backoffDelay, unreadLabel } from './notifications.service';

describe('unreadLabel', () => {
  it('esconde zero e desconhecido, limita em 99+', () => {
    expect(unreadLabel(null)).toBeNull();
    expect(unreadLabel(0)).toBeNull();
    expect(unreadLabel(3)).toBe('3');
    expect(unreadLabel(99)).toBe('99');
    expect(unreadLabel(100)).toBe('99+');
  });
});

describe('backoffDelay', () => {
  it('dobra a cada falha até o teto de 10 minutos', () => {
    expect(backoffDelay(1)).toBe(60_000);
    expect(backoffDelay(2)).toBe(120_000);
    expect(backoffDelay(3)).toBe(240_000);
    expect(backoffDelay(10)).toBe(600_000);
  });
});

describe('NotificationsService', () => {
  let service: NotificationsService;
  let http: HttpTestingController;
  const isCount = (r: { url: string }) => r.url === '/api/v1/notifications';

  beforeEach(() => {
    sessionStorage.clear();
    TestBed.configureTestingModule({ providers: [provideHttpClient(), provideHttpClientTesting()] });
    service = TestBed.inject(NotificationsService);
    http = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    service.stop();
    http.verify();
  });

  it('lê meta.unread_count com unread=true e limit=1', () => {
    service.refresh(true);
    const request = http.expectOne(isCount);
    expect(request.request.params.toString()).toBe('unread=true&limit=1');
    request.flush({ data: [], meta: { unread_count: 7 } });
    expect(service.unread()).toBe(7);
    expect(service.label()).toBe('7');
  });

  it('mantém desconhecido quando a resposta não traz o contador', () => {
    service.refresh(true);
    http.expectOne(isCount).flush({ data: [] });
    expect(service.unread()).toBeNull();
    expect(service.label()).toBeNull();
  });

  it('desliga a sondagem quando a rota não existe', () => {
    service.refresh(true);
    http.expectOne(isCount).flush(null, { status: 404, statusText: 'Not Found' });
    expect(service.unread()).toBeNull();
    service.refresh(true);
    http.expectNone(isCount);
    expect(Number(sessionStorage.getItem('hermes.notifications.unavailable'))).toBeGreaterThan(Date.now());
  });

  it('recua depois de falha transitória, mas atende a atualização forçada', () => {
    service.refresh(true);
    http.expectOne(isCount).flush(null, { status: 503, statusText: 'Unavailable' });
    service.refresh();
    http.expectNone(isCount);
    service.refresh(true);
    http.expectOne(isCount).flush({ data: [], meta: { unread_count: 2 } });
    expect(service.unread()).toBe(2);
  });
});
