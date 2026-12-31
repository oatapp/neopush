ALTER TABLE push_tasks
    ALTER COLUMN source DROP DEFAULT;

ALTER TABLE push_tasks
    ALTER COLUMN source TYPE SMALLINT USING (
        CASE LOWER(BTRIM(source))
            WHEN 'web' THEN 2
            WHEN '2' THEN 2
            WHEN 'system' THEN 3
            WHEN '3' THEN 3
            ELSE 1
        END
    );

ALTER TABLE push_tasks
    ALTER COLUMN source SET DEFAULT 1,
    ALTER COLUMN source SET NOT NULL;

ALTER TABLE push_tasks
    DROP CONSTRAINT IF EXISTS chk_push_tasks_source;

ALTER TABLE push_tasks
    ADD CONSTRAINT chk_push_tasks_source CHECK (source IN (1, 2, 3));

CREATE INDEX IF NOT EXISTS idx_push_tasks_app_source_created_id
    ON push_tasks (app_id, source, created_at DESC, task_id DESC);
