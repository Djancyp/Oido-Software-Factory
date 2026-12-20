-- Refinement results and the policy gate (docs/architecture/pipeline.md step 3).
CREATE TYPE blast_radius AS ENUM ('low', 'medium', 'high');
ALTER TABLE tasks
    ADD COLUMN blast_radius blast_radius,                  -- NULL = not refined
    ADD COLUMN touches TEXT[] NOT NULL DEFAULT '{}',        -- path prefixes the work changes
    ADD COLUMN refined_at TIMESTAMPTZ,
    ADD COLUMN approval_required BOOLEAN NOT NULL DEFAULT false, -- policy result at refine time
    ADD COLUMN approved_at TIMESTAMPTZ,
    ADD COLUMN approved_by UUID REFERENCES users(id) ON DELETE SET NULL;

-- Owner setting: a refined task touching one of these needs a person's OK.
ALTER TABLE projects ADD COLUMN protected_paths TEXT[] NOT NULL DEFAULT '{}';

-- Blockers a refiner names and the parts it splits off are real edges
-- (a wrong one only delays work; people remove it like any other).
ALTER TABLE task_dependencies DROP CONSTRAINT task_dependencies_source_check;
ALTER TABLE task_dependencies ADD CONSTRAINT task_dependencies_source_check
    CHECK (source IN ('user', 'github', 'triage', 'agent'));
