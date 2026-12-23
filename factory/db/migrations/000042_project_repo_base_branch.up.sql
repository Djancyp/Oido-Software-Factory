-- Branch agent PRs target in this repo (OSF-103). NULL = the repo's default
-- branch, so existing rows keep today's behavior.
ALTER TABLE project_repos ADD COLUMN base_branch TEXT;
