import { ChangeDetectionStrategy, Component, HostListener, input, output } from '@angular/core';

@Component({
  selector: 'hx-modal',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="scrim" (click)="dismiss()"></div>
    <div class="panel" role="dialog" aria-modal="true" [attr.aria-label]="title()">
      <header>
        <h3>{{ title() }}</h3>
        <button type="button" class="circular" (click)="dismiss()" aria-label="Fechar">×</button>
      </header>
      <div class="body">
        <ng-content />
      </div>
      <footer>
        <ng-content select="[slot=actions]" />
      </footer>
    </div>
  `,
  styles: `
    :host {
      position: fixed;
      inset: 0;
      z-index: var(--z-modal);
      display: grid;
      place-items: center;
      padding: var(--s-4);
    }

    .scrim {
      position: absolute;
      inset: 0;
      background: var(--scrim);
      backdrop-filter: blur(6px);
    }

    .panel {
      position: relative;
      width: min(100%, 560px);
      max-height: 88svh;
      overflow: auto;
      padding: 34px;
      background: var(--glass);
      border: 1px solid var(--line);
      border-radius: var(--r-modal);
      box-shadow: inset 0 1px 0 var(--glass-edge), var(--shadow);
      backdrop-filter: var(--glass-blur);
      -webkit-backdrop-filter: var(--glass-blur);
      animation: hx-rise 0.45s var(--ease);
    }

    header {
      display: flex;
      align-items: flex-start;
      justify-content: space-between;
      gap: var(--s-4);
      margin-bottom: var(--s-5);
    }

    h3 {
      font-size: 22px;
    }

    footer {
      display: flex;
      justify-content: flex-end;
      gap: var(--s-2);
      margin-top: var(--s-5);
    }

    footer:empty {
      display: none;
    }

    @keyframes hx-rise {
      from {
        opacity: 0;
        transform: translateY(12px);
      }
    }
  `,
})
export class HxModal {
  readonly title = input.required<string>();
  readonly closed = output<void>();

  @HostListener('document:keydown.escape')
  dismiss(): void {
    this.closed.emit();
  }
}

@Component({
  selector: 'hx-confirm',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [HxModal],
  template: `
    <hx-modal [title]="title()" (closed)="cancelled.emit()">
      <p>{{ message() }}</p>
      @if (irreversible()) {
        <p class="warn-note">Esta ação não pode ser desfeita.</p>
      }
      <div slot="actions">
        <button type="button" class="ghost" (click)="cancelled.emit()">Cancelar</button>
        <button type="button" class="primary" (click)="confirmed.emit()">{{ confirmLabel() }}</button>
      </div>
    </hx-modal>
  `,
  styles: `
    .warn-note {
      margin-top: var(--s-3);
      color: var(--hot);
      font-size: 12.5px;
    }

    [slot='actions'] {
      display: flex;
      gap: var(--s-2);
    }
  `,
})
export class HxConfirm {
  readonly title = input('Confirmar');
  readonly message = input.required<string>();
  readonly confirmLabel = input('Confirmar');
  readonly irreversible = input(false);
  readonly confirmed = output<void>();
  readonly cancelled = output<void>();
}

@Component({
  selector: 'hx-drawer',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="scrim" (click)="closed.emit()"></div>
    <aside role="dialog" aria-modal="true" [attr.aria-label]="title()">
      <header>
        <p class="eyebrow">{{ title() }}</p>
        <button type="button" class="circular" (click)="closed.emit()" aria-label="Fechar">×</button>
      </header>
      <ng-content />
    </aside>
  `,
  styles: `
    :host {
      position: fixed;
      inset: 0;
      z-index: var(--z-drawer);
    }

    .scrim {
      position: absolute;
      inset: 0;
      background: var(--scrim);
      backdrop-filter: blur(6px);
    }

    aside {
      position: absolute;
      top: 0;
      right: 0;
      height: 100%;
      width: min(100%, 420px);
      padding: 30px;
      overflow: auto;
      background: var(--bg);
      border-left: 1px solid var(--line);
      box-shadow: var(--shadow);
      animation: hx-slide 0.45s var(--ease);
    }

    header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      margin-bottom: var(--s-5);
    }

    @keyframes hx-slide {
      from {
        transform: translateX(100%);
      }
    }
  `,
})
export class HxDrawer {
  readonly title = input.required<string>();
  readonly closed = output<void>();

  @HostListener('document:keydown.escape')
  onEscape(): void {
    this.closed.emit();
  }
}
