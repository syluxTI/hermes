import {
  Component,
  ElementRef,
  afterNextRender,
  computed,
  effect,
  inject,
  signal,
  viewChild,
} from '@angular/core';
import { NavigationEnd, Router, RouterLink, RouterOutlet } from '@angular/router';
import { filter } from 'rxjs';

import { AuthService } from './core/auth/auth.service';
import { LegalService } from './core/legal/legal.service';
import { MotionService } from './core/motion/motion.service';
import { PLATFORM_MODULES, PlatformModule, isModuleActive } from './core/modules/modules.registry';
import { NotificationsService } from './core/notifications/notifications.service';
import { ThemeService } from './core/theme/theme.service';
// Importações diretas, não pelo barril `./ui`: o shell está no bundle inicial e o barril
// arrastaria a biblioteca inteira (gráficos, formulários) para fora do lazy loading.
import { CookieBanner } from './features/legal/cookie-banner';
import { HxCursor } from './ui/cursor';
import { HxGrain, HxVignette } from './ui/overlays';
import { HxToastHost } from './ui/toast';

export interface ModuleSector {
  readonly name: string;
  readonly modules: readonly PlatformModule[];
}

@Component({
  imports: [RouterOutlet, RouterLink, HxGrain, HxVignette, HxToastHost, HxCursor, CookieBanner],
  selector: 'app-root',
  styleUrl: './app.css',
  templateUrl: './app.html',
})
export class App {
  private readonly auth = inject(AuthService);
  private readonly themes = inject(ThemeService);
  private readonly motion = inject(MotionService);
  private readonly router = inject(Router);
  private readonly notifications = inject(NotificationsService);
  private readonly legal = inject(LegalService);

  private readonly linkRow = viewChild<ElementRef<HTMLElement>>('linkRow');

  readonly principal = this.auth.principal;
  readonly isAuthenticated = this.auth.isAuthenticated;
  readonly theme = this.themes.theme;
  readonly pill = signal<{ x: number; w: number } | null>(null);
  readonly url = signal(this.router.url);
  readonly unreadLabel = this.notifications.label;
  readonly showCookieNotice = this.legal.needsCookieDecision;

  readonly sectors = computed<readonly ModuleSector[]>(() => {
    const groups = new Map<string, PlatformModule[]>();
    for (const module of PLATFORM_MODULES) {
      const list = groups.get(module.group) ?? [];
      list.push(module);
      groups.set(module.group, list);
    }
    return Array.from(groups, ([name, modules]) => ({ name, modules }));
  });

  readonly bellLabel = computed(() => {
    const label = this.unreadLabel();
    return label ? `Notificações: ${label} não lida(s)` : 'Notificações';
  });

  constructor() {
    this.legal.loadCookieState();

    this.router.events.pipe(filter((e): e is NavigationEnd => e instanceof NavigationEnd)).subscribe((event) => {
      this.url.set(event.urlAfterRedirects);
      this.schedulePill();
      if (this.isAuthenticated()) {
        this.notifications.refresh();
      }
    });

    effect(() => {
      if (this.isAuthenticated()) {
        this.notifications.start();
      } else {
        this.notifications.stop();
        this.legal.invalidatePending();
      }
    });

    effect(() => {
      this.sectors();
      this.principal();
      this.schedulePill();
    });

    afterNextRender(() => {
      this.schedulePill();
      addEventListener('resize', () => this.movePill(), { passive: true });
    });
  }

  toggleTheme(): void {
    this.themes.toggle();
  }

  logout(): void {
    this.auth.logout();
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

  isActive(module: PlatformModule): boolean {
    return isModuleActive(module, this.url());
  }

  lockLabel(module: PlatformModule): string | null {
    if (!this.isAvailable(module)) {
      return `Fase ${module.phase}`;
    }
    if (!this.canSee(module)) {
      return 'Sem permissão';
    }
    return null;
  }

  onLinkHover(event: Event): void {
    this.motion.nudge(event.target as Element);
  }

  private schedulePill(): void {
    if (typeof requestAnimationFrame !== 'function') {
      return;
    }
    requestAnimationFrame(() => requestAnimationFrame(() => this.movePill()));
  }

  private movePill(): void {
    const row = this.linkRow()?.nativeElement;
    if (!row) {
      this.pill.set(null);
      return;
    }
    const target = row.querySelector<HTMLElement>('.module.active');
    if (!target || target.offsetWidth === 0) {
      this.pill.set(null);
      return;
    }
    this.pill.set({ x: target.offsetLeft, w: target.offsetWidth });
    this.revealActive(target);
  }

  private revealActive(target: HTMLElement): void {
    if (typeof target.scrollIntoView !== 'function') {
      return;
    }
    target.scrollIntoView({
      block: 'nearest',
      inline: 'nearest',
      behavior: this.motion.reduced ? 'auto' : 'smooth',
    });
  }
}
