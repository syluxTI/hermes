import { Component, ElementRef, afterNextRender, computed, inject, signal, viewChild } from '@angular/core';
import { NavigationEnd, Router, RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { filter } from 'rxjs';

import { AuthService } from './core/auth/auth.service';
import { MotionService } from './core/motion/motion.service';
import { PLATFORM_MODULES, PlatformModule } from './core/modules/modules.registry';
import { ThemeService } from './core/theme/theme.service';
import { HxDrawer, HxGrain, HxToastHost, HxVignette } from './ui';

@Component({
  imports: [RouterOutlet, RouterLink, RouterLinkActive, HxGrain, HxVignette, HxDrawer, HxToastHost],
  selector: 'app-root',
  styleUrl: './app.css',
  templateUrl: './app.html',
})
export class App {
  private readonly auth = inject(AuthService);
  private readonly themes = inject(ThemeService);
  private readonly motion = inject(MotionService);
  private readonly router = inject(Router);

  private readonly linkRow = viewChild<ElementRef<HTMLElement>>('linkRow');

  readonly principal = this.auth.principal;
  readonly isAuthenticated = this.auth.isAuthenticated;
  readonly theme = this.themes.theme;
  readonly drawerOpen = signal(false);
  readonly pill = signal<{ x: number; w: number } | null>(null);

  readonly navModules = computed(() => {
    const principal = this.principal();
    return PLATFORM_MODULES.filter(
      (m) => m.route !== null && (m.permission === null || (principal?.permissions ?? []).includes(m.permission)),
    );
  });

  readonly groupedModules = computed(() => {
    const groups = new Map<string, PlatformModule[]>();
    for (const module of PLATFORM_MODULES) {
      const list = groups.get(module.group) ?? [];
      list.push(module);
      groups.set(module.group, list);
    }
    return Array.from(groups, ([name, modules]) => ({ name, modules }));
  });

  constructor() {
    this.router.events.pipe(filter((e) => e instanceof NavigationEnd)).subscribe(() => {
      this.drawerOpen.set(false);
      this.schedulePill();
    });
    afterNextRender(() => {
      this.schedulePill();
      addEventListener('resize', () => this.movePill(), { passive: true });
    });
  }

  private schedulePill(): void {
    requestAnimationFrame(() => requestAnimationFrame(() => this.movePill()));
  }

  toggleTheme(): void {
    this.themes.toggle();
  }

  logout(): void {
    this.auth.logout();
  }

  openDrawer(): void {
    this.drawerOpen.set(true);
  }

  isAvailable(module: PlatformModule): boolean {
    return module.route !== null;
  }

  canSee(module: PlatformModule): boolean {
    if (module.permission === null) {
      return true;
    }
    return (this.principal()?.permissions ?? []).includes(module.permission);
  }

  onLinkHover(event: Event): void {
    this.motion.nudge(event.target as Element);
  }

  private movePill(): void {
    const row = this.linkRow()?.nativeElement;
    if (!row) {
      this.pill.set(null);
      return;
    }
    const active = row.querySelector<HTMLElement>('a.active');
    if (!active) {
      this.pill.set(null);
      return;
    }
    this.pill.set({ x: active.offsetLeft, w: active.offsetWidth });
  }
}
