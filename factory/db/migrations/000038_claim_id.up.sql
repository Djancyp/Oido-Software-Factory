-- A fencing token: every claim is a new row, so an identity column is a
-- unique id per claim. An old run's calls carry its id and fail (410) once
-- the task was reclaimed, even by the same token.
ALTER TABLE task_claims ADD COLUMN claim_id BIGINT GENERATED ALWAYS AS IDENTITY UNIQUE;
