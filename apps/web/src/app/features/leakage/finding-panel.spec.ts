import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, TestRequest, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { afterEach, describe, expect, it } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { LeakageFindingPanel } from './finding-panel';
import { FindingDetail, Transition } from './leakage.model';

const BASE = `${API_BASE_URL}/leakage/findings`;
const PROOF = '11111111-2222-3333-4444-555555555555';

// Dados de exemplo: existem só neste teste.
function detail(overrides: Partial<FindingDetail> = {}): FindingDetail {
  return {
    id: 'f1',
    client_id: 'c1',
    client_name: 'Cliente de Teste',
    company_id: 'e1',
    company_name: 'Empresa de Teste',
    detector_key: 'sale_without_receipt',
    detector_version: '1.0.0',
    transaction_ids: ['aaaaaaaa-0000-0000-0000-000000000001'],
    movement_ids: [],
    occurred_on: '2026-03-10',
    stage: 'identified',
    amount: '120.500000',
    currency: 'BRL',
    amount_is_estimate: false,
    estimation_method: null,
    confidence: '0.8',
    rationale: 'Venda de BRL 120.50 sem recebimento correspondente no extrato após 5 dias.',
    is_recurring: false,
    audit_finding_id: null,
    audit_id: null,
    condition_cleared: false,
    dismiss_kind: null,
    recovered_amount: null,
    recovery_transaction_id: null,
    recovery_movement_id: null,
    recovery_document_id: null,
    recovery_dispute_id: null,
    correlated_detectors: ['sale_without_receipt', 'withheld_amount'],
    stage_changed_at: '2026-03-11T12:00:00Z',
    stage_changed_by: null,
    detected_at: '2026-03-11T12:00:00Z',
    updated_at: '2026-03-11T12:00:00Z',
    signals: [
      { id: 's1', detector_key: 'sale_without_receipt', detector_version: '1.0.0', is_primary: true, amount: '120.500000', currency: 'BRL', rationale: 'Sinal principal do achado.', details: null, active: true, detected_at: '2026-03-11T12:00:00Z' },
      { id: 's2', detector_key: 'withheld_amount', detector_version: '1.0.0', is_primary: false, amount: null, currency: 'BRL', rationale: 'Sinal correlato sem valor.', details: null, active: true, detected_at: '2026-03-11T12:00:00Z' },
    ],
    events: [
      { id: 'ev1', event_type: 'detected', from_stage: null, to_stage: 'identified', justification: null, details: null, actor: null, actor_type: 'system', created_at: '2026-03-11T12:00:00Z' },
    ],
    transitions: [
      { target_stage: 'under_analysis', label: 'Em análise', requires: ['justification'] },
      { target_stage: 'validated', label: 'Validado', requires: ['justification'] },
      { target_stage: 'dismissed', label: 'Descartado', requires: ['justification', 'dismiss_kind'] },
    ],
    ...overrides,
  };
}

const TO_ESTIMATED: Transition = { target_stage: 'estimated', label: 'Estimado', requires: ['justification', 'amount', 'estimation_method'] };
const TO_RECOVERED: Transition = { target_stage: 'recovered', label: 'Recuperado', requires: ['justification', 'recovered_amount', 'proof'] };

type Internals = Record<'justification' | 'estimationMethod' | 'dismissKind' | 'proofKind' | 'proofId', { set(value: string): void }> &
  Record<'amount' | 'recoveredAmount', { set(value: string | null): void }>;

describe('LeakageFindingPanel · detalhe do achado', () => {
  let fixture: ComponentFixture<LeakageFindingPanel>;
  let http: HttpTestingController;
  let changed: FindingDetail[];

  function setup(permissions: string[] = ['leakage.read', 'audits.classify']): void {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([{ path: '**', children: [] }]),
        { provide: AuthService, useValue: { principal: signal({ permissions }), can: (p: string) => permissions.includes(p) } },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(LeakageFindingPanel);
    fixture.componentRef.setInput('id', 'f1');
    changed = [];
    fixture.componentInstance.changed.subscribe((value) => changed.push(value));
    fixture.detectChanges();
  }

  const el = (): HTMLElement => fixture.nativeElement as HTMLElement;
  const text = (): string => (el().textContent ?? '').replace(/\s+/g, ' ');
  const part = (name: string): string => (el().querySelector(`[data-test="${name}"]`)?.textContent ?? '').replace(/\s+/g, ' ').trim();
  const get = (): TestRequest => http.expectOne((r) => r.method === 'GET' && r.url === `${BASE}/f1`);
  const post = (): TestRequest => http.expectOne((r) => r.method === 'POST' && r.url === `${BASE}/f1/promote`);
  const internals = (): Internals => fixture.componentInstance as unknown as Internals;
  const targets = (): string[] => [...el().querySelectorAll('[data-target]')].map((b) => b.getAttribute('data-target') ?? '');

  async function settle(): Promise<void> {
    await fixture.whenStable();
    fixture.detectChanges();
  }

  async function load(value: FindingDetail, permissions?: string[]): Promise<void> {
    setup(permissions);
    get().flush(value);
    await settle();
  }

  function pick(target: string): void {
    (el().querySelector(`[data-target="${target}"]`) as HTMLButtonElement).click();
    fixture.detectChanges();
  }

  function submit(): void {
    (el().querySelector('[data-test="promote-form"]') as HTMLFormElement).dispatchEvent(new Event('submit', { cancelable: true }));
    fixture.detectChanges();
  }

  afterEach(() => {
    fixture.destroy();
    http.verify();
  });

  it('carregando: esqueleto; depois o detalhe', async () => {
    setup();
    expect(el().querySelector('hx-skeleton')).not.toBeNull();
    get().flush(detail());
    await settle();
    expect(el().querySelector('hx-skeleton')).toBeNull();
    expect(text()).toContain('Venda sem recebimento');
  });

  it('404 (inexistente ou fora do escopo) é tratado, sem ações', async () => {
    setup();
    get().flush({ status: 404, title: 'Não encontrado', detail: 'Achado de vazamento não encontrado' }, { status: 404, statusText: 'x' });
    await settle();
    expect(text()).toContain('Achado não encontrado');
    expect(text()).toContain('fora do seu escopo');
    expect(el().querySelector('[data-test="promote"]')).toBeNull();
  });

  it('erro: mostra o detalhe do backend e deixa tentar de novo', async () => {
    setup();
    get().flush({ status: 500, detail: 'Detalhe indisponível agora.' }, { status: 500, statusText: 'x' });
    await settle();
    expect(text()).toContain('Detalhe indisponível agora.');
    ([...el().querySelectorAll('button')].find((b) => b.textContent?.includes('Tentar de novo')) as HTMLButtonElement).click();
    fixture.detectChanges();
    get().flush(detail());
    await settle();
    expect(part('rationale')).toContain('sem recebimento correspondente');
  });

  it('mostra fundamentação, sinais correlatos, registros envolvidos e histórico', async () => {
    await load(detail());
    expect(part('rationale')).toBe('Venda de BRL 120.50 sem recebimento correspondente no extrato após 5 dias.');
    const signals = part('signals');
    expect(signals).toContain('Venda sem recebimento');
    expect(signals).toContain('Principal');
    expect(signals).toContain('Valor retido');
    expect(signals).toContain('Correlato');
    expect(signals).toContain('Sinal correlato sem valor.');
    // Sinal sem valor é "não quantificado", não zero.
    expect(signals).toContain('não quantificado');
    expect(signals).not.toContain('0,00');
    expect(el().querySelector('[data-test="records"] a')?.getAttribute('href')).toBe('/transacoes/aaaaaaaa-0000-0000-0000-000000000001');
    expect(part('history')).toContain('Achado detectado');
    expect(part('amount')).toContain('120,50');
    expect(part('amount')).toContain('Apurado');
    expect(el().querySelector('[data-test="condition-cleared"]')).toBeNull();
    expect(el().querySelector('[data-test="recovered"]')).toBeNull();
  });

  it('valor null é "não quantificado"; nunca 0', async () => {
    await load(detail({ amount: null, signals: [] }));
    expect(part('amount')).toBe('não quantificado');
    expect(part('amounts')).not.toContain('0,00');
  });

  it('valor estimado é rotulado e mostra o método; não aparece como recuperado', async () => {
    await load(detail({ stage: 'estimated', amount_is_estimate: true, estimation_method: 'Valor bruto da venda: o líquido esperado não é conhecido.' }));
    expect(part('amount')).toContain('Estimado');
    expect(part('amount')).not.toContain('Apurado');
    expect(part('estimation-method')).toBe('Método da estimativa: Valor bruto da venda: o líquido esperado não é conhecido.');
    expect(el().querySelector('[data-test="recovered"]')).toBeNull();
    expect(part('amounts')).not.toContain('recuperado');
  });

  it('estágio recuperado mostra o valor recuperado em bloco próprio, separado do valor do achado', async () => {
    await load(detail({ stage: 'recovered', amount: '500.000000', amount_is_estimate: true, estimation_method: 'Média', recovered_amount: '80.000000', recovery_document_id: PROOF, transitions: [] }));
    expect(part('recovered')).toContain('80,00');
    expect(part('recovered')).not.toContain('500,00');
    expect(part('amount')).toContain('500,00');
    expect(part('amount')).toContain('Estimado');
    // Nenhuma soma dos dois.
    expect(text()).not.toContain('580,00');
    expect(part('records')).toContain('Comprovação: documento');
  });

  it('condition_cleared aparece como alerta', async () => {
    await load(detail({ condition_cleared: true }));
    const alert = el().querySelector('[data-test="condition-cleared"]') as HTMLElement;
    expect(alert.getAttribute('role')).toBe('alert');
    expect(alert.textContent).toContain('deixou de existir nos dados');
  });

  it('oferece só os destinos de transitions', async () => {
    await load(detail());
    expect(targets()).toEqual(['under_analysis', 'validated', 'dismissed']);
    // Os demais estágios não viram botão, mesmo existindo na tabela geral.
    for (const absent of ['estimated', 'disputed', 'recovered', 'identified']) {
      expect(el().querySelector(`[data-target="${absent}"]`)).toBeNull();
    }
    expect(el().querySelector('[data-test="promote-form"]')).toBeNull();
  });

  it('achado de auditoria validado: o servidor omite "Em contestação" e a tela não o inventa', async () => {
    await load(
      detail({
        stage: 'validated',
        audit_finding_id: PROOF,
        transitions: [TO_RECOVERED, { target_stage: 'under_analysis', label: 'Em análise', requires: ['justification'] }, { target_stage: 'dismissed', label: 'Descartado', requires: ['justification', 'dismiss_kind'] }],
      }),
    );
    expect(targets()).toEqual(['recovered', 'under_analysis', 'dismissed']);
    expect(el().querySelector('[data-target="disputed"]')).toBeNull();
    expect(part('records')).toContain('Achado de auditoria de origem');
  });

  it('sem transitions (conduzido por contestação): explica e não oferece botão', async () => {
    await load(detail({ stage: 'disputed', transitions: [] }));
    expect(targets()).toEqual([]);
    expect(part('no-transitions')).toContain('conduzido pela contestação');
  });

  it('sem audits.classify a mudança de estágio não aparece', async () => {
    await load(detail(), ['leakage.read']);
    expect(el().querySelector('[data-test="promote"]')).toBeNull();
    expect(targets()).toEqual([]);
    expect(text()).not.toContain('Mudar estágio');
    // O restante do detalhe continua visível.
    expect(part('rationale')).toContain('sem recebimento');
  });

  it('justificativa obrigatória com ao menos 10 caracteres: não envia antes disso', async () => {
    await load(detail());
    pick('under_analysis');
    expect(el().querySelectorAll('[data-test="promote-form"] hx-field')).toHaveLength(1);
    expect(el().querySelector('[data-test="promote-form"] hx-money-input')).toBeNull();
    expect(el().querySelector('[data-test="promote-form"] hx-select')).toBeNull();
    submit();
    http.expectNone((r) => r.method === 'POST');
    expect(text()).toContain('Informe a justificativa.');
    internals().justification.set('curta');
    fixture.detectChanges();
    submit();
    http.expectNone((r) => r.method === 'POST');
    expect(text()).toContain('A justificativa precisa de ao menos 10 caracteres.');
    internals().justification.set('Vou conferir contra o extrato');
    fixture.detectChanges();
    submit();
    const request = post();
    expect(request.request.body).toEqual({ target_stage: 'under_analysis', justification: 'Vou conferir contra o extrato' });
    const fresh = detail({ stage: 'under_analysis', transitions: [TO_ESTIMATED] });
    request.flush(fresh);
    await settle();
    expect(changed).toEqual([fresh]);
    expect(targets()).toEqual(['estimated']);
    expect(el().querySelector('[data-test="promote-form"]')).toBeNull();
  });

  it('"estimado" exige valor e método', async () => {
    await load(detail({ stage: 'under_analysis', transitions: [TO_ESTIMATED] }));
    pick('estimated');
    expect(el().querySelector('[data-test="promote-form"] hx-money-input')).not.toBeNull();
    internals().justification.set('Estimativa pela média mensal');
    fixture.detectChanges();
    submit();
    http.expectNone((r) => r.method === 'POST');
    expect(text()).toContain('Informe o valor estimado.');
    expect(text()).toContain('Descreva o método da estimativa.');
    internals().amount.set('150.000000');
    internals().estimationMethod.set('Média dos três últimos meses');
    fixture.detectChanges();
    submit();
    const request = post();
    expect(request.request.body).toEqual({
      target_stage: 'estimated',
      justification: 'Estimativa pela média mensal',
      amount: '150.000000',
      estimation_method: 'Média dos três últimos meses',
    });
    request.flush(detail({ stage: 'estimated', amount: '150.000000', amount_is_estimate: true, estimation_method: 'Média dos três últimos meses', transitions: [] }));
    await settle();
    expect(part('amount')).toContain('Estimado');
  });

  it('descarte exige o tipo de descarte', async () => {
    await load(detail());
    pick('dismissed');
    internals().justification.set('Transferência entre contas próprias');
    fixture.detectChanges();
    submit();
    http.expectNone((r) => r.method === 'POST');
    expect(text()).toContain('Escolha o tipo de descarte.');
    internals().dismissKind.set('false_positive');
    fixture.detectChanges();
    submit();
    const request = post();
    expect(request.request.body).toEqual({ target_stage: 'dismissed', justification: 'Transferência entre contas próprias', dismiss_kind: 'false_positive' });
    request.flush(detail({ stage: 'dismissed', dismiss_kind: 'false_positive', transitions: [] }));
    await settle();
    expect(text()).toContain('Descarte: Falso positivo');
  });

  it('"recuperado" exige valor recuperado e comprovação', async () => {
    await load(detail({ stage: 'validated', transitions: [TO_RECOVERED] }));
    pick('recovered');
    internals().justification.set('Crédito recebido em conta');
    fixture.detectChanges();
    submit();
    http.expectNone((r) => r.method === 'POST');
    expect(text()).toContain('Informe o valor recuperado, maior que zero.');
    expect(text()).toContain('Informe a comprovação');
    internals().recoveredAmount.set('80.000000');
    internals().proofKind.set('document');
    internals().proofId.set(PROOF);
    fixture.detectChanges();
    submit();
    const request = post();
    expect(request.request.body).toEqual({
      target_stage: 'recovered',
      justification: 'Crédito recebido em conta',
      recovered_amount: '80.000000',
      proof_document_id: PROOF,
    });
    request.flush(detail({ stage: 'recovered', recovered_amount: '80.000000', recovery_document_id: PROOF, transitions: [] }));
    await settle();
    expect(part('recovered')).toContain('80,00');
  });

  it.each([
    ['managed_by_dispute', 'Este achado integra uma contestação: o estágio é conduzido pela contestação.'],
    ['use_dispute_flow', 'Este achado vem de uma auditoria: a contestação é aberta no módulo de contestações, a partir do achado aprovado.'],
    ['invalid_transition', 'Não é possível passar de "Identificado" para "Em análise".'],
  ])('409 %s: exibe a mensagem do servidor e oferece recarregar', async (code, message) => {
    await load(detail());
    pick('under_analysis');
    internals().justification.set('Vou conferir contra o extrato');
    fixture.detectChanges();
    submit();
    post().flush({ type: `https://hermes.local/problems/${code}`, title: 'Conflito de estado', status: 409, detail: message }, { status: 409, statusText: 'x' });
    fixture.detectChanges();
    const alert = el().querySelector('[data-test="promote-error"]') as HTMLElement;
    expect(alert.getAttribute('role')).toBe('alert');
    expect(alert.textContent).toBe(message);
    expect(changed).toEqual([]);
    ([...el().querySelectorAll('button')].find((b) => b.textContent?.includes('Recarregar achado')) as HTMLButtonElement).click();
    fixture.detectChanges();
    get().flush(detail({ stage: 'disputed', transitions: [] }));
    await settle();
    expect(targets()).toEqual([]);
  });

  it('422 do backend aparece no campo', async () => {
    await load(detail({ stage: 'validated', transitions: [TO_RECOVERED] }));
    pick('recovered');
    internals().justification.set('Crédito recebido em conta');
    internals().recoveredAmount.set('80.000000');
    internals().proofId.set(PROOF);
    fixture.detectChanges();
    submit();
    const request = post();
    expect(request.request.body.proof_transaction_id).toBe(PROOF);
    request.flush(
      { status: 422, detail: 'A requisição tem campos inválidos', errors: [{ field: 'proof_transaction_id', code: 'not_found' }] },
      { status: 422, statusText: 'x' },
    );
    fixture.detectChanges();
    expect(text()).toContain('Comprovação não encontrada');
    expect(el().querySelector('[data-test="promote-error"]')).toBeNull();
    expect(el().querySelector('[data-test="promote-form"]')).not.toBeNull();
  });
});
