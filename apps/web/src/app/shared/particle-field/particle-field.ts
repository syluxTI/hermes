import { Component, ElementRef, NgZone, OnDestroy, afterNextRender, inject, viewChild } from '@angular/core';

interface Dot {
  hx: number;
  hy: number;
  x: number;
  y: number;
  vx: number;
  vy: number;
  phase: number;
  delay: number;
}

interface Ripple {
  x: number;
  y: number;
  age: number;
}

const SPACING_MIN = 46;
const SPACING_MAX = 76;
const HOME_PULL = 0.014;
const NEIGHBOUR_PULL = 0.09;
const DAMPING = 0.9;
const HOVER_RADIUS = 200;
const HOVER_PUSH = 11;
const WAVE_SPEED = 620;
const WAVE_BAND = 90;
const WAVE_LIFE = 2.1;
const WAVE_PUSH = 26;
const APPEAR_MS = 520;
const MAX_RIPPLES = 5;

@Component({
  selector: 'app-particle-field',
  template: '<canvas #surface aria-hidden="true"></canvas>',
  styleUrl: './particle-field.css',
})
export class ParticleField implements OnDestroy {
  private readonly zone = inject(NgZone);
  private readonly surface = viewChild.required<ElementRef<HTMLCanvasElement>>('surface');

  private ctx: CanvasRenderingContext2D | null = null;
  private dots: Dot[] = [];
  private edges: number[] = [];
  private ripples: Ripple[] = [];
  private cols = 0;
  private rows = 0;
  private width = 0;
  private height = 0;
  private pointerX = -9999;
  private pointerY = -9999;
  private pointerLive = false;
  private frameId = 0;
  private startedAt = 0;
  private lastAt = 0;
  private dotInk = 'rgba(13, 13, 12, 0.6)';
  private lineInk = 'rgba(13, 13, 12, 0.3)';
  private themeWatcher: MutationObserver | null = null;

  private readonly onPointerMove = (event: PointerEvent) => {
    this.pointerX = event.clientX;
    this.pointerY = event.clientY;
    this.pointerLive = true;
  };

  private readonly onPointerLeave = () => {
    this.pointerLive = false;
    this.pointerX = -9999;
    this.pointerY = -9999;
  };

  private readonly onPointerDown = (event: PointerEvent) => {
    this.ripples.push({ x: event.clientX, y: event.clientY, age: 0 });
    if (this.ripples.length > MAX_RIPPLES) {
      this.ripples.shift();
    }
  };

  private readonly onResize = () => {
    this.measure();
    this.build();
  };

  constructor() {
    afterNextRender(() => this.boot());
  }

  ngOnDestroy(): void {
    cancelAnimationFrame(this.frameId);
    window.removeEventListener('pointermove', this.onPointerMove);
    window.removeEventListener('pointerdown', this.onPointerDown);
    window.removeEventListener('resize', this.onResize);
    document.removeEventListener('pointerleave', this.onPointerLeave);
    this.themeWatcher?.disconnect();
  }

  private boot(): void {
    const canvas = this.surface().nativeElement;
    this.ctx = canvas.getContext('2d');
    if (!this.ctx) {
      return;
    }
    this.readInk();
    this.measure();
    this.build();
    this.themeWatcher = new MutationObserver(() => this.readInk());
    this.themeWatcher.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['data-theme'],
    });

    if (this.calm()) {
      this.paint(1);
      return;
    }

    window.addEventListener('resize', this.onResize, { passive: true });
    this.zone.runOutsideAngular(() => {
      window.addEventListener('pointermove', this.onPointerMove, { passive: true });
      window.addEventListener('pointerdown', this.onPointerDown, { passive: true });
      document.addEventListener('pointerleave', this.onPointerLeave, { passive: true });
      this.startedAt = performance.now();
      this.lastAt = this.startedAt;
      this.frameId = requestAnimationFrame((time) => this.tick(time));
    });
  }

  private calm(): boolean {
    return typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches;
  }

  private readInk(): void {
    const canvas = this.surface().nativeElement;
    const channels = getComputedStyle(canvas).color.match(/-?\d+(\.\d+)?/g);
    if (!channels || channels.length < 3) {
      return;
    }
    const [r, g, b] = channels;
    this.dotInk = `rgba(${r}, ${g}, ${b}, 0.6)`;
    this.lineInk = `rgba(${r}, ${g}, ${b}, 0.3)`;
  }

  private measure(): void {
    const canvas = this.surface().nativeElement;
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    this.width = window.innerWidth;
    this.height = window.innerHeight;
    canvas.width = Math.round(this.width * dpr);
    canvas.height = Math.round(this.height * dpr);
    this.ctx?.setTransform(dpr, 0, 0, dpr, 0, 0);
  }

  private build(): void {
    const spacing = Math.max(SPACING_MIN, Math.min(SPACING_MAX, Math.round(this.width / 22)));
    this.cols = Math.floor(this.width / spacing) + 3;
    this.rows = Math.floor(this.height / spacing) + 3;
    const offsetX = (this.width - (this.cols - 1) * spacing) / 2;
    const offsetY = (this.height - (this.rows - 1) * spacing) / 2;

    this.dots = [];
    for (let iy = 0; iy < this.rows; iy++) {
      for (let ix = 0; ix < this.cols; ix++) {
        const hx = offsetX + ix * spacing;
        const hy = offsetY + iy * spacing;
        this.dots.push({
          hx,
          hy,
          x: hx,
          y: hy,
          vx: 0,
          vy: 0,
          phase: (ix * 0.7 + iy * 1.1) % (Math.PI * 2),
          delay: (ix + iy) * 14,
        });
      }
    }

    this.edges = [];
    for (let iy = 0; iy < this.rows; iy++) {
      for (let ix = 0; ix < this.cols; ix++) {
        const here = iy * this.cols + ix;
        if (ix + 1 < this.cols) {
          this.edges.push(here, here + 1);
        }
        if (iy + 1 < this.rows) {
          this.edges.push(here, here + this.cols);
        }
      }
    }
  }

  private tick(time: number): void {
    const dt = Math.min((time - this.lastAt) / 1000, 0.05);
    this.lastAt = time;
    this.step(dt, time);
    this.paint((time - this.startedAt) / APPEAR_MS);
    this.frameId = requestAnimationFrame((next) => this.tick(next));
  }

  private step(dt: number, time: number): void {
    for (const ripple of this.ripples) {
      ripple.age += dt;
    }
    this.ripples = this.ripples.filter((ripple) => ripple.age < WAVE_LIFE);

    const ax = new Float32Array(this.dots.length);
    const ay = new Float32Array(this.dots.length);

    for (let e = 0; e < this.edges.length; e += 2) {
      const i = this.edges[e];
      const j = this.edges[e + 1];
      const a = this.dots[i];
      const b = this.dots[j];
      const dx = b.x - b.hx - (a.x - a.hx);
      const dy = b.y - b.hy - (a.y - a.hy);
      ax[i] += dx * NEIGHBOUR_PULL;
      ay[i] += dy * NEIGHBOUR_PULL;
      ax[j] -= dx * NEIGHBOUR_PULL;
      ay[j] -= dy * NEIGHBOUR_PULL;
    }

    for (let i = 0; i < this.dots.length; i++) {
      const dot = this.dots[i];
      const driftX = Math.cos(time / 1900 + dot.phase) * 0.7;
      const driftY = Math.sin(time / 1500 + dot.phase) * 0.9;

      let fx = (dot.hx + driftX - dot.x) * HOME_PULL + ax[i];
      let fy = (dot.hy + driftY - dot.y) * HOME_PULL + ay[i];

      if (this.pointerLive) {
        const px = dot.x - this.pointerX;
        const py = dot.y - this.pointerY;
        const d2 = px * px + py * py;
        if (d2 < HOVER_RADIUS * HOVER_RADIUS) {
          const d = Math.sqrt(d2) || 0.001;
          const falloff = 1 - d / HOVER_RADIUS;
          const strength = falloff * falloff * HOVER_PUSH;
          fx += (px / d) * strength;
          fy += (py / d) * strength;
        }
      }

      for (const ripple of this.ripples) {
        const px = dot.x - ripple.x;
        const py = dot.y - ripple.y;
        const d = Math.sqrt(px * px + py * py) || 0.001;
        const band = d - ripple.age * WAVE_SPEED;
        if (band > -WAVE_BAND && band < WAVE_BAND) {
          const shape = Math.cos((band / WAVE_BAND) * (Math.PI / 2));
          const fade = 1 - ripple.age / WAVE_LIFE;
          const strength = shape * fade * fade * WAVE_PUSH;
          fx += (px / d) * strength;
          fy += (py / d) * strength;
        }
      }

      dot.vx = (dot.vx + fx) * DAMPING;
      dot.vy = (dot.vy + fy) * DAMPING;
      dot.x += dot.vx;
      dot.y += dot.vy;
    }
  }

  private reveal(dot: Dot, elapsed: number): number {
    return Math.max(0, Math.min(1, (elapsed - dot.delay) / APPEAR_MS));
  }

  private paint(progress: number): void {
    const ctx = this.ctx;
    if (!ctx) {
      return;
    }
    const elapsed = progress * APPEAR_MS;
    ctx.clearRect(0, 0, this.width, this.height);

    ctx.strokeStyle = this.lineInk;
    ctx.lineWidth = 0.6;
    ctx.beginPath();
    for (let e = 0; e < this.edges.length; e += 2) {
      const a = this.dots[this.edges[e]];
      const b = this.dots[this.edges[e + 1]];
      if (this.reveal(a, elapsed) < 1 || this.reveal(b, elapsed) < 1) {
        continue;
      }
      ctx.moveTo(a.x, a.y);
      ctx.lineTo(b.x, b.y);
    }
    ctx.stroke();

    ctx.fillStyle = this.dotInk;
    for (const dot of this.dots) {
      const shown = this.reveal(dot, elapsed);
      if (shown <= 0) {
        continue;
      }
      const shift = Math.hypot(dot.x - dot.hx, dot.y - dot.hy);
      const radius = (1.5 + Math.min(shift, 20) * 0.07) * (0.4 + shown * 0.6);
      ctx.beginPath();
      ctx.arc(dot.x, dot.y, radius, 0, Math.PI * 2);
      ctx.fill();
    }
  }
}
