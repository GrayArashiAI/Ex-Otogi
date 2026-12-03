-- +goose Up
-- A sticker has one description, which an operator rewrites in place
-- (EXO-83): an operator's note replaces the summary it covered, and the
-- summary of a sticker without one stays as its description.
UPDATE stickers SET summary = note WHERE note != '';
ALTER TABLE stickers DROP COLUMN note;
ALTER TABLE stickers RENAME COLUMN summary TO description;
