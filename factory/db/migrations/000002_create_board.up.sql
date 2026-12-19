-- Project board (docs/architecture/board.md). Every child row carries
-- project_id and composite FKs keep statuses, tasks and tags inside one project.

-- Short key for task ids (OSF-42). Backfill mirrors board.ProjectKey: initials
-- of 2+ words, else the first 3 chars; leading digits dropped; else 'PRJ'.
ALTER TABLE projects
    ADD COLUMN key TEXT NOT NULL DEFAULT 'PRJ' CHECK (key ~ '^[A-Z][A-Z0-9]{1,9}$'),
    ADD COLUMN next_task_number INT NOT NULL DEFAULT 1;

UPDATE projects p SET key = CASE WHEN k.key ~ '^[A-Z][A-Z0-9]{1,9}$' THEN k.key ELSE 'PRJ' END
FROM (
    SELECT id, (
        SELECT left(regexp_replace(
                   CASE WHEN count(*) >= 2 THEN string_agg(left(w, 1), '' ORDER BY ord)
                        ELSE left(max(w), 3) END,
                   '^[0-9]+', ''), 10)
        FROM regexp_split_to_table(upper(name), '[^A-Z0-9]+') WITH ORDINALITY AS t(w, ord)
        WHERE w <> ''
    ) AS key
    FROM projects
) k
WHERE k.id = p.id;

ALTER TABLE projects ALTER COLUMN key DROP DEFAULT;

CREATE TYPE status_category AS ENUM ('todo', 'active', 'done');
-- declared in sort order: ORDER BY priority = most urgent first
CREATE TYPE task_priority   AS ENUM ('urgent', 'high', 'normal', 'low', 'none');

-- position: fractional index (board.KeyBetween); "C" collation = byte order.
CREATE TABLE board_statuses (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id  UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 50),
    color       TEXT NOT NULL CHECK (color ~ '^#[0-9a-f]{6}$'),
    category    status_category NOT NULL,
    wip_limit   INT CHECK (wip_limit > 0),
    position    TEXT COLLATE "C" NOT NULL,
    UNIQUE (project_id, name),
    UNIQUE (project_id, position),
    UNIQUE (project_id, id)
);

CREATE TABLE tasks (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id    UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    number        INT  NOT NULL,
    status_id     UUID NOT NULL,
    position      TEXT COLLATE "C" NOT NULL,
    title         TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 500),
    description   TEXT NOT NULL DEFAULT '' CHECK (length(description) <= 100000),
    priority      task_priority NOT NULL DEFAULT 'none',
    start_at      DATE,
    due_at        DATE CHECK (due_at >= start_at),
    estimate_min  INT CHECK (estimate_min > 0),
    archived_at   TIMESTAMPTZ,
    completed_at  TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (project_id, number),
    UNIQUE (status_id, position),
    UNIQUE (project_id, id),
    -- RESTRICT: a status holding tasks can't be deleted (API → 409)
    FOREIGN KEY (project_id, status_id) REFERENCES board_statuses(project_id, id) ON DELETE RESTRICT
);
CREATE INDEX tasks_board_idx ON tasks(project_id, status_id, position) WHERE archived_at IS NULL;

CREATE TABLE tags (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id  UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 30),
    color       TEXT NOT NULL CHECK (color ~ '^#[0-9a-f]{6}$'),
    UNIQUE (project_id, name),
    UNIQUE (project_id, id)
);

CREATE TABLE task_tags (
    project_id  UUID NOT NULL,
    task_id     UUID NOT NULL,
    tag_id      UUID NOT NULL,
    PRIMARY KEY (task_id, tag_id),
    FOREIGN KEY (project_id, task_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, tag_id)  REFERENCES tags(project_id, id)  ON DELETE CASCADE
);
CREATE INDEX task_tags_tag_idx ON task_tags(tag_id);

-- Existing projects get the default workflow (same as SeedStatuses).
INSERT INTO board_statuses (project_id, name, color, category, position)
SELECT p.id, s.name, s.color, s.category::status_category, s.position
FROM projects p
CROSS JOIN (VALUES
    ('To do',       '#87909e', 'todo',   'a1'),
    ('In progress', '#5b8def', 'active', 'a2'),
    ('Review',      '#f59e0b', 'active', 'a3'),
    ('Done',        '#22c55e', 'done',   'a4')
) AS s(name, color, category, position);
