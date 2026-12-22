DELETE FROM instance_settings
WHERE key IN ('ingestion.ocr_min_confidence', 'ingestion.identity_tolerance', 'ingestion.preview_rows', 'reports.expiration_days');

DELETE FROM role_permissions WHERE permission_id IN (SELECT id FROM permissions WHERE key = 'notifications.read');
DELETE FROM permissions WHERE key = 'notifications.read';

DROP TABLE IF EXISTS reports;
