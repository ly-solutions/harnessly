-- compat: previous
-- Old samples keep serving the existing machine cards. The device feed only
-- publishes samples recorded under the current owner's own session and keys.
ALTER TABLE machine_cards ADD COLUMN usage_owner_id TEXT;
