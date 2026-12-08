-- Only reports published by the version-aware hub retire a previous physical card.
ALTER TABLE dot_messages ADD COLUMN case_version INTEGER;
ALTER TABLE dot_messages ADD COLUMN case_retired INTEGER;
