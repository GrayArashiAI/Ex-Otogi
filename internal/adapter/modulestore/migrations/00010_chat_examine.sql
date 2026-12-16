-- +goose Up
-- The chat module's media.examine setting is gone: media is looked at with
-- examine_media without it, and settings are read strictly.
--
-- module_settings is append-only, and this, like 00009, rewrites revisions
-- already saved: every revision of the chat module loses media.examine from
-- its profiles, so that one restored in the panel or by otogi settings
-- revert can be read. A revision's by and at stay as they were.
--
-- Profile order holds because the aggregate reads a subquery ordered by the
-- array index (json_each's key); json() keeps each profile an object.
UPDATE module_settings
SET settings = json_set(settings, '$.profiles', (
    SELECT json_group_array(json(profile))
    FROM (
        SELECT json_remove(value, '$.media.examine') AS profile
        FROM json_each(module_settings.settings, '$.profiles')
        ORDER BY key)))
WHERE module = 'chat' AND json_type(settings, '$.profiles') = 'array';

