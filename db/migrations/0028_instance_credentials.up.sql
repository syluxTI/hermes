CREATE TABLE instance_credentials (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    key             TEXT NOT NULL,
    encrypted_value BYTEA,
    key_version     INT NOT NULL DEFAULT 1,
    fingerprint     CHAR(12) NOT NULL,
    expires_at      TIMESTAMPTZ,
    created_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at      TIMESTAMPTZ,
    revoked_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    revoke_reason   TEXT,
    CONSTRAINT instance_credentials_key_check
        CHECK (key ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$'),
    CONSTRAINT instance_credentials_fingerprint_check CHECK (fingerprint ~ '^[0-9a-f]{12}$'),
    CONSTRAINT instance_credentials_value_check
        CHECK ((revoked_at IS NULL) = (encrypted_value IS NOT NULL))
);

COMMENT ON TABLE instance_credentials IS
    'Cofre de credenciais da instancia: chave de dependencia externa cifrada em AES-256-GCM. Tabela global, sem RLS, como instance_settings; a protecao e a permissao credentials.read / credentials.write exigida na rota e o fato de o segredo nunca sair do backend.';

CREATE UNIQUE INDEX instance_credentials_active_unique ON instance_credentials (key)
    WHERE revoked_at IS NULL;
CREATE INDEX instance_credentials_history_idx ON instance_credentials (key, created_at DESC);

INSERT INTO permissions (key, module, description) VALUES
    ('credentials.read',  'credentials', 'Visualizar o cofre de credenciais da instância'),
    ('credentials.write', 'credentials', 'Registrar, rotacionar e revogar credenciais da instância')
ON CONFLICT (key) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id
  FROM roles r
 CROSS JOIN permissions p
 WHERE r.key IN ('owner', 'admin')
   AND p.key IN ('credentials.read', 'credentials.write')
ON CONFLICT DO NOTHING;
