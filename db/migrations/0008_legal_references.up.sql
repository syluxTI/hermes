CREATE TABLE legal_references (
    id                     UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code                   TEXT NOT NULL UNIQUE,
    title                  TEXT NOT NULL,
    body                   TEXT NOT NULL,
    source_url             TEXT NOT NULL,
    domain                 TEXT NOT NULL,
    period_months          INTEGER,
    anchor                 TEXT,
    verified_at            DATE NOT NULL,
    verified_by            TEXT NOT NULL,
    review_interval_months INTEGER NOT NULL DEFAULT 6,
    next_review_at         DATE NOT NULL,
    superseded_by          TEXT,
    notes                  TEXT,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT legal_references_domain_check
        CHECK (domain IN ('fiscal', 'contratual', 'privacidade', 'societario')),
    CONSTRAINT legal_references_period_check
        CHECK (period_months IS NULL OR period_months > 0),
    CONSTRAINT legal_references_review_check
        CHECK (review_interval_months > 0)
);

CREATE INDEX legal_references_review_idx ON legal_references (next_review_at);
CREATE INDEX legal_references_domain_idx ON legal_references (domain);

CREATE OR REPLACE FUNCTION legal_references_set_review() RETURNS TRIGGER AS $$
BEGIN
    NEW.next_review_at := NEW.verified_at + (NEW.review_interval_months * INTERVAL '1 month');
    NEW.updated_at := now();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER legal_references_review_trg
    BEFORE INSERT OR UPDATE ON legal_references
    FOR EACH ROW EXECUTE FUNCTION legal_references_set_review();

CREATE TABLE legal_reference_reviews (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    reference_id UUID NOT NULL REFERENCES legal_references(id) ON DELETE CASCADE,
    reviewed_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    reviewed_by  TEXT NOT NULL,
    outcome      TEXT NOT NULL,
    body_before  TEXT,
    body_after   TEXT,
    notes        TEXT,
    CONSTRAINT legal_reference_reviews_outcome_check
        CHECK (outcome IN ('unchanged', 'amended', 'superseded', 'unreachable'))
);

CREATE INDEX legal_reference_reviews_ref_idx
    ON legal_reference_reviews (reference_id, reviewed_at DESC);

REVOKE UPDATE, DELETE, TRUNCATE ON legal_reference_reviews FROM hermes_app;

INSERT INTO legal_references
    (code, title, body, source_url, domain, period_months, anchor, verified_at, verified_by, notes)
VALUES
    ('CTN-173',
     'CTN, art. 173 — decadência do lançamento',
     'O direito de a Fazenda Pública constituir o crédito tributário extingue-se após 5 (cinco) anos, contados: I - do primeiro dia do exercício seguinte àquele em que o lançamento poderia ter sido efetuado; II - da data em que se tornar definitiva a decisão que houver anulado, por vício formal, o lançamento anteriormente efetuado.',
     'https://www.planalto.gov.br/ccivil_03/leis/l5172compilado.htm',
     'fiscal', 60,
     'primeiro dia do exercício seguinte ao fato gerador',
     DATE '2026-12-18', 'claude-opus-5',
     'Base do prazo fiscal de 5 anos. O marco inicial empurra a guarda efetiva para até cerca de 6 anos a partir do fato gerador.'),

    ('CTN-174',
     'CTN, art. 174 — prescrição da cobrança',
     'A ação para a cobrança do crédito tributário prescreve em 5 (cinco) anos, contados da data da sua constituição definitiva.',
     'https://www.planalto.gov.br/ccivil_03/leis/l5172compilado.htm',
     'fiscal', 60,
     'constituição definitiva do crédito tributário',
     DATE '2026-12-18', 'claude-opus-5',
     NULL),

    ('CTN-195-PU',
     'CTN, art. 195, parágrafo único — guarda de livros e comprovantes',
     'Os livros obrigatórios de escrituração comercial e fiscal e os comprovantes dos lançamentos neles efetuados serão conservados até que ocorra a prescrição dos créditos tributários decorrentes das operações a que se refiram.',
     'https://www.planalto.gov.br/ccivil_03/leis/l5172compilado.htm',
     'fiscal', NULL,
     'prescrição dos créditos da operação a que o documento se refere',
     DATE '2026-12-18', 'claude-opus-5',
     'Determina que o prazo se mede por operação, não por data de upload do arquivo. O expurgo deve ser calculado a partir da competência do documento.'),

    ('CC-205',
     'Código Civil, art. 205 — prescrição geral',
     'A prescrição ocorre em dez anos, quando a lei não lhe haja fixado prazo menor.',
     'https://www.planalto.gov.br/ccivil_03/leis/2002/l10406compilada.htm',
     'contratual', 120,
     'fim da vigência do contrato',
     DATE '2026-12-18', 'claude-opus-5',
     'Limite externo seguro para contratos e aditivos.'),

    ('CC-206-P5-I',
     'Código Civil, art. 206, § 5º, I — cobrança de dívida líquida',
     'Prescreve em cinco anos a pretensão de cobrança de dívidas líquidas constantes de instrumento público ou particular.',
     'https://www.planalto.gov.br/ccivil_03/leis/2002/l10406compilada.htm',
     'contratual', 60,
     'vencimento da dívida',
     DATE '2026-12-18', 'claude-opus-5',
     'Prazo menor que o do art. 205 e específico para cobrança. Não reduz a guarda do contrato, que segue o art. 205.'),

    ('CC-1194',
     'Código Civil, art. 1.194 — conservação da escrituração',
     'O empresário e a sociedade empresária são obrigados a conservar em boa guarda toda a escrituração, correspondência e mais papéis concernentes à sua atividade, enquanto não ocorrer prescrição ou decadência no tocante aos atos neles consignados.',
     'https://www.planalto.gov.br/ccivil_03/leis/2002/l10406compilada.htm',
     'societario', NULL,
     'prescrição ou decadência dos atos consignados',
     DATE '2026-12-18', 'claude-opus-5',
     NULL),

    ('ADI-RFB-4-2019',
     'Ato Declaratório Interpretativo RFB nº 4, de 09/10/2019',
     'Os documentos originais poderão ser destruídos depois de digitalizados, e os documentos armazenados em meio eletrônico poderão ser eliminados depois de transcorrido o prazo de prescrição dos créditos tributários decorrentes das operações a que eles se referem.',
     'https://www.gov.br/receitafederal',
     'fiscal', NULL,
     'prescrição dos créditos da operação',
     DATE '2026-12-18', 'claude-opus-5',
     'Sustenta ADR-010 e ADR-013: a renderização substitui o original para fins de guarda, e o expurgo real é lícito após a prescrição.'),

    ('LGPD-15-16',
     'Lei 13.709/2018 (LGPD), arts. 15 e 16 — eliminação dos dados',
     'O tratamento de dados pessoais será terminado quando alcançada a finalidade ou quando deixarem de ser necessários, hipótese em que os dados serão eliminados, ressalvada a conservação para cumprimento de obrigação legal ou regulatória.',
     'https://www.planalto.gov.br/ccivil_03/_ato2015-2018/2018/lei/l13709.htm',
     'privacidade', NULL,
     'fim da finalidade do tratamento',
     DATE '2026-12-18', 'claude-opus-5',
     'Obriga o expurgo real: guardar além do prazo legal é tratamento sem finalidade.');
