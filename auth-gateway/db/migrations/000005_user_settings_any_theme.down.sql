ALTER TABLE user_settings DROP CONSTRAINT user_settings_theme_check;
UPDATE user_settings SET theme = 'system' WHERE theme NOT IN ('system', 'light', 'dark');
ALTER TABLE user_settings ADD CONSTRAINT user_settings_theme_check
    CHECK (theme IN ('system', 'light', 'dark'));
