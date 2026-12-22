DROP TABLE IF EXISTS ai_proposals;
DROP TABLE IF EXISTS ai_runs;
DROP TABLE IF EXISTS ai_consents;

DROP FUNCTION IF EXISTS ai_proposals_protect();
DROP FUNCTION IF EXISTS ai_runs_protect();
DROP FUNCTION IF EXISTS ai_consents_protect();

DELETE FROM instance_settings
 WHERE key IN ('ai.max_output_tokens', 'ai.request_timeout_seconds', 'ai.monthly_token_budget',
               'ai.price_input_usd_per_mtok', 'ai.price_output_usd_per_mtok');

DELETE FROM role_permissions
 WHERE permission_id IN (SELECT id FROM permissions WHERE key IN ('ai.read', 'ai.use', 'ai.review', 'ai.consent'));
DELETE FROM permissions WHERE key IN ('ai.read', 'ai.use', 'ai.review', 'ai.consent');
