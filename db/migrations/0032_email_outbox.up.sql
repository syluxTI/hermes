CREATE TABLE email_messages (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id       UUID REFERENCES clients(id) ON DELETE SET NULL,
    user_id         UUID REFERENCES users(id) ON DELETE SET NULL,
    template        TEXT NOT NULL,
    recipient       TEXT NOT NULL,
    recipient_name  TEXT NOT NULL DEFAULT '',
    subject         TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'queued',
    provider        TEXT NOT NULL DEFAULT 'brevo',
    provider_id     TEXT,
    failure_type    TEXT,
    failure_detail  TEXT,
    attempts        INT NOT NULL DEFAULT 0,
    entity_type     TEXT,
    entity_id       TEXT,
    idempotency_key TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    sent_at         TIMESTAMPTZ,
    CONSTRAINT email_messages_status_check
        CHECK (status IN ('queued', 'sent', 'failed', 'suppressed')),
    CONSTRAINT email_messages_sent_check
        CHECK ((status = 'sent') = (sent_at IS NOT NULL)),
    CONSTRAINT email_messages_failure_check
        CHECK ((status IN ('failed', 'suppressed')) = (failure_type IS NOT NULL))
);

COMMENT ON TABLE email_messages IS
    'Registro de cada e-mail transacional que a instancia tentou enviar: destinatario, modelo, resultado e identificador do provedor. Nao guarda o corpo: o conteudo e reproduzivel pelo modelo mais a entidade de origem, e guardar texto com dado financeiro duplicaria a exposicao.';

COMMENT ON COLUMN email_messages.idempotency_key IS
    'Chave derivada do fato que originou o e-mail (modelo + entidade + destinatario). O indice unico impede que a repeticao de um job mande o mesmo e-mail duas vezes.';

COMMENT ON COLUMN email_messages.status IS
    'queued: aceito e na fila. sent: provedor aceitou e devolveu identificador. failed: recusado de forma definitiva. suppressed: nao enviado por decisao da propria instancia, como ausencia de chave ou destinatario invalido.';

CREATE UNIQUE INDEX email_messages_idempotency_unique ON email_messages (idempotency_key);
CREATE INDEX email_messages_recipient_idx ON email_messages (recipient, created_at DESC);
CREATE INDEX email_messages_status_idx ON email_messages (status, created_at DESC);
CREATE INDEX email_messages_client_idx ON email_messages (client_id, created_at DESC)
    WHERE client_id IS NOT NULL;

ALTER TABLE email_messages ENABLE ROW LEVEL SECURITY;
ALTER TABLE email_messages FORCE ROW LEVEL SECURITY;

CREATE POLICY email_messages_scope ON email_messages
    USING (
        user_id = app_current_user()
        OR (client_id IS NULL AND app_scope_is_unrestricted())
        OR app_client_scope_allows(client_id)
    )
    WITH CHECK (client_id IS NULL OR app_client_scope_allows(client_id));

ALTER TABLE users
    ADD COLUMN email_opt_out BOOLEAN NOT NULL DEFAULT false;

COMMENT ON COLUMN users.email_opt_out IS
    'Quando verdadeiro, a instancia nao envia e-mail operacional para este usuario. E-mail de seguranca da conta ignora esta marca: a pessoa precisa saber que a senha mudou mesmo tendo dispensado avisos.';
