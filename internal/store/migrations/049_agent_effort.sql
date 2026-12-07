-- The effort level claude gets at --effort for each agent's runs; '' = Claude Code's default (no flag).
ALTER TABLE agents ADD COLUMN effort TEXT NOT NULL DEFAULT '';
