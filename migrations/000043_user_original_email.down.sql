-- The address a login account had before it moved onto the member's
-- address goes; the pending list shows the account's address only.
ALTER TABLE users DROP COLUMN original_email;
