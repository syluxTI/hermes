DROP TRIGGER IF EXISTS cookie_consents_guard ON cookie_consents;
DROP TRIGGER IF EXISTS legal_acceptances_immutable ON legal_acceptances;
DROP TRIGGER IF EXISTS legal_documents_guard ON legal_documents;
DROP TRIGGER IF EXISTS legal_documents_seal ON legal_documents;

DROP TABLE IF EXISTS cookie_consents;
DROP TABLE IF EXISTS legal_acceptances;
DROP TABLE IF EXISTS legal_documents;

DROP FUNCTION IF EXISTS cookie_consents_guard();
DROP FUNCTION IF EXISTS legal_documents_guard();
DROP FUNCTION IF EXISTS legal_documents_seal();

DELETE FROM role_permissions WHERE permission_id IN (
    SELECT id FROM permissions WHERE key IN ('legal.publish', 'legal.read'));
DELETE FROM permissions WHERE key IN ('legal.publish', 'legal.read');
