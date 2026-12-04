-- Link each candidate profile to the auth-service account that owns it.
-- Nullable: profiles created before auth existed (Week 1) have no owner;
-- recruiters can still read them, nobody can edit them.
ALTER TABLE candidates ADD COLUMN user_id UUID;

-- One active profile per account.
CREATE UNIQUE INDEX uq_candidates_user ON candidates (user_id)
    WHERE deleted_at IS NULL AND user_id IS NOT NULL;
