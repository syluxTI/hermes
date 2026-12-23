import { ChangeDetectionStrategy, Component, ElementRef, OnDestroy, afterNextRender, inject, viewChild } from '@angular/core';

const INTERACTIVE = 'a[href], button:not(:disabled), [role="button"], [role="tab"], [role="menuitem"], summary, label.check, label.toggle, [data-cursor]';
const TEXTUAL = 'input:not([type="checkbox"]):not([type="radio"]):not([type="file"]), textarea, select, [contenteditable="true"]';

export const CURSOR_QUERY = '(hover: hover) and (pointer: fine) and (prefers-reduced-motion: no-preference)';

export const CURSOR_GEOMETRY = {
  ring: 40,
  grow: 84,
  point: 5,
  label: 9.5,
} as const;

const CURSOR_PROPERTIES: readonly (readonly [string, number])[] = [
  ['--c-ring', CURSOR_GEOMETRY.ring],
  ['--c-grow', CURSOR_GEOMETRY.grow],
  ['--c-point', CURSOR_GEOMETRY.point],
  ['--c-label', CURSOR_GEOMETRY.label],
];

export interface CursorTarget {
  readonly textual: boolean;
  readonly interactive: boolean;
  readonly label: string;
}

export function cursorTarget(target: EventTarget | null): CursorTarget {
  const element = target instanceof Element ? target : null;
  const textual = element?.closest(TEXTUAL) ?? null;
  const interactive = textual ? null : (element?.closest(INTERACTIVE) ?? null);
  return {
    textual: textual !== null,
    interactive: interactive !== null,
    label: interactive?.closest('[data-cursor-label]')?.getAttribute('data-cursor-label') ?? '',
  };
}

/**
 * Cursor do Design System (PDF §6.3): anel de 40px com ponto central, que cresce para 84px sobre
 * elementos interativos e pode mostrar um rótulo (`data-cursor-label="abrir"`).
 *
 * Só existe com ponteiro fino e hover reais e sem `prefers-reduced-motion`. É um complemento: o
 * cursor nativo nunca é escondido, e o anel some sobre campos de texto para não atrapalhar a
 * seleção. Animado por `requestAnimationFrame` próprio — nenhuma biblioteca toca este elemento.
 */
@Component({
  selector: 'hx-cursor',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="ring" #ring><span class="tip" #tip></span></div>
    <div class="point" #point></div>
  `,
  host: { 'aria-hidden': 'true' },
  styles: `
    :host {
      position: fixed;
      inset: 0;
      z-index: var(--z-cursor);
      pointer-events: none;
      display: none;
    }

    :host(.on) {
      display: block;
    }

    .ring,
    .point {
      position: absolute;
      top: 0;
      left: 0;
      border-radius: 50%;
      opacity: 0;
      will-change: transform;
    }

    .ring {
      width: var(--c-ring);
      height: var(--c-ring);
      margin: calc(var(--c-ring) / -2) 0 0 calc(var(--c-ring) / -2);
      border: 1px solid color-mix(in srgb, var(--fg) 45%, transparent);
      display: grid;
      place-items: center;
      transition:
        width var(--d-transform) var(--ease),
        height var(--d-transform) var(--ease),
        margin var(--d-transform) var(--ease),
        opacity var(--d-color) var(--ease),
        border-color var(--d-color) var(--ease);
    }

    .point {
      width: var(--c-point);
      height: var(--c-point);
      margin: calc(var(--c-point) / -2) 0 0 calc(var(--c-point) / -2);
      background: var(--fg);
      transition: opacity var(--d-color) var(--ease);
    }

    :host(.seen) .ring,
    :host(.seen) .point {
      opacity: 1;
    }

    :host(.grow) .ring {
      width: var(--c-grow);
      height: var(--c-grow);
      margin: calc(var(--c-grow) / -2) 0 0 calc(var(--c-grow) / -2);
      border-color: color-mix(in srgb, var(--fg) 30%, transparent);
    }

    :host(.grow) .point,
    :host(.text) .point,
    :host(.text) .ring {
      opacity: 0;
    }

    :host(.press) .ring {
      border-color: var(--fg);
    }

    .tip {
      font-family: 'Chakra Petch', 'Inter', sans-serif;
      font-size: var(--c-label);
      font-weight: 500;
      letter-spacing: 0.2em;
      text-transform: uppercase;
      color: var(--fg);
      opacity: 0;
      transition: opacity var(--d-color) var(--ease);
    }

    :host(.grow.labelled) .tip {
      opacity: 1;
    }
  `,
})
export class HxCursor implements OnDestroy {
  private readonly host = inject<ElementRef<HTMLElement>>(ElementRef);
  private readonly ring = viewChild.required<ElementRef<HTMLElement>>('ring');
  private readonly point = viewChild.required<ElementRef<HTMLElement>>('point');
  private readonly tip = viewChild.required<ElementRef<HTMLElement>>('tip');

  private media: MediaQueryList | null = null;
  private frame = 0;
  private active = false;
  private x = 0;
  private y = 0;
  private ringX = 0;
  private ringY = 0;
  private placed = false;

  private readonly onMedia = (): void => this.toggle();

  private readonly onMove = (event: PointerEvent): void => {
    if (event.pointerType !== 'mouse') {
      this.host.nativeElement.classList.remove('seen');
      return;
    }
    this.x = event.clientX;
    this.y = event.clientY;
    if (!this.placed) {
      this.placed = true;
      this.ringX = this.x;
      this.ringY = this.y;
    }
    const classes = this.host.nativeElement.classList;
    classes.add('seen');
    const { textual, interactive, label } = cursorTarget(event.target);
    classes.toggle('text', textual);
    classes.toggle('grow', interactive);
    classes.toggle('labelled', label !== '');
    if (this.tip().nativeElement.textContent !== label) {
      this.tip().nativeElement.textContent = label;
    }
    this.point().nativeElement.style.transform = `translate3d(${this.x}px, ${this.y}px, 0)`;
    if (this.frame === 0) {
      this.frame = requestAnimationFrame(this.step);
    }
  };

  private readonly onLeave = (): void => this.host.nativeElement.classList.remove('seen');
  private readonly onDown = (): void => this.host.nativeElement.classList.add('press');
  private readonly onUp = (): void => this.host.nativeElement.classList.remove('press');

  private readonly step = (): void => {
    this.ringX += (this.x - this.ringX) * 0.22;
    this.ringY += (this.y - this.ringY) * 0.22;
    const settled = Math.abs(this.x - this.ringX) < 0.1 && Math.abs(this.y - this.ringY) < 0.1;
    if (settled) {
      this.ringX = this.x;
      this.ringY = this.y;
    }
    this.ring().nativeElement.style.transform = `translate3d(${this.ringX}px, ${this.ringY}px, 0)`;
    this.frame = settled ? 0 : requestAnimationFrame(this.step);
  };

  constructor() {
    afterNextRender(() => {
      const style = this.host.nativeElement.style;
      for (const [name, value] of CURSOR_PROPERTIES) {
        style.setProperty(name, `${value}px`);
      }
      if (typeof matchMedia !== 'function') {
        return;
      }
      this.media = matchMedia(CURSOR_QUERY);
      this.media.addEventListener('change', this.onMedia);
      this.toggle();
    });
  }

  ngOnDestroy(): void {
    this.media?.removeEventListener('change', this.onMedia);
    this.disable();
  }

  private toggle(): void {
    if (this.media?.matches) {
      this.enable();
    } else {
      this.disable();
    }
  }

  private enable(): void {
    if (this.active) {
      return;
    }
    this.active = true;
    this.host.nativeElement.classList.add('on');
    document.addEventListener('pointermove', this.onMove, { passive: true });
    document.addEventListener('pointerdown', this.onDown, { passive: true });
    document.addEventListener('pointerup', this.onUp, { passive: true });
    document.documentElement.addEventListener('pointerleave', this.onLeave);
  }

  private disable(): void {
    if (!this.active) {
      return;
    }
    this.active = false;
    this.placed = false;
    cancelAnimationFrame(this.frame);
    this.frame = 0;
    this.host.nativeElement.classList.remove('on', 'seen', 'grow', 'text', 'press', 'labelled');
    document.removeEventListener('pointermove', this.onMove);
    document.removeEventListener('pointerdown', this.onDown);
    document.removeEventListener('pointerup', this.onUp);
    document.documentElement.removeEventListener('pointerleave', this.onLeave);
  }
}
