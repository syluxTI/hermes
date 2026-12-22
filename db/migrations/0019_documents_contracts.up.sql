-- btree_gist permite restrições de exclusão que combinam igualdade (uuid, texto) com sobreposição de
-- intervalo de datas: é o que impede, no banco, duas cláusulas em vigor para o mesmo critério na mesma data.
CREATE EXTENSION IF NOT EXISTS btree_gist;

CREATE TABLE documents (
    id                   UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id            UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    company_id           UUID,
    doc_type             TEXT NOT NULL,
    title                TEXT NOT NULL,
    notes                TEXT,
    issued_at            DATE,
    reference_date       DATE,
    financial_account_id UUID,
    transaction_id       UUID,
    current_version      INT NOT NULL DEFAULT 1,
    retention_basis      TEXT NOT NULL,
    retention_until      DATE,
    purged_at            TIMESTAMPTZ,
    purge_reason         TEXT,
    uploaded_by          UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT documents_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT documents_account_fk
        FOREIGN KEY (financial_account_id, client_id) REFERENCES financial_accounts (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT documents_transaction_fk
        FOREIGN KEY (transaction_id, client_id) REFERENCES transactions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT documents_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT documents_type_check
        CHECK (doc_type IN ('contract', 'amendment', 'termination', 'invoice', 'receipt', 'bank_doc',
                            'fee_table', 'tax_doc', 'other')),
    CONSTRAINT documents_title_check CHECK (length(btrim(title)) > 0),
    CONSTRAINT documents_retention_basis_check CHECK (retention_basis IN ('fiscal', 'contractual')),
    CONSTRAINT documents_version_check CHECK (current_version >= 1),
    CONSTRAINT documents_purge_check CHECK (purged_at IS NULL OR purge_reason IS NOT NULL)
);

CREATE INDEX documents_client_type_idx ON documents (client_id, doc_type);
CREATE INDEX documents_client_created_idx ON documents (client_id, created_at DESC, id DESC);
CREATE INDEX documents_company_idx ON documents (client_id, company_id) WHERE company_id IS NOT NULL;
CREATE INDEX documents_account_idx ON documents (financial_account_id) WHERE financial_account_id IS NOT NULL;
CREATE INDEX documents_transaction_idx ON documents (transaction_id) WHERE transaction_id IS NOT NULL;
CREATE INDEX documents_retention_idx ON documents (retention_until) WHERE purged_at IS NULL AND retention_until IS NOT NULL;

CREATE TRIGGER documents_set_updated_at BEFORE UPDATE ON documents
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE documents ENABLE ROW LEVEL SECURITY;
ALTER TABLE documents FORCE ROW LEVEL SECURITY;

CREATE POLICY documents_scope ON documents
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

REVOKE DELETE, TRUNCATE ON documents FROM hermes_app;

-- Cada envio é uma versão. O conteúdo (chave do armazenamento, checksum, tamanho, nome, tipo) nunca muda:
-- o papel da aplicação só recebe UPDATE nas colunas de processamento, e um gatilho recusa qualquer
-- alteração de conteúdo mesmo para outros papéis.
CREATE TABLE document_versions (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id          UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    document_id        UUID NOT NULL,
    version            INT NOT NULL,
    file_name          TEXT NOT NULL,
    mime_type          TEXT NOT NULL DEFAULT 'application/octet-stream',
    file_size          BIGINT NOT NULL,
    storage_key        TEXT NOT NULL,
    checksum_sha256    CHAR(64) NOT NULL,
    note               TEXT,
    uploaded_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    detected_format    TEXT NOT NULL DEFAULT 'unknown',
    text_status        TEXT NOT NULL DEFAULT 'pending',
    text_failure       TEXT,
    text_attempt       INT NOT NULL DEFAULT 1,
    page_count         INT,
    ocr_applied        BOOLEAN NOT NULL DEFAULT false,
    ocr_engine         TEXT,
    ocr_confidence     NUMERIC(5,4),
    extractor_version  TEXT,
    processed_at       TIMESTAMPTZ,
    reader_warnings    JSONB NOT NULL DEFAULT '[]'::jsonb,
    content_purged_at  TIMESTAMPTZ,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT document_versions_document_fk
        FOREIGN KEY (document_id, client_id) REFERENCES documents (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT document_versions_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT document_versions_number_unique UNIQUE (document_id, version),
    CONSTRAINT document_versions_version_check CHECK (version >= 1),
    CONSTRAINT document_versions_size_check CHECK (file_size > 0),
    CONSTRAINT document_versions_checksum_check CHECK (checksum_sha256 ~ '^[0-9a-f]{64}$'),
    CONSTRAINT document_versions_text_status_check
        CHECK (text_status IN ('pending', 'processing', 'ready', 'failed', 'unsupported', 'purged')),
    CONSTRAINT document_versions_ocr_confidence_check
        CHECK (ocr_confidence IS NULL OR (ocr_confidence >= 0 AND ocr_confidence <= 1))
);

CREATE INDEX document_versions_checksum_idx ON document_versions (client_id, checksum_sha256);
CREATE INDEX document_versions_storage_idx ON document_versions (storage_key);
CREATE INDEX document_versions_status_idx ON document_versions (text_status, updated_at)
    WHERE text_status IN ('pending', 'processing');

CREATE TRIGGER document_versions_set_updated_at BEFORE UPDATE ON document_versions
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE OR REPLACE FUNCTION document_versions_protect_content() RETURNS trigger AS $$
BEGIN
    IF NEW.storage_key IS DISTINCT FROM OLD.storage_key
       OR NEW.checksum_sha256 IS DISTINCT FROM OLD.checksum_sha256
       OR NEW.file_size IS DISTINCT FROM OLD.file_size
       OR NEW.file_name IS DISTINCT FROM OLD.file_name
       OR NEW.mime_type IS DISTINCT FROM OLD.mime_type
       OR NEW.document_id IS DISTINCT FROM OLD.document_id
       OR NEW.client_id IS DISTINCT FROM OLD.client_id
       OR NEW.version IS DISTINCT FROM OLD.version
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION 'original imutável: o conteúdo de uma versão de documento não pode ser alterado'
            USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END
$$ LANGUAGE plpgsql;

CREATE TRIGGER document_versions_content_immutable BEFORE UPDATE ON document_versions
    FOR EACH ROW EXECUTE FUNCTION document_versions_protect_content();

ALTER TABLE document_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE document_versions FORCE ROW LEVEL SECURITY;

CREATE POLICY document_versions_scope ON document_versions
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

REVOKE UPDATE, DELETE, TRUNCATE ON document_versions FROM hermes_app;
GRANT UPDATE (detected_format, text_status, text_failure, text_attempt, page_count, ocr_applied, ocr_engine,
              ocr_confidence, extractor_version, processed_at, reader_warnings, content_purged_at, updated_at)
    ON document_versions TO hermes_app;

-- Texto por página: dado derivado do original, gravado uma única vez por versão. O expurgo de retenção
-- esvazia o texto (UPDATE), sem apagar a linha.
CREATE TABLE document_pages (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id           UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    document_version_id UUID NOT NULL,
    page_number         INT NOT NULL,
    text                TEXT,
    from_ocr            BOOLEAN NOT NULL DEFAULT false,
    ocr_confidence      NUMERIC(5,4),
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT document_pages_version_fk
        FOREIGN KEY (document_version_id, client_id) REFERENCES document_versions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT document_pages_unique UNIQUE (document_version_id, page_number),
    CONSTRAINT document_pages_number_check CHECK (page_number >= 1),
    CONSTRAINT document_pages_confidence_check
        CHECK (ocr_confidence IS NULL OR (ocr_confidence >= 0 AND ocr_confidence <= 1))
);

ALTER TABLE document_pages ENABLE ROW LEVEL SECURITY;
ALTER TABLE document_pages FORCE ROW LEVEL SECURITY;

CREATE POLICY document_pages_scope ON document_pages
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

REVOKE UPDATE, DELETE, TRUNCATE ON document_pages FROM hermes_app;
GRANT UPDATE (text) ON document_pages TO hermes_app;

-- Extrações vivem separadas do original (BR-070) e apontam documento, versão, página e trecho (BR-071).
-- Os deslocamentos char_start/char_end contam caracteres Unicode (pontos de código) no texto da página.
CREATE TABLE document_extractions (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id           UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    document_id         UUID NOT NULL,
    document_version_id UUID NOT NULL,
    page_number         INT,
    char_start          INT,
    char_end            INT,
    excerpt             TEXT NOT NULL,
    matched_text        TEXT NOT NULL,
    excerpt_located     BOOLEAN NOT NULL DEFAULT true,
    kind                TEXT NOT NULL,
    value_amount        NUMERIC(20,6),
    value_currency      CHAR(3),
    value_rate          NUMERIC(12,8),
    value_quantity      INT,
    value_date          DATE,
    unit                TEXT NOT NULL,
    extraction_method   TEXT NOT NULL,
    extractor_version   TEXT,
    confidence          NUMERIC(5,4) NOT NULL,
    from_ocr            BOOLEAN NOT NULL DEFAULT false,
    status              TEXT NOT NULL DEFAULT 'suggested',
    reviewed_by         UUID REFERENCES users(id) ON DELETE SET NULL,
    reviewed_at         TIMESTAMPTZ,
    review_note         TEXT,
    ocr_confirmed       BOOLEAN NOT NULL DEFAULT false,
    created_by          UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT document_extractions_document_fk
        FOREIGN KEY (document_id, client_id) REFERENCES documents (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT document_extractions_version_fk
        FOREIGN KEY (document_version_id, client_id) REFERENCES document_versions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT document_extractions_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT document_extractions_kind_check
        CHECK (kind IN ('monetary_value', 'percentage', 'penalty', 'interest', 'deadline', 'date',
                        'cancellation', 'adjustment', 'termination', 'obligation')),
    CONSTRAINT document_extractions_unit_check
        CHECK (unit IN ('currency', 'percent', 'percent_per_day', 'percent_per_month', 'percent_per_year',
                        'days', 'business_days', 'months', 'years', 'date', 'text')),
    CONSTRAINT document_extractions_method_check
        CHECK (extraction_method IN ('manual', 'parser', 'ai_assisted')),
    CONSTRAINT document_extractions_status_check CHECK (status IN ('suggested', 'confirmed', 'rejected')),
    CONSTRAINT document_extractions_confidence_check CHECK (confidence >= 0 AND confidence <= 1),
    CONSTRAINT document_extractions_excerpt_check CHECK (length(btrim(excerpt)) > 0),
    CONSTRAINT document_extractions_offsets_check
        CHECK ((char_start IS NULL AND char_end IS NULL)
               OR (page_number IS NOT NULL AND char_start >= 0 AND char_end > char_start)),
    CONSTRAINT document_extractions_page_check CHECK (page_number IS NULL OR page_number >= 1),
    CONSTRAINT document_extractions_amount_check
        CHECK (value_amount IS NULL OR value_currency IS NOT NULL),
    -- Decisão humana sempre com autor e instante; sugestão ainda não tem revisor.
    CONSTRAINT document_extractions_review_check
        CHECK ((status = 'suggested' AND reviewed_at IS NULL)
               OR (status <> 'suggested' AND reviewed_by IS NOT NULL AND reviewed_at IS NOT NULL)),
    -- BR-014: valor vindo de OCR só é confirmado com conferência explícita.
    CONSTRAINT document_extractions_ocr_check
        CHECK (status <> 'confirmed' OR NOT from_ocr OR ocr_confirmed)
);

CREATE UNIQUE INDEX document_extractions_parser_unique
    ON document_extractions (document_version_id, extractor_version, kind, page_number, char_start, char_end)
    WHERE extraction_method = 'parser';
CREATE INDEX document_extractions_document_idx ON document_extractions (document_id, document_version_id, page_number, char_start);
CREATE INDEX document_extractions_status_idx ON document_extractions (client_id, status);

CREATE TRIGGER document_extractions_set_updated_at BEFORE UPDATE ON document_extractions
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE document_extractions ENABLE ROW LEVEL SECURITY;
ALTER TABLE document_extractions FORCE ROW LEVEL SECURITY;

CREATE POLICY document_extractions_scope ON document_extractions
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

REVOKE UPDATE, DELETE, TRUNCATE ON document_extractions FROM hermes_app;
GRANT UPDATE (status, reviewed_by, reviewed_at, review_note, ocr_confirmed, updated_at)
    ON document_extractions TO hermes_app;

CREATE TABLE contracts (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id               UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    company_id              UUID NOT NULL,
    title                   TEXT NOT NULL,
    counterparty_name       TEXT NOT NULL,
    counterparty_key        TEXT NOT NULL,
    counterparty_tax_id     TEXT,
    counterparty_kind       TEXT NOT NULL,
    contract_type           TEXT,
    financial_account_id    UUID,
    document_id             UUID,
    signed_at               DATE,
    effective_from          DATE NOT NULL,
    effective_to            DATE,
    renewal_rule            TEXT,
    termination_rule        TEXT,
    status                  TEXT NOT NULL DEFAULT 'active',
    terminated_at           DATE,
    termination_reason      TEXT,
    termination_document_id UUID,
    notes                   TEXT,
    created_by              UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT contracts_company_fk
        FOREIGN KEY (company_id, client_id) REFERENCES companies (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT contracts_account_fk
        FOREIGN KEY (financial_account_id, client_id) REFERENCES financial_accounts (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT contracts_document_fk
        FOREIGN KEY (document_id, client_id) REFERENCES documents (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT contracts_termination_document_fk
        FOREIGN KEY (termination_document_id, client_id) REFERENCES documents (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT contracts_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT contracts_title_check CHECK (length(btrim(title)) > 0),
    CONSTRAINT contracts_counterparty_check
        CHECK (length(btrim(counterparty_name)) > 0 AND length(counterparty_key) > 0),
    CONSTRAINT contracts_counterparty_kind_check
        CHECK (counterparty_kind IN ('bank', 'acquirer', 'gateway', 'supplier', 'other')),
    CONSTRAINT contracts_status_check CHECK (status IN ('active', 'suspended', 'terminated', 'expired')),
    CONSTRAINT contracts_period_check CHECK (effective_to IS NULL OR effective_to >= effective_from),
    CONSTRAINT contracts_terminated_check
        CHECK (status <> 'terminated'
               OR (terminated_at IS NOT NULL AND termination_reason IS NOT NULL AND effective_to IS NOT NULL))
);

CREATE INDEX contracts_client_idx ON contracts (client_id, created_at DESC, id DESC);
CREATE INDEX contracts_company_idx ON contracts (client_id, company_id, status);
CREATE INDEX contracts_counterparty_idx ON contracts (client_id, company_id, counterparty_key);
CREATE INDEX contracts_document_idx ON contracts (document_id) WHERE document_id IS NOT NULL;

CREATE TRIGGER contracts_set_updated_at BEFORE UPDATE ON contracts
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE contracts ENABLE ROW LEVEL SECURITY;
ALTER TABLE contracts FORCE ROW LEVEL SECURITY;

CREATE POLICY contracts_scope ON contracts
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

REVOKE DELETE, TRUNCATE ON contracts FROM hermes_app;

CREATE TABLE contract_amendments (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id      UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    contract_id    UUID NOT NULL,
    number         INT NOT NULL,
    title          TEXT NOT NULL,
    summary        TEXT,
    document_id    UUID,
    signed_at      DATE,
    effective_from DATE NOT NULL,
    created_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT contract_amendments_contract_fk
        FOREIGN KEY (contract_id, client_id) REFERENCES contracts (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT contract_amendments_document_fk
        FOREIGN KEY (document_id, client_id) REFERENCES documents (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT contract_amendments_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT contract_amendments_number_unique UNIQUE (contract_id, number),
    CONSTRAINT contract_amendments_title_check CHECK (length(btrim(title)) > 0)
);

CREATE INDEX contract_amendments_document_idx ON contract_amendments (document_id) WHERE document_id IS NOT NULL;

ALTER TABLE contract_amendments ENABLE ROW LEVEL SECURITY;
ALTER TABLE contract_amendments FORCE ROW LEVEL SECURITY;

CREATE POLICY contract_amendments_scope ON contract_amendments
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

REVOKE UPDATE, DELETE, TRUNCATE ON contract_amendments FROM hermes_app;

-- Cada linha é uma VERSÃO de cláusula. Nada é sobrescrito: uma sucessão no tempo (aditivo) encerra a
-- vigência da versão anterior e cria outra; uma correção marca a anterior como substituída (replaced_at)
-- e cria outra com o conteúdo certo. lineage_id liga as versões da mesma cláusula.
CREATE TABLE contract_clauses (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id           UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    contract_id         UUID NOT NULL,
    lineage_id          UUID NOT NULL,
    version             INT NOT NULL,
    previous_version_id UUID REFERENCES contract_clauses(id) ON DELETE RESTRICT,
    change_kind         TEXT NOT NULL DEFAULT 'created',
    change_reason       TEXT,
    amendment_id        UUID,
    clause_type         TEXT NOT NULL,
    label               TEXT NOT NULL,
    modality            TEXT NOT NULL DEFAULT '',
    brand               TEXT NOT NULL DEFAULT '',
    installments_min    INT,
    installments_max    INT,
    value_amount        NUMERIC(20,6),
    value_currency      CHAR(3),
    value_rate          NUMERIC(12,8),
    value_quantity      INT,
    unit                TEXT NOT NULL,
    terms               TEXT,
    valid_from          DATE NOT NULL,
    valid_to            DATE,
    extraction_id       UUID,
    document_id         UUID,
    page_number         INT,
    text_excerpt        TEXT,
    extraction_method   TEXT NOT NULL DEFAULT 'manual',
    confidence          NUMERIC(5,4),
    validation_status   TEXT NOT NULL DEFAULT 'pending',
    validated_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    validated_at        TIMESTAMPTZ,
    validation_note     TEXT,
    replaced_at         TIMESTAMPTZ,
    replaced_by_id      UUID REFERENCES contract_clauses(id) ON DELETE RESTRICT,
    created_by          UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT contract_clauses_contract_fk
        FOREIGN KEY (contract_id, client_id) REFERENCES contracts (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT contract_clauses_amendment_fk
        FOREIGN KEY (amendment_id, client_id) REFERENCES contract_amendments (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT contract_clauses_extraction_fk
        FOREIGN KEY (extraction_id, client_id) REFERENCES document_extractions (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT contract_clauses_document_fk
        FOREIGN KEY (document_id, client_id) REFERENCES documents (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT contract_clauses_id_client_unique UNIQUE (id, client_id),
    CONSTRAINT contract_clauses_lineage_version_unique UNIQUE (lineage_id, version),
    CONSTRAINT contract_clauses_version_check CHECK (version >= 1),
    CONSTRAINT contract_clauses_change_kind_check CHECK (change_kind IN ('created', 'superseded', 'corrected')),
    CONSTRAINT contract_clauses_change_reason_check
        CHECK (change_kind = 'created' OR length(btrim(coalesce(change_reason, ''))) > 0),
    CONSTRAINT contract_clauses_type_check
        CHECK (clause_type IN ('fee_rate', 'fixed_fee', 'penalty', 'interest', 'settlement_deadline',
                               'adjustment', 'cancellation', 'termination', 'anticipation_rate',
                               'minimum_charge', 'obligation', 'other')),
    CONSTRAINT contract_clauses_label_check CHECK (length(btrim(label)) > 0),
    CONSTRAINT contract_clauses_unit_check
        CHECK (unit IN ('percent', 'percent_per_day', 'percent_per_month', 'percent_per_year',
                        'currency', 'currency_per_month', 'days', 'business_days', 'months', 'text')),
    -- A unidade determina qual valor existe; valor desconhecido nunca vira zero.
    CONSTRAINT contract_clauses_value_check
        CHECK (
            (unit LIKE 'percent%' AND value_rate IS NOT NULL AND value_rate >= 0
                 AND value_amount IS NULL AND value_quantity IS NULL)
            OR (unit LIKE 'currency%' AND value_amount IS NOT NULL AND value_amount >= 0
                 AND value_currency IS NOT NULL AND value_rate IS NULL AND value_quantity IS NULL)
            OR (unit IN ('days', 'business_days', 'months') AND value_quantity IS NOT NULL AND value_quantity >= 0
                 AND value_amount IS NULL AND value_rate IS NULL)
            OR (unit = 'text' AND value_amount IS NULL AND value_rate IS NULL AND value_quantity IS NULL
                 AND length(btrim(coalesce(terms, ''))) > 0)
        ),
    CONSTRAINT contract_clauses_currency_check CHECK (value_currency IS NULL OR value_currency ~ '^[A-Z]{3}$'),
    CONSTRAINT contract_clauses_installments_check
        CHECK ((installments_min IS NULL OR installments_min >= 1)
               AND (installments_max IS NULL OR installments_max >= coalesce(installments_min, 1))),
    CONSTRAINT contract_clauses_period_check CHECK (valid_to IS NULL OR valid_to >= valid_from),
    CONSTRAINT contract_clauses_method_check
        CHECK (extraction_method IN ('manual', 'parser', 'ai_assisted')),
    CONSTRAINT contract_clauses_confidence_check
        CHECK (confidence IS NULL OR (confidence >= 0 AND confidence <= 1)),
    CONSTRAINT contract_clauses_validation_status_check
        CHECK (validation_status IN ('pending', 'validated', 'rejected')),
    CONSTRAINT contract_clauses_validation_check
        CHECK ((validation_status = 'pending' AND validated_at IS NULL)
               OR (validation_status <> 'pending' AND validated_by IS NOT NULL AND validated_at IS NOT NULL)),
    CONSTRAINT contract_clauses_replaced_check
        CHECK ((replaced_at IS NULL) = (replaced_by_id IS NULL)),
    -- Sobreposição recusada: para o mesmo contrato, tipo e critério, só uma versão em vigor por data.
    CONSTRAINT contract_clauses_no_overlap
        EXCLUDE USING gist (
            contract_id WITH =,
            clause_type WITH =,
            modality WITH =,
            brand WITH =,
            (coalesce(installments_min, 0)) WITH =,
            (coalesce(installments_max, 0)) WITH =,
            daterange(valid_from, valid_to, '[]') WITH &&
        ) WHERE (replaced_at IS NULL AND validation_status <> 'rejected')
);

CREATE INDEX contract_clauses_contract_idx ON contract_clauses (contract_id, clause_type, valid_from);
CREATE INDEX contract_clauses_lineage_idx ON contract_clauses (lineage_id, version);
CREATE INDEX contract_clauses_extraction_idx ON contract_clauses (extraction_id) WHERE extraction_id IS NOT NULL;

CREATE TRIGGER contract_clauses_set_updated_at BEFORE UPDATE ON contract_clauses
    FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE contract_clauses ENABLE ROW LEVEL SECURITY;
ALTER TABLE contract_clauses FORCE ROW LEVEL SECURITY;

CREATE POLICY contract_clauses_scope ON contract_clauses
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

-- O conteúdo de uma versão não muda: a aplicação só pode encerrar a vigência, registrar a validação
-- e marcar a substituição.
REVOKE UPDATE, DELETE, TRUNCATE ON contract_clauses FROM hermes_app;
GRANT UPDATE (valid_to, validation_status, validated_by, validated_at, validation_note,
              replaced_at, replaced_by_id, updated_at)
    ON contract_clauses TO hermes_app;

-- Dependências: quem usou uma versão de cláusula como fundamento (achado de auditoria, taxa esperada...)
-- registra o uso aqui. Quando a cláusula muda, os usos são marcados como desatualizados (BR-075).
CREATE TABLE contract_clause_usages (
    id                    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id             UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    clause_id             UUID NOT NULL,
    entity_type           TEXT NOT NULL,
    entity_id             TEXT NOT NULL,
    used_for_date         DATE,
    note                  TEXT,
    registered_by         UUID REFERENCES users(id) ON DELETE SET NULL,
    registered_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    stale                 BOOLEAN NOT NULL DEFAULT false,
    stale_at              TIMESTAMPTZ,
    stale_reason          TEXT,
    stale_cause_clause_id UUID REFERENCES contract_clauses(id) ON DELETE RESTRICT,
    resolved_at           TIMESTAMPTZ,
    resolved_by           UUID REFERENCES users(id) ON DELETE SET NULL,
    resolution_note       TEXT,
    CONSTRAINT contract_clause_usages_clause_fk
        FOREIGN KEY (clause_id, client_id) REFERENCES contract_clauses (id, client_id) ON DELETE RESTRICT,
    CONSTRAINT contract_clause_usages_unique UNIQUE (clause_id, entity_type, entity_id),
    CONSTRAINT contract_clause_usages_entity_check
        CHECK (length(btrim(entity_type)) > 0 AND length(btrim(entity_id)) > 0),
    CONSTRAINT contract_clause_usages_stale_check
        CHECK ((NOT stale AND stale_at IS NULL) OR (stale AND stale_at IS NOT NULL AND stale_reason IS NOT NULL))
);

CREATE INDEX contract_clause_usages_entity_idx ON contract_clause_usages (client_id, entity_type, entity_id);
CREATE INDEX contract_clause_usages_stale_idx ON contract_clause_usages (client_id, stale) WHERE stale AND resolved_at IS NULL;

ALTER TABLE contract_clause_usages ENABLE ROW LEVEL SECURITY;
ALTER TABLE contract_clause_usages FORCE ROW LEVEL SECURITY;

CREATE POLICY contract_clause_usages_scope ON contract_clause_usages
    USING (app_client_scope_allows(client_id))
    WITH CHECK (app_client_scope_allows(client_id));

REVOKE DELETE, TRUNCATE ON contract_clause_usages FROM hermes_app;
