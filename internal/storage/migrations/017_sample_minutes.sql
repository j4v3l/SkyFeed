-- One bit per UTC minute with at least one accepted snapshot. Existing hours
-- are NULL because older versions did not measure sample coverage.
ALTER TABLE report_rollups ADD COLUMN sample_minutes INTEGER
    CHECK (sample_minutes BETWEEN 0 AND 1152921504606846975);
