-- Pause-hold key (decision 0134): the key of the hold that paused this run.
-- Any state write that takes the run out of paused clears it.
ALTER TABLE instances ADD COLUMN pause_hold TEXT;

CREATE TRIGGER instances_clear_pause_hold
AFTER UPDATE OF state ON instances
WHEN NEW.state <> 'paused' AND NEW.pause_hold IS NOT NULL
BEGIN
    UPDATE instances SET pause_hold = NULL WHERE id = NEW.id;
END;
