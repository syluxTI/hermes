import { ChangeDetectionStrategy, Component, ElementRef, inject, signal, viewChildren } from '@angular/core';

import { CURTAIN_BANDS, MotionService } from '../core/motion/motion.service';

@Component({
  selector: 'hx-curtain',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @for (band of bands; track band) {
      <i #band></i>
    }
  `,
  host: {
    'aria-hidden': 'true',
    '[class.playing]': 'playing()',
  },
  styles: `
    :host {
      position: fixed;
      inset: 0;
      z-index: var(--z-curtain);
      pointer-events: none;
      display: none;
      grid-template-columns: repeat(5, 1fr);
    }

    :host(.playing) {
      display: grid;
    }

    i {
      display: block;
      background: var(--bg);
      transform: scaleY(0);
      transform-origin: 50% 0%;
      will-change: transform;
    }
  `,
})
export class HxCurtain {
  private readonly motion = inject(MotionService);
  private readonly bandRefs = viewChildren<ElementRef<HTMLElement>>('band');

  protected readonly bands = Array.from({ length: CURTAIN_BANDS }, (_, index) => index);
  readonly playing = signal(false);

  play(): void {
    const elements = this.bandRefs().map((ref) => ref.nativeElement);
    if (elements.length === 0) {
      return;
    }
    this.playing.set(true);
    this.motion.curtain(elements, () => this.playing.set(false));
  }
}
