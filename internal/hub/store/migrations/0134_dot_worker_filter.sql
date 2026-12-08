-- The cheap filter of Metis (HRN-2041): p, the model and what it read, for a run of an event before its sorting.
ALTER TABLE dot_worker_runs ADD COLUMN filter_verdict TEXT;
ALTER TABLE dot_settings ADD COLUMN filter_config TEXT;
