-- Conciliação (Fase 6).
--
-- reconciliation_runs          execução versionada do motor (escopo, engine, ruleset congelado, contagens)
-- reconciliation_items         resultado de primeira classe: correspondência, divergência, duplicidade ou ausência
-- reconciliation_item_members  registros (transações e movimentações) que compõem o resultado: 1:1, 1:N ou N:1
-- reconciliation_candidates    candidatos ordenados de um resultado que aguarda revisão, com a explicação por critério
-- reconciliation_rejections    decisões humanas de "não corresponde" e "não é duplicidade", que o motor respeita
-- reconciliation_events        histórico imutável das decisões humanas sobre cada resultado
--
-- Nada é apagado: um resultado é encerrado (active = false, com motivo e autor) e, quando for o caso,
-- substituído por outro. Um registro participa de no máximo um resultado vigente.

CREATE TABLE reconciliation_runs (
    id                    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id             UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    company_id            UUID,
    financial_account_id  UUID,
    period_start          DATE NOT NULL,
    period_end            DATE NOT NULL,
    scope                 JSONB NOT NULL DEFAULT '{}'::jsonb,
    engine_version        TEXT NOT NULL,
    ruleset_version       TEXT NOT NULL,
    ruleset               JSONB NOT NULL,
    input_hash            CHAR(64),
    result_hash           CHAR(64),
    status                TEXT NOT NULL DEFAULT 'queued',
    transaction_count     INT,
    movement_count        INT,
    item_count            INT,
    matched_count         INT,
    remarks_count         INT,
    divergent_count       INT,
    duplicate_count       INT,
    unmatched_count       INT,
    awaiting_review_count INT,
    critical_count        INT,
    requires_review_count INT,
    preserved_count       INT,
    superseded_count      INT,
    failure_reason        TEXT,
    requested_by          UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    requested_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at            TIMESTAMPTZ,
    finished_at           TIMESTAMPTZ,
    duration_ms           BIGINT,
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT reconciliation_runs_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_runs_account_fk
        FOREIGN KEY (financial_account_id, client_id) REFERENCES financial_accounts (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_runs_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT reconciliation_runs_status_check CHECK (status IN ('queued', 'running', 'completed', 'failed')),
    CONSTRAINT reconciliation_runs_period_check CHECK (period_start <= period_end),
    CONSTRAINT reconciliation_runs_completed_check
        CHECK (status <> 'completed'
               OR (input_hash IS NOT NULL AND result_hash IS NOT NULL AND finished_at IS NOT NULL
                   AND item_count IS NOT NULL)),
    CONSTRAINT reconciliation_runs_versions_check
        CHECK (length(btrim(engine_version)) > 0 AND length(btrim(ruleset_version)) > 0)
);

CREATE INDEX reconciliation_runs_client_idx ON reconciliation_runs (client_id, requested_at DESC, id DESC);
CREATE INDEX reconciliation_runs_status_idx ON reconciliation_runs (status, requested_at);

CREATE TRIGGER reconciliation_runs_set_updated_at BEFORE UPDATE ON reconciliation_runs
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE reconciliation_items (
    id                          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id                   UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    run_id                      UUID,
    seq                         INT NOT NULL DEFAULT 0,
    origin                      TEXT NOT NULL,
    status                      TEXT NOT NULL,
    match_type                  TEXT NOT NULL,
    cardinality                 TEXT NOT NULL DEFAULT 'none',
    reason_code                 TEXT NOT NULL,
    confidence                  NUMERIC(5,4),
    criteria                    JSONB NOT NULL DEFAULT '[]'::jsonb,
    matched_criteria            TEXT[] NOT NULL DEFAULT '{}',
    currency                    CHAR(3) NOT NULL,
    transaction_amount          NUMERIC(20,6),
    movement_amount             NUMERIC(20,6),
    amount_basis                TEXT,
    amount_difference           NUMERIC(20,6),
    date_difference_days        INT,
    justification               TEXT NOT NULL,
    remarks                     TEXT,
    duplicate_of_transaction_id UUID,
    duplicate_of_movement_id    UUID,
    review_state                TEXT NOT NULL DEFAULT 'none',
    reviewed_by                 UUID REFERENCES users(id) ON DELETE RESTRICT,
    reviewed_at                 TIMESTAMPTZ,
    review_notes                TEXT,
    active                      BOOLEAN NOT NULL DEFAULT true,
    ended_at                    TIMESTAMPTZ,
    ended_by                    UUID REFERENCES users(id) ON DELETE RESTRICT,
    end_kind                    TEXT,
    end_reason                  TEXT,
    superseded_by_run_id        UUID,
    replaced_by_item_id         UUID,
    previous_item_id            UUID,
    created_by                  UUID REFERENCES users(id) ON DELETE RESTRICT,
    created_at                  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT reconciliation_items_run_fk
        FOREIGN KEY (run_id, client_id) REFERENCES reconciliation_runs (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_items_superseded_fk
        FOREIGN KEY (superseded_by_run_id, client_id) REFERENCES reconciliation_runs (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_items_duplicate_transaction_fk
        FOREIGN KEY (duplicate_of_transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_items_duplicate_movement_fk
        FOREIGN KEY (duplicate_of_movement_id, client_id) REFERENCES financial_movements (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_items_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT reconciliation_items_origin_check CHECK (origin IN ('engine', 'manual')),
    CONSTRAINT reconciliation_items_status_check
        CHECK (status IN ('auto_reconciled', 'reconciled_with_remarks', 'divergent', 'duplicate', 'unmatched',
                          'awaiting_review', 'critical_inconsistency')),
    CONSTRAINT reconciliation_items_match_type_check CHECK (match_type IN ('exact', 'approximate', 'manual', 'none')),
    CONSTRAINT reconciliation_items_cardinality_check CHECK (cardinality IN ('1:1', '1:N', 'N:1', 'none')),
    CONSTRAINT reconciliation_items_basis_check CHECK (amount_basis IS NULL OR amount_basis IN ('gross', 'net')),
    CONSTRAINT reconciliation_items_review_state_check
        CHECK (review_state IN ('none', 'pending', 'approved', 'rejected')),
    CONSTRAINT reconciliation_items_end_kind_check
        CHECK (end_kind IS NULL OR end_kind IN ('superseded', 'replaced', 'unmatched', 'rejected')),
    CONSTRAINT reconciliation_items_currency_check CHECK (currency ~ '^[A-Z]{3}$'),
    CONSTRAINT reconciliation_items_confidence_check
        CHECK (confidence IS NULL OR (confidence >= 0 AND confidence <= 1)),
    -- Toda correspondência tem confiança; ausência de correspondência não tem.
    CONSTRAINT reconciliation_items_match_confidence_check CHECK (match_type = 'none' OR confidence IS NOT NULL),
    -- BR-029: toda associação (e todo resultado) grava a justificativa.
    CONSTRAINT reconciliation_items_justification_check CHECK (length(btrim(justification)) > 0),
    -- "Conciliado automaticamente" só pode nascer do motor, de uma correspondência exata ou aproximada.
    CONSTRAINT reconciliation_items_auto_check
        CHECK (status <> 'auto_reconciled' OR (origin = 'engine' AND match_type IN ('exact', 'approximate'))),
    CONSTRAINT reconciliation_items_manual_author_check CHECK (origin <> 'manual' OR created_by IS NOT NULL),
    CONSTRAINT reconciliation_items_review_author_check
        CHECK (review_state NOT IN ('approved', 'rejected') OR (reviewed_by IS NOT NULL AND reviewed_at IS NOT NULL)),
    CONSTRAINT reconciliation_items_ended_check
        CHECK ((active AND ended_at IS NULL AND end_kind IS NULL)
               OR (NOT active AND ended_at IS NOT NULL AND end_kind IS NOT NULL)),
    CONSTRAINT reconciliation_items_duplicate_check
        CHECK (status <> 'duplicate' OR duplicate_of_transaction_id IS NOT NULL OR duplicate_of_movement_id IS NOT NULL)
);

CREATE INDEX reconciliation_items_run_idx ON reconciliation_items (run_id, seq) WHERE run_id IS NOT NULL;
CREATE INDEX reconciliation_items_run_status_idx ON reconciliation_items (client_id, run_id, status);
CREATE INDEX reconciliation_items_active_idx ON reconciliation_items (client_id, status, created_at DESC, seq, id)
    WHERE active;
CREATE INDEX reconciliation_items_review_idx ON reconciliation_items (client_id, created_at DESC, seq, id)
    WHERE active AND review_state = 'pending';
CREATE INDEX reconciliation_items_listing_idx ON reconciliation_items (created_at DESC, seq, id);

CREATE TRIGGER reconciliation_items_set_updated_at BEFORE UPDATE ON reconciliation_items
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE reconciliation_item_members (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id      UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    item_id        UUID NOT NULL,
    side           TEXT NOT NULL,
    transaction_id UUID,
    movement_id    UUID,
    position       INT NOT NULL DEFAULT 0,
    amount         NUMERIC(20,6) NOT NULL,
    active         BOOLEAN NOT NULL DEFAULT true,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT reconciliation_item_members_item_fk
        FOREIGN KEY (item_id, client_id) REFERENCES reconciliation_items (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_item_members_transaction_fk
        FOREIGN KEY (transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_item_members_movement_fk
        FOREIGN KEY (movement_id, client_id) REFERENCES financial_movements (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_item_members_side_check
        CHECK ((side = 'transaction' AND transaction_id IS NOT NULL AND movement_id IS NULL)
               OR (side = 'movement' AND movement_id IS NOT NULL AND transaction_id IS NULL)),
    CONSTRAINT reconciliation_item_members_amount_check CHECK (amount >= 0)
);

-- Um registro participa de no máximo um resultado vigente.
CREATE UNIQUE INDEX reconciliation_item_members_active_transaction_unique
    ON reconciliation_item_members (transaction_id) WHERE active AND transaction_id IS NOT NULL;
CREATE UNIQUE INDEX reconciliation_item_members_active_movement_unique
    ON reconciliation_item_members (movement_id) WHERE active AND movement_id IS NOT NULL;
CREATE UNIQUE INDEX reconciliation_item_members_item_transaction_unique
    ON reconciliation_item_members (item_id, transaction_id) WHERE transaction_id IS NOT NULL;
CREATE UNIQUE INDEX reconciliation_item_members_item_movement_unique
    ON reconciliation_item_members (item_id, movement_id) WHERE movement_id IS NOT NULL;
CREATE INDEX reconciliation_item_members_transaction_idx
    ON reconciliation_item_members (client_id, transaction_id) WHERE transaction_id IS NOT NULL;
CREATE INDEX reconciliation_item_members_movement_idx
    ON reconciliation_item_members (client_id, movement_id) WHERE movement_id IS NOT NULL;

CREATE TABLE reconciliation_candidates (
    id                   UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id            UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    item_id              UUID NOT NULL,
    rank                 INT NOT NULL,
    transaction_id       UUID,
    movement_id          UUID,
    match_type           TEXT NOT NULL,
    confidence           NUMERIC(5,4) NOT NULL,
    criteria             JSONB NOT NULL DEFAULT '[]'::jsonb,
    matched_criteria     TEXT[] NOT NULL DEFAULT '{}',
    value_agrees         BOOLEAN NOT NULL,
    amount_basis         TEXT,
    amount_difference    NUMERIC(20,6),
    date_difference_days INT,
    decision             TEXT NOT NULL DEFAULT 'pending',
    decided_by           UUID REFERENCES users(id) ON DELETE RESTRICT,
    decided_at           TIMESTAMPTZ,
    decision_notes       TEXT,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT reconciliation_candidates_item_fk
        FOREIGN KEY (item_id, client_id) REFERENCES reconciliation_items (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_candidates_transaction_fk
        FOREIGN KEY (transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_candidates_movement_fk
        FOREIGN KEY (movement_id, client_id) REFERENCES financial_movements (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_candidates_target_check
        CHECK ((transaction_id IS NOT NULL) <> (movement_id IS NOT NULL)),
    CONSTRAINT reconciliation_candidates_match_type_check CHECK (match_type IN ('exact', 'approximate')),
    CONSTRAINT reconciliation_candidates_confidence_check CHECK (confidence >= 0 AND confidence <= 1),
    CONSTRAINT reconciliation_candidates_basis_check CHECK (amount_basis IS NULL OR amount_basis IN ('gross', 'net')),
    CONSTRAINT reconciliation_candidates_decision_check CHECK (decision IN ('pending', 'accepted', 'rejected')),
    CONSTRAINT reconciliation_candidates_decision_author_check
        CHECK (decision = 'pending' OR (decided_by IS NOT NULL AND decided_at IS NOT NULL)),
    CONSTRAINT reconciliation_candidates_rank_unique UNIQUE (item_id, rank)
);

CREATE INDEX reconciliation_candidates_item_idx ON reconciliation_candidates (client_id, item_id, rank);

CREATE TABLE reconciliation_rejections (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id      UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    kind           TEXT NOT NULL,
    transaction_id UUID,
    movement_id    UUID,
    item_id        UUID,
    reason         TEXT NOT NULL,
    rejected_by    UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    rejected_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at     TIMESTAMPTZ,
    revoked_by     UUID REFERENCES users(id) ON DELETE RESTRICT,
    revoke_reason  TEXT,
    CONSTRAINT reconciliation_rejections_item_fk
        FOREIGN KEY (item_id, client_id) REFERENCES reconciliation_items (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_rejections_transaction_fk
        FOREIGN KEY (transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_rejections_movement_fk
        FOREIGN KEY (movement_id, client_id) REFERENCES financial_movements (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_rejections_kind_check CHECK (kind IN ('match', 'duplicate')),
    -- "match": o par transação × movimentação não se corresponde. "duplicate": o registro não é duplicidade.
    CONSTRAINT reconciliation_rejections_target_check
        CHECK ((kind = 'match' AND transaction_id IS NOT NULL AND movement_id IS NOT NULL)
               OR (kind = 'duplicate' AND ((transaction_id IS NOT NULL) <> (movement_id IS NOT NULL)))),
    CONSTRAINT reconciliation_rejections_reason_check CHECK (length(btrim(reason)) > 0),
    CONSTRAINT reconciliation_rejections_revoked_check
        CHECK (revoked_at IS NULL OR (revoked_by IS NOT NULL AND length(btrim(coalesce(revoke_reason, ''))) > 0))
);

CREATE UNIQUE INDEX reconciliation_rejections_match_unique
    ON reconciliation_rejections (transaction_id, movement_id) WHERE kind = 'match' AND revoked_at IS NULL;
CREATE UNIQUE INDEX reconciliation_rejections_duplicate_transaction_unique
    ON reconciliation_rejections (transaction_id)
    WHERE kind = 'duplicate' AND revoked_at IS NULL AND transaction_id IS NOT NULL;
CREATE UNIQUE INDEX reconciliation_rejections_duplicate_movement_unique
    ON reconciliation_rejections (movement_id)
    WHERE kind = 'duplicate' AND revoked_at IS NULL AND movement_id IS NOT NULL;
CREATE INDEX reconciliation_rejections_client_idx ON reconciliation_rejections (client_id) WHERE revoked_at IS NULL;
CREATE INDEX reconciliation_rejections_movement_idx ON reconciliation_rejections (movement_id)
    WHERE movement_id IS NOT NULL;

CREATE TABLE reconciliation_events (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id     UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    item_id       UUID NOT NULL,
    event_type    TEXT NOT NULL,
    actor_user_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    justification TEXT NOT NULL,
    details       JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT reconciliation_events_item_fk
        FOREIGN KEY (item_id, client_id) REFERENCES reconciliation_items (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT reconciliation_events_type_check
        CHECK (event_type IN ('approved', 'suggestion_approved', 'rejected', 'candidate_rejected',
                              'manual_matched', 'unmatched', 'replaced')),
    -- Toda decisão humana tem justificativa.
    CONSTRAINT reconciliation_events_justification_check CHECK (length(btrim(justification)) > 0)
);

CREATE INDEX reconciliation_events_item_idx ON reconciliation_events (client_id, item_id, created_at, id);

CREATE TRIGGER reconciliation_events_immutable BEFORE UPDATE OR DELETE ON reconciliation_events
    FOR EACH ROW EXECUTE FUNCTION forbid_mutation();

DO $$
DECLARE
    t TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['reconciliation_runs', 'reconciliation_items', 'reconciliation_item_members',
                             'reconciliation_candidates', 'reconciliation_rejections', 'reconciliation_events']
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

REVOKE UPDATE ON reconciliation_events FROM hermes_app;
