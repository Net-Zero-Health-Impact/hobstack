-- Combined cards: the sources stay as history (no FK, cards are not deleted individually).
ALTER TABLE brainstorm_cards ADD COLUMN source_a INTEGER;
ALTER TABLE brainstorm_cards ADD COLUMN source_b INTEGER;
ALTER TABLE brainstorm_cards ADD COLUMN edited INTEGER NOT NULL DEFAULT 0;
