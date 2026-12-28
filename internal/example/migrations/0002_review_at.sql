-- When to look at a resource again, in Unix milliseconds. NULL: no time set.
ALTER TABLE resources ADD COLUMN review_at INTEGER;
