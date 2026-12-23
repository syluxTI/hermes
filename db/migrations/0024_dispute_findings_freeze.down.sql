ALTER TABLE dispute_events DROP COLUMN IF EXISTS seq;
ALTER TABLE dispute_recoveries DROP COLUMN IF EXISTS seq;
ALTER TABLE audit_finding_history DROP COLUMN IF EXISTS seq;
ALTER TABLE leakage_events DROP COLUMN IF EXISTS seq;
ALTER TABLE reconciliation_events DROP COLUMN IF EXISTS seq;
ALTER TABLE tax_rule_history DROP COLUMN IF EXISTS seq;
DROP TRIGGER IF EXISTS dispute_findings_freeze ON dispute_findings;
DROP FUNCTION IF EXISTS dispute_findings_freeze();
