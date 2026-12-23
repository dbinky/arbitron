-- The per-alias record of which default profiles have been offered to this
-- database. source says what the enqueuer put into profile_seed_pending for
-- the alias: 'bundled', 'config', or nothing ('').
CREATE TABLE profile_default_seed (
    alias      TEXT PRIMARY KEY,
    offered_at TEXT NOT NULL,
    source     TEXT NOT NULL DEFAULT '' CHECK (source IN ('', 'bundled', 'config')),
    config_json TEXT
);

-- Deleting a recorded default profile also drops its pending seed, so a
-- deleted default stays deleted (decision 0071). A config-only alias has no
-- record and keeps today's behaviour.
CREATE TRIGGER profiles_clear_seed_on_delete AFTER DELETE ON profiles
BEGIN
    DELETE FROM profile_seed_pending WHERE alias = OLD.alias
        AND EXISTS (SELECT 1 FROM profile_default_seed WHERE alias = OLD.alias);
END;

-- Upgrade: a database that has already taken its one-time config snapshot
-- keeps every legacy default it still has. Legacy aliases without a profile
-- are left unrecorded and offered once at the next boot.
INSERT INTO profile_default_seed (alias, offered_at, source)
SELECT alias, strftime('%Y-%m-%dT%H:%M:%SZ', 'now'), ''
FROM profiles
WHERE alias IN (
    'default-chat', 'default-agent', 'assessor', 'interviewer',
    'planner', 'reviewer', 'coder'
)
AND EXISTS (SELECT 1 FROM profile_seed_state);
