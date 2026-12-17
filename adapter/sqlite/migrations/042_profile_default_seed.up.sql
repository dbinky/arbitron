-- Bundled default profiles: a per-alias record of which bundled aliases have
-- been offered to this database (decisions 0068-0071, 0073). `source` says
-- what the enqueuer put in profile_seed_pending for that alias: 'bundled',
-- 'config', or nothing (''). `config_json` holds this boot's first config
-- candidate for the alias, serialized as profile_seed_pending.profile_json,
-- or NULL when the boot's config does not define it.
CREATE TABLE profile_default_seed (
    alias       TEXT PRIMARY KEY,
    offered_at  TEXT NOT NULL,
    source      TEXT NOT NULL DEFAULT '' CHECK (source IN ('', 'bundled', 'config')),
    config_json TEXT
);

-- A deleted default stays deleted (decision 0071): removing a profile of a
-- recorded default alias drops its pending seed, so the seed retry cannot
-- recreate it. A config-only alias (no record row) keeps its pending seed, as
-- before. Atomic with every delete path, like profiles_revision_floor_on_delete.
CREATE TRIGGER profiles_clear_seed_on_delete
AFTER DELETE ON profiles
BEGIN
    DELETE FROM profile_seed_pending WHERE alias = OLD.alias
        AND EXISTS (SELECT 1 FROM profile_default_seed WHERE alias = OLD.alias);
END;

-- Upgraded databases (marker present) have already been offered the legacy
-- stock defaults that were stored; record exactly those as offered with an
-- empty source, so a stored default is never re-offered while a legacy
-- default deleted before this release is offered once again (decision 0073).
-- A fresh database records nothing: every bundled alias is offered at first
-- boot, and `rescue`/`toil` (new in this release) are offered on upgrade too.
INSERT INTO profile_default_seed (alias, offered_at, source, config_json)
SELECT alias, strftime('%Y-%m-%dT%H:%M:%SZ', 'now'), '', NULL
FROM profiles
WHERE EXISTS (SELECT 1 FROM profile_seed_state)
  AND alias IN ('default-chat', 'default-agent', 'assessor', 'interviewer',
               'planner', 'reviewer', 'coder');
