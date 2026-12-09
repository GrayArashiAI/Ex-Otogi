-- +goose Up
-- Reference pictures: pictures operators keep, each with what it shows, for
-- the pictures people send to be told apart by, such as whether one shows
-- the agent herself. Kept through the management plane only.
CREATE TABLE reference_pictures (
    id          INTEGER PRIMARY KEY AUTOINCREMENT, -- never reused
    sha256      BLOB    NOT NULL UNIQUE,
    media_type  TEXT    NOT NULL,
    bytes       BLOB    NOT NULL,
    description TEXT    NOT NULL DEFAULT '',
    added_by    TEXT    NOT NULL,
    added_at    INTEGER NOT NULL  -- unix ms
);
