const WIDTH = 1000;
const PADDING = 64;
const COLUMN_GAP = 40;
const ROW_HEIGHT = 46;

export function drawRecoveryCard(email: string, codes: string[]): string {
  const rows = Math.ceil(codes.length / 2);
  const height = PADDING * 2 + 150 + rows * ROW_HEIGHT + 80;

  const canvas = document.createElement('canvas');
  const scale = 2;
  canvas.width = WIDTH * scale;
  canvas.height = height * scale;
  const ctx = canvas.getContext('2d');
  if (!ctx) {
    return '';
  }
  ctx.scale(scale, scale);

  ctx.fillStyle = '#0d0d0c';
  ctx.fillRect(0, 0, WIDTH, height);

  ctx.strokeStyle = 'rgba(240, 238, 230, 0.18)';
  ctx.lineWidth = 1;
  ctx.strokeRect(20.5, 20.5, WIDTH - 41, height - 41);

  ctx.fillStyle = 'rgba(240, 238, 230, 0.45)';
  ctx.font = '600 14px "IBM Plex Mono", ui-monospace, monospace';
  ctx.fillText('SYLUX TECHNOLOGIES · HERMES', PADDING, PADDING + 10);

  ctx.fillStyle = '#f0eee6';
  ctx.font = '600 34px system-ui, -apple-system, "Segoe UI", sans-serif';
  ctx.fillText('Códigos de recuperação', PADDING, PADDING + 60);

  ctx.fillStyle = 'rgba(240, 238, 230, 0.6)';
  ctx.font = '15px system-ui, -apple-system, "Segoe UI", sans-serif';
  ctx.fillText(email, PADDING, PADDING + 90);
  ctx.fillText(`Emitidos em ${new Date().toLocaleString('pt-BR')}`, PADDING, PADDING + 114);

  const columnWidth = (WIDTH - PADDING * 2 - COLUMN_GAP) / 2;
  ctx.font = '600 22px "IBM Plex Mono", ui-monospace, monospace';

  codes.forEach((code, index) => {
    const column = index % 2;
    const row = Math.floor(index / 2);
    const x = PADDING + column * (columnWidth + COLUMN_GAP);
    const y = PADDING + 150 + row * ROW_HEIGHT;

    ctx.fillStyle = 'rgba(240, 238, 230, 0.06)';
    ctx.fillRect(x, y, columnWidth, ROW_HEIGHT - 10);

    ctx.fillStyle = 'rgba(240, 238, 230, 0.4)';
    ctx.font = '13px "IBM Plex Mono", ui-monospace, monospace';
    ctx.fillText(String(index + 1).padStart(2, '0'), x + 14, y + 24);

    ctx.fillStyle = '#f0eee6';
    ctx.font = '600 20px "IBM Plex Mono", ui-monospace, monospace';
    ctx.fillText(code, x + 48, y + 25);
  });

  ctx.fillStyle = 'rgba(232, 80, 58, 0.9)';
  ctx.font = '600 14px system-ui, -apple-system, "Segoe UI", sans-serif';
  ctx.fillText('Cada código serve uma única vez. Guarde este arquivo fora do computador de trabalho.', PADDING, height - PADDING - 8);

  return canvas.toDataURL('image/png');
}
