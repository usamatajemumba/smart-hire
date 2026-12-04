DROP INDEX IF EXISTS uq_candidates_user;
ALTER TABLE candidates DROP COLUMN IF EXISTS user_id;
