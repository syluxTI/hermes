import {
  Directive,
  ElementRef,
  TemplateRef,
  ViewContainerRef,
  computed,
  effect,
  inject,
  input,
  signal,
} from '@angular/core';

import { AuthService } from '../core/auth/auth.service';

@Directive({ selector: '[hxPermission]' })
export class HxPermission {
  private readonly auth = inject(AuthService);
  private readonly tpl = inject(TemplateRef<unknown>);
  private readonly vcr = inject(ViewContainerRef);
  private rendered = false;

  readonly hxPermission = input.required<string>();

  private readonly granted = computed(() => {
    const principal = this.auth.principal();
    return principal ? principal.permissions.includes(this.hxPermission()) : false;
  });

  constructor() {
    effect(() => {
      const allow = this.granted();
      if (allow && !this.rendered) {
        this.vcr.createEmbeddedView(this.tpl);
        this.rendered = true;
      } else if (!allow && this.rendered) {
        this.vcr.clear();
        this.rendered = false;
      }
    });
  }
}

@Directive({
  selector: '[hxTooltip]',
  host: {
    '(mouseenter)': 'show()',
    '(mouseleave)': 'hide()',
    '(focus)': 'show()',
    '(blur)': 'hide()',
    '[attr.aria-label]': 'hxTooltip()',
  },
})
export class HxTooltip {
  private readonly host = inject(ElementRef<HTMLElement>);
  private readonly open = signal(false);
  private node: HTMLElement | null = null;

  readonly hxTooltip = input.required<string>();

  constructor() {
    effect(() => {
      if (this.open()) {
        this.mount();
      } else {
        this.unmount();
      }
    });
  }

  protected show(): void {
    this.open.set(true);
  }

  protected hide(): void {
    this.open.set(false);
  }

  private mount(): void {
    if (this.node) {
      return;
    }
    const el = document.createElement('div');
    el.textContent = this.hxTooltip();
    el.setAttribute('role', 'tooltip');
    Object.assign(el.style, {
      position: 'fixed',
      zIndex: '95',
      padding: '6px 10px',
      borderRadius: '999px',
      border: '1px solid var(--line)',
      background: 'var(--bg)',
      color: 'var(--fg-body)',
      fontSize: '11.5px',
      pointerEvents: 'none',
      boxShadow: 'var(--shadow)',
    });
    document.body.appendChild(el);
    const rect = (this.host.nativeElement as HTMLElement).getBoundingClientRect();
    el.style.left = `${rect.left + rect.width / 2 - el.offsetWidth / 2}px`;
    el.style.top = `${rect.top - el.offsetHeight - 8}px`;
    this.node = el;
  }

  private unmount(): void {
    this.node?.remove();
    this.node = null;
  }
}
