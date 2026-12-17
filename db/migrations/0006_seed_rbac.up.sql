INSERT INTO permissions (key, module, description) VALUES
    ('clients.read',            'clients',        'Visualizar clientes'),
    ('clients.write',           'clients',        'Criar e editar clientes'),
    ('clients.delete',          'clients',        'Arquivar clientes'),
    ('companies.read',          'companies',      'Visualizar empresas'),
    ('companies.write',         'companies',      'Criar e editar empresas'),
    ('accounts.read',           'accounts',       'Visualizar contas financeiras'),
    ('accounts.write',          'accounts',       'Criar e editar contas financeiras'),
    ('integrations.read',       'integrations',   'Visualizar integrações'),
    ('integrations.connect',    'integrations',   'Conectar e autenticar integrações'),
    ('integrations.sync',       'integrations',   'Disparar sincronizações'),
    ('integrations.write_ops',  'integrations',   'Aprovar operação de escrita externa'),
    ('ingestion.read',          'ingestion',      'Visualizar importações'),
    ('ingestion.import',        'ingestion',      'Importar arquivos'),
    ('ingestion.commit',        'ingestion',      'Promover staging para o núcleo'),
    ('transactions.read',       'transactions',   'Visualizar transações'),
    ('transactions.write',      'transactions',   'Lançar e editar transações'),
    ('reconciliation.read',     'reconciliation', 'Visualizar conciliações'),
    ('reconciliation.run',      'reconciliation', 'Executar conciliação'),
    ('reconciliation.match',    'reconciliation', 'Associar e desassociar registros'),
    ('reconciliation.approve',  'reconciliation', 'Aprovar conciliação revisada'),
    ('audits.read',             'audits',         'Visualizar auditorias'),
    ('audits.run',              'audits',         'Executar motor de auditoria'),
    ('audits.classify',         'audits',         'Classificar achados'),
    ('audits.approve',          'audits',         'Aprovar auditoria'),
    ('disputes.read',           'disputes',       'Visualizar contestações'),
    ('disputes.prepare',        'disputes',       'Preparar contestação'),
    ('disputes.authorize',      'disputes',       'Autorizar envio de contestação'),
    ('documents.read',          'documents',      'Visualizar documentos'),
    ('documents.write',         'documents',      'Enviar e organizar documentos'),
    ('contracts.read',          'contracts',      'Visualizar contratos'),
    ('contracts.write',         'contracts',      'Editar contratos e cláusulas'),
    ('contracts.validate',      'contracts',      'Validar cláusula extraída'),
    ('tax.read',                'tax',            'Consultar inteligência tributária'),
    ('tax.write',               'tax',            'Editar perfil e regras tributárias'),
    ('reports.read',            'reports',        'Visualizar relatórios'),
    ('reports.generate',        'reports',        'Gerar relatórios'),
    ('reports.export',          'reports',        'Exportar dados'),
    ('tasks.read',              'tasks',          'Visualizar tarefas e filas'),
    ('tasks.manage',            'tasks',          'Reprocessar e cancelar tarefas'),
    ('users.read',              'users',          'Visualizar usuários'),
    ('users.manage',            'users',          'Gerenciar usuários e papéis'),
    ('logs.read',               'logs',           'Consultar trilha de auditoria'),
    ('settings.read',           'settings',       'Visualizar configurações'),
    ('settings.write',          'settings',       'Alterar configurações');

INSERT INTO roles (key, name, description, is_system, requires_mfa) VALUES
    ('owner',         'Proprietário',  'Acesso total à instância', true, true),
    ('admin',         'Administrador', 'Configuração, integrações e usuários', true, true),
    ('analyst',       'Analista',      'Operação diária de importação, conciliação e análise', true, false),
    ('auditor',       'Auditor',       'Classificação de achados, aprovação de auditoria e preparo de contestação', true, true),
    ('viewer',        'Leitor',        'Somente leitura', true, false),
    ('client_portal', 'Portal cliente', 'Acesso restrito aos dados do próprio cliente', true, false);

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r CROSS JOIN permissions p WHERE r.key = 'owner';

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r JOIN permissions p ON p.key NOT IN ('disputes.authorize', 'audits.approve')
WHERE r.key = 'admin';

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r JOIN permissions p ON p.key IN (
    'clients.read', 'companies.read', 'accounts.read', 'accounts.write',
    'integrations.read', 'integrations.sync',
    'ingestion.read', 'ingestion.import', 'ingestion.commit',
    'transactions.read', 'transactions.write',
    'reconciliation.read', 'reconciliation.run', 'reconciliation.match',
    'audits.read', 'audits.run',
    'disputes.read',
    'documents.read', 'documents.write',
    'contracts.read', 'tax.read',
    'reports.read', 'reports.generate', 'reports.export',
    'tasks.read'
) WHERE r.key = 'analyst';

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r JOIN permissions p ON p.key IN (
    'clients.read', 'companies.read', 'accounts.read',
    'integrations.read', 'ingestion.read',
    'transactions.read',
    'reconciliation.read', 'reconciliation.approve',
    'audits.read', 'audits.classify', 'audits.approve',
    'disputes.read', 'disputes.prepare',
    'documents.read', 'contracts.read', 'contracts.validate',
    'tax.read', 'reports.read', 'reports.generate', 'logs.read'
) WHERE r.key = 'auditor';

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r JOIN permissions p ON p.key LIKE '%.read'
WHERE r.key = 'viewer';

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id FROM roles r JOIN permissions p ON p.key IN (
    'clients.read', 'companies.read', 'transactions.read',
    'reports.read', 'documents.read'
) WHERE r.key = 'client_portal';
