-- detached agent ("on the bench"): no boss and not linked to the user either.
-- It only makes sense when parent_id is NULL; it does not work until you link it.
ALTER TABLE agents ADD COLUMN detached INTEGER NOT NULL DEFAULT 0;
