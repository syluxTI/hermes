-- Vazamento de receita (Fase 7, BR-060 a BR-065).
--
-- leakage_runs             execução dos detectores: versões, disponibilidade de cada um, contagens
-- leakage_findings         achado, em exatamente um estágio por vez (BR-061)
-- leakage_finding_records  registros (transações e movimentações) do achado: um registro pertence a no
--                          máximo um achado vigente — é o que impede dois detectores de contarem o mesmo
--                          fato duas vezes (BR-065)
-- leakage_signals          o que cada detector apontou sobre o achado (detectores correlatos agrupados)
-- leakage_events           histórico imutável das mudanças de estágio

INSERT INTO instance_settings (key, value) VALUES
    ('leakage.receipt_grace_days', '30'::jsonb),
    ('leakage.recurrence_min_months', '3'::jsonb),
    ('leakage.amount_tolerance', '"0.01"'::jsonb)
ON CONFLICT (key) DO NOTHING;

CREATE TABLE leakage_runs (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id      UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    company_id     UUID,
    period_start   DATE NOT NULL,
    period_end     DATE NOT NULL,
    engine_version TEXT NOT NULL,
    ruleset        JSONB NOT NULL,
    status         TEXT NOT NULL DEFAULT 'queued',
    detectors      JSONB,
    created_count  INT,
    updated_count  INT,
    unchanged_count INT,
    merged_count   INT,
    cleared_count  INT,
    result_hash    CHAR(64),
    failure_reason TEXT,
    requested_by   UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    requested_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at     TIMESTAMPTZ,
    finished_at    TIMESTAMPTZ,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT leakage_runs_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT leakage_runs_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT leakage_runs_status_check CHECK (status IN ('queued', 'running', 'completed', 'failed')),
    CONSTRAINT leakage_runs_period_check CHECK (period_start <= period_end),
    CONSTRAINT leakage_runs_completed_check
        CHECK (status <> 'completed' OR (detectors IS NOT NULL AND result_hash IS NOT NULL AND finished_at IS NOT NULL))
);

CREATE INDEX leakage_runs_client_idx ON leakage_runs (client_id, requested_at DESC, id DESC);
CREATE INDEX leakage_runs_status_idx ON leakage_runs (status, requested_at);

CREATE TRIGGER leakage_runs_set_updated_at BEFORE UPDATE ON leakage_runs
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE leakage_findings (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id               UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    company_id              UUID NOT NULL,
    run_id                  UUID,
    detector_key            TEXT NOT NULL,
    detector_version        TEXT NOT NULL,
    fact_key                TEXT NOT NULL,
    transaction_ids         UUID[] NOT NULL DEFAULT '{}',
    movement_ids            UUID[] NOT NULL DEFAULT '{}',
    occurred_on             DATE NOT NULL,
    stage                   TEXT NOT NULL,
    -- amount nulo: a perda existe mas não é quantificável com os dados disponíveis (nunca zero).
    amount                  NUMERIC(20,6),
    currency                CHAR(3) NOT NULL,
    amount_is_estimate      BOOLEAN NOT NULL DEFAULT false,
    -- BR-063: todo valor estimado carrega o método de apuração.
    estimation_method       TEXT,
    confidence              NUMERIC(5,4) NOT NULL,
    rationale               TEXT NOT NULL,
    is_recurring            BOOLEAN NOT NULL DEFAULT false,
    audit_finding_id        UUID,
    audit_id                UUID,
    touched_by_human        BOOLEAN NOT NULL DEFAULT false,
    condition_cleared       BOOLEAN NOT NULL DEFAULT false,
    dismiss_kind            TEXT,
    recovered_amount        NUMERIC(20,6),
    recovery_transaction_id UUID,
    recovery_movement_id    UUID,
    recovery_document_id    UUID,
    recovery_dispute_id     UUID,
    stage_changed_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    stage_changed_by        UUID REFERENCES users(id) ON DELETE RESTRICT,
    active                  BOOLEAN NOT NULL DEFAULT true,
    detected_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT leakage_findings_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT leakage_findings_run_fk
        FOREIGN KEY (run_id, client_id) REFERENCES leakage_runs (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT leakage_findings_audit_finding_fk
        FOREIGN KEY (audit_finding_id, client_id) REFERENCES audit_findings (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT leakage_findings_audit_fk
        FOREIGN KEY (audit_id, client_id) REFERENCES audits (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT leakage_findings_recovery_transaction_fk
        FOREIGN KEY (recovery_transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT leakage_findings_recovery_movement_fk
        FOREIGN KEY (recovery_movement_id, client_id) REFERENCES financial_movements (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT leakage_findings_recovery_document_fk
        FOREIGN KEY (recovery_document_id, client_id) REFERENCES documents (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT leakage_findings_recovery_dispute_fk
        FOREIGN KEY (recovery_dispute_id, client_id) REFERENCES disputes (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT leakage_findings_id_client_unique UNIQUE (id, client_id),
    -- BR-060 / §5.1: exatamente os treze detectores.
    CONSTRAINT leakage_findings_detector_check
        CHECK (detector_key IN ('sale_without_receipt', 'partial_receipt', 'excess_fee', 'duplicate_charge',
                                'missing_refund', 'unidentified_payment', 'withheld_amount',
                                'settlement_divergence', 'inconsistent_advance', 'recurring_tariff',
                                'unclassified_expense', 'charge_after_termination', 'unregistered_revenue')),
    -- BR-061: um único estágio por vez — a coluna é única e o conjunto é fechado.
    CONSTRAINT leakage_findings_stage_check
        CHECK (stage IN ('identified', 'estimated', 'under_analysis', 'validated', 'disputed', 'recovered', 'dismissed')),
    CONSTRAINT leakage_findings_currency_check CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT leakage_findings_amount_check CHECK (amount IS NULL OR amount >= 0),
    CONSTRAINT leakage_findings_confidence_check CHECK (confidence >= 0 AND confidence <= 1),
    CONSTRAINT leakage_findings_rationale_check CHECK (length(btrim(rationale)) > 0),
    CONSTRAINT leakage_findings_estimate_check
        CHECK (NOT amount_is_estimate OR (amount IS NOT NULL AND length(btrim(coalesce(estimation_method, ''))) > 0)),
    -- "Identificado" é valor apurado nos registros; valor estimado fica em "estimado" até ser analisado.
    CONSTRAINT leakage_findings_identified_check CHECK (stage <> 'identified' OR NOT amount_is_estimate),
    CONSTRAINT leakage_findings_estimated_check CHECK (stage <> 'estimated' OR amount_is_estimate),
    -- BR-064: recuperado exige valor e comprovação (crédito identificado, documento ou contestação com comprovante).
    CONSTRAINT leakage_findings_recovered_check
        CHECK ((stage = 'recovered') = (recovered_amount IS NOT NULL)
               AND (stage <> 'recovered'
                    OR (recovered_amount > 0
                        AND (recovery_transaction_id IS NOT NULL OR recovery_movement_id IS NOT NULL
                             OR recovery_document_id IS NOT NULL OR recovery_dispute_id IS NOT NULL)))),
    CONSTRAINT leakage_findings_dismissed_check
        CHECK ((stage = 'dismissed') = (dismiss_kind IS NOT NULL)
               AND (dismiss_kind IS NULL
                    OR dismiss_kind IN ('false_positive', 'condition_cleared', 'unrecoverable', 'not_a_loss')))
);

CREATE UNIQUE INDEX leakage_findings_active_fact_unique ON leakage_findings (client_id, fact_key) WHERE active;
CREATE INDEX leakage_findings_stage_idx ON leakage_findings (client_id, stage);
CREATE INDEX leakage_findings_detector_idx ON leakage_findings (client_id, detector_key, stage);
CREATE INDEX leakage_findings_listing_idx ON leakage_findings (client_id, detected_at DESC, id DESC);
CREATE INDEX leakage_findings_audit_finding_idx ON leakage_findings (audit_finding_id) WHERE audit_finding_id IS NOT NULL;

CREATE TRIGGER leakage_findings_set_updated_at BEFORE UPDATE ON leakage_findings
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE leakage_finding_records (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id      UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    finding_id     UUID NOT NULL,
    transaction_id UUID,
    movement_id    UUID,
    active         BOOLEAN NOT NULL DEFAULT true,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT leakage_finding_records_finding_fk
        FOREIGN KEY (finding_id, client_id) REFERENCES leakage_findings (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT leakage_finding_records_transaction_fk
        FOREIGN KEY (transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT leakage_finding_records_movement_fk
        FOREIGN KEY (movement_id, client_id) REFERENCES financial_movements (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT leakage_finding_records_target_check
        CHECK ((transaction_id IS NOT NULL) <> (movement_id IS NOT NULL))
);

-- BR-065: o mesmo fato financeiro não está em dois achados vigentes.
CREATE UNIQUE INDEX leakage_finding_records_active_transaction_unique
    ON leakage_finding_records (transaction_id) WHERE active AND transaction_id IS NOT NULL;
CREATE UNIQUE INDEX leakage_finding_records_active_movement_unique
    ON leakage_finding_records (movement_id) WHERE active AND movement_id IS NOT NULL;
CREATE INDEX leakage_finding_records_finding_idx ON leakage_finding_records (client_id, finding_id);

CREATE TABLE leakage_signals (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id        UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    finding_id       UUID NOT NULL,
    detector_key     TEXT NOT NULL,
    detector_version TEXT NOT NULL,
    fact_key         TEXT NOT NULL,
    is_primary       BOOLEAN NOT NULL DEFAULT false,
    amount           NUMERIC(20,6),
    currency         CHAR(3) NOT NULL,
    rationale        TEXT NOT NULL,
    details          JSONB NOT NULL DEFAULT '{}'::jsonb,
    active           BOOLEAN NOT NULL DEFAULT true,
    detected_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT leakage_signals_finding_fk
        FOREIGN KEY (finding_id, client_id) REFERENCES leakage_findings (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT leakage_signals_unique UNIQUE (finding_id, detector_key, fact_key)
);

CREATE INDEX leakage_signals_finding_idx ON leakage_signals (client_id, finding_id);
CREATE INDEX leakage_signals_fact_idx ON leakage_signals (client_id, detector_key, fact_key) WHERE active;

CREATE TABLE leakage_events (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id     UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    finding_id    UUID NOT NULL,
    event_type    TEXT NOT NULL,
    from_stage    TEXT,
    to_stage      TEXT,
    justification TEXT,
    details       JSONB NOT NULL DEFAULT '{}'::jsonb,
    actor_user_id UUID REFERENCES users(id) ON DELETE RESTRICT,
    actor_type    TEXT NOT NULL DEFAULT 'user',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT leakage_events_finding_fk
        FOREIGN KEY (finding_id, client_id) REFERENCES leakage_findings (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT leakage_events_type_check
        CHECK (event_type IN ('detected', 'updated', 'signal_added', 'stage_changed', 'condition_cleared')),
    CONSTRAINT leakage_events_actor_check CHECK (actor_type IN ('user', 'system', 'worker')),
    -- Toda mudança de estágio feita por humano tem autor e justificativa.
    CONSTRAINT leakage_events_human_check
        CHECK (actor_type <> 'user'
               OR (actor_user_id IS NOT NULL AND length(btrim(coalesce(justification, ''))) > 0))
);

CREATE INDEX leakage_events_finding_idx ON leakage_events (client_id, finding_id, created_at, id);

CREATE TRIGGER leakage_events_immutable BEFORE UPDATE OR DELETE ON leakage_events
    FOR EACH ROW EXECUTE FUNCTION forbid_mutation();

DO $$
DECLARE
    t TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['leakage_runs', 'leakage_findings', 'leakage_finding_records', 'leakage_signals',
                             'leakage_events']
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format(
            'CREATE POLICY %I ON %I USING (app_client_scope_allows(client_id)) WITH CHECK (app_client_scope_allows(client_id))',
            t || '_scope', t);
        EXECUTE format('REVOKE DELETE, TRUNCATE ON %I FROM hermes_app', t);
    END LOOP;
END
$$;

REVOKE UPDATE ON leakage_events FROM hermes_app;
