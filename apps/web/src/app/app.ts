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
import { MotionService } from './core/motion/motion.service';
import {
  ModuleSubview,
  PLATFORM_MODULES,
  PlatformModule,
  isModuleActive,
  moduleForUrl,
} from './core/modules/modules.registry';
import { NotificationsService } from './core/notifications/notifications.service';
import { ThemeService } from './core/theme/theme.service';
// Importações diretas, não pelo barril `./ui`: o shell está no bundle inicial e o barril
// arrastaria a biblioteca inteira (gráficos, formulários) para fora do lazy loading.
import { HxCurtain } from './ui/curtain';
import { HxCursor } from './ui/cursor';
import { HxGrain, HxVignette } from './ui/overlays';
import { HxDrawer } from './ui/surfaces';
import { HxToastHost } from './ui/toast';

function pathOf(url: string): string {
  return url.split(/[?#]/)[0];
}

@Component({
  imports: [RouterOutlet, RouterLink, HxGrain, HxVignette, HxDrawer, HxToastHost, HxCursor, HxCurtain],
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

  private readonly linkRow = viewChild<ElementRef<HTMLElement>>('linkRow');
  private readonly page = viewChild<ElementRef<HTMLElement>>('page');
  private readonly curtain = viewChild<HxCurtain>('curtain');

  readonly principal = this.auth.principal;
  readonly isAuthenticated = this.auth.isAuthenticated;
  readonly theme = this.themes.theme;
  readonly drawerOpen = signal(false);
  readonly pill = signal<{ x: number; w: number } | null>(null);
  readonly url = signal(this.router.url);
  readonly unreadLabel = this.notifications.label;

  /** Módulos primários visíveis para o usuário: os links da pílula. */
  readonly navModules = computed(() => PLATFORM_MODULES.filter((m) => m.primary && m.route !== null && this.canSee(m)));

  readonly activeModule = computed(() => moduleForUrl(this.url()));

  /** O acesso "Módulos" assume o estado ativo quando a rota é de um módulo fora da pílula. */
  readonly moreActive = computed(() => {
    const active = this.activeModule();
    return active !== null && !this.navModules().some((m) => m.key === active.key);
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

  readonly bellLabel = computed(() => {
    const label = this.unreadLabel();
    return label ? `Notificações: ${label} não lida(s)` : 'Notificações';
  });

  constructor() {
    let lastPath = pathOf(this.router.url);

    this.router.events.pipe(filter((e): e is NavigationEnd => e instanceof NavigationEnd)).subscribe((event) => {
      this.url.set(event.urlAfterRedirects);
      this.drawerOpen.set(false);
      this.schedulePill();
      if (this.isAuthenticated()) {
        this.notifications.refresh();
      }
      const path = pathOf(event.urlAfterRedirects);
      if (path !== lastPath) {
        lastPath = path;
        this.enterPage();
      }
    });

    effect(() => {
      if (this.isAuthenticated()) {
        this.notifications.start();
      } else {
        this.notifications.stop();
      }
    });

    effect(() => {
      this.navModules();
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

  isActive(module: PlatformModule): boolean {
    return isModuleActive(module, this.url());
  }

  /** Subvisões além da rota principal, para o drawer. */
  extraViews(module: PlatformModule): readonly ModuleSubview[] {
    return (module.subviews ?? []).filter((view) => view.route !== module.route);
  }

  isViewActive(view: ModuleSubview): boolean {
    const path = pathOf(this.url());
    return path === view.route || path.startsWith(`${view.route}/`);
  }

  onLinkHover(event: Event): void {
    this.motion.nudge(event.target as Element);
  }

  private enterPage(): void {
    this.curtain()?.play();
    requestAnimationFrame(() => {
      const host = this.page()?.nativeElement;
      if (host) {
        this.motion.enterPage(host);
      }
    });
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
    const candidates = Array.from(row.querySelectorAll<HTMLElement>('.active'));
    let target = candidates.find((el) => el.offsetWidth > 0) ?? null;
    // Em tela estreita os links somem: o estado ativo migra para o acesso "Módulos".
    if (!target && candidates.length > 0) {
      target = row.querySelector<HTMLElement>('.more');
    }
    if (!target || target.offsetWidth === 0) {
      this.pill.set(null);
      return;
    }
    this.pill.set({ x: target.offsetLeft, w: target.offsetWidth });
  }
}
