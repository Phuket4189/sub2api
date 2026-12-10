#!/bin/sh
set -eu
# Only the postgres bootstrap role can create roles. The app owns this one DB.
psql --set=ON_ERROR_STOP=1 --username="$POSTGRES_USER" --dbname=accountdesk <<'SQL'
\set pw `cat /run/secrets/app_password`
CREATE ROLE accountdesk LOGIN PASSWORD :'pw' NOSUPERUSER NOCREATEROLE NOCREATEDB NOREPLICATION;
ALTER DATABASE accountdesk OWNER TO accountdesk;
REVOKE ALL ON DATABASE accountdesk FROM PUBLIC;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
ALTER SCHEMA public OWNER TO accountdesk;
SQL
