-- The API Portal adds this column to a SQLite database itself at startup (src/db/sqliteAddedColumns.js).
-- subscriptions.display_name: the optional name a subscriber gives a subscription.
ALTER TABLE subscriptions ADD COLUMN display_name VARCHAR(255);
