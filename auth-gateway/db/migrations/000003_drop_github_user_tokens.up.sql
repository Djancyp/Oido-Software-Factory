-- User tokens are used only during login to sync installations (auth.md
-- ADR-005); nothing reads them later, so don't keep them at rest.
DROP TABLE github_user_tokens;
