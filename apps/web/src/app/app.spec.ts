import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Component } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { beforeEach, describe, expect, it } from 'vitest';

import { App } from './app';
import { HxCurtain } from './ui/curtain';

@Component({ selector: 'app-stub', template: '<p>destino</p>' })
class Stub {}

describe('App · cortina ligada ao router', () => {
  let fixture: ComponentFixture<App>;
  let router: Router;

  function curtain(): HxCurtain {
    const debug = fixture.debugElement.query((node) => node.name === 'hx-curtain');
    return debug.componentInstance as HxCurtain;
  }

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([
          { path: 'um', component: Stub },
          { path: 'dois', component: Stub },
        ]),
      ],
    });
    router = TestBed.inject(Router);
    fixture = TestBed.createComponent(App);
    await fixture.whenStable();
    TestBed.inject(HttpTestingController).verify();
  });

  it('monta a cortina com as cinco faixas, parada', () => {
    expect(curtain().playing()).toBe(false);
    expect(fixture.nativeElement.querySelectorAll('hx-curtain i').length).toBe(5);
  });

  it('toca a cortina quando a rota muda de caminho', async () => {
    await router.navigateByUrl('/um');
    await fixture.whenStable();
    expect(curtain().playing()).toBe(true);

    curtain().playing.set(false);
    await router.navigateByUrl('/dois');
    await fixture.whenStable();
    expect(curtain().playing()).toBe(true);
  });

  it('não toca quando só a query string muda', async () => {
    await router.navigateByUrl('/um');
    await fixture.whenStable();
    curtain().playing.set(false);

    await router.navigateByUrl('/um?q=pix');
    await fixture.whenStable();
    expect(curtain().playing()).toBe(false);
  });
});
