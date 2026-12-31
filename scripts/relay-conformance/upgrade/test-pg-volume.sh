#!/bin/sh
# Use a disposable PostgreSQL 16 Linux container with only /tmp writable.
# Args: path to the checked migrate binary, migrations directory, scale.
set -eu
umask 077
[ "$#" = 3 ] && [ -x "$1" ] && [ -f "$2/versions.txt" ] || exit 2
migrator=$1
migrations=$2
scale=$3
case "$scale" in 1|10|50) ;; *) exit 2 ;; esac
dir=$(CDPATH="" cd "$(dirname "$0")" && pwd)
work=$(mktemp -d /tmp/volume.XXXXXXXX)
trap 'rm -rf "$work"' EXIT
tool() { env -i PATH="$PATH" LANG=C HOME="$work" "$@"; }

# Never open a caller's DSN, data directory, TCP listener or socket.
tool initdb -D "$work/data" -U volume_sample --auth-host=reject --auth-local=trust -E UTF8 --no-locale >/dev/null
stop() {
    tool pg_ctl -D "$work/data" -m fast -w stop >/dev/null || return 1
    rm -rf "$work"
}
tool pg_ctl -D "$work/data" -l "$work/server.log" -w start \
    -o "-c listen_addresses= -c unix_socket_directories=$work -c autovacuum=off -c log_line_prefix=%a: -c shared_buffers=64MB -c work_mem=8MB -c max_parallel_maintenance_workers=0" >/dev/null
trap stop EXIT
database=postgres
db() {
    tool psql -X -w -qAt -v ON_ERROR_STOP=1 -h "$work" -U volume_sample -d "$database" "$@"
}
[ "$(db -c 'SHOW server_version_num')" -ge 160000 ]
[ "$(db -c 'SHOW server_version_num')" -lt 170000 ]
[ "$(db -c 'SHOW fsync')" = on ]
db -c 'CREATE DATABASE volume_source'
db -c 'CREATE DATABASE volume_clone'
db -c 'CREATE DATABASE volume_recovered'

# Centiseconds from Linux uptime. Keep the catalog and WAL queries outside
# the timed command. WAL deltas include any concurrent cluster maintenance.
tick() { awk 'NR==1 {printf "%.0f\n", 100 * $1}' /proc/uptime; }
timed() {
    tag=$1
    shift
    lsn=$(db -c 'SELECT pg_current_wal_insert_lsn()')
    begin=$(tick)
    "$@"
    end=$(tick)
    wal=$(db -c "SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(), '$lsn')")
    bytes=$(db -c 'SELECT pg_database_size(current_database())')
    [ "$end" -ge "$begin" ] && [ "$wal" -ge 0 ] && [ "$bytes" -gt 0 ] || exit 1
    echo "stage=$tag centiseconds=$((end - begin)) wal=$wal db_bytes=$bytes"
}

# Use unmodified SQL files, with separate directories for the staged run.
for n in 11 13 14 27 28; do
    mkdir "$work/m$n"
    head -n "$n" "$migrations/versions.txt" >"$work/manifest"
    while IFS= read -r name; do
        case "$name" in *[!a-z0-9_]*) exit 2 ;; esac
        cp "$migrations/$name.sql" "$work/m$n/"
    done <"$work/manifest"
done
migrate() {
    tool GOMAXPROCS=2 LAIAI_DSN="host=$work user=volume_sample dbname=$database sslmode=disable application_name=$tag log_min_duration_statement=0" \
        "$migrator" -dir "$1" >"$work/migrate.out"
}
apply() {
    timed "$1" migrate "$2"
    [ "$(grep -c '^applied: ' "$work/migrate.out")" -eq "$3" ]
    [ "$(db -c 'SELECT count(*) FROM schema_migrations')" -eq "$4" ]
}
layout() {
    db -v expected="$1" -f "$dir/pg-layout.sql"
    db -f "$dir/pg-studio-readiness.sql" >"$work/studio-readiness"
    grep -Fxq "database|on|f|16|$1|00$1" "$work/studio-readiness"
    if [ "$1" -ge 28 ]; then
        grep -Fxq 'studio|12|t|t' "$work/studio-readiness"
    else
        grep -Fxq 'studio|0||' "$work/studio-readiness"
    fi
    if [ "$1" = 11 ]; then
        db -f "$dir/pg-activity.sql"
    else
        db -f "$dir/pg-drain.sql"
    fi
}
dump() {
    tool pg_dump -h "$work" -U volume_sample -d "$database" -Fc --no-owner --no-privileges -f "$work/$1.dump"
}
restore() {
    tool pg_restore --exit-on-error -h "$work" -U volume_sample -d "$database" --no-owner --no-privileges "$work/$1.dump"
}
# Regenerate the full read list independently at the destination. This
# catches missing or extra tables, columns and sequences before comparing rows.
snapshot() {
    db -v mode=full -f "$dir/volume-rows.sql" >"$work/$1.sql"
    db -f "$work/$1.sql" >"$work/$1.rows"
    awk -F'|' '/^rel:/ {t++; n+=$2} /^seq:/ {s++}
        END {if (t < 45 || s < 31 || t+s != NR) exit 1
             printf "snapshot=%s tables=%d rows=%d sequences=%d\n", name,t,n,s}' \
        name="$1" "$work/$1.rows"
}
same() {
    cmp "$work/$1.sql" "$work/$2.sql"
    cmp "$work/$1.rows" "$work/$2.rows"
}
verify_version() {
    layout "$1"
    db -v scale="$scale" -f "$dir/volume-check.sql"
    db -f "$work/original-columns.sql" >"$work/$database.legacy"
    cmp "$work/legacy.rows" "$work/$database.legacy"
    tag=repeat
    migrate "$2"
    [ "$(cat "$work/migrate.out")" = 'up to date' ]
    echo "verified=$database version=$1 five_legacy_tables=unchanged repeat=0"
}

# Record both 0014 executions using only the seven named index statements
# of their own migrator sessions, excluding parse/bind and implicit indexes.
index_times() {
    awk -v label="$1" '
      index($0, label ":") == 1 && /duration:/ && /(statement:|execute [^:]+:) CREATE (UNIQUE )?INDEX IF NOT EXISTS / {
          for (i=1; i<NF; i++) {
              if ($i == "duration:") elapsed=$(i+1)
              if ($i == "EXISTS") name=$(i+1)
          }
          if (name ~ /^(idx_logs_user_created|idx_logs_archive_created_id|idx_logs_archive_user_created|uidx_usage_daily_stats_dims|idx_usage_daily_stats_date_(org|user|model))$/) {
              if (seen[name]++ || elapsed !~ /^[0-9]+[.][0-9]+$/) exit 1
              count++
              print "build=" label, "index=" name, "ms=" elapsed
          }
      }
      END {if (count != 7) exit 1}' "$work/server.log"
}

echo "scale=$scale"
database=volume_source
apply init "$work/m11" 11 11
db -v scale="$scale" -f "$dir/volume-seed.sql" >/dev/null
layout 11
snapshot origin
db -v mode=legacy -f "$dir/volume-rows.sql" >"$work/legacy.sql"
db -v mode=head -f "$dir/volume-rows.sql" >"$work/original-columns.sql"
db -f "$work/legacy.sql" >"$work/legacy.rows"
[ "$(grep -c '^rel:' "$work/legacy.rows")" = 5 ]
timed dump11 dump old
database=volume_clone
timed restore11 restore old
layout 11
snapshot clone
same origin clone

database=volume_source
apply part13 "$work/m13" 2 13
apply part14 "$work/m14" 1 14
index_times part14
apply part27 "$work/m27" 13 27
verify_version 27 "$work/m27"
apply part28 "$work/m28" 1 28
verify_version 28 "$work/m28"
apply part29 "$migrations" 1 29
verify_version 29 "$migrations"

database=volume_clone
apply once29 "$migrations" 18 29
index_times once29
verify_version 29 "$migrations"
# Exercise a nonempty studio table as well as the built-in seeds on restore.
db -c "INSERT INTO playground_2026_user_prefs (user_id, prefs_json)
       SELECT min(id), '{\"favorites\":[]}' FROM users"
snapshot head
timed dump29 dump new
database=volume_recovered
timed restore29 restore new
snapshot recovered
same head recovered
verify_version 29 "$migrations"

# Destructive controls run only in the throwaway third database, after
# matching both transfers. Check that only the intended row/sequence differs.
changed() {
    snapshot changed
    cmp "$work/head.sql" "$work/changed.sql"
    awk -F'|' -v expected="$1" '
      NR == FNR {original[$1]=$0; next}
      !($1 in original) {exit 1}
      original[$1] != $0 {if ($1 != expected) exit 1; different++}
      END {if (different != 1) exit 1}' "$work/head.rows" "$work/changed.rows"
}
[ "$database" = volume_recovered ]
reject_layout() {
    code=0
    db -v expected="$1" -f "$dir/pg-layout.sql" >/dev/null 2>&1 || code=$?
    [ "$code" = 3 ]
}
reject_layout 11
db -c 'ALTER TABLE playground_2026_workflow_assets RENAME TO missing_links'
reject_layout 29
db -c 'ALTER TABLE missing_links RENAME TO playground_2026_workflow_assets'
db -c 'ALTER TABLE api_keys RENAME only_playground_2026 TO missing_marker'
reject_layout 29
db -c 'ALTER TABLE api_keys RENAME missing_marker TO only_playground_2026'
db -c 'ALTER FUNCTION laiai_poll_progress RENAME TO missing_poll'
reject_layout 29
db -c 'ALTER FUNCTION missing_poll RENAME TO laiai_poll_progress'
layout 29
db -c "UPDATE invocation_contents SET response_content = 'changed' WHERE invocation_id = 100"
changed rel:invocation_contents
db -c "UPDATE invocation_contents SET response_content = 'output-100' WHERE invocation_id = 100"
db -c "SELECT nextval(pg_get_serial_sequence('users', 'id'))" >/dev/null
changed seq:users_id_seq
echo "dump11_bytes=$(wc -c <"$work/old.dump") dump29_bytes=$(wc -c <"$work/new.dump")"
echo "PASS scale=$scale backups=2 restores=2 heads=4 controls=6"
