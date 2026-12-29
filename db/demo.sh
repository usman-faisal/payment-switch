#!/bin/sh
set -eu
psql -v ON_ERROR_STOP=1 -v secret="$WEBHOOK_SECRET" -U "$POSTGRES_USER" -d "$POSTGRES_DB" <<'SQL'
insert into payments.merchants (id, webhook_url, webhook_secret)
values ('demo', 'http://simulator:8090/webhooks', :'secret');
SQL
