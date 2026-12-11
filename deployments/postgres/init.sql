-- Creates one database per service (database-per-service, see docs/adr/0002).
-- No other service may read or write another service's database.
--
-- Idempotent: the `postgres-init` Compose job runs it on every `make up`, so a
-- database added in a later week also appears on an existing data volume.
-- (CREATE DATABASE has no IF NOT EXISTS; \gexec runs the generated statement
-- only when the SELECT returns a row.)
SELECT 'CREATE DATABASE smarthire_jobs'
WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'smarthire_jobs')\gexec
SELECT 'CREATE DATABASE smarthire_candidates'
WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'smarthire_candidates')\gexec
SELECT 'CREATE DATABASE smarthire_auth'
WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'smarthire_auth')\gexec
