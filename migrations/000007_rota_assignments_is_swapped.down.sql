-- The column is dropped in place. The old script rebuilt the table
-- and dropped the original, which cascaded: the implicit "DELETE
-- FROM" that DROP TABLE performs with foreign keys enabled deleted
-- every hat_swaps row, because the swaps reference the assignments
-- with ON DELETE CASCADE. SQLite has supported DROP COLUMN since
-- 3.35, and is_swapped is neither indexed nor named in a constraint
-- or a trigger.

ALTER TABLE rota_assignments DROP COLUMN is_swapped;
