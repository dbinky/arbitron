-- The pause_hold column is retained (see README.md: column additions are
-- forward-only).
DROP TRIGGER IF EXISTS instances_clear_pause_hold;
