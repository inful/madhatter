-- The repair cannot be undone: the links it restores were destroyed
-- by migration 000003 and nothing kept a record of what they were.
-- Rolling back leaves the repaired links in place.

SELECT 1;
