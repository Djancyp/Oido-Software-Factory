-- Shadow-mode TypeSafe check of a refine hand-back (OSF-119). Same lease and
-- backoff pattern as triage_jobs; nothing reads the result yet.

-- One pending check per task; holds the refinement as handed back, so a
-- later re-refine can't change what is judged. 'infinity' = gave up.
CREATE TABLE refine_check_jobs (
    task_id       UUID PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    spec          TEXT NOT NULL,
    acceptance    TEXT[] NOT NULL DEFAULT '{}',
    attempts      INT NOT NULL DEFAULT 0,
    next_attempt  TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_error    TEXT
);
CREATE INDEX refine_check_jobs_due_idx ON refine_check_jobs(next_attempt);

-- Every answered check: exact request/response and the three probabilities.
CREATE TABLE refine_check_runs (
    id                    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id            UUID NOT NULL,
    task_id               UUID NOT NULL,
    model                 TEXT NOT NULL,
    request               JSONB NOT NULL,
    response              JSONB NOT NULL,
    spec_addresses_ticket DOUBLE PRECISION NOT NULL,
    acceptance_observable DOUBLE PRECISION NOT NULL,
    no_scope_creep        DOUBLE PRECISION NOT NULL,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (project_id, task_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE
);
CREATE INDEX refine_check_runs_task_idx ON refine_check_runs(task_id, created_at DESC);
