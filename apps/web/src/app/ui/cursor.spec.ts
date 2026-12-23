import { TestBed } from '@angular/core/testing';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { CURSOR_GEOMETRY, CURSOR_QUERY, HxCursor, cursorTarget } from './cursor';

const original = globalThis.matchMedia;

function stubMedia(matches: boolean): void {
  globalThis.matchMedia = ((query: string) => ({
    media: query,
    matches,
    onchange: null,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
    addListener: () => undefined,
    removeListener: () => undefined,
    dispatchEvent: () => false,
  })) as unknown as typeof globalThis.matchMedia;
}

async function render() {
  const fixture = TestBed.createComponent(HxCursor);
  await fixture.whenStable();
  return fixture;
}

function move(target: Element, x = 40, y = 60): void {
  const event = new MouseEvent('pointermove', { clientX: x, clientY: y, bubbles: true });
  Object.defineProperty(event, 'pointerType', { value: 'mouse' });
  Object.defineProperty(event, 'target', { value: target });
  document.dispatchEvent(event);
}

describe('CURSOR_QUERY', () => {
  it('exige ponteiro fino, hover real e nenhuma preferência por menos movimento', () => {
    expect(CURSOR_QUERY).toContain('(hover: hover)');
    expect(CURSOR_QUERY).toContain('(pointer: fine)');
    expect(CURSOR_QUERY).toContain('(prefers-reduced-motion: no-preference)');
  });
});

describe('CURSOR_GEOMETRY', () => {
  it('fica nas faixas do Design System §6.3', () => {
    expect(CURSOR_GEOMETRY.ring).toBeGreaterThanOrEqual(34);
    expect(CURSOR_GEOMETRY.ring).toBeLessThanOrEqual(52);
    expect(CURSOR_GEOMETRY.grow).toBeGreaterThanOrEqual(84);
    expect(CURSOR_GEOMETRY.grow).toBeLessThanOrEqual(110);
    expect(CURSOR_GEOMETRY.point).toBeGreaterThanOrEqual(5);
    expect(CURSOR_GEOMETRY.point).toBeLessThanOrEqual(6);
    expect(CURSOR_GEOMETRY.label).toBeGreaterThanOrEqual(9);
    expect(CURSOR_GEOMETRY.label).toBeLessThanOrEqual(10);
  });
});

describe('cursorTarget', () => {
  it('sem alvo, não cresce nem recua', () => {
    expect(cursorTarget(null)).toEqual({ textual: false, interactive: false, label: '' });
  });

  it('cresce sobre link, botão habilitado e papel de botão', () => {
    const host = document.createElement('div');
    host.innerHTML = `
      <a href="/x" id="link">x</a>
      <button id="on">ok</button>
      <button id="off" disabled>não</button>
      <span role="button" id="role">papel</span>
      <p id="plain">texto</p>
    `;
    document.body.append(host);
    const at = (id: string) => cursorTarget(host.querySelector(`#${id}`));
    expect(at('link').interactive).toBe(true);
    expect(at('on').interactive).toBe(true);
    expect(at('off').interactive).toBe(false);
    expect(at('role').interactive).toBe(true);
    expect(at('plain').interactive).toBe(false);
    host.remove();
  });

  it('recua sobre campo de texto, mas não sobre caixa de seleção', () => {
    const host = document.createElement('div');
    host.innerHTML = `
      <input id="text" type="text" />
      <textarea id="area"></textarea>
      <input id="check" type="checkbox" />
    `;
    document.body.append(host);
    const at = (id: string) => cursorTarget(host.querySelector(`#${id}`));
    expect(at('text')).toEqual({ textual: true, interactive: false, label: '' });
    expect(at('area').textual).toBe(true);
    expect(at('check').textual).toBe(false);
    host.remove();
  });

  it('lê o rótulo do ancestral com data-cursor-label', () => {
    const host = document.createElement('div');
    host.innerHTML = '<div data-cursor-label="abrir"><button id="b"><span id="s">ir</span></button></div>';
    document.body.append(host);
    expect(cursorTarget(host.querySelector('#s')).label).toBe('abrir');
    host.remove();
  });
});

describe('HxCursor', () => {
  afterEach(() => {
    globalThis.matchMedia = original;
  });

  it('fica desligado quando a consulta de mídia não casa', async () => {
    stubMedia(false);
    const fixture = await render();
    const host = fixture.nativeElement as HTMLElement;
    expect(host.classList.contains('on')).toBe(false);
    expect(host.getAttribute('aria-hidden')).toBe('true');
  });

  it('publica a geometria do anel como propriedades do host', async () => {
    stubMedia(true);
    const fixture = await render();
    const style = (fixture.nativeElement as HTMLElement).style;
    expect(style.getPropertyValue('--c-ring')).toBe(`${CURSOR_GEOMETRY.ring}px`);
    expect(style.getPropertyValue('--c-grow')).toBe(`${CURSOR_GEOMETRY.grow}px`);
    expect(style.getPropertyValue('--c-point')).toBe(`${CURSOR_GEOMETRY.point}px`);
    expect(style.getPropertyValue('--c-label')).toBe(`${CURSOR_GEOMETRY.label}px`);
  });

  it('liga, acompanha o ponteiro e reage a interativo, campo de texto e clique', async () => {
    stubMedia(true);
    const fixture = await render();
    const host = fixture.nativeElement as HTMLElement;
    expect(host.classList.contains('on')).toBe(true);

    const bed = document.createElement('div');
    bed.innerHTML = '<div data-cursor-label="abrir"><button id="b">ir</button></div><input id="t" type="text" />';
    document.body.append(bed);

    move(bed.querySelector('#b')!);
    expect(host.classList.contains('seen')).toBe(true);
    expect(host.classList.contains('grow')).toBe(true);
    expect(host.classList.contains('labelled')).toBe(true);
    expect(host.querySelector('.tip')?.textContent).toBe('abrir');

    move(bed.querySelector('#t')!);
    expect(host.classList.contains('text')).toBe(true);
    expect(host.classList.contains('grow')).toBe(false);

    document.dispatchEvent(new MouseEvent('pointerdown'));
    expect(host.classList.contains('press')).toBe(true);
    document.dispatchEvent(new MouseEvent('pointerup'));
    expect(host.classList.contains('press')).toBe(false);

    fixture.destroy();
    bed.remove();
  });

  it('ignora ponteiro grosso: toque não revela o anel', async () => {
    stubMedia(true);
    const fixture = await render();
    const host = fixture.nativeElement as HTMLElement;
    const event = new MouseEvent('pointermove', { clientX: 10, clientY: 10 });
    Object.defineProperty(event, 'pointerType', { value: 'touch' });
    document.dispatchEvent(event);
    expect(host.classList.contains('seen')).toBe(false);
    fixture.destroy();
  });
});
