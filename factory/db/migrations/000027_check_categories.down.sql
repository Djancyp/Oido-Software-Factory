ALTER TABLE projects DROP COLUMN IF EXISTS check_categories;
DELETE FROM pr_checks WHERE name <> '';
ALTER TABLE pr_checks DROP CONSTRAINT pr_checks_pkey;
ALTER TABLE pr_checks ADD PRIMARY KEY (github_repo_id, pr_number, app);
ALTER TABLE pr_checks DROP COLUMN name, DROP COLUMN category, DROP COLUMN url;
