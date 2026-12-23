-- Contestações (Fase 7, BR-090 a BR-096).
--
-- disputes            contestação: nasce de auditoria aprovada, passa por autorização e só então pode ser
--                     registrada como enviada — por um humano, com canal, data e protocolo informados por ele
-- dispute_findings    achados de auditoria que compõem o dossiê
-- dispute_events      histórico imutável do ciclo (BR-095)
-- dispute_recoveries  valores recuperados, sempre com comprovação (BR-096); estornados, nunca apagados
--
-- Não existe envio automático: nesta fase não há canal integrado, e o banco recusa channel = integration.

CREATE SEQUENCE disputes_code_seq;

CREATE TABLE disputes (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id          UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    audit_id           UUID NOT NULL,
    company_id         UUID,
    code               TEXT NOT NULL DEFAULT ('CTT-' || lpad(nextval('disputes_code_seq')::text, 6, '0')),
    counterparty       TEXT NOT NULL,
    grounds            TEXT NOT NULL DEFAULT '',
    claimed_amount     NUMERIC(20,6) NOT NULL,
    currency           CHAR(3) NOT NULL,
    status             TEXT NOT NULL DEFAULT 'draft',
    deadline           DATE,
    owner_user_id      UUID REFERENCES users(id) ON DELETE SET NULL,
    created_by         UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    prepared_by        UUID REFERENCES users(id) ON DELETE RESTRICT,
    prepared_at        TIMESTAMPTZ,
    authorized_by      UUID REFERENCES users(id) ON DELETE RESTRICT,
    authorized_at      TIMESTAMPTZ,
    authorization_note TEXT,
    dossier            JSONB,
    dossier_hash       CHAR(64),
    submitted_at       TIMESTAMPTZ,
    submitted_by       UUID REFERENCES users(id) ON DELETE RESTRICT,
    sent_on            DATE,
    channel            TEXT,
    channel_detail     TEXT,
    protocol           TEXT,
    recovered_amount   NUMERIC(20,6) NOT NULL DEFAULT 0,
    recovered_at       TIMESTAMPTZ,
    closed_at          TIMESTAMPTZ,
    closed_by          UUID REFERENCES users(id) ON DELETE RESTRICT,
    close_outcome      TEXT,
    close_reason       TEXT,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- BR-090: não existe contestação sem auditoria.
    CONSTRAINT disputes_audit_fk
        FOREIGN KEY (audit_id, client_id) REFERENCES audits (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT disputes_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT disputes_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT disputes_code_unique UNIQUE (code),
    CONSTRAINT disputes_counterparty_check CHECK (length(btrim(counterparty)) > 0),
    CONSTRAINT disputes_currency_check CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT disputes_amounts_check CHECK (claimed_amount >= 0 AND recovered_amount >= 0),
    CONSTRAINT disputes_status_check
        CHECK (status IN ('draft', 'internal_review', 'awaiting_authorization', 'authorized', 'submitted',
                          'in_progress', 'partially_recovered', 'recovered', 'rejected', 'closed')),
    CONSTRAINT disputes_prepared_check
        CHECK (status IN ('draft', 'internal_review', 'closed')
               OR (prepared_by IS NOT NULL AND prepared_at IS NOT NULL AND length(btrim(grounds)) > 0)),
    CONSTRAINT disputes_authorized_check
        CHECK ((authorized_by IS NULL) = (authorized_at IS NULL)
               AND (authorized_by IS NULL OR (dossier IS NOT NULL AND dossier_hash IS NOT NULL))),
    CONSTRAINT disputes_authorized_status_check
        CHECK (status NOT IN ('authorized', 'submitted', 'in_progress', 'partially_recovered', 'recovered', 'rejected')
               OR authorized_by IS NOT NULL),
    -- BR-093: quem prepara não autoriza.
    CONSTRAINT disputes_segregation_check
        CHECK (authorized_by IS NULL
               OR (authorized_by <> created_by AND (prepared_by IS NULL OR authorized_by <> prepared_by))),
    -- BR-092: o envio só pode ser registrado se houver autorização anterior.
    CONSTRAINT disputes_submission_check
        CHECK (submitted_at IS NULL
               OR (authorized_by IS NOT NULL AND authorized_at IS NOT NULL AND authorized_at <= submitted_at
                   AND submitted_by IS NOT NULL AND sent_on IS NOT NULL AND channel IS NOT NULL
                   AND length(btrim(coalesce(channel_detail, ''))) > 0)),
    CONSTRAINT disputes_submitted_status_check
        CHECK (status NOT IN ('submitted', 'in_progress', 'partially_recovered', 'recovered', 'rejected')
               OR submitted_at IS NOT NULL),
    -- Nenhum envio automático: não há canal integrado nesta fase.
    CONSTRAINT disputes_channel_check CHECK (channel IS NULL OR channel = 'manual'),
    CONSTRAINT disputes_recovered_status_check
        CHECK (status NOT IN ('partially_recovered', 'recovered') OR recovered_amount > 0),
    CONSTRAINT disputes_closed_check
        CHECK (status <> 'closed'
               OR (closed_at IS NOT NULL AND closed_by IS NOT NULL AND close_outcome IS NOT NULL
                   AND length(btrim(coalesce(close_reason, ''))) > 0)),
    CONSTRAINT disputes_close_outcome_check
        CHECK (close_outcome IS NULL
               OR close_outcome IN ('recovered', 'partially_recovered', 'not_recovered', 'withdrawn'))
);

CREATE INDEX disputes_client_idx ON disputes (client_id, created_at DESC, id DESC);
CREATE INDEX disputes_audit_idx ON disputes (client_id, audit_id);
CREATE INDEX disputes_status_idx ON disputes (client_id, status);

CREATE TRIGGER disputes_set_updated_at BEFORE UPDATE ON disputes
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Depois da autorização o dossiê está congelado por hash (BR-094): autorização, dossiê, valor
-- reclamado e fundamentação não mudam mais; e um envio registrado não é reescrito.
CREATE OR REPLACE FUNCTION disputes_protect() RETURNS trigger AS $$
BEGIN
    IF OLD.authorized_by IS NOT NULL AND NEW.status NOT IN ('draft', 'internal_review') THEN
        IF NEW.authorized_by IS DISTINCT FROM OLD.authorized_by
           OR NEW.authorized_at IS DISTINCT FROM OLD.authorized_at
           OR NEW.dossier IS DISTINCT FROM OLD.dossier
           OR NEW.dossier_hash IS DISTINCT FROM OLD.dossier_hash
           OR NEW.claimed_amount IS DISTINCT FROM OLD.claimed_amount
           OR NEW.currency IS DISTINCT FROM OLD.currency
           OR NEW.grounds IS DISTINCT FROM OLD.grounds
           OR NEW.counterparty IS DISTINCT FROM OLD.counterparty
           OR NEW.audit_id IS DISTINCT FROM OLD.audit_id THEN
            RAISE EXCEPTION 'contestação autorizada: dossiê e autorização estão congelados (BR-094)'
                USING ERRCODE = 'restrict_violation';
        END IF;
    END IF;
    IF OLD.submitted_at IS NOT NULL
       AND (NEW.submitted_at IS DISTINCT FROM OLD.submitted_at OR NEW.submitted_by IS DISTINCT FROM OLD.submitted_by
            OR NEW.sent_on IS DISTINCT FROM OLD.sent_on OR NEW.channel IS DISTINCT FROM OLD.channel
            OR NEW.channel_detail IS DISTINCT FROM OLD.channel_detail OR NEW.protocol IS DISTINCT FROM OLD.protocol) THEN
        RAISE EXCEPTION 'o registro de envio de uma contestação não pode ser alterado'
            USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END
$$ LANGUAGE plpgsql;

CREATE TRIGGER disputes_protect BEFORE UPDATE ON disputes
    FOR EACH ROW EXECUTE FUNCTION disputes_protect();

CREATE TABLE dispute_findings (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id        UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    dispute_id       UUID NOT NULL,
    audit_finding_id UUID NOT NULL,
    claimed_amount   NUMERIC(20,6) NOT NULL,
    recovered_amount NUMERIC(20,6) NOT NULL DEFAULT 0,
    active           BOOLEAN NOT NULL DEFAULT true,
    added_by         UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    added_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    removed_by       UUID REFERENCES users(id) ON DELETE RESTRICT,
    removed_at       TIMESTAMPTZ,
    CONSTRAINT dispute_findings_dispute_fk
        FOREIGN KEY (dispute_id, client_id) REFERENCES disputes (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT dispute_findings_finding_fk
        FOREIGN KEY (audit_finding_id, client_id) REFERENCES audit_findings (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT dispute_findings_amounts_check CHECK (claimed_amount > 0 AND recovered_amount >= 0),
    CONSTRAINT dispute_findings_removed_check
        CHECK ((active AND removed_at IS NULL) OR (NOT active AND removed_at IS NOT NULL AND removed_by IS NOT NULL))
);

-- Um achado está em no máximo uma contestação vigente: o mesmo valor não é reclamado duas vezes.
CREATE UNIQUE INDEX dispute_findings_active_finding_unique ON dispute_findings (audit_finding_id) WHERE active;
CREATE INDEX dispute_findings_dispute_idx ON dispute_findings (client_id, dispute_id);

CREATE TABLE dispute_events (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id     UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    dispute_id    UUID NOT NULL,
    event_type    TEXT NOT NULL,
    payload       JSONB NOT NULL DEFAULT '{}'::jsonb,
    actor_user_id UUID REFERENCES users(id) ON DELETE RESTRICT,
    occurred_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT dispute_events_dispute_fk
        FOREIGN KEY (dispute_id, client_id) REFERENCES disputes (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT dispute_events_type_check
        CHECK (event_type IN ('created', 'updated', 'finding_added', 'finding_removed', 'sent_to_internal_review',
                              'authorization_requested', 'authorization_refused', 'authorized', 'submitted',
                              'response_recorded', 'note', 'recovery_recorded', 'recovery_reversed', 'closed'))
);

CREATE INDEX dispute_events_dispute_idx ON dispute_events (client_id, dispute_id, occurred_at, id);

CREATE TRIGGER dispute_events_immutable BEFORE UPDATE OR DELETE ON dispute_events
    FOR EACH ROW EXECUTE FUNCTION forbid_mutation();

CREATE TABLE dispute_recoveries (
    id                    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id             UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    dispute_id            UUID NOT NULL,
    amount                NUMERIC(20,6) NOT NULL,
    currency              CHAR(3) NOT NULL,
    received_on           DATE NOT NULL,
    -- BR-064 / BR-096: valor recuperado só com comprovação — o crédito identificado ou o documento.
    credit_transaction_id UUID,
    credit_movement_id    UUID,
    evidence_document_id  UUID,
    allocations           JSONB NOT NULL,
    note                  TEXT,
    idempotency_key       TEXT NOT NULL,
    recorded_by           UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    recorded_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    reversed_at           TIMESTAMPTZ,
    reversed_by           UUID REFERENCES users(id) ON DELETE RESTRICT,
    reversal_reason       TEXT,
    CONSTRAINT dispute_recoveries_dispute_fk
        FOREIGN KEY (dispute_id, client_id) REFERENCES disputes (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT dispute_recoveries_transaction_fk
        FOREIGN KEY (credit_transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT dispute_recoveries_movement_fk
        FOREIGN KEY (credit_movement_id, client_id) REFERENCES financial_movements (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT dispute_recoveries_document_fk
        FOREIGN KEY (evidence_document_id, client_id) REFERENCES documents (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT dispute_recoveries_amount_check CHECK (amount > 0),
    CONSTRAINT dispute_recoveries_currency_check CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT dispute_recoveries_proof_check
        CHECK (credit_transaction_id IS NOT NULL OR credit_movement_id IS NOT NULL OR evidence_document_id IS NOT NULL),
    CONSTRAINT dispute_recoveries_idempotency_unique UNIQUE (dispute_id, idempotency_key),
    CONSTRAINT dispute_recoveries_reversed_check
        CHECK ((reversed_at IS NULL AND reversed_by IS NULL AND reversal_reason IS NULL)
               OR (reversed_at IS NOT NULL AND reversed_by IS NOT NULL
                   AND length(btrim(coalesce(reversal_reason, ''))) > 0))
);

CREATE INDEX dispute_recoveries_dispute_idx ON dispute_recoveries (client_id, dispute_id, recorded_at);

DO $$
DECLARE
    t TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['disputes', 'dispute_findings', 'dispute_events', 'dispute_recoveries']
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

REVOKE UPDATE ON dispute_events FROM hermes_app;
REVOKE UPDATE ON dispute_recoveries FROM hermes_app;
GRANT UPDATE (reversed_at, reversed_by, reversal_reason) ON dispute_recoveries TO hermes_app;
