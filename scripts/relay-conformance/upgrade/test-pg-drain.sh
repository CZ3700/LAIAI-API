#!/bin/sh
# Run inside an unprivileged postgres:16-alpine test container. Always make
# our own socket-only temporary cluster, even if PG* variables are inherited.
set -eu
dir=$(CDPATH="" cd "$(dirname "$0")" && pwd)
work=$(mktemp -d /tmp/drain.XXXXXXXX)
trap 'rm -rf "$work"' EXIT
tool() { env -i PATH="$PATH" LANG=C HOME="$work" "$@"; }
tool initdb -D "$work/data" -U sample --auth-host=reject --auth-local=trust -E UTF8 --no-locale > /dev/null
stop() {
    tool pg_ctl -D "$work/data" -m immediate -w stop > /dev/null || return 1
    rm -rf "$work"
}
tool pg_ctl -D "$work/data" -l "$work/server.log" -w start \
    -o "-c listen_addresses= -c unix_socket_directories=$work -c max_prepared_transactions=2 -c autovacuum=off" > /dev/null
trap stop EXIT
reader=sample
db() { tool psql -X -w -qAt -v ON_ERROR_STOP=1 -h "$work" -U "$reader" -d postgres "$@"; }
db <<'SQL'
CREATE TABLE schema_migrations(version text);
INSERT INTO schema_migrations SELECT lpad(i::text,4,'0')||'_fixture' FROM generate_series(1,26) i;
CREATE TABLE tasks(status text);
CREATE TABLE task_runs(phase text);
CREATE TABLE ledger_holds(status smallint);
CREATE TABLE notify_outbox(status text);
CREATE TABLE task_deliveries(status text);
CREATE TABLE relay_response_jobs(settled boolean);
CREATE TABLE asset_claims(state text);
CREATE TABLE task_asset_refs(released_at timestamptz);
SQL

count=0
clear="tasks_clear=t runs_clear=t holds_clear=t outbox_clear=t deliveries_clear=t responses_clear=t claims_clear=t refs_clear=t tables_clear=t migrator_clear=t prepared_clear=t"
expect() {
    want="$clear"
    code=0
    for field do
        code=3
        if [ "$field" = invalid ]; then
            want=""
        else
            want=$(printf '%s\n' "$want" | sed "s/${field}_clear=t/${field}_clear=f/")
        fi
    done
    actual=0
    db -f "$dir/pg-drain.sql" >"$work/flags" 2>"$work/error" || actual=$?
    if [ "$actual" -ne "$code" ] || [ "$(cat "$work/flags")" != "$want" ]; then
        echo "case $count expected $* exit=$code, got exit=$actual" >&2
        cat "$work/flags" "$work/error" >&2
        exit 1
    fi
    if [ "$code" -ne 0 ]; then grep -q 'no rows returned' "$work/error"; fi
    count=$((count+1))
}
expect invalid
db -c "INSERT INTO schema_migrations VALUES ('0027_key_usage_checkpoints_pg')"
expect
db <<'SQL'
INSERT INTO tasks VALUES ('succeeded'),('failed'),('cancelled');
INSERT INTO task_runs VALUES ('terminal');
INSERT INTO ledger_holds VALUES (1),(2);
INSERT INTO notify_outbox VALUES ('sent'),('dead');
INSERT INTO task_deliveries VALUES ('acknowledged'),('skipped');
INSERT INTO relay_response_jobs VALUES (true);
INSERT INTO asset_claims VALUES ('ready'),('rejected'),('deleted');
INSERT INTO task_asset_refs VALUES (now());
SQL
expect
check() {
    db -c "INSERT INTO $1 VALUES ($2)"
    expect "$3"
    db -c "TRUNCATE $1"
}
check tasks "'queued'" tasks
check tasks "'running'" tasks
check tasks NULL tasks
check task_runs "'confirming'" runs
check task_runs "'cancel_pending'" runs
check ledger_holds 0 holds
check notify_outbox "'pending'" outbox
check task_deliveries "'pending'" deliveries
check task_deliveries "'sending'" deliveries
check task_deliveries "'review'" deliveries
check relay_response_jobs false responses
check relay_response_jobs NULL responses
check asset_claims "'dispatching'" claims
check asset_claims "'delete_pending'" claims
check task_asset_refs NULL refs
db <<'SQL'
BEGIN;
INSERT INTO tasks VALUES ('succeeded');
PREPARE TRANSACTION 'writer';
SQL
expect tables prepared
db -c "ROLLBACK PREPARED 'writer'"
db <<'SQL' > /dev/null
BEGIN;
SELECT pg_advisory_xact_lock(7829140001);
PREPARE TRANSACTION 'migrator';
SQL
expect migrator prepared
db -c "ROLLBACK PREPARED 'migrator'"
expect
db <<'SQL'
CREATE ROLE limited LOGIN;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO limited;
ALTER TABLE tasks ENABLE ROW LEVEL SECURITY;
INSERT INTO tasks VALUES ('queued');
SQL
reader=limited
expect invalid
reader=sample
expect tasks
db <<'SQL'
TRUNCATE tasks;
ALTER TABLE task_runs RENAME TO sample_runs;
CREATE VIEW task_runs AS SELECT * FROM sample_runs;
SQL
expect invalid
echo "PASS $count PostgreSQL 16 drain cases"
