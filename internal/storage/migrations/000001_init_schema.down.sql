-- Rollback NeoPush v1 Core Schema

DROP FUNCTION IF EXISTS drop_expired_partitions(TEXT, INT);
DROP FUNCTION IF EXISTS ensure_partitions_ahead(INT);

DROP TABLE IF EXISTS task_funnel_stats CASCADE;
DROP FUNCTION IF EXISTS create_delivery_logs_partition(DATE);
DROP TABLE IF EXISTS delivery_logs CASCADE;

DROP FUNCTION IF EXISTS create_user_inbox_partition(DATE);
DROP TABLE IF EXISTS user_inbox CASCADE;
DROP TABLE IF EXISTS user_seq CASCADE;

DROP TABLE IF EXISTS topic_subscriptions CASCADE;
DROP TABLE IF EXISTS push_task_timezone_runs CASCADE;
DROP TABLE IF EXISTS push_tasks CASCADE;
DROP TABLE IF EXISTS templates CASCADE;
DROP TABLE IF EXISTS devices CASCADE;
DROP TABLE IF EXISTS apps CASCADE;
