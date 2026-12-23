import { Injectable } from '@angular/core';
import { animate } from 'animejs';
import { gsap } from 'gsap';

export const REDUCED_SECONDS = 0.00001;

export const CURTAIN_BANDS = 5;

export interface CurtainTiming {
  readonly duration: number;
  readonly stagger: number;
}

export function curtainTiming(reduced: boolean): CurtainTiming {
  return reduced ? { duration: REDUCED_SECONDS, stagger: 0 } : { duration: 0.78, stagger: 0.055 };
}

export function pageTiming(reduced: boolean): CurtainTiming {
  return reduced ? { duration: REDUCED_SECONDS, stagger: 0 } : { duration: 0.7, stagger: 0 };
}

@Injectable({ providedIn: 'root' })
export class MotionService {
  get reduced(): boolean {
    return typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches;
  }

  get pointerCoarse(): boolean {
    return typeof matchMedia === 'function' && matchMedia('(hover: none)').matches;
  }

  revealLines(host: Element, selector = '[data-reveal]'): void {
    const targets = Array.from(host.querySelectorAll<HTMLElement>(selector));
    if (targets.length === 0) {
      return;
    }
    if (this.reduced) {
      targets.forEach((el) => {
        el.style.transform = 'none';
        el.style.opacity = '1';
      });
      return;
    }
    gsap.fromTo(
      targets,
      { yPercent: 106, opacity: 0 },
      {
        yPercent: 0,
        opacity: 1,
        duration: 1,
        ease: 'expo.out',
        stagger: 0.07,
        clearProps: 'transform',
      },
    );
  }

  enterPage(host: Element): void {
    const { duration } = pageTiming(this.reduced);
    gsap.fromTo(
      host,
      { opacity: 0, y: this.reduced ? 0 : 10 },
      { opacity: 1, y: 0, duration, ease: 'expo.out', clearProps: 'all' },
    );
  }

  curtain(bands: readonly Element[], done: () => void): void {
    if (bands.length === 0) {
      done();
      return;
    }
    const { duration, stagger } = curtainTiming(this.reduced);
    gsap.fromTo(
      bands,
      { scaleY: 1 },
      {
        scaleY: 0,
        duration,
        stagger,
        ease: 'expo.out',
        transformOrigin: '50% 0%',
        clearProps: 'transform',
        onComplete: done,
      },
    );
  }

  nudge(target: Element): void {
    if (this.reduced || this.pointerCoarse) {
      return;
    }
    animate(target, {
      scale: [1, 1.05, 1],
      duration: 420,
      ease: 'outQuad',
    });
  }

  countTo(target: HTMLElement, value: number, format: (n: number) => string): void {
    if (this.reduced) {
      target.textContent = format(value);
      return;
    }
    const state = { n: 0 };
    gsap.to(state, {
      n: value,
      duration: 1.1,
      ease: 'expo.out',
      onUpdate: () => {
        target.textContent = format(state.n);
      },
    });
  }
}
