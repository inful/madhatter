-- Repair the cover links that migration 000003 destroyed.
--
-- Migration 000003 rebuilt rota_assignments by copying the rows into
-- the new table first and dropping the old table afterwards. With
-- foreign keys enabled - the app's DSN sets foreign_keys(1) - the
-- DROP TABLE performs an implicit DELETE FROM, and the new table's
-- self-referencing foreign key (ON DELETE SET NULL) fired against
-- the rows that had already been copied: every cover lost the
-- assignment it covers. The rota engine could no longer find the
-- cover of a leave, the reconciler lost it and the calendar's
-- "covered" badge went with it.
--
-- The links are restored from the date: a cover and the assignment
-- it covers share a date, and UNIQUE(date, is_cover) allows exactly
-- one original per date. A cover whose original is gone - the
-- original was deleted, which sets the link to NULL - has no
-- original left for its date and stays unlinked.

UPDATE rota_assignments
SET original_assignment_id = (
    SELECT original.id
    FROM rota_assignments AS original
    WHERE original.date = rota_assignments.date
      AND original.is_cover = 0
)
WHERE is_cover = 1
  AND original_assignment_id IS NULL;
