ALTER TABLE users DROP COLUMN IF EXISTS email_opt_out;

DROP POLICY IF EXISTS email_messages_scope ON email_messages;
DROP TABLE IF EXISTS email_messages;
