-- Optional auto-approve of high-blast refinements (OSF-120, pipeline.md ADR-P05).
-- Off by default. A person still approves anything the independent check
-- finds sensitive or unsure, and anything touching protected_paths.
ALTER TABLE projects ADD COLUMN auto_approve BOOLEAN NOT NULL DEFAULT false;

-- The check judges the refinement's touches too: snapshotted with the spec.
ALTER TABLE refine_check_jobs ADD COLUMN touches TEXT[] NOT NULL DEFAULT '{}';
-- NULL on runs made before this question existed.
ALTER TABLE refine_check_runs ADD COLUMN touches_sensitive DOUBLE PRECISION;
