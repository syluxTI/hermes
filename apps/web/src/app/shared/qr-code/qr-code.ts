import { ChangeDetectionStrategy, Component, computed, input } from '@angular/core';
import { DomSanitizer, SafeHtml } from '@angular/platform-browser';
import { inject } from '@angular/core';
import qrcode from 'qrcode-generator';

const MARGIN = 4;
const LOGO_SHARE = 0.22;

@Component({
  selector: 'app-qr-code',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `<div class="frame" [innerHTML]="svg()" [attr.aria-label]="label()" role="img"></div>`,
  styles: `
    :host {
      display: block;
    }

    .frame {
      width: 100%;
      max-width: 232px;
      margin: 0 auto;
      padding: 12px;
      border-radius: var(--r-grid);
      background: #f0eee6;
      line-height: 0;
    }

    .frame svg {
      display: block;
      width: 100%;
      height: auto;
    }
  `,
})
export class QrCode {
  private readonly sanitizer = inject(DomSanitizer);

  readonly value = input.required<string>();
  readonly label = input('Código QR para o aplicativo autenticador');

  readonly svg = computed<SafeHtml>(() => this.sanitizer.bypassSecurityTrustHtml(this.markup()));

  private markup(): string {
    const data = this.value();
    if (!data) {
      return '';
    }

    const qr = qrcode(0, 'H');
    qr.addData(data);
    qr.make();

    const modules = qr.getModuleCount();
    const size = modules + MARGIN * 2;

    let path = '';
    for (let row = 0; row < modules; row++) {
      for (let col = 0; col < modules; col++) {
        if (qr.isDark(row, col)) {
          path += `M${col + MARGIN} ${row + MARGIN}h1v1h-1z`;
        }
      }
    }

    const logo = Math.round(size * LOGO_SHARE);
    const offset = (size - logo) / 2;
    const radius = logo * 0.22;

    return (
      `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${size} ${size}" shape-rendering="crispEdges">` +
      `<rect width="${size}" height="${size}" fill="#f0eee6"/>` +
      `<path d="${path}" fill="#070708"/>` +
      `<rect x="${offset}" y="${offset}" width="${logo}" height="${logo}" rx="${radius}" fill="#f0eee6"/>` +
      `<rect x="${offset + 0.6}" y="${offset + 0.6}" width="${logo - 1.2}" height="${logo - 1.2}" rx="${radius}" fill="#070708"/>` +
      `<image href="brand/hermes-mark-paper.svg" x="${offset + logo * 0.24}" y="${offset + logo * 0.2}" width="${logo * 0.52}" height="${logo * 0.6}" preserveAspectRatio="xMidYMid meet"/>` +
      `</svg>`
    );
  }
}
