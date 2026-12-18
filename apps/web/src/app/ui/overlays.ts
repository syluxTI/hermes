import { ChangeDetectionStrategy, Component } from '@angular/core';

@Component({
  selector: 'hx-grain',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <svg aria-hidden="true" focusable="false">
      <filter id="hx-grain-filter">
        <feTurbulence type="fractalNoise" baseFrequency="0.85" numOctaves="3" stitchTiles="stitch" />
        <feColorMatrix type="saturate" values="0" />
      </filter>
      <rect width="100%" height="100%" filter="url(#hx-grain-filter)" />
    </svg>
  `,
  styles: `
    :host {
      position: fixed;
      inset: 0;
      z-index: var(--z-grain);
      pointer-events: none;
      opacity: var(--grain-opacity);
      mix-blend-mode: var(--grain-blend);
      animation: hx-grain-shift 1.1s steps(4) infinite;
    }

    svg {
      width: 100%;
      height: 100%;
    }

    @keyframes hx-grain-shift {
      0% {
        transform: translate(0, 0);
      }
      25% {
        transform: translate(-2%, 1%);
      }
      50% {
        transform: translate(1%, -2%);
      }
      75% {
        transform: translate(2%, 2%);
      }
      100% {
        transform: translate(0, 0);
      }
    }

    @media (prefers-reduced-motion: reduce) {
      :host {
        animation: none;
      }
    }
  `,
})
export class HxGrain {}

@Component({
  selector: 'hx-vignette',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: '',
  styles: `
    :host {
      position: fixed;
      inset: 0;
      z-index: calc(var(--z-grain) - 1);
      pointer-events: none;
      background: var(--vignette);
    }
  `,
})
export class HxVignette {}
