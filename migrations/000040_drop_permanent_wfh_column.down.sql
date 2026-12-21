-- The permanent-WFH flag is stored again.
--
-- The column comes back for the down-migration: a database rolled
-- back to the previous version reads the flag from here. The value is
-- rebuilt from the recurring days, which is what the flag means.
ALTER TABLE team_members ADD COLUMN is_permanent_wfh INTEGER NOT NULL DEFAULT 0;

UPDATE team_members
SET is_permanent_wfh = CASE
	WHEN recurring_wfh_monday = 1
	 AND recurring_wfh_tuesday = 1
	 AND recurring_wfh_wednesday = 1
	 AND recurring_wfh_thursday = 1
	 AND recurring_wfh_friday = 1 THEN 1
	ELSE 0
END;
