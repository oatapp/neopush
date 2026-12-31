DROP INDEX IF EXISTS idx_push_tasks_app_source_created_id;

ALTER TABLE push_tasks
    DROP CONSTRAINT IF EXISTS chk_push_tasks_source;

ALTER TABLE push_tasks
    ALTER COLUMN source DROP DEFAULT;

ALTER TABLE push_tasks
    ALTER COLUMN source TYPE VARCHAR(32) USING (
        CASE source
            WHEN 2 THEN 'web'
            WHEN 3 THEN 'system'
            ELSE 'api'
        END
    );

ALTER TABLE push_tasks
    ALTER COLUMN source SET DEFAULT 'api',
    ALTER COLUMN source SET NOT NULL;
