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

probe=pg-drain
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
    db -f "$dir/$probe.sql" >"$work/flags" 2>"$work/error" || actual=$?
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
db -c "INSERT INTO schema_migrations VALUES ('0028_playground_2026_pg')"
expect
db -c "INSERT INTO schema_migrations VALUES ('0029_unknown')"
expect invalid
db -c "UPDATE schema_migrations SET version='0029_poll_progress_pg' WHERE version='0029_unknown'"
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

# Same short-lived cluster, a fresh fixture for the pre-upgrade reader.
probe=pg-providers
count=0
clear="shape_clear=t platform_clear=t organization_clear=t names_clear=t converters_clear=t protocols_clear=t"
db <<'SQL'
CREATE TABLE channels (
    id bigint PRIMARY KEY, owner_org_id bigint, provider varchar(64),
    converter varchar(64), status smallint DEFAULT 1
);
SQL
expect invalid
db <<'SQL'
TRUNCATE schema_migrations;
INSERT INTO schema_migrations SELECT lpad(i::text,4,'0')||'_fixture' FROM generate_series(1,10) i;
INSERT INTO schema_migrations VALUES ('0011_invocation_contents_pg');
SQL
expect
db <<'SQL'
INSERT INTO channels(id,owner_org_id,provider,converter) VALUES
    (1,0,'openai',''),(2,7,'openai_compat',''),(3,2,'兼容',''),(4,0,'unlisted','none'),
    (5,9,'unlisted','openai_chat_to_anthropic_messages'),(6,0,'openai_compatible',''),
    (7,0,'openai-compatible',''),(8,0,'unlisted','openai_chat_to_gemini_generate_content'),
    (9,2,'unlisted','openai_chat_to_openai_responses');
SQL
expect

# No credential, URL or customer data columns are present in this fixture.
provider_case() {
    row=$1
    shift
    db -c "INSERT INTO channels VALUES ($row)"
    expect "$@"
    db -c "DELETE FROM channels WHERE id NOT BETWEEN 1 AND 9"
}
provider_case "0,0,'openai','',1" shape platform
provider_case "10,-1,'openai','',1" shape
provider_case "10,NULL,'openai','',1" shape
provider_case "10,0,'','',1" shape platform protocols
provider_case "10,8,'model ','none',1" shape organization
provider_case "10,0,U&'\3000model','none',1" shape platform
provider_case "10,0,NULL,'',1" shape platform names protocols
provider_case "10,17,'openai',NULL,1" shape organization converters
provider_case "10,0,'unknown','',1" platform protocols
provider_case "10,2,'OpenAI','',0" organization protocols
provider_case "10,1,'openai','unsupported',1" organization converters
provider_case "10,0,'openai','openai_chat_to_ollama_chat',1" platform converters
for name in bedrock_bearer coze_chat dify_chat jimeng_gateway spark_ws vertex_express xai_video; do
    provider_case "10,7,'$name','',0" organization names
done
provider_case "10,0,'spark_ws','none',1" platform names
expect
db <<'SQL'
GRANT SELECT ON channels TO limited;
ALTER TABLE channels ENABLE ROW LEVEL SECURITY;
INSERT INTO channels VALUES (10,4,'coze_chat','none',0);
SQL
reader=limited
expect invalid
reader=sample
expect organization names
db <<'SQL'
ALTER TABLE channels RENAME TO old_channels;
CREATE VIEW channels AS SELECT * FROM old_channels WHERE status=1;
SQL
expect invalid
db -c 'DROP VIEW channels'
expect invalid
echo "PASS $count PostgreSQL 16 legacy provider cases"

# Exercise the legacy activity reader independently of the 0027 status set.
probe=pg-activity
count=0
clear="tasks_clear=t holds_clear=t outbox_clear=t tables_clear=t migrator_clear=t"
db <<'SQL'
CREATE TABLE users(id bigint);
CREATE TABLE usage_daily_stats(id bigint);
CREATE TABLE invocations(id bigint);
CREATE TABLE invocations_archive(id bigint);
ALTER TABLE tasks DISABLE ROW LEVEL SECURITY;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO limited;
TRUNCATE tasks, ledger_holds, notify_outbox;
SQL
expect
db <<'SQL'
INSERT INTO tasks VALUES ('succeeded'),('failed'),('cancelled');
INSERT INTO ledger_holds VALUES (1),(2);
INSERT INTO notify_outbox VALUES ('sent'),('dead');
SQL
expect
check tasks "'queued'" tasks
check tasks "'running'" tasks
check tasks "'unconfirmed'" tasks
check tasks NULL tasks
check ledger_holds 0 holds
check ledger_holds 3 holds
check ledger_holds NULL holds
check notify_outbox "'pending'" outbox
check notify_outbox "'retrying'" outbox
check notify_outbox NULL outbox
expect

# Hold a real transaction open until the second connection has sampled it.
# A write is still invisible to the reader's snapshot at this point.
with_transaction() {
    statement=$1
    table=$2
    mode=$3
    shift 3
    mkfifo "$work/commands"
    db <"$work/commands" > /dev/null &
    writer=$!
    exec 3>"$work/commands"
    printf "%s\n" "BEGIN; SET LOCAL idle_in_transaction_session_timeout='12s'; $statement;" >&3
    polls=0
    while [ "$(db -c "SELECT EXISTS (SELECT FROM pg_locks
                       WHERE pid <> pg_backend_pid() AND relation='public.$table'::regclass
                       AND mode='$mode' AND granted)")" != t ]; do
        polls=$((polls+1))
        [ "$polls" -lt 80 ] || exit 1
        sleep 0.05
    done
    expect "$@"
    echo 'ROLLBACK;' >&3
    exec 3>&-
    wait "$writer"
    rm "$work/commands"
}
with_transaction "SELECT 1 FROM tasks" tasks AccessShareLock
with_transaction "INSERT INTO tasks VALUES ('running')" tasks RowExclusiveLock tables
with_transaction "INSERT INTO ledger_holds VALUES (0)" ledger_holds RowExclusiveLock tables
with_transaction "INSERT INTO notify_outbox VALUES ('pending')" notify_outbox RowExclusiveLock tables
with_transaction "SELECT 1 FROM schema_migrations FOR UPDATE" schema_migrations RowShareLock tables
with_transaction "SELECT 1 FROM invocations" invocations AccessShareLock tables
with_transaction "SELECT pg_advisory_xact_lock(7829140001); SELECT 1 FROM tasks" tasks AccessShareLock migrator
expect

# The transaction can outlive its client and have no lock on the sampled tables.
db <<'SQL'
BEGIN;
INSERT INTO task_deliveries VALUES ('pending');
PREPARE TRANSACTION 'legacy-other-work';
SQL
expect invalid
db -c "ROLLBACK PREPARED 'legacy-other-work'"
expect
db -c 'ALTER TABLE tasks ENABLE ROW LEVEL SECURITY'
reader=limited
expect invalid
reader=sample
db -c "INSERT INTO schema_migrations VALUES ('0012_fixture')"
expect invalid
db <<'SQL'
DELETE FROM schema_migrations WHERE version='0012_fixture';
ALTER TABLE notify_outbox RENAME TO old_outbox;
CREATE VIEW notify_outbox AS SELECT * FROM old_outbox;
SQL
expect invalid
db <<'SQL'
DROP VIEW notify_outbox;
CREATE TABLE partitioned_outbox(status text) PARTITION BY LIST (status);
CREATE TABLE notify_outbox PARTITION OF partitioned_outbox DEFAULT;
SQL
expect invalid
echo "PASS $count PostgreSQL 16 legacy activity cases"
