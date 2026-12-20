ALTER TABLE agent_tokens DROP COLUMN user_id;
DROP TRIGGER project_owner_member ON projects;
DROP FUNCTION project_owner_member();
DROP TABLE project_members;
