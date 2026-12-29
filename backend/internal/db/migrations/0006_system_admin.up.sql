-- Explicit instance-level system administrator flag on users (decoupled from workspace ownership).

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS is_system_admin BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE users
SET is_system_admin = TRUE
WHERE id = COALESCE(
    (
        SELECT wm.user_id
        FROM workspace_members wm
        JOIN users u ON u.id = wm.user_id
        WHERE wm.role = 'owner'
        ORDER BY u.is_active DESC, wm.joined_at ASC, u.created_at ASC, u.id ASC
        LIMIT 1
    ),
    (
        SELECT u.id
        FROM users u
        ORDER BY u.is_active DESC, u.created_at ASC, u.id ASC
        LIMIT 1
    )
)
AND NOT EXISTS (
    SELECT 1 FROM users WHERE is_system_admin = TRUE
);
