-- Quality stage, static vs dynamic (pipeline.md section 5, ADR-P07): one
-- pr_checks row per check run, keyed by its name; name '' is a whole check
-- suite (apps whose runs the factory doesn't get). category is the default
-- from name keywords; projects.check_categories overrides it by run name.
ALTER TABLE pr_checks
    ADD COLUMN name     TEXT NOT NULL DEFAULT '',
    ADD COLUMN category TEXT NOT NULL DEFAULT 'other' CHECK (category IN ('static', 'dynamic', 'other')),
    ADD COLUMN url      TEXT NOT NULL DEFAULT '';
ALTER TABLE pr_checks DROP CONSTRAINT pr_checks_pkey;
ALTER TABLE pr_checks ADD PRIMARY KEY (github_repo_id, pr_number, app, name);

-- lower-cased check run name → static | dynamic | other (owner setting)
ALTER TABLE projects ADD COLUMN check_categories JSONB NOT NULL DEFAULT '{}'
    CHECK (jsonb_typeof(check_categories) = 'object');
