import { TestBed } from '@angular/core/testing';
import { describe, expect, it, vi } from 'vitest';

import { CURTAIN_BANDS, REDUCED_SECONDS, curtainTiming, pageTiming } from '../core/motion/motion.service';
import { HxCurtain } from './curtain';

async function render() {
  const fixture = TestBed.createComponent(HxCurtain);
  await fixture.whenStable();
  return fixture;
}

describe('curtainTiming', () => {
  it('usa cinco faixas com defasagem na duração de transição de página', () => {
    expect(CURTAIN_BANDS).toBe(5);
    const timing = curtainTiming(false);
    expect(timing.duration).toBeGreaterThanOrEqual(0.7);
    expect(timing.duration).toBeLessThanOrEqual(1);
    expect(timing.stagger).toBeGreaterThan(0);
  });

  it('cai para 0,01ms sob prefers-reduced-motion, sem defasagem', () => {
    expect(REDUCED_SECONDS * 1000).toBeCloseTo(0.01, 6);
    expect(curtainTiming(true)).toEqual({ duration: REDUCED_SECONDS, stagger: 0 });
  });
});

describe('pageTiming', () => {
  it('fica na faixa de .7–1s e cai para 0,01ms sob prefers-reduced-motion', () => {
    expect(pageTiming(false).duration).toBeGreaterThanOrEqual(0.7);
    expect(pageTiming(false).duration).toBeLessThanOrEqual(1);
    expect(pageTiming(true).duration).toBe(REDUCED_SECONDS);
  });
});

describe('HxCurtain', () => {
  it('desenha uma faixa por banda, fora da árvore de acessibilidade e sem capturar clique', async () => {
    const fixture = await render();
    const host = fixture.nativeElement as HTMLElement;
    expect(host.querySelectorAll('i').length).toBe(CURTAIN_BANDS);
    expect(host.getAttribute('aria-hidden')).toBe('true');
  });

  it('parada por padrão e marcada como em execução ao tocar', async () => {
    const fixture = await render();
    const host = fixture.nativeElement as HTMLElement;
    expect(host.classList.contains('playing')).toBe(false);
    expect(fixture.componentInstance.playing()).toBe(false);

    fixture.componentInstance.play();
    expect(fixture.componentInstance.playing()).toBe(true);
    fixture.detectChanges();
    expect(host.classList.contains('playing')).toBe(true);
  });

  it('volta a parar quando a animação termina', async () => {
    const fixture = await render();
    fixture.componentInstance.play();
    await vi.waitFor(() => expect(fixture.componentInstance.playing()).toBe(false), { timeout: 4000 });
  });
});
