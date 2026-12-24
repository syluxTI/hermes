import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { LegalDocument } from '../../core/legal/legal.models';
import { LegalDocumentPage } from './legal-document';

const URL = '/api/v1/legal/documents/cookies';

const DOCUMENT: LegalDocument = {
  id: '44444444-4444-4444-8444-444444444444',
  kind: 'cookie_policy',
  kind_label: 'Política de Cookies',
  slug: 'cookies',
  version: '2026-12-23',
  title: 'Política de Cookies do Hermes',
  summary: 'Quatro itens no total, três indispensáveis.',
  body: '# Política de Cookies\n\n## 1. O princípio adotado\n\nNão há pixel de terceiro.',
  content_sha256: 'd'.repeat(64),
  requires_acceptance: true,
  effective_from: '2026-12-23T12:00:00Z',
  published_at: '2026-12-23T10:30:00Z',
  retired_at: null,
  counsel_reviewed_at: null,
  counsel_reviewed_by: null,
};

describe('LegalDocumentPage · página pública', () => {
  let fixture: ComponentFixture<LegalDocumentPage>;
  let http: HttpTestingController;

  const text = (): string => (fixture.nativeElement as HTMLElement).textContent ?? '';
  const el = (): HTMLElement => fixture.nativeElement as HTMLElement;

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [provideHttpClient(), provideHttpClientTesting(), provideRouter([])],
    });
    http = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(LegalDocumentPage);
    fixture.componentRef.setInput('slug', 'cookies');
    fixture.detectChanges();
  });

  afterEach(() => http.verify());

  async function settle(): Promise<void> {
    await fixture.whenStable();
    fixture.detectChanges();
  }

  it('mostra esqueleto enquanto carrega e não inventa conteúdo', () => {
    expect(el().querySelector('hx-skeleton')).not.toBeNull();
    expect(el().querySelector('hx-markdown')).toBeNull();
    http.expectOne(URL).flush(DOCUMENT);
  });

  it('renderiza o texto do Markdown e expõe versão, vigência e hash', async () => {
    http.expectOne(URL).flush(DOCUMENT);
    await settle();

    expect(el().querySelector('h1')?.textContent).toContain('Política de Cookies do Hermes');
    expect(el().querySelector('hx-markdown')?.textContent).toContain('Não há pixel de terceiro.');
    expect(text()).toContain('2026-12-23');
    expect(text()).toContain('23/12/2026');
    expect(text()).toContain('d'.repeat(64));
    expect(text()).toContain('Este documento exige aceite expresso');
  });

  it('não expõe ao usuário final a revisão jurídica, nem quando ela existe', async () => {
    http.expectOne(URL).flush({ ...DOCUMENT, counsel_reviewed_at: '2026-12-20T10:00:00Z', counsel_reviewed_by: 'Dra. X' });
    await settle();

    expect(text()).not.toContain('Dra. X');
    expect(text().toLowerCase()).not.toContain('revisão jurídica');
    expect(text().toLowerCase()).not.toContain('revisado');
  });

  it('declara o vazio quando a API responde sem o corpo do documento', async () => {
    http.expectOne(URL).flush({ ...DOCUMENT, body: '' });
    await settle();

    expect(el().querySelector('hx-markdown')).toBeNull();
    expect(text()).toContain('A API respondeu sem o corpo deste documento.');
  });

  it('mostra o erro devolvido e permite tentar de novo', async () => {
    http
      .expectOne(URL)
      .flush(
        { type: 'https://hermes.sylux.com/errors/not_found', title: 'Recurso inexistente', status: 404, detail: 'Não há versão vigente da Política de Cookies' },
        { status: 404, statusText: 'Not Found' },
      );
    await settle();

    expect(text()).toContain('Não há versão vigente da Política de Cookies');

    const retry = Array.from(el().querySelectorAll<HTMLButtonElement>('button')).find((b) =>
      (b.textContent ?? '').includes('Tentar de novo'),
    );
    expect(retry).toBeDefined();
    retry?.click();
    fixture.detectChanges();
    http.expectOne(URL).flush(DOCUMENT);
    await settle();

    expect(text()).toContain('Não há pixel de terceiro.');
  });

  it('liga as três páginas legais entre si e marca a atual', async () => {
    http.expectOne(URL).flush(DOCUMENT);
    await settle();

    const nav = el().querySelector('nav.siblings');
    expect(Array.from(nav?.querySelectorAll('a') ?? []).map((a) => a.getAttribute('href'))).toEqual([
      '/termos',
      '/privacidade',
    ]);
    expect(nav?.querySelector('[aria-current="page"]')?.textContent).toBe('Política de Cookies');
  });
});
