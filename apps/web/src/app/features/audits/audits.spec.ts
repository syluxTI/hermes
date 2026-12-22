import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, TestRequest, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { API_BASE_URL } from '../../core/api';
import { AuthService } from '../../core/auth/auth.service';
import { Audits } from './audits';
import { Audit, Dispute, Finding } from './audits.model';

const ALL = ['audits.read', 'audits.run', 'audits.classify', 'audits.approve', 'disputes.read', 'disputes.prepare', 'disputes.authorize'];

// Dados de exemplo: existem só neste teste.
function audit(overrides: Partial<Audit> = {}): Audit {
  return {
    id: 'a1',
    client_id: 'c1',
    client_name: 'Cliente de Teste',
    company_id: null,
    company_name: null,
    code: 'AUD-0001',
    title: 'Taxas de março',
    category: 'acquiring_fees',
    period_start: '2026-03-01',
    period_end: '2026-03-31',
    status: 'in_review',
    priority: 'normal',
    owner: null,
    due_date: null,
    engine_version: '1.2.0',
    ruleset_version: '2026.03',
    ruleset: null,
    input_hash: null,
    result_hash: null,
    run_count: 1,
    last_run: null,
    failure_reason: null,
    queued_at: null,
    started_at: null,
    finished_at: '2026-04-01T12:00:00Z',
    approved_by: null,
    approved_at: null,
    approval_note: null,
    rejected_by: null,
    rejected_at: null,
    rejection_reason: null,
    closed_at: null,
    created_by: { id: 'u1', full_name: 'Pessoa Operadora' },
    created_at: '2026-04-01T11:00:00Z',
    updated_at: '2026-04-01T12:00:00Z',
    totals: [],
    by_classification: [],
    by_status: [],
    pending_review_count: 0,
    ...overrides,
  };
}

function finding(overrides: Partial<Finding> = {}): Finding {
  return {
    id: 'f1',
    client_id: 'c1',
    client_name: 'Cliente de Teste',
    audit_id: 'a1',
    audit_code: 'AUD-0001',
    audit_status: 'in_review',
    company_id: 'e1',
    company_name: 'Empresa de Teste Ltda',
    fact_kind: 'payment_fee',
    transaction_id: 't1',
    payment_fee_id: null,
    raw_record_id: 'raw-1',
    financial_account_id: null,
    financial_account_name: null,
    fee_type: 'mdr',
    provider_key: null,
    occurred_on: '2026-03-10',
    base_amount: '1000.000000',
    charged_rate: '3.000000',
    expected_rate: '2.500000',
    expected_value: '25.000000',
    charged_value: '30.000000',
    difference_value: '5.000000',
    currency: 'BRL',
    origin: 'engine',
    rule_key: 'fee.mdr',
    rule_version: '2026.03',
    reference_document: null,
    data_source: 'Extrato da adquirente',
    confidence: '0.9000',
    financial_impact: '5.000000',
    rationale: 'Cobrado acima do esperado.',
    limitations: '',
    requires_validation: true,
    expected_source: 'contract_clause',
    expected_source_validated: true,
    source_conflict: false,
    contract_id: null,
    contract_clause_id: null,
    charged_after_contract_end: false,
    engine_classification: 'divergence_identified',
    classification: 'divergence_identified',
    classification_origin: 'engine',
    status: 'pending_review',
    reviewed_by: null,
    reviewed_at: null,
    review_rationale: null,
    approved_by: null,
    approved_at: null,
    approval_note: null,
    recovered_amount: '0.000000',
    needs_reevaluation: false,
    reevaluation_reason: null,
    active: true,
    ended_at: null,
    end_kind: null,
    end_reason: null,
    evidence_count: 0,
    documentary_evidence_count: 0,
    dispute_id: null,
    dispute_code: null,
    created_at: '2026-04-01T12:00:00Z',
    updated_at: '2026-04-01T12:00:00Z',
    ...overrides,
  };
}

const dispute = {
  id: 'd1',
  client_id: 'c1',
  client_name: 'Cliente de Teste',
  audit_id: 'a1',
  audit_code: 'AUD-0001',
  code: 'CONT-0001',
  counterparty: 'Adquirente de Teste',
  grounds: '',
  claimed_amount: '5.000000',
  currency: 'BRL',
  status: 'draft',
  deadline: null,
  recovered_amount: '0.000000',
  finding_count: 1,
} as unknown as Dispute;

describe('Audits · auditorias', () => {
  let fixture: ComponentFixture<Audits>;
  let http: HttpTestingController;
  let router: Router;

  async function setup(permissions: string[] = ALL, url = '/'): Promise<void> {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([{ path: '**', children: [] }]),
        { provide: AuthService, useValue: { principal: signal({ permissions }), can: (p: string) => permissions.includes(p) } },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    router = TestBed.inject(Router);
    await router.navigateByUrl(url);
    fixture = TestBed.createComponent(Audits);
    fixture.detectChanges();
  }

  const el = (): HTMLElement => fixture.nativeElement as HTMLElement;
  const text = (): string => el().textContent ?? '';
  const button = (action: string): HTMLButtonElement | null => el().querySelector(`[data-action="${action}"]`);

  /** Requisição que nasce de um recurso reativo: espera os efeitos pendentes até ela ser emitida. */
  async function request(path: string, method = 'GET'): Promise<TestRequest> {
    for (let attempt = 0; attempt < 20; attempt++) {
      fixture.detectChanges();
      const found = http.match((r) => r.url === `${API_BASE_URL}${path}` && r.method === method);
      if (found.length > 0) {
        expect(found).toHaveLength(1);
        return found[0];
      }
      await new Promise((resolve) => setTimeout(resolve, 0));
    }
    throw new Error(`Nenhuma requisição ${method} para ${path}`);
  }

  async function settle(): Promise<void> {
    await fixture.whenStable();
    fixture.detectChanges();
  }

  /** Responde as cargas iniciais; com `selected`, também a auditoria escolhida e os achados dela. */
  async function answer(parts: { audits?: Audit[]; selected?: Audit; findings?: Finding[]; disputes?: Dispute[] | null } = {}): Promise<void> {
    (await request('/dashboard/filters')).flush({ clients: [{ id: 'c1', name: 'Cliente de Teste' }], companies: [], accounts: [], currencies: ['BRL'] });
    (await request('/audits')).flush({ data: parts.audits ?? (parts.selected ? [parts.selected] : []), page: { has_more: false } });
    if (parts.disputes !== null) {
      (await request('/disputes')).flush({ data: parts.disputes ?? [], page: { has_more: false } });
    }
    if (parts.selected) {
      (await request(`/audits/${parts.selected.id}`)).flush(parts.selected);
      (await request(`/audits/${parts.selected.id}/findings`)).flush({ data: parts.findings ?? [], page: { has_more: false } });
    }
    await settle();
  }

  function submit(form: string): void {
    (el().querySelector(`form[data-form="${form}"]`) as HTMLFormElement).dispatchEvent(new Event('submit', { cancelable: true }));
    fixture.detectChanges();
  }

  const instance = <K extends string>(): Record<K, { set(value: unknown): void }> =>
    fixture.componentInstance as unknown as Record<K, { set(value: unknown): void }>;

  afterEach(() => {
    fixture.destroy();
    http.verify();
    vi.useRealTimers();
  });

  describe('estados da tela', () => {
    it('sem audits.read: avisa e não chama a API', async () => {
      await setup([]);
      expect(text()).toContain('Sem permissão');
      expect(text()).not.toContain('Nova auditoria');
      http.expectNone(() => true);
    });

    it('carregando: esqueleto enquanto as respostas não chegam', async () => {
      await setup();
      expect(el().querySelector('hx-skeleton')).not.toBeNull();
      await answer();
    });

    it('vazio: cada bloco explica a ausência, sem número inventado', async () => {
      await setup();
      await answer();
      expect(text()).toContain('Nenhuma auditoria');
      expect(text()).toContain('Nenhuma auditoria selecionada');
      expect(text()).toContain('Nenhuma contestação');
    });

    it('erro: a lista mostra o detalhe do backend', async () => {
      await setup();
      (await request('/dashboard/filters')).flush({}, { status: 500, statusText: 'x' });
      (await request('/audits')).flush({ status: 500, detail: 'Auditorias indisponíveis agora.' }, { status: 500, statusText: 'x' });
      (await request('/disputes')).flush({ status: 500, detail: 'Contestações indisponíveis agora.' }, { status: 500, statusText: 'x' });
      await settle();
      expect(text()).toContain('Auditorias indisponíveis agora.');
      expect(text()).toContain('Contestações indisponíveis agora.');
    });

    it('auditoria fora do escopo (404): "não encontrada", sem pedir achados nem vazar dados', async () => {
      await setup(ALL, '/?audit_id=a9');
      (await request('/dashboard/filters')).flush({ clients: [], companies: [], accounts: [], currencies: [] });
      (await request('/audits')).flush({ data: [] });
      (await request('/disputes')).flush({ data: [] });
      (await request('/audits/a9')).flush({ status: 404, detail: 'Auditoria não encontrada' }, { status: 404, statusText: 'x' });
      await settle();
      expect(text()).toContain('Auditoria não encontrada');
      expect(text()).toContain('fora do seu escopo');
      expect(text()).not.toContain('Tentar de novo');
      http.expectNone((r) => r.url.endsWith('/findings'));
    });

    it('sem disputes.read: a seção de contestações não existe e /disputes não é chamado', async () => {
      await setup(['audits.read']);
      await answer({ disputes: null });
      expect(text()).not.toContain('Contestações');
      http.expectNone((r) => r.url.endsWith('/disputes'));
    });
  });

  describe('auditoria selecionada', () => {
    const selected = audit({
      totals: [
        { currency: 'BRL', finding_count: 10, analyzed_amount: '1000.000000', compared_count: 8, compared_charged_amount: '800.000000', expected_amount: '760.000000', difference_amount: '40.000000', financial_impact: '40.000000' },
        { currency: 'USD', finding_count: 2, analyzed_amount: '50.000000', compared_count: 0, compared_charged_amount: null, expected_amount: null, difference_amount: null, financial_impact: null },
      ],
      by_classification: [
        { key: 'divergence_identified', count: 6 },
        { key: 'no_documentary_basis_found', count: 4 },
        { key: 'regular', count: 2 },
      ],
      by_status: [{ key: 'pending_review', count: 10 }],
      pending_review_count: 10,
    });

    it('cabeçalho: estado e versões do motor e do conjunto de regras', async () => {
      await setup(ALL, '/?audit_id=a1');
      await answer({ selected });
      const card = el().querySelector('[data-test="audit"]')?.textContent ?? '';
      expect(card).toContain('AUD-0001');
      expect(card).toContain('Em revisão');
      expect(card).toContain('1.2.0');
      expect(card).toContain('2026.03');
      expect(card).toContain('01/03/2026 a 31/03/2026');
    });

    it('totais por moeda: uma linha por moeda, nunca somadas; null é travessão e não zero', async () => {
      await setup(ALL, '/?audit_id=a1');
      await answer({ selected });
      const rows = el().querySelectorAll('tr[data-currency]');
      expect(rows).toHaveLength(2);
      const brl = el().querySelector('tr[data-currency="BRL"]')?.textContent ?? '';
      const usd = el().querySelector('tr[data-currency="USD"]') as Element;
      expect(brl).toContain('1.000,00');
      expect(brl).toContain('760,00');
      expect(brl).not.toContain('50,00');
      expect(usd.textContent).toContain('50,00');
      expect(usd.textContent).not.toContain('1.000,00');
      // BRL 1000 + USD 50 não vira 1050 em lugar nenhum.
      expect(text()).not.toContain('1.050');
      expect(text()).toContain('nunca são somados entre moedas');
      // USD: cobrado comparado, esperado, diferença e impacto são desconhecidos.
      const cells = [...usd.querySelectorAll('td')].map((td) => td.textContent?.trim());
      expect(cells.filter((cell) => cell === '—')).toHaveLength(4);
      expect(cells).not.toContain('0,00');
      // Nenhum zero isolado (o "0,00" de "50,00" não conta).
      expect(usd.textContent).not.toMatch(/(^|\D)0,00/);
    });

    it('contagens por classificação e por estado com os rótulos fiéis', async () => {
      await setup(ALL, '/?audit_id=a1');
      await answer({ selected });
      const byClass = el().querySelector('[data-test="by-classification"]')?.textContent ?? '';
      expect(byClass).toContain('Divergência identificada');
      expect(byClass).toContain('Sem base documental');
      expect(byClass).toContain('Regular');
      expect(byClass).not.toMatch(/indevid|irregular/i);
      expect(el().querySelector('[data-test="by-status"]')?.textContent).toContain('Pendente de revisão');
    });

    it('achados: valor esperado desconhecido é travessão, e a linha leva ao detalhe', async () => {
      await setup(ALL, '/?audit_id=a1');
      await answer({
        selected,
        findings: [
          finding(),
          finding({ id: 'f2', classification: 'no_documentary_basis_found', expected_value: null, difference_value: null, financial_impact: null, expected_source: 'none', needs_reevaluation: true }),
        ],
      });
      const first = el().querySelector('tr[data-finding="f1"]') as Element;
      expect(first.textContent).toContain('Divergência identificada');
      expect(first.textContent).toContain('30,00');
      expect(first.textContent).toContain('25,00');
      expect(first.querySelector('a')?.getAttribute('href')).toBe('/auditorias/achados/f1');
      const second = el().querySelector('tr[data-finding="f2"]') as Element;
      expect(second.textContent).toContain('Sem base documental');
      expect(second.textContent).not.toMatch(/indevid|irregular/i);
      expect(second.textContent).toContain('reavaliar');
      const cells = [...second.querySelectorAll('td')].map((td) => td.textContent?.trim());
      expect(cells.filter((cell) => cell === '—')).toHaveLength(3);
      expect(second.textContent).not.toMatch(/(^|\D)0,00/);
    });

    it('filtros de achado na URL viram os parâmetros da API (finding_status → status)', async () => {
      await setup(ALL, '/?audit_id=a1&classification=duplicated&finding_status=reviewed&has_impact=true&status=in_review');
      (await request('/dashboard/filters')).flush({ clients: [], companies: [], accounts: [], currencies: [] });
      const list = await request('/audits');
      expect(list.request.params.get('status')).toBe('in_review');
      expect(list.request.params.has('classification')).toBe(false);
      list.flush({ data: [selected] });
      const disputes = await request('/disputes');
      expect(disputes.request.params.get('audit_id')).toBe('a1');
      disputes.flush({ data: [] });
      (await request('/audits/a1')).flush(selected);
      const findings = await request('/audits/a1/findings');
      expect(findings.request.params.get('classification')).toBe('duplicated');
      expect(findings.request.params.get('status')).toBe('reviewed');
      expect(findings.request.params.get('has_impact')).toBe('true');
      expect(findings.request.params.has('finding_status')).toBe(false);
      findings.flush({ data: [] });
      await settle();
      expect(text()).toContain('Nenhum achado desta auditoria corresponde aos filtros aplicados.');
    });

    it('clicar em uma auditoria da lista grava audit_id na URL', async () => {
      await setup();
      await answer({ audits: [audit()] });
      const row = [...el().querySelectorAll('hx-data-table tbody tr')].find((tr) => tr.textContent?.includes('AUD-0001')) as HTMLElement;
      row.click();
      await vi.waitFor(() => expect(router.url).toContain('audit_id=a1'));
      (await request('/audits/a1')).flush(audit());
      (await request('/audits/a1/findings')).flush({ data: [] });
      (await request('/disputes')).flush({ data: [] });
      await settle();
      expect(el().querySelector('[data-test="audit"]')).not.toBeNull();
    });
  });

  describe('permissões e estado decidem as ações', () => {
    it('só leitura: nenhuma ação aparece', async () => {
      await setup(['audits.read'], '/?audit_id=a1');
      await answer({ selected: audit(), disputes: null });
      for (const action of ['new', 'run', 'approve', 'reject', 'close', 'prepare']) {
        expect(button(action)).toBeNull();
      }
      expect(el().querySelector('[data-test="audit-blocked"]')).toBeNull();
    });

    it('audits.run sem audits.approve: executa, mas não aprova nem encerra', async () => {
      await setup(['audits.read', 'audits.run'], '/?audit_id=a1');
      await answer({ selected: audit(), disputes: null });
      expect(button('new')).not.toBeNull();
      expect(button('run')?.textContent).toContain('Reexecutar');
      expect(button('approve')).toBeNull();
      expect(button('close')).toBeNull();
    });

    it('achados pendentes: aprovar aparece desabilitado, com o motivo', async () => {
      await setup(ALL, '/?audit_id=a1');
      await answer({ selected: audit({ pending_review_count: 3 }) });
      expect(button('approve')?.disabled).toBe(true);
      expect(button('reject')?.disabled).toBe(false);
      expect(button('close')?.disabled).toBe(true);
      const blocked = el().querySelector('[data-test="audit-blocked"]')?.textContent ?? '';
      expect(blocked).toContain('Aprovar: Há 3 achado(s) pendente(s) de revisão');
      expect(blocked).toContain('Encerrar: Só uma auditoria aprovada');
    });

    it('rejeitar exige motivo; a recusa 422 do servidor aparece com o detail', async () => {
      await setup(ALL, '/?audit_id=a1');
      await answer({ selected: audit() });
      button('reject')?.click();
      fixture.detectChanges();
      submit('action');
      http.expectNone((r) => r.method === 'POST');
      expect(text()).toContain('Informe o motivo.');
      instance<'actionText'>().actionText.set('Período incompleto no extrato.');
      submit('action');
      const post = await request('/audits/a1/reject', 'POST');
      expect(post.request.body).toEqual({ reason: 'Período incompleto no extrato.' });
      post.flush(
        { type: 'https://hermes.sylux.com/errors/segregation_of_duties', status: 422, detail: 'Quem revisou achados desta auditoria não pode decidir sobre ela.' },
        { status: 422, statusText: 'x' },
      );
      fixture.detectChanges();
      expect(el().querySelector('hx-modal [role="alert"]')?.textContent).toContain('Quem revisou achados desta auditoria não pode decidir sobre ela.');
    });

    it('aprovar envia a nota e atualiza o estado com o que voltou', async () => {
      await setup(ALL, '/?audit_id=a1');
      await answer({ selected: audit() });
      button('approve')?.click();
      fixture.detectChanges();
      submit('action');
      const post = await request('/audits/a1/approve', 'POST');
      expect(post.request.body).toEqual({});
      post.flush(audit({ status: 'approved', approved_by: { id: 'u2', full_name: 'Pessoa Aprovadora' } }));
      (await request('/audits/a1/findings')).flush({ data: [] });
      await settle();
      expect(el().querySelector('hx-modal')).toBeNull();
      expect(el().querySelector('[data-test="audit"]')?.textContent).toContain('Aprovada');
      expect(button('run')?.disabled).toBe(true);
    });
  });

  describe('nova auditoria', () => {
    it('formulário incompleto não envia e aponta os campos', async () => {
      await setup();
      await answer();
      button('new')?.click();
      fixture.detectChanges();
      submit('audit');
      http.expectNone((r) => r.method === 'POST');
      expect(text()).toContain('Escolha o cliente.');
      expect(text()).toContain('Informe o início do período.');
    });

    it('envia cliente, período, categoria e "executar agora"; depois seleciona a auditoria criada', async () => {
      await setup();
      await answer();
      button('new')?.click();
      fixture.detectChanges();
      const form = instance<'newClient' | 'newStart' | 'newEnd' | 'newCategory' | 'newRun'>();
      form.newClient.set('c1');
      form.newStart.set('2026-03-01');
      form.newEnd.set('2026-03-31');
      form.newCategory.set('bank_tariffs');
      form.newRun.set(true);
      submit('audit');
      const post = await request('/audits', 'POST');
      expect(post.request.body).toEqual({ client_id: 'c1', period_start: '2026-03-01', period_end: '2026-03-31', category: 'bank_tariffs', run: true });
      const created = audit({ id: 'a2', status: 'queued', run_count: 0, finished_at: null });
      post.flush(created, { status: 202, statusText: 'Accepted' });
      (await request('/audits')).flush({ data: [created] });
      await vi.waitFor(() => expect(router.url).toContain('audit_id=a2'));
      (await request('/audits/a2')).flush(created);
      (await request('/audits/a2/findings')).flush({ data: [] });
      (await request('/disputes')).flush({ data: [] });
      await settle();
      expect(el().querySelector('hx-modal')).toBeNull();
      expect(text()).toContain('Na fila');
    });
  });

  describe('sondagem', () => {
    it('auditoria na fila é relida até terminar; ao concluir, os achados recarregam e a sondagem para', async () => {
      vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
      await setup(ALL, '/?audit_id=a1');
      const queued = audit({ status: 'queued', run_count: 0, finished_at: null });
      await answer({ selected: queued });
      expect(text()).toContain('Esta tela relê o estado');
      vi.advanceTimersByTime(2600);
      // A mesma auditoria está na lista e selecionada: uma única leitura.
      (await request('/audits/a1')).flush(audit({ status: 'in_review' }));
      (await request('/audits/a1/findings')).flush({ data: [finding()] });
      await settle();
      expect(el().querySelector('[data-test="audit"]')?.textContent).toContain('Em revisão');
      expect(el().querySelector('tr[data-finding="f1"]')).not.toBeNull();
      vi.advanceTimersByTime(5200);
      http.expectNone((r) => r.url === `${API_BASE_URL}/audits/a1`);
    });

    it('a sondagem para ao destruir o componente', async () => {
      vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
      await setup(ALL, '/?audit_id=a1');
      await answer({ selected: audit({ status: 'running' }) });
      fixture.destroy();
      vi.advanceTimersByTime(5200);
      http.expectNone((r) => r.url === `${API_BASE_URL}/audits/a1`);
    });
  });

  describe('contestações', () => {
    it('lista as contestações com link para o detalhe e o aviso de que nada é enviado pelo sistema', async () => {
      await setup();
      await answer({ disputes: [dispute] });
      expect(text()).toContain('O Hermes não envia contestações');
      expect(text()).toContain('Adquirente de Teste');
      expect(text()).toContain('Rascunho');
      expect(el().querySelector('a[href="/auditorias/contestacoes/d1"]')?.textContent).toContain('CONT-0001');
      // Nenhum botão da tela oferece "Enviar".
      const labels = [...el().querySelectorAll('button')].map((b) => b.textContent?.trim() ?? '');
      expect(labels.some((label) => /^enviar/i.test(label))).toBe(false);
    });

    it('auditoria não aprovada: explica por que não há contestação a preparar', async () => {
      await setup(ALL, '/?audit_id=a1');
      await answer({ selected: audit(), findings: [finding()] });
      expect(button('prepare')).toBeNull();
      expect(el().querySelector('[data-test="prepare-blocked"]')?.textContent).toContain('auditoria aprovada');
      expect(el().querySelector('tr[data-finding="f1"] hx-checkbox')).toBeNull();
    });

    it('sem disputes.prepare não há seleção nem botão de preparar', async () => {
      await setup(['audits.read', 'disputes.read'], '/?audit_id=a1');
      await answer({ selected: audit({ status: 'approved' }), findings: [finding({ status: 'approved', classification: 'possibly_undue', audit_status: 'approved' })] });
      expect(button('prepare')).toBeNull();
      expect(el().querySelector('hx-checkbox')).toBeNull();
    });

    it('auditoria aprovada: só achado aprovado e conclusivo é selecionável; cria o rascunho e navega', async () => {
      await setup(ALL, '/?audit_id=a1');
      const approved = audit({ status: 'approved' });
      await answer({
        selected: approved,
        findings: [
          finding({ status: 'approved', classification: 'possibly_undue', audit_status: 'approved' }),
          finding({ id: 'f2', status: 'approved', classification: 'no_documentary_basis_found', audit_status: 'approved' }),
        ],
      });
      const boxes = [...el().querySelectorAll('tr[data-finding] input[type="checkbox"]')] as HTMLInputElement[];
      expect(boxes).toHaveLength(2);
      expect(boxes[0].disabled).toBe(false);
      expect(boxes[1].disabled).toBe(true);
      expect(el().querySelector('tr[data-finding="f2"]')?.textContent).toContain('não é uma conclusão que sustente contestação');
      expect(button('prepare')?.disabled).toBe(true);

      boxes[0].click();
      fixture.detectChanges();
      expect(button('prepare')?.disabled).toBe(false);
      button('prepare')?.click();
      fixture.detectChanges();
      expect(el().querySelector('hx-modal')?.textContent).toContain('O Hermes não envia nada à contraparte');
      submit('dispute');
      http.expectNone((r) => r.method === 'POST');
      expect(text()).toContain('Informe a contraparte.');

      const form = instance<'counterparty' | 'grounds' | 'deadline'>();
      form.counterparty.set('Adquirente de Teste');
      form.grounds.set('Taxa cobrada acima da cláusula 4.2 do contrato.');
      form.deadline.set('2027-01-31');
      const navigate = vi.spyOn(router, 'navigate').mockResolvedValue(true);
      submit('dispute');
      const post = await request('/disputes', 'POST');
      expect(post.request.body).toEqual({
        audit_id: 'a1',
        finding_ids: ['f1'],
        counterparty: 'Adquirente de Teste',
        grounds: 'Taxa cobrada acima da cláusula 4.2 do contrato.',
        deadline: '2027-01-31',
      });
      post.flush({ ...dispute, id: 'd2' }, { status: 201, statusText: 'Created' });
      fixture.detectChanges();
      expect(navigate).toHaveBeenCalledWith(['/auditorias/contestacoes', 'd2']);
    });
  });
});
