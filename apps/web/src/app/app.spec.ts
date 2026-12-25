import { provideHttpClient } from '@angular/common/http';
import { provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { describe, expect, it } from 'vitest';

import { App } from './app';
import { AuthService } from './core/auth/auth.service';
import { PLATFORM_MODULES } from './core/modules/modules.registry';
import { NotificationsService } from './core/notifications/notifications.service';

const SECTORS = ['operação', 'dados', 'inteligência', 'fundamentação', 'administração'];

const ALL_PERMISSIONS = PLATFORM_MODULES.map((m) => m.permission).filter((p): p is string => p !== null);

describe('App · barra horizontal de módulos', () => {
  let fixture: ComponentFixture<App>;

  async function mount(permissions: readonly string[], url = '/visao-geral'): Promise<void> {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([{ path: '**', children: [] }]),
        {
          provide: AuthService,
          useValue: {
            principal: signal({ permissions }),
            isAuthenticated: signal(true),
            logout: () => undefined,
          },
        },
        {
          provide: NotificationsService,
          useValue: {
            label: signal<string | null>(null),
            start: () => undefined,
            stop: () => undefined,
            refresh: () => undefined,
          },
        },
      ],
    });
    await TestBed.inject(Router).navigateByUrl(url);
    fixture = TestBed.createComponent(App);
    await fixture.whenStable();
  }

  const bar = (): HTMLElement => fixture.nativeElement.querySelector('nav.module-bar') as HTMLElement;
  const items = (): HTMLElement[] => Array.from(bar().querySelectorAll<HTMLElement>('.module'));
  const labels = (): string[] => items().map((el) => (el.textContent ?? '').trim());

  it('mostra os 19 módulos do registro repartidos pelos cinco setores', async () => {
    await mount(ALL_PERMISSIONS);

    expect(items().length).toBe(19);
    expect(items().length).toBe(PLATFORM_MODULES.length);

    const sectors = Array.from(bar().querySelectorAll<HTMLElement>('.sector'));
    expect(sectors.map((s) => (s.querySelector('.sector-name')?.textContent ?? '').trim())).toEqual(SECTORS);
    expect(sectors.reduce((total, s) => total + s.querySelectorAll('.panel .module').length, 0)).toBe(19);
  });

  it('rotula a nav e liga a lista de cada setor ao seu rótulo', async () => {
    await mount(ALL_PERMISSIONS);

    expect(bar().getAttribute('aria-label')).toBe('Módulos da plataforma');

    for (const sector of Array.from(bar().querySelectorAll<HTMLElement>('.sector'))) {
      const label = sector.querySelector<HTMLElement>('.sector-name');
      expect(label?.id).toBeTruthy();
      expect(sector.querySelector('ul.panel-list')?.getAttribute('aria-labelledby')).toBe(label?.id);
    }
  });

  it('não transforma em link o módulo sem permissão e diz o motivo', async () => {
    await mount([]);

    const locked = Array.from(bar().querySelectorAll<HTMLElement>('.module.locked'));
    expect(locked.length).toBe(17);
    for (const el of locked) {
      expect(el.tagName).toBe('SPAN');
      expect(el.querySelector('a')).toBeNull();
      expect(el.textContent).toContain('Sem permissão');
    }

    const open = Array.from(bar().querySelectorAll<HTMLAnchorElement>('a.module')).map((a) =>
      (a.textContent ?? '').trim(),
    );
    expect(open).toEqual(['Visão geral', 'Notificações']);
  });

  it('marca o módulo ativo com aria-current, inclusive quando a rota é subrota dele', async () => {
    await mount(ALL_PERMISSIONS, '/transacoes');

    const current = Array.from(bar().querySelectorAll<HTMLElement>('[aria-current="page"]'));
    expect(current.length).toBe(1);
    expect((current[0].textContent ?? '').trim()).toBe('Contas');
    expect(current[0].classList.contains('active')).toBe(true);
    expect(current[0].classList.contains('module')).toBe(true);
  });

  it('deixa as subrotas fora da navegação global', async () => {
    await mount(ALL_PERMISSIONS, '/transacoes');

    for (const absent of ['Transações', 'Movimentações', 'Extratos', 'Credenciais', 'Parâmetros']) {
      expect(labels()).not.toContain(absent);
    }
  });

  it('mantém uma barra só: marca, setores e ações dentro do mesmo cabeçalho', async () => {
    await mount(ALL_PERMISSIONS);

    const header = fixture.nativeElement.querySelector('header.shell-nav') as HTMLElement;
    expect(header).not.toBeNull();
    expect(header.querySelector('.brand')).not.toBeNull();
    expect(header.querySelector('nav.module-bar')).not.toBeNull();
    expect(header.querySelector('.actions .bell')).not.toBeNull();

    expect(fixture.nativeElement.querySelectorAll('nav.module-bar').length).toBe(1);
    expect(fixture.nativeElement.querySelector('.shell-head > nav.module-bar')).toBeNull();
    expect(header.textContent).not.toContain('Módulos');
    expect(fixture.nativeElement.querySelector('hx-drawer')).toBeNull();
  });

  it('separa os setores por ponto e guarda os módulos num painel por setor', async () => {
    await mount(ALL_PERMISSIONS, '/clientes');

    const dots = Array.from(bar().querySelectorAll<HTMLElement>('li.dot'));
    expect(dots.length).toBe(SECTORS.length - 1);
    for (const dot of dots) {
      expect((dot.textContent ?? '').trim()).toBe('•');
      expect(dot.getAttribute('aria-hidden')).toBe('true');
    }

    const sectors = Array.from(bar().querySelectorAll<HTMLElement>('.sector'));
    expect(sectors.every((s) => s.querySelector('.panel') !== null)).toBe(true);
    expect(bar().querySelector('.pill')).toBeNull();
    expect(bar().querySelector('.track')).toBeNull();
  });

  it('marca o setor que contém a tela aberta', async () => {
    await mount(ALL_PERMISSIONS, '/clientes');

    const marked = Array.from(bar().querySelectorAll<HTMLElement>('.sector.on'));
    expect(marked.length).toBe(1);
    expect((marked[0].querySelector('.sector-name')?.textContent ?? '').trim()).toBe('operação');
  });

  it('não monta a casca quando ninguém está autenticado', async () => {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([{ path: '**', children: [] }]),
        {
          provide: AuthService,
          useValue: { principal: signal(null), isAuthenticated: signal(false), logout: () => undefined },
        },
        {
          provide: NotificationsService,
          useValue: {
            label: signal<string | null>(null),
            start: () => undefined,
            stop: () => undefined,
            refresh: () => undefined,
          },
        },
      ],
    });
    fixture = TestBed.createComponent(App);
    await fixture.whenStable();

    expect(fixture.nativeElement.querySelector('nav.module-bar')).toBeNull();
    expect(fixture.nativeElement.querySelector('header.shell-nav')).toBeNull();
  });
});
