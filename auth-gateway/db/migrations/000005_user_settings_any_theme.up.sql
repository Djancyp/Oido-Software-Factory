-- Theme is now a dashboard theme slug (the storefront owns the list, e.g.
-- 'tokyo-night'); 'system' stays the default look. Only the shape is checked here.
ALTER TABLE user_settings DROP CONSTRAINT user_settings_theme_check;
UPDATE user_settings SET theme = 'system' WHERE theme IN ('light', 'dark');
ALTER TABLE user_settings ADD CONSTRAINT user_settings_theme_check
    CHECK (theme ~ '^[a-z0-9][a-z0-9-]{0,39}$');
