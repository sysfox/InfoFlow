-- Rollback explicit system administrator flag on users

ALTER TABLE users
    DROP COLUMN IF EXISTS is_system_admin;
