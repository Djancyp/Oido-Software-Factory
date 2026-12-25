-- Release lifecycle (OSF-127, board.md ADR-B09): merged != deployed != QA'd.
--
-- on_merge: the column a merged PR moves its task to when the project closes
-- issues later than merge. At most one per project; it is a work-in-flight
-- column (active), never done: done is what closes the issue.
ALTER TABLE board_statuses ADD COLUMN on_merge BOOLEAN NOT NULL DEFAULT false,
    ADD CONSTRAINT board_statuses_on_merge_active CHECK (NOT on_merge OR category = 'active');
CREATE UNIQUE INDEX board_statuses_on_merge_one ON board_statuses(project_id) WHERE on_merge;

-- close_on: what closes the linked GitHub issue.
--   merge  : a merged PR moves the task to the first done column (the old
--            behaviour; existing projects keep it).
--   deploy : a merged PR moves it to the on_merge column; the issue closes
--            when the task reaches a done column (Released).
--   manual : like deploy; only a person moves it on.
ALTER TABLE projects ADD COLUMN close_on TEXT NOT NULL DEFAULT 'merge'
    CHECK (close_on IN ('merge', 'deploy', 'manual'));
