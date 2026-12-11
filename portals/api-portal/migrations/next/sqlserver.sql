-- subscriptions.display_name: the optional name a subscriber gives a subscription.
IF COL_LENGTH(N'dbo.subscriptions', N'display_name') IS NULL
ALTER TABLE dbo.subscriptions ADD display_name NVARCHAR(255) NULL;
