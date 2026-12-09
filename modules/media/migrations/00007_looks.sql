-- +goose Up
-- What a picture looks like (look.go), so a copy of a kept sticker that is
-- another file is known as the sticker: QQ hands a sticker posted through
-- it back recompressed, as a still of its first frame, or with its EXIF
-- rewritten. A look is taken where the bytes are at hand: when the media is
-- fetched to be described, from its kept original when it is seen again,
-- and when a sticker is kept. It goes with its description, unseen for as
-- long.
CREATE TABLE looks (
    algorithm TEXT    NOT NULL, -- as its description's key
    digest    BLOB    NOT NULL,
    look      BLOB    NOT NULL,
    seen_at   INTEGER NOT NULL, -- unix ms
    PRIMARY KEY (algorithm, digest)
);
CREATE INDEX looks_seen ON looks (seen_at);

-- Set when a sticker is kept; those kept before get theirs when the module
-- starts.
ALTER TABLE stickers ADD COLUMN look BLOB;
