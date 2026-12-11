-- A Database's open connections in the minute and the bytes its data
-- takes, both NULL for an App or when its query failed.
ALTER TABLE usage_points ADD COLUMN connections INTEGER;
ALTER TABLE usage_points ADD COLUMN data_bytes INTEGER;
