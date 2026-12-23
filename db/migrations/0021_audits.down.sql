DROP TABLE IF EXISTS audit_finding_history;
DROP TABLE IF EXISTS audit_evidences;
DROP FUNCTION IF EXISTS audit_evidences_protect();
DROP TABLE IF EXISTS audit_findings;
DROP FUNCTION IF EXISTS audit_findings_guard();
DROP FUNCTION IF EXISTS audit_finding_has_documentary_evidence(UUID);
DROP TABLE IF EXISTS audits;
DROP SEQUENCE IF EXISTS audits_code_seq;

DELETE FROM instance_settings WHERE key = 'audits.amount_tolerance';
DELETE FROM role_permissions WHERE permission_id IN (SELECT id FROM permissions WHERE key IN ('fees.read', 'leakage.read'));
DELETE FROM permissions WHERE key IN ('fees.read', 'leakage.read');
