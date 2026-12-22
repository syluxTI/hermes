-- Depois da autorização o dossiê da contestação está congelado por hash (BR-094). O serviço já recusa
-- alterações, mas faltava a defesa no banco: a partir da autorização não entra achado novo, nenhum é
-- apagado, e o valor reclamado e o achado de cada linha não mudam. O valor recuperado e a retirada
-- lógica continuam livres, porque fazem parte do acompanhamento posterior ao envio.
CREATE OR REPLACE FUNCTION dispute_findings_freeze() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    target UUID;
    frozen BOOLEAN;
BEGIN
    IF TG_OP = 'DELETE' THEN
        target := OLD.dispute_id;
    ELSE
        target := NEW.dispute_id;
    END IF;
    IF TG_OP = 'UPDATE'
       AND NEW.claimed_amount = OLD.claimed_amount
       AND NEW.audit_finding_id = OLD.audit_finding_id
       AND NEW.dispute_id = OLD.dispute_id THEN
        RETURN NEW;
    END IF;
    SELECT d.authorized_at IS NOT NULL INTO frozen FROM disputes d WHERE d.id = target;
    IF COALESCE(frozen, FALSE) THEN
        RAISE EXCEPTION 'os achados de uma contestação autorizada não podem ser alterados'
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER dispute_findings_freeze
    BEFORE INSERT OR UPDATE OR DELETE ON dispute_findings
    FOR EACH ROW EXECUTE FUNCTION dispute_findings_freeze();

-- Eventos gravados na mesma transação têm o mesmo instante (now() é o início da transação): sem uma
-- sequência, a ordem do histórico dentro do instante dependia do UUID aleatório.
ALTER TABLE dispute_events ADD COLUMN seq BIGINT GENERATED ALWAYS AS IDENTITY;
ALTER TABLE dispute_recoveries ADD COLUMN seq BIGINT GENERATED ALWAYS AS IDENTITY;
ALTER TABLE audit_finding_history ADD COLUMN seq BIGINT GENERATED ALWAYS AS IDENTITY;
ALTER TABLE leakage_events ADD COLUMN seq BIGINT GENERATED ALWAYS AS IDENTITY;
ALTER TABLE reconciliation_events ADD COLUMN seq BIGINT GENERATED ALWAYS AS IDENTITY;
ALTER TABLE tax_rule_history ADD COLUMN seq BIGINT GENERATED ALWAYS AS IDENTITY;
