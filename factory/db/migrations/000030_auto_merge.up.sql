-- Auto-merge (OSF-30, pipeline.md ADR-P05): per-project opt-in, off by
-- default. The factory merges a task's PR when every criterion holds; the
-- owner sets them here.
CREATE TYPE merge_method AS ENUM ('merge', 'squash', 'rebase');
ALTER TABLE projects
    ADD COLUMN auto_merge_enabled          BOOL         NOT NULL DEFAULT false,
    ADD COLUMN auto_merge_max_blast        blast_radius NOT NULL DEFAULT 'low',
    ADD COLUMN auto_merge_require_approval BOOL         NOT NULL DEFAULT true,
    ADD COLUMN auto_merge_method           merge_method NOT NULL DEFAULT 'squash';
