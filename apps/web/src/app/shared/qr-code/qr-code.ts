import { ChangeDetectionStrategy, Component, computed, input } from '@angular/core';
import { DomSanitizer, SafeHtml } from '@angular/platform-browser';
import { inject } from '@angular/core';
import qrcode from 'qrcode-generator';

const MARGIN = 4;
const LOGO_SHARE = 0.24;
const MARK_WIDTH = 901.67;
const MARK_HEIGHT = 1000;
const MARK_SHARE = 0.54;
const MARK_PATH =
  'M9.3 0 L380.3 0 L385 3.7 L385 14.8 L378.5 22.3 L317.3 22.3 L313.5 26 L313.5 372.9 L309.8 377.6 L83.5 377.6 L76.1 372.9 L76.1 24.1 L72.4 20.4 L9.3 20.4 L5.6 16.7 L5.6 3.7 Z M519.5 0 L890.5 0 L896.1 5.6 L896.1 14.8 L888.7 22.3 L827.5 22.3 L823.7 26 L823.7 372.9 L818.2 378.5 L593.7 378.5 L586.3 372.9 L586.3 24.1 L582.6 20.4 L519.5 20.4 L515.8 16.7 L515.8 3.7 Z M63.1 397 L846 397 L849.7 400.7 L849.7 591.8 L846 595.5 L63.1 595.5 L59.4 591.8 L59.4 400.7 Z M81.6 417.4 L77.9 421.2 L77.9 571.4 L83.5 577 L825.6 577 L831.2 571.4 L831.2 421.2 L827.5 417.4 Z M107.6 441.6 L122.4 445.3 L122.4 482.4 L126.2 485.2 L169.8 485.2 L169.8 445.3 L174.4 441.6 L189.2 445.3 L189.2 547.3 L185.5 551 L170.7 547.3 L170.7 515.8 L163.3 507.4 L123.4 507.4 L123.4 547.3 L118.7 551 L103.9 547.3 L103.9 445.3 Z M218.9 441.6 L296.8 441.6 L300.6 445.3 L300.6 502.8 L296.8 506.5 L261.6 506.5 L257.9 502.8 L257.9 489.8 L261.6 486.1 L276.4 486.1 L280.1 482.4 L280.1 465.7 L276.4 462 L237.5 462 L233.8 465.7 L233.8 526.9 L237.5 531.5 L296.8 531.5 L300.6 536.2 L296.8 551 L218.9 551 L215.2 547.3 L215.2 445.3 Z M330.2 441.6 L408.2 441.6 L411.9 445.3 L411.9 502.8 L389.6 510.2 L389.6 526.9 L411.9 534.3 L411.9 547.3 L408.2 551 L372.9 551 L369.2 547.3 L369.2 491.7 L390.5 486.1 L389.1 465.7 L389.1 462 L348.8 462 L345.1 465.7 L345.1 547.3 L341.4 551 L328.4 551 L324.7 547.3 L324.7 458.3 Z M439.7 441.6 L497.2 441.6 L500.9 445.3 L500.9 504.6 L504.6 508.3 L519.5 504.6 L519.5 445.3 L523.2 441.6 L580.7 441.6 L584.4 445.3 L584.4 547.3 L580.7 551 L567.7 551 L564 547.3 L564 465.7 L560.3 462 L543.6 462 L539.9 465.7 L539.9 525 L536.2 528.8 L484.2 528.8 L480.5 525 L480.5 465.7 L476.8 462 L460.1 462 L456.4 465.7 L456.4 547.3 L452.7 551 L439.7 551 L436 547.3 L436 445.3 Z M612.2 441.6 L690.2 441.6 L693.9 445.3 L693.9 502.8 L690.2 506.5 L656.8 506.5 L654 502.8 L654 487.9 L666 487.9 L675.3 482.4 L675.3 465.7 L671.6 462 L632.7 462 L628.9 465.7 L628.9 526.9 L632.7 530.6 L688.3 530.6 L693.9 536.2 L690.2 551 L612.2 551 L608.5 547.3 L608.5 445.3 Z M723.6 441.6 L801.5 441.6 L805.2 445.3 L805.2 458.3 L801.5 462 L742.1 462 L738.4 465.7 L738.4 480.5 L744 486.1 L801.5 486.1 L805.2 489.8 L805.2 547.3 L801.5 551 L723.6 551 L719.9 547.3 L723.6 531.5 L782.9 531.5 L786.6 526.9 L786.6 510.2 L782.9 506.5 L723.6 506.5 L719.9 502.8 L719.9 445.3 Z M77.9 621.5 L302.4 621.5 L309.8 627.1 L309.8 975.9 L313.5 979.6 L376.6 979.6 L380.3 983.3 L380.3 996.3 L376.6 1000 L5.6 1000 L0.9 996.3 L0.9 988.9 L7.4 977.7 L68.6 977.7 L72.4 974 L72.4 627.1 Z M599.3 621.5 L823.7 621.5 L831.2 627.1 L831.2 975.9 L834.9 979.6 L898 979.6 L901.7 983.3 L901.7 996.3 L898 1000 L526.9 1000 L521.3 994.4 L521.3 987 L528.8 977.7 L590 977.7 L593.7 974 L593.7 627.1 Z';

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

    const logo = size * LOGO_SHARE;
    const offset = (size - logo) / 2;
    const radius = logo * 0.22;
    const scale = (logo * MARK_SHARE) / MARK_HEIGHT;
    const markX = offset + (logo - MARK_WIDTH * scale) / 2;
    const markY = offset + (logo - MARK_HEIGHT * scale) / 2;

    return (
      `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${size} ${size}" shape-rendering="crispEdges">` +
      `<rect width="${size}" height="${size}" fill="#f0eee6"/>` +
      `<path d="${path}" fill="#070708"/>` +
      `<rect x="${offset}" y="${offset}" width="${logo}" height="${logo}" rx="${radius}" fill="#f0eee6"/>` +
      `<rect x="${offset + 0.7}" y="${offset + 0.7}" width="${logo - 1.4}" height="${logo - 1.4}" rx="${radius * 0.88}" fill="#070708"/>` +
      `<g transform="translate(${markX} ${markY}) scale(${scale})" shape-rendering="geometricPrecision"><path d="${MARK_PATH}" fill="#f0eee6" fill-rule="evenodd"/></g>` +
      `</svg>`
    );
  }
}
