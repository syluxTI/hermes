import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { AcceptanceState, LegalDocument } from '../../core/legal/legal.models';
import { LegalService } from '../../core/legal/legal.service';
import { AcceptanceGate } from './acceptance-gate';
import { contextFor, reachedEnd, withoutAccepted } from './acceptance.logic';

const BODY = '# Termos de Uso\n\n## 1. O que é\n\nTexto integral do documento.\n\n- primeiro dever\n- segundo dever';

const DOCUMENT: LegalDocument = {
  id: '33333333-3333-4333-8333-333333333333',
  kind: 'terms_of_use',
  kind_label: 'Termos de Uso',
  slug: 'termos',
  version: '2026-12-23',
  title: 'Termos de Uso do Hermes',
  summary: 'Versão inicial.',
  body: BODY,
  content_sha256: 'b'.repeat(64),
  requires_acceptance: true,
  effective_from: '2026-12-23T00:00:00Z',
  published_at: '2026-12-23T10:00:00Z',
  retired_at: null,
  counsel_reviewed_at: null,
  counsel_reviewed_by: null,
};

const PENDING: AcceptanceState = {
  pending: [
    {
      kind: 'terms_of_use',
      kind_label: 'Termos de Uso',
      slug: 'termos',
      version: '2026-12-23',
      title: 'Termos de Uso do Hermes',
      summary: 'Versão inicial.',
      content_sha256: 'b'.repeat(64),
      reason: 'first_access',
    },
  ],
  accepted: [],
};

describe('acceptance.logic', () => {
  it('só considera lido quando a caixa chegou ao fim, e nunca sem medida', () => {
    expect(reachedEnd({ scrollTop: 0, clientHeight: 0, scrollHeight: 0 })).toBe(false);
    expect(reachedEnd({ scrollTop: 0, clientHeight: 400, scrollHeight: 1000 })).toBe(false);
    expect(reachedEnd({ scrollTop: 500, clientHeight: 400, scrollHeight: 1000 })).toBe(false);
    expect(reachedEnd({ scrollTop: 600, clientHeight: 400, scrollHeight: 1000 })).toBe(true);
    expect(reachedEnd({ scrollTop: 594, clientHeight: 400, scrollHeight: 1000 })).toBe(true);
    expect(reachedEnd({ scrollTop: 0, clientHeight: 400, scrollHeight: 300 })).toBe(true);
  });

  it('traduz o motivo do pendente para o contexto do aceite', () => {
    expect(contextFor('first_access')).toBe('first_access');
    expect(contextFor('new_version')).toBe('new_version');
  });

  it('tira da fila só o documento aceito', () => {
    const rest = withoutAccepted(
      [PENDING.pending[0], { ...PENDING.pending[0], kind: 'privacy_policy', slug: 'privacidade' }],
      'terms_of_use',
    );
    expect(rest.map((item) => item.kind)).toEqual(['privacy_policy']);
  });
});

describe('AcceptanceGate · portão de aceite', () => {
  let fixture: ComponentFixture<AcceptanceGate>;
  let http: HttpTestingController;
  let legal: LegalService;
  let navigate: ReturnType<typeof vi.spyOn>;

  const el = (): HTMLElement => fixture.nativeElement as HTMLElement;
  const acceptButton = (): HTMLButtonElement => {
    const found = Array.from(el().querySelectorAll<HTMLButtonElement>('button')).find((b) =>
      (b.textContent ?? '').trim().startsWith('Li e aceito'),
    );
    if (!found) {
      throw new Error('botão de aceite não encontrado');
    }
    return found;
  };
  const box = (): HTMLElement => {
    const found = el().querySelector<HTMLElement>('.scroll');
    if (!found) {
      throw new Error('caixa de rolagem não encontrada');
    }
    return found;
  };

  async function settle(): Promise<void> {
    await Promise.resolve();
    await Promise.resolve();
    await Promise.resolve();
    fixture.detectChanges();
  }

  async function abrirLeitor(): Promise<void> {
    if (el().querySelector('.scroll')) {
      return;
    }
    const abrir = el().querySelector<HTMLButtonElement>('button.opener');
    if (!abrir) {
      throw new Error('botão de abrir o documento não encontrado');
    }
    abrir.click();
    await settle();
  }

  async function scrollTo(position: number, total = 1000, visible = 400): Promise<void> {
    await abrirLeitor();
    const target = box();
    Object.defineProperty(target, 'scrollHeight', { configurable: true, value: total });
    Object.defineProperty(target, 'clientHeight', { configurable: true, value: visible });
    Object.defineProperty(target, 'scrollTop', { configurable: true, writable: true, value: position });
    target.dispatchEvent(new Event('scroll'));
    await settle();
  }

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [provideHttpClient(), provideHttpClientTesting(), provideRouter([])],
    });
    http = TestBed.inject(HttpTestingController);
    legal = TestBed.inject(LegalService);
    navigate = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);

    fixture = TestBed.createComponent(AcceptanceGate);
    fixture.detectChanges();
    http.expectOne('/api/v1/legal/acceptances/me').flush(PENDING);
    await settle();
    http.expectOne('/api/v1/legal/documents/termos').flush(DOCUMENT);
    await settle();
  });

  afterEach(() => {
    http.verify();
    vi.restoreAllMocks();
  });

  it('guarda o texto atrás de um botão e o abre ocupando a folha inteira', async () => {
    expect(el().querySelector('h2')?.textContent).toContain('Termos de Uso do Hermes');
    expect(el().querySelector('.scroll')).toBeNull();

    const abrir = el().querySelector<HTMLButtonElement>('button.opener');
    expect(abrir).not.toBeNull();
    expect(abrir!.textContent).toContain('Ler o documento');

    await abrirLeitor();

    expect(el().querySelector('.page')?.classList.contains('lendo')).toBe(true);
    expect(el().querySelector('.doc')?.classList.contains('reading')).toBe(true);
    const voltar = Array.from(el().querySelectorAll<HTMLButtonElement>('button')).find(
      (b) => (b.textContent ?? '').trim() === 'Voltar',
    );
    expect(voltar).not.toBeNull();

    const rendered = box().textContent ?? '';
    expect(rendered).toContain('Texto integral do documento.');
    expect(box().querySelectorAll('li')).toHaveLength(2);
    expect(box().textContent).not.toContain('# Termos de Uso');
  });

  it('mantém o aceite desabilitado até o texto ser rolado até o fim', async () => {
    expect(acceptButton().disabled).toBe(true);
    await abrirLeitor();
    expect(el().textContent).toContain('Role o texto até o fim para habilitar o aceite.');

    await scrollTo(100);
    expect(acceptButton().disabled).toBe(true);

    await scrollTo(600);
    expect(acceptButton().disabled).toBe(false);
    expect(el().textContent).toContain('Texto lido até o fim.');
  });

  it('envia tipo, versão e hash exatamente como vieram da API', async () => {
    await scrollTo(600);

    acceptButton().click();
    const request = http.expectOne('/api/v1/legal/acceptances');
    expect(request.request.method).toBe('POST');
    expect(request.request.body).toEqual({
      kind: 'terms_of_use',
      version: '2026-12-23',
      content_sha256: 'b'.repeat(64),
      context: 'first_access',
    });

    request.flush({ id: 'x', kind: 'terms_of_use', version: '2026-12-23' }, { status: 201, statusText: 'Created' });
    await settle();

    expect(legal.pendingAcceptances()).toEqual([]);
    expect(navigate).toHaveBeenCalledWith(['/visao-geral']);
  });

  it('em 409 explica que o texto mudou, recarrega o documento e volta a exigir a leitura', async () => {
    await scrollTo(600);

    acceptButton().click();
    http.expectOne('/api/v1/legal/acceptances').flush(
      {
        type: 'https://hermes.sylux.com/errors/conflict',
        title: 'Conflito de estado',
        status: 409,
        detail: 'O texto aceito não corresponde ao texto vigente. Recarregue o documento antes de aceitar',
      },
      { status: 409, statusText: 'Conflict' },
    );
    await settle();

    const reload = http.expectOne('/api/v1/legal/documents/termos');
    reload.flush({ ...DOCUMENT, version: '2026-12-24', content_sha256: 'c'.repeat(64) });
    await settle();

    expect(el().textContent).toContain('O texto mudou enquanto você lia');
    expect(el().textContent).toContain('O texto aceito não corresponde ao texto vigente');
    expect(acceptButton().disabled).toBe(true);
    expect(legal.pendingAcceptances()).toHaveLength(1);

    await scrollTo(600);
    acceptButton().click();
    const retry = http.expectOne('/api/v1/legal/acceptances');
    expect(retry.request.body).toEqual({
      kind: 'terms_of_use',
      version: '2026-12-24',
      content_sha256: 'c'.repeat(64),
      context: 'first_access',
    });
    retry.flush({ id: 'y' }, { status: 201, statusText: 'Created' });
    await settle();
  });

  it('declara o vazio em vez de inventar documento quando nada está pendente', async () => {
    legal.setPending([]);
    await settle();

    expect(el().querySelector('hx-empty')).not.toBeNull();
    expect(el().textContent).toContain('Não há documento legal aguardando o seu aceite.');
  });
});
