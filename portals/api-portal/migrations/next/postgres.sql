-- subscriptions.display_name: the optional name a subscriber gives a subscription.
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS display_name VARCHAR(255);
