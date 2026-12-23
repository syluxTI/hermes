DROP TABLE IF EXISTS instance_credentials;

DELETE FROM role_permissions WHERE permission_id IN (
    SELECT id FROM permissions WHERE key IN ('credentials.read', 'credentials.write'));
DELETE FROM permissions WHERE key IN ('credentials.read', 'credentials.write');
