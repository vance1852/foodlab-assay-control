-- Chain of custody extension: record how the samples reached the laboratory.
-- Existing rows are backfilled as walk-in intake, which matches the paper forms
-- that were in use before the channel became mandatory.

ALTER TABLE assay_requests ADD COLUMN intake_channel TEXT NOT NULL DEFAULT 'walk_in';

UPDATE assay_requests SET intake_channel = 'walk_in' WHERE intake_channel = '';

CREATE INDEX idx_requests_channel ON assay_requests(laboratory_id, intake_channel, received_at);
