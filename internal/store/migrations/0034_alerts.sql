ALTER TABLE alerts
    ADD COLUMN id bigserial UNIQUE,
    ADD COLUMN severity text NOT NULL DEFAULT 'warning' CHECK (severity IN ('warning','critical'));

ALTER TABLE alerts
    ADD COLUMN occurrences bigint NOT NULL DEFAULT 1,
    ADD COLUMN acknowledged boolean NOT NULL DEFAULT false,
    ADD COLUMN snoozed_until timestamptz;

-- Run in the same row lock as the observation. Old browser actions must
-- never silence a new severity, even when the kind and subject match.
CREATE FUNCTION alert_transition() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.severity <> OLD.severity THEN
        NEW.id := nextval('alerts_id_seq');
        NEW.acknowledged := false;
        NEW.snoozed_until := NULL;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER alert_transition BEFORE UPDATE OF severity ON alerts
FOR EACH ROW EXECUTE FUNCTION alert_transition();

UPDATE alerts SET severity='critical'
WHERE kind IN ('app_update_rolled_back','tunnel_down','test_restore_failed','update_rolled_back','update_rollback_failed','drive_failing');

-- Clear, ClearAllBut and destination removal all resolve by deleting.
CREATE TABLE alert_history (
    id bigint PRIMARY KEY,
    kind text NOT NULL,
    subject text NOT NULL,
    message text NOT NULL,
    raised_at timestamptz NOT NULL,
    resolved_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX alert_resolution ON alert_history (resolved_at DESC);

CREATE FUNCTION alert_resolved() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO alert_history(id,kind,subject,message,raised_at)
    VALUES (OLD.id,OLD.kind,OLD.subject,OLD.message,OLD.raised_at);
    RETURN OLD;
END;
$$;
CREATE TRIGGER alert_resolved AFTER DELETE ON alerts
FOR EACH ROW EXECUTE FUNCTION alert_resolved();
