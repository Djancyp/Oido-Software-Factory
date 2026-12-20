-- Project members (docs/architecture/pipeline.md, ADR-P06). The owner is a
-- member too (trigger below), so every read and board write checks one table;
-- owner-only settings keep checking projects.owner_id.
CREATE TABLE project_members (
    project_id  UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    added_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, user_id)
);
CREATE INDEX project_members_user_idx ON project_members(user_id);

INSERT INTO project_members (project_id, user_id, added_at)
SELECT id, owner_id, created_at FROM projects;

CREATE FUNCTION project_owner_member() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO project_members (project_id, user_id) VALUES (NEW.id, NEW.owner_id);
    RETURN NULL;
END $$;
CREATE TRIGGER project_owner_member AFTER INSERT ON projects
    FOR EACH ROW EXECUTE FUNCTION project_owner_member();

-- A token belongs to the member who minted it; existing ones to the owner.
-- Removing the member revokes it (AgentTokenByHash also requires membership).
ALTER TABLE agent_tokens ADD COLUMN user_id UUID REFERENCES users(id) ON DELETE CASCADE;
UPDATE agent_tokens k SET user_id = p.owner_id FROM projects p WHERE p.id = k.project_id;
ALTER TABLE agent_tokens ALTER COLUMN user_id SET NOT NULL;
CREATE INDEX agent_tokens_user_idx ON agent_tokens(project_id, user_id);
