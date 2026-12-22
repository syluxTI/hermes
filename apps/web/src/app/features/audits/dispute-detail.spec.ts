import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { afterEach, describe, expect, it } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { DisputeActions, DisputeDetailData, DisputeFinding, Lock, Recovery } from './audits.model';
import { DisputeDetail } from './dispute-detail';

const URL = `${API_BASE_URL}/disputes/d1`;
const ALL = ['disputes.read', 'disputes.prepare', 'disputes.authorize', 'audits.read'];
const PREPARER = ['disputes.read', 'disputes.prepare', 'audits.read'];
const UUID = '11111111-2222-3333-4444-555555555555';
const AUTOMATION = 'O Hermes não envia contestações. O envio é feito por uma pessoa, fora do sistema, e registrado aqui com canal, data e protocolo.';
const NO_AUTHORIZATION = 'Sem autorização registrada, o envio não pode ser registrado (BR-092).';

const free: Lock = { allowed: true, reasons: [] };
const locked = (...reasons: string[]): Lock => ({ allowed: false, reasons });

/** Travas de um rascunho, como `actionsOf` devolve. */
function draftActions(overrides: Partial<DisputeActions> = {}): DisputeActions {
  return {
    edit: free,
    send_to_review: free,
    request_authorization: free,
    authorize: locked('A contestação não está aguardando autorização.'),
    refuse_authorization: locked('A contestação não está aguardando autorização.'),
    submit: locked(NO_AUTHORIZATION),
    record_response: locked('Só há resposta a registrar depois do envio.'),
    record_recovery: locked('Só há recuperação a registrar depois do envio.'),
    close: free,
    ...overrides,
  };
}

const submittedActions = (): DisputeActions =>
  draftActions({
    edit: locked('Só uma contestação em rascunho ou em revisão interna pode ser alterada.'),
    send_to_review: locked('Só um rascunho pode ir para revisão interna.'),
    request_authorization: locked('A contestação já saiu da preparação.'),
    submit: locked('O envio já foi registrado.'),
    record_response: free,
    record_recovery: free,
  });

function finding(overrides: Partial<DisputeFinding> = {}): DisputeFinding {
  return {
    id: 'df1',
    audit_finding_id: 'f1',
    claimed_amount: '5.000000',
    recovered_amount: '0.000000',
    active: true,
    classification: 'above_contracted_rate',
    finding_status: 'approved',
    fee_type: 'mdr',
    occurred_on: '2026-03-10',
    charged_value: '30.000000',
    expected_value: '25.000000',
    currency: 'BRL',
    rationale: 'Cobrado acima da cláusula.',
    evidence_count: 2,
    added_at: '2026-04-10T12:00:00Z',
    ...overrides,
  };
}

function recovery(overrides: Partial<Recovery> = {}): Recovery {
  return {
    id: 'r1',
    amount: '5.000000',
    currency: 'BRL',
    received_on: '2026-05-02',
    credit_transaction_id: null,
    credit_movement_id: 'mov-1',
    evidence_document_id: null,
    allocations: [],
    note: 'Crédito no extrato de maio.',
    recorded_by: { id: 'u1', full_name: 'Pessoa Operadora' },
    recorded_at: '2026-05-03T12:00:00Z',
    reversed_at: null,
    reversed_by: null,
    reversal_reason: null,
    ...overrides,
  };
}

// Dados de exemplo: existem só neste teste.
function detail(overrides: Partial<DisputeDetailData> = {}): DisputeDetailData {
  return {
    id: 'd1',
    client_id: 'c1',
    client_name: 'Cliente de Teste',
    audit_id: 'a1',
    audit_code: 'AUD-0001',
    company_id: null,
    company_name: null,
    code: 'CONT-0001',
    counterparty: 'Adquirente de Teste',
    grounds: 'Taxa cobrada acima da cláusula 4.2 do contrato.',
    claimed_amount: '5.000000',
    currency: 'USD',
    status: 'draft',
    deadline: '2027-01-31',
    owner: null,
    created_by: { id: 'u1', full_name: 'Pessoa Operadora' },
    prepared_by: null,
    prepared_at: null,
    authorized_by: null,
    authorized_at: null,
    authorization_note: null,
    dossier_hash: null,
    submitted_at: null,
    submitted_by: null,
    sent_on: null,
    channel: null,
    channel_detail: null,
    protocol: null,
    recovered_amount: '0.000000',
    recovered_at: null,
    closed_at: null,
    closed_by: null,
    close_outcome: null,
    close_reason: null,
    finding_count: 1,
    created_at: '2026-04-10T12:00:00Z',
    updated_at: '2026-04-10T12:00:00Z',
    findings: [finding({ currency: 'USD' })],
    events: [],
    recoveries: [],
    dossier: null,
    dossier_intact: null,
    actions: draftActions(),
    automation: AUTOMATION,
    ...overrides,
  };
}

const submitted = (overrides: Partial<DisputeDetailData> = {}): DisputeDetailData =>
  detail({
    status: 'submitted',
    authorized_by: { id: 'u2', full_name: 'Pessoa Autorizadora' },
    authorized_at: '2026-04-12T12:00:00Z',
    dossier_hash: 'a'.repeat(64),
    dossier: { findings: [{ id: 'f1' }] },
    dossier_intact: true,
    submitted_at: '2026-04-13T12:00:00Z',
    submitted_by: { id: 'u1', full_name: 'Pessoa Operadora' },
    sent_on: '2026-04-13',
    channel: 'manual',
    channel_detail: 'Portal da adquirente',
    protocol: 'P-123',
    actions: submittedActions(),
    ...overrides,
  });

describe('DisputeDetail · contestação', () => {
  let fixture: ComponentFixture<DisputeDetail>;
  let http: HttpTestingController;

  function setup(permissions: string[] = ALL): void {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: AuthService, useValue: { principal: signal({ permissions }), can: (p: string) => permissions.includes(p) } },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(DisputeDetail);
    fixture.componentRef.setInput('id', 'd1');
    fixture.detectChanges();
  }

  const el = (): HTMLElement => fixture.nativeElement as HTMLElement;
  const text = (): string => el().textContent ?? '';
  const button = (action: string): HTMLButtonElement | null => el().querySelector(`[data-action="${action}"]`);
  const actions = (): string[] => [...el().querySelectorAll('[data-action]')].map((node) => node.getAttribute('data-action') ?? '');
  const blocked = (action: string): string => el().querySelector(`[data-blocked="${action}"]`)?.textContent ?? '';
  const instance = <K extends string>(): Record<K, { set(value: unknown): void }> =>
    fixture.componentInstance as unknown as Record<K, { set(value: unknown): void }>;

  async function settle(): Promise<void> {
    await fixture.whenStable();
    fixture.detectChanges();
  }

  async function load(data: DisputeDetailData): Promise<void> {
    http.expectOne(URL).flush(data);
    await settle();
  }

  function click(action: string): void {
    (button(action) as HTMLButtonElement).click();
    fixture.detectChanges();
  }

  function write(value: string): void {
    const areas = el().querySelectorAll('hx-modal textarea');
    const area = areas[areas.length - 1] as HTMLTextAreaElement;
    area.value = value;
    area.dispatchEvent(new Event('input'));
    fixture.detectChanges();
  }

  function submit(): void {
    (el().querySelector('hx-modal form') as HTMLFormElement).dispatchEvent(new Event('submit', { cancelable: true }));
    fixture.detectChanges();
  }

  afterEach(() => {
    fixture.destroy();
    http.verify();
  });

  describe('estados da tela', () => {
    it('sem disputes.read: avisa e não chama a API', () => {
      setup(['audits.read']);
      expect(text()).toContain('Sem permissão');
      http.expectNone(() => true);
    });

    it('carregando: esqueleto antes da resposta', async () => {
      setup();
      expect(el().querySelector('hx-skeleton')).not.toBeNull();
      await load(detail());
    });

    it('404: contestação não encontrada, sem "tentar de novo" e sem dado algum', async () => {
      setup();
      http.expectOne(URL).flush({ status: 404, detail: 'Contestação não encontrada' }, { status: 404, statusText: 'x' });
      await settle();
      expect(text()).toContain('Contestação não encontrada');
      expect(text()).toContain('fora do seu escopo');
      expect(text()).not.toContain('Tentar de novo');
      expect(el().querySelector('[data-action]')).toBeNull();
    });

    it('erro do servidor: detalhe do backend e "tentar de novo"', async () => {
      setup();
      http.expectOne(URL).flush({ status: 500, title: 'Falha no servidor', detail: 'Banco indisponível.' }, { status: 500, statusText: 'x' });
      await settle();
      expect(text()).toContain('Banco indisponível.');
      expect(text()).toContain('Tentar de novo');
    });

    it('vazio: sem achados, recuperações, dossiê nem eventos, cada bloco explica a ausência', async () => {
      setup();
      await load(detail({ findings: [], finding_count: 0 }));
      expect(text()).toContain('Nenhum achado');
      expect(text()).toContain('Nenhuma recuperação');
      expect(text()).toContain('Dossiê ainda não congelado');
      expect(text()).toContain('Sem eventos');
    });
  });

  describe('cabeçalho e aviso de automação', () => {
    it('mostra código, contraparte, estado, valores na moeda da contestação e prazo', async () => {
      setup();
      await load(detail());
      expect(el().querySelector('hx-page-header')?.textContent).toContain('CONT-0001');
      expect(text()).toContain('Adquirente de Teste');
      expect(el().querySelector('[data-test="status"]')?.textContent).toContain('Rascunho');
      const claimed = el().querySelector('[data-test="claimed"]')?.textContent ?? '';
      expect(claimed).toContain('USD');
      expect(claimed).toContain('5,00');
      expect(el().querySelector('[data-test="recovered"]')?.textContent).toContain('USD');
      expect(text()).toContain('31/01/2027');
      expect(el().querySelector('[data-test="grounds"]')?.textContent).toContain('cláusula 4.2');
    });

    it('prazo ausente é travessão com explicação, nunca uma data inventada', async () => {
      setup();
      await load(detail({ deadline: null }));
      expect(text()).toContain('Sem prazo definido');
    });

    it('o aviso de automação do servidor está SEMPRE visível, em qualquer estado', async () => {
      setup();
      await load(detail());
      expect(el().querySelector('[data-test="automation"]')?.textContent).toBe(AUTOMATION);
      fixture.destroy();
      TestBed.resetTestingModule();
      setup(['disputes.read']);
      await load(submitted({ status: 'closed', automation: 'Nada é enviado pelo sistema.' }));
      expect(el().querySelector('[data-test="automation"]')?.textContent).toBe('Nada é enviado pelo sistema.');
    });

    it('se o servidor não mandar o aviso, a tela ainda o exibe', async () => {
      setup();
      await load(detail({ automation: '' }));
      expect(el().querySelector('[data-test="automation"]')?.textContent).toContain('O Hermes não envia contestações');
    });

    it('nenhum botão da tela se chama "Enviar": o rótulo é "Registrar envio"', async () => {
      setup();
      await load(detail({ status: 'authorized', authorized_by: { id: 'u2', full_name: 'Pessoa Autorizadora' }, actions: draftActions({ submit: free }) }));
      const labels = [...el().querySelectorAll('button')].map((b) => b.textContent?.trim() ?? '');
      expect(labels).toContain('Registrar envio');
      expect(labels.some((label) => /^enviar\b/i.test(label))).toBe(false);
      expect(text()).not.toMatch(/envio automático|enviar agora|enviado pelo hermes/i);
    });
  });

  describe('achados, recuperações, dossiê e linha do tempo', () => {
    it('achados do dossiê com rótulo fiel, valores e link para o achado', async () => {
      setup();
      await load(detail({ findings: [finding({ currency: 'USD' }), finding({ id: 'df2', audit_finding_id: 'f2', active: false, currency: 'USD', expected_value: null })] }));
      const first = el().querySelector('tr[data-finding="f1"]') as Element;
      expect(first.textContent).toContain('Acima da taxa contratada');
      expect(first.textContent).toContain('30,00');
      expect(first.querySelector('a')?.getAttribute('href')).toBe('/auditorias/achados/f1');
      const second = el().querySelector('tr[data-finding="f2"]') as Element;
      expect(second.textContent).toContain('retirado');
      // Valor esperado desconhecido: travessão.
      expect([...second.querySelectorAll('td')].map((td) => td.textContent?.trim())).toContain('—');
    });

    it('recuperação mostra a comprovação; a estornada fica riscada com o motivo e sem botão de estorno', async () => {
      setup();
      await load(
        submitted({
          recoveries: [
            recovery(),
            recovery({ id: 'r2', credit_movement_id: null, evidence_document_id: 'doc-9', reversed_at: '2026-05-10T12:00:00Z', reversed_by: { id: 'u2', full_name: 'Pessoa Autorizadora' }, reversal_reason: 'Crédito era de outra contestação.' }),
          ],
        }),
      );
      const first = el().querySelector('[data-recovery="r1"]') as Element;
      expect(first.querySelector('[data-test="proof"]')?.textContent).toContain('movimentação');
      expect(first.querySelector('[data-test="proof"]')?.textContent).toContain('mov-1');
      expect(first.querySelector('[data-action="reverse"]')).not.toBeNull();
      const second = el().querySelector('[data-recovery="r2"]') as Element;
      expect(second.classList.contains('revoked')).toBe(true);
      expect(second.querySelector('a[href="/documentos/doc-9"]')).not.toBeNull();
      expect(second.querySelector('[data-test="reversed"]')?.textContent).toContain('Motivo: Crédito era de outra contestação.');
      expect(second.querySelector('[data-action="reverse"]')).toBeNull();
    });

    it('dossiê congelado: hash e integridade depois da autorização', async () => {
      setup();
      await load(submitted());
      const dossier = el().querySelector('[data-test="dossier"]')?.textContent ?? '';
      expect(dossier).toContain('Hash do dossiê');
      expect(dossier).toContain('Dossiê íntegro: o hash confere');
      expect(dossier).toContain('Pessoa Autorizadora');
      expect(el().querySelector('[data-test="dossier"] hx-json-view')).not.toBeNull();
    });

    it('dossiê adulterado: o hash não confere e isso é dito', async () => {
      setup();
      await load(submitted({ dossier_intact: false }));
      expect(el().querySelector('[data-test="dossier"]')?.textContent).toContain('Hash NÃO confere');
    });

    it('envio registrado e linha do tempo falam em registro feito por uma pessoa', async () => {
      setup();
      await load(
        submitted({
          events: [
            { id: 'e1', event_type: 'authorized', payload: {}, actor: { id: 'u2', full_name: 'Pessoa Autorizadora' }, occurred_at: '2026-04-12T12:00:00Z' },
            { id: 'e2', event_type: 'submitted', payload: { channel: 'manual' }, actor: { id: 'u1', full_name: 'Pessoa Operadora' }, occurred_at: '2026-04-13T12:00:00Z' },
          ],
        }),
      );
      const submission = el().querySelector('[data-test="submission"]')?.textContent ?? '';
      expect(submission).toContain('Enviada por uma pessoa em 13/04/2026');
      expect(submission).toContain('Portal da adquirente');
      expect(submission).toContain('protocolo P-123');
      expect(text()).toContain('Envio registrado (feito por uma pessoa, fora do sistema)');
      expect(text()).toContain('Autorizada (dossiê congelado)');
    });
  });

  describe('permissões e actions.* decidem as ações', () => {
    it('só leitura: nenhuma ação', async () => {
      setup(['disputes.read']);
      await load(submitted({ recoveries: [recovery()] }));
      expect(actions()).toEqual([]);
      expect(el().querySelector('[data-test="blocked"]')).toBeNull();
    });

    it('sem disputes.authorize: autorizar, recusar e estornar não existem', async () => {
      setup(PREPARER);
      await load(submitted({ status: 'awaiting_authorization', recoveries: [recovery()], actions: draftActions({ authorize: free, refuse_authorization: free }) }));
      expect(button('authorize')).toBeNull();
      expect(button('refuse_authorization')).toBeNull();
      expect(button('reverse')).toBeNull();
      expect(actions()).toEqual(['edit', 'send_to_review', 'request_authorization', 'submit', 'response', 'note', 'recovery', 'close']);
    });

    it('só disputes.authorize: autoriza e recusa, mas não prepara nem registra envio', async () => {
      setup(['disputes.read', 'disputes.authorize']);
      await load(detail({ status: 'awaiting_authorization', actions: draftActions({ authorize: free, refuse_authorization: free }) }));
      expect(actions()).toEqual(['authorize', 'refuse_authorization']);
    });

    it('"Registrar envio" fica bloqueado sem autorização, com o motivo do servidor', async () => {
      setup();
      await load(detail());
      expect(button('submit')?.textContent?.trim()).toBe('Registrar envio');
      expect(button('submit')?.disabled).toBe(true);
      expect(blocked('submit')).toContain(NO_AUTHORIZATION);
      expect(button('authorize')?.disabled).toBe(true);
      expect(blocked('authorize')).toContain('A contestação não está aguardando autorização.');
      expect(blocked('recovery')).toContain('Só há recuperação a registrar depois do envio.');
      expect(button('edit')?.disabled).toBe(false);
      expect(blocked('edit')).toBe('');
    });

    it('pedir autorização bloqueado mostra todos os motivos (fundamentação e evidência)', async () => {
      setup();
      await load(detail({ actions: draftActions({ request_authorization: locked('Falta a fundamentação da contestação.', '1 achado(s) sem evidência documental anexada: o dossiê é congelado com as evidências (BR-094).') }) }));
      expect(button('request_authorization')?.disabled).toBe(true);
      expect(blocked('request_authorization')).toContain('Falta a fundamentação da contestação.');
      expect(blocked('request_authorization')).toContain('BR-094');
    });
  });

  describe('preparação', () => {
    it('editar envia contraparte, fundamentação e prazo; esvaziar o prazo manda clear_deadline', async () => {
      setup();
      await load(detail());
      click('edit');
      const form = instance<'counterparty' | 'deadline'>();
      form.counterparty.set('');
      fixture.detectChanges();
      submit();
      http.expectNone((r) => r.method === 'PATCH');
      expect(text()).toContain('Informe a contraparte.');
      form.counterparty.set('Adquirente Nova');
      form.deadline.set('');
      submit();
      const patch = http.expectOne(URL);
      expect(patch.request.method).toBe('PATCH');
      expect(patch.request.body).toEqual({ counterparty: 'Adquirente Nova', grounds: 'Taxa cobrada acima da cláusula 4.2 do contrato.', clear_deadline: true });
      patch.flush(detail({ counterparty: 'Adquirente Nova', deadline: null }));
      await settle();
      expect(el().querySelector('hx-modal')).toBeNull();
      expect(text()).toContain('Adquirente Nova');
    });

    it('encaminhar à revisão e pedir autorização chamam as rotas certas', async () => {
      setup();
      await load(detail());
      click('send_to_review');
      submit();
      const review = http.expectOne(`${URL}/review`);
      expect(review.request.body).toEqual({});
      review.flush(detail({ status: 'internal_review' }));
      await settle();
      click('request_authorization');
      write('Dossiê conferido.');
      submit();
      const ask = http.expectOne(`${URL}/request-authorization`);
      expect(ask.request.body).toEqual({ note: 'Dossiê conferido.' });
      ask.flush(detail({ status: 'awaiting_authorization' }));
      await settle();
      expect(el().querySelector('[data-test="status"]')?.textContent).toContain('Aguardando autorização');
    });
  });

  describe('autorização', () => {
    const awaiting = (): DisputeDetailData => detail({ status: 'awaiting_authorization', actions: draftActions({ authorize: free, refuse_authorization: free }) });

    it('autorizar com sucesso congela o dossiê e libera o registro do envio', async () => {
      setup();
      await load(awaiting());
      click('authorize');
      expect(el().querySelector('hx-modal')?.textContent).toContain('Autorizar não envia nada');
      submit();
      const post = http.expectOne(`${URL}/authorize`);
      expect(post.request.method).toBe('POST');
      post.flush(detail({ status: 'authorized', authorized_by: { id: 'u2', full_name: 'Pessoa Autorizadora' }, authorized_at: '2026-04-12T12:00:00Z', dossier_hash: 'b'.repeat(64), dossier: {}, dossier_intact: true, actions: draftActions({ submit: free }) }));
      await settle();
      expect(el().querySelector('[data-test="status"]')?.textContent).toContain('Autorizada');
      expect(button('submit')?.disabled).toBe(false);
      expect(text()).toContain('Dossiê íntegro');
    });

    it('403 mfa_required: a mensagem do servidor aparece no formulário', async () => {
      setup();
      await load(awaiting());
      click('authorize');
      submit();
      http.expectOne(`${URL}/authorize`).flush(
        { type: 'https://hermes.sylux.com/errors/mfa_required', title: 'Sem permissão', status: 403, detail: 'Autorizar uma contestação exige MFA ativo na sua conta.' },
        { status: 403, statusText: 'Forbidden' },
      );
      fixture.detectChanges();
      expect(el().querySelector('hx-modal [role="alert"]')?.textContent).toContain('Autorizar uma contestação exige MFA ativo na sua conta.');
      expect(el().querySelector('hx-modal')).not.toBeNull();
    });

    it('422 segregation_of_duties: a mensagem do servidor aparece no formulário', async () => {
      setup();
      await load(awaiting());
      click('authorize');
      submit();
      http.expectOne(`${URL}/authorize`).flush(
        { type: 'https://hermes.sylux.com/errors/segregation_of_duties', status: 422, detail: 'Quem participou da preparação não pode autorizar a contestação.' },
        { status: 422, statusText: 'x' },
      );
      fixture.detectChanges();
      expect(el().querySelector('hx-modal [role="alert"]')?.textContent).toContain('Quem participou da preparação não pode autorizar a contestação.');
    });

    it('recusar a autorização exige motivo', async () => {
      setup();
      await load(awaiting());
      click('refuse_authorization');
      submit();
      http.expectNone((r) => r.method === 'POST');
      expect(text()).toContain('Informe o motivo.');
      write('Falta a fatura do período no dossiê.');
      submit();
      const post = http.expectOne(`${URL}/refuse-authorization`);
      expect(post.request.body).toEqual({ reason: 'Falta a fatura do período no dossiê.' });
      post.flush(detail({ status: 'internal_review' }));
      await settle();
    });
  });

  describe('registrar envio', () => {
    const authorized = (): DisputeDetailData =>
      detail({ status: 'authorized', authorized_by: { id: 'u2', full_name: 'Pessoa Autorizadora' }, authorized_at: '2026-04-12T12:00:00Z', dossier_hash: 'c'.repeat(64), dossier: {}, dossier_intact: true, actions: draftActions({ submit: free }) });

    it('o formulário deixa explícito que o Hermes não envia nada', async () => {
      setup();
      await load(authorized());
      click('submit');
      const modal = el().querySelector('hx-modal') as Element;
      expect(modal.textContent).toContain('Registrar envio');
      expect(modal.querySelector('[data-test="explain"]')?.textContent).toContain('O Hermes NÃO envia nada à contraparte');
      expect(modal.textContent).toContain('Canal por onde você enviou');
      expect(modal.textContent).toContain('Data em que você enviou');
      const submitButton = modal.querySelector('button[type="submit"]') as HTMLButtonElement;
      expect(submitButton.textContent?.trim()).toBe('Registrar envio');
    });

    it('exige canal e data; envia canal informado, data e protocolo, sem o campo "channel"', async () => {
      setup();
      await load(authorized());
      click('submit');
      submit();
      http.expectNone((r) => r.method === 'POST');
      expect(text()).toContain('Informe por qual canal você enviou.');
      expect(text()).toContain('Informe a data em que o envio foi feito.');
      const form = instance<'channelDetail' | 'sentOn' | 'protocol'>();
      form.channelDetail.set('Portal da adquirente');
      form.sentOn.set('2026-04-13');
      form.protocol.set('P-123');
      submit();
      const post = http.expectOne(`${URL}/submit`);
      expect(post.request.body).toEqual({ channel_detail: 'Portal da adquirente', sent_on: '2026-04-13', protocol: 'P-123' });
      post.flush(submitted());
      await settle();
      expect(el().querySelector('[data-test="status"]')?.textContent).toContain('Envio registrado');
    });

    it('409 authorization_required do servidor aparece com o detail', async () => {
      setup();
      await load(authorized());
      click('submit');
      const form = instance<'channelDetail' | 'sentOn'>();
      form.channelDetail.set('E-mail ao gerente');
      form.sentOn.set('2026-04-13');
      submit();
      http.expectOne(`${URL}/submit`).flush(
        { type: 'https://hermes.sylux.com/errors/authorization_required', status: 409, detail: 'Sem autorização registrada, o envio não pode ser registrado (BR-092).' },
        { status: 409, statusText: 'Conflict' },
      );
      fixture.detectChanges();
      expect(el().querySelector('hx-modal [role="alert"]')?.textContent).toContain('BR-092');
      expect(text()).toContain('Recarregar a contestação');
    });
  });

  describe('resposta, recuperação, estorno e encerramento', () => {
    it('registrar resposta envia response_recorded com descrição e resultado', async () => {
      setup();
      await load(submitted());
      click('response');
      submit();
      http.expectNone((r) => r.method === 'POST');
      instance<'outcome'>().outcome.set('partially_accepted');
      write('A adquirente reconheceu parte do valor.');
      submit();
      const post = http.expectOne(`${URL}/events`);
      expect(post.request.body).toEqual({ event_type: 'response_recorded', description: 'A adquirente reconheceu parte do valor.', outcome: 'partially_accepted' });
      post.flush(submitted({ status: 'in_progress' }), { status: 201, statusText: 'Created' });
      await settle();
    });

    it('recuperação exige comprovação: sem ela nada é enviado', async () => {
      setup();
      await load(submitted());
      click('recovery');
      const form = instance<'amount' | 'receivedOn'>();
      form.amount.set('5.000000');
      form.receivedOn.set('2026-05-02');
      submit();
      http.expectNone((r) => r.method === 'POST');
      expect(text()).toContain('sem comprovação não há valor recuperado');
      expect(el().querySelector('hx-modal')).not.toBeNull();
    });

    it('recuperação envia Idempotency-Key, reaproveitada no retry do mesmo formulário e trocada no seguinte', async () => {
      setup();
      await load(submitted());
      click('recovery');
      const form = instance<'amount' | 'receivedOn' | 'proofKind' | 'proofId'>();
      form.amount.set('5.000000');
      form.receivedOn.set('2026-05-02');
      form.proofKind.set('credit_movement_id');
      form.proofId.set(UUID);
      submit();
      const first = http.expectOne(`${URL}/recovery`);
      const key = first.request.headers.get('Idempotency-Key');
      expect(key).toMatch(/^[0-9a-f-]{36}$/);
      expect(first.request.body).toEqual({ amount: '5.000000', received_on: '2026-05-02', credit_movement_id: UUID });
      expect(typeof (first.request.body as { amount: unknown }).amount).toBe('string');
      // Falha de rede: a pessoa tenta de novo no mesmo formulário.
      first.error(new ProgressEvent('error'));
      fixture.detectChanges();
      expect(el().querySelector('hx-modal [role="alert"]')).not.toBeNull();
      submit();
      const retry = http.expectOne(`${URL}/recovery`);
      expect(retry.request.headers.get('Idempotency-Key')).toBe(key);
      retry.flush(submitted({ status: 'recovered', recovered_amount: '5.000000', recoveries: [recovery()] }), { status: 201, statusText: 'Created' });
      await settle();
      expect(el().querySelector('hx-modal')).toBeNull();
      expect(el().querySelector('[data-recovery="r1"]')).not.toBeNull();

      // Outro formulário, outra operação: chave nova.
      click('recovery');
      form.amount.set('1.000000');
      form.receivedOn.set('2026-05-03');
      form.proofKind.set('evidence_document_id');
      form.proofId.set(UUID);
      submit();
      const second = http.expectOne(`${URL}/recovery`);
      expect(second.request.headers.get('Idempotency-Key')).not.toBe(key);
      expect(second.request.body).toEqual({ amount: '1.000000', received_on: '2026-05-03', evidence_document_id: UUID });
      second.flush(submitted(), { status: 201, statusText: 'Created' });
      await settle();
    });

    it('com mais de um achado, pede e envia as parcelas por achado', async () => {
      setup();
      await load(submitted({ findings: [finding({ currency: 'USD' }), finding({ id: 'df2', audit_finding_id: 'f2', currency: 'USD' })], finding_count: 2 }));
      click('recovery');
      expect(el().querySelectorAll('hx-modal hx-money-input')).toHaveLength(3);
      const form = instance<'amount' | 'receivedOn' | 'proofKind' | 'proofId' | 'allocations'>();
      form.amount.set('5.000000');
      form.receivedOn.set('2026-05-02');
      form.proofKind.set('credit_transaction_id');
      form.proofId.set(UUID);
      submit();
      http.expectNone((r) => r.method === 'POST');
      expect(text()).toContain('informe a parcela recuperada de cada achado');
      form.allocations.set({ f1: '3.000000', f2: '2.000000' });
      submit();
      const post = http.expectOne(`${URL}/recovery`);
      expect(post.request.body).toEqual({
        amount: '5.000000',
        received_on: '2026-05-02',
        credit_transaction_id: UUID,
        allocations: [
          { audit_finding_id: 'f1', amount: '3.000000' },
          { audit_finding_id: 'f2', amount: '2.000000' },
        ],
      });
      post.flush(submitted(), { status: 201, statusText: 'Created' });
      await settle();
    });

    it('422 de validação do servidor (comprovação não encontrada) é traduzido no formulário', async () => {
      setup();
      await load(submitted());
      click('recovery');
      const form = instance<'amount' | 'receivedOn' | 'proofKind' | 'proofId'>();
      form.amount.set('5.000000');
      form.receivedOn.set('2026-05-02');
      form.proofKind.set('evidence_document_id');
      form.proofId.set(UUID);
      submit();
      http.expectOne(`${URL}/recovery`).flush(
        { type: 'https://hermes.sylux.com/errors/validation_failed', status: 422, detail: 'A requisição tem campos inválidos', errors: [{ field: 'evidence_document_id', code: 'not_found' }] },
        { status: 422, statusText: 'x' },
      );
      fixture.detectChanges();
      expect(el().querySelector('hx-modal [role="alert"]')?.textContent).toContain('Documento comprobatório: Registro não encontrado ou fora do seu escopo.');
    });

    it('estornar recuperação exige motivo e chama a rota de estorno', async () => {
      setup();
      await load(submitted({ recoveries: [recovery()], recovered_amount: '5.000000' }));
      click('reverse');
      submit();
      http.expectNone((r) => r.method === 'POST');
      write('Crédito era de outra contestação.');
      submit();
      const post = http.expectOne(`${URL}/recoveries/r1/reverse`);
      expect(post.request.body).toEqual({ reason: 'Crédito era de outra contestação.' });
      post.flush(submitted({ recoveries: [recovery({ reversed_at: '2026-05-10T12:00:00Z', reversal_reason: 'Crédito era de outra contestação.' })] }));
      await settle();
      expect(el().querySelector('[data-recovery="r1"]')?.classList.contains('revoked')).toBe(true);
    });

    it('encerrar sem valor recuperado exige desfecho e motivo', async () => {
      setup();
      await load(submitted());
      click('close');
      submit();
      http.expectNone((r) => r.method === 'POST');
      expect(text()).toContain('Sem valor recuperado, informe o desfecho');
      expect(text()).toContain('Informe o motivo.');
      instance<'outcome'>().outcome.set('not_recovered');
      write('A adquirente recusou em definitivo.');
      submit();
      const post = http.expectOne(`${URL}/close`);
      expect(post.request.body).toEqual({ reason: 'A adquirente recusou em definitivo.', outcome: 'not_recovered' });
      post.flush(submitted({ status: 'closed', close_outcome: 'not_recovered', close_reason: 'A adquirente recusou em definitivo.', closed_at: '2026-06-01T12:00:00Z', actions: draftActions({ close: locked('A contestação já está encerrada.') }) }));
      await settle();
      expect(text()).toContain('Não recuperada');
      expect(button('close')?.disabled).toBe(true);
    });

    it('encerrar com valor recuperado não pede desfecho: ele decorre dos valores', async () => {
      setup();
      await load(submitted({ status: 'partially_recovered', recovered_amount: '2.000000' }));
      click('close');
      expect(el().querySelector('hx-modal hx-select')).toBeNull();
      expect(el().querySelector('hx-modal')?.textContent).toContain('o desfecho é o que os valores dizem');
      write('Valor residual abandonado pelo cliente.');
      submit();
      const post = http.expectOne(`${URL}/close`);
      expect(post.request.body).toEqual({ reason: 'Valor residual abandonado pelo cliente.' });
      post.flush(submitted({ status: 'closed', close_outcome: 'partially_recovered' }));
      await settle();
    });
  });
});
