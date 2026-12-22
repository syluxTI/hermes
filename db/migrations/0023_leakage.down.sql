DROP TABLE IF EXISTS leakage_events;
DROP TABLE IF EXISTS leakage_signals;
DROP TABLE IF EXISTS leakage_finding_records;
DROP TABLE IF EXISTS leakage_findings;
DROP TABLE IF EXISTS leakage_runs;

DELETE FROM instance_settings
 WHERE key IN ('leakage.receipt_grace_days', 'leakage.recurrence_min_months', 'leakage.amount_tolerance');
