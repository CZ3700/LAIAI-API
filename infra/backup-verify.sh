#!/usr/bin/env bash
# Restore one trusted backup.sh archive to an isolated PostgreSQL 16 cluster.
# No production DSN, bind mount, published port or persistent data volume.
set -euo pipefail
umask 077

die() { printf 'backup-verify: %s\n' "$*" >&2; exit 1; }
(( $# <= 1 )) || die 'usage: backup-verify.sh [backup.sql.gz[.enc]]'
root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
dir=${BACKUP_DIR:-/var/backups/laiai}
file=${1-}
if (( $# == 0 )); then
  shopt -s nullglob
  for candidate in "$dir"/laiai-*.sql.gz{,.enc}; do
    [[ -f $candidate && ! -L $candidate ]] || continue
    if [[ -z $file || $candidate -nt $file ]]; then file=$candidate; fi
  done
fi
[[ -n $file && -s $file && -f $file && ! -L $file ]] || die 'no regular backup file'
case "$file" in
  *.sql.gz.enc) [[ -n ${LAIAI_BACKUP_PASSPHRASE:-} ]] || die 'encrypted archive needs LAIAI_BACKUP_PASSPHRASE' ;;
  *.sql.gz) ;;
  *) die 'expected .sql.gz or .sql.gz.enc' ;;
esac
owner=${POSTGRES_USER:-laiai}
expected=${LAIAI_BACKUP_EXPECTED:-}
memory=${LAIAI_RESTORE_MEMORY:-1g}
[[ $owner =~ ^[a-zA-Z_][a-zA-Z0-9_-]{0,62}$ ]] || die 'invalid owner'
[[ -z $expected || $expected =~ ^[1-9][0-9]{0,3}$ ]] || die 'expected an integer migration count'
[[ $memory =~ ^[1-9][0-9]*[mg]$ ]] || die 'invalid restore memory limit'
versions=$(paste -sd, "$root/migrations/versions.txt")
[[ $versions =~ ^[0-9]{4}_[a-z0-9_]+(,[0-9]{4}_[a-z0-9_]+)*$ ]] || die 'invalid migration manifest'
layout=$(cat "$root/scripts/relay-conformance/upgrade/pg-layout.sql")
[[ -n $layout ]] || die 'missing layout check'
image=$(docker image inspect --format '{{.Id}}' -- "${POSTGRES_IMAGE:-postgres:16-alpine}")
[[ $image =~ ^sha256:[0-9a-f]{64}$ ]] || die 'missing local PostgreSQL image'

unpack() {
  if [[ $file == *.enc ]]; then
    openssl enc -d -aes-256-cbc -pbkdf2 -pass env:LAIAI_BACKUP_PASSPHRASE -in "$file" | gzip -dc
  else
    gzip -dc -- "$file"
  fi
}

# Buffer SQL only in a private tmpfs. Never echo dump contents or database errors.
restore=$(cat <<'RESTORE'
set -eu
umask 077
base=/var/lib/postgresql/data
work=$(mktemp -d "$base/restore.XXXXXX")
cd "$work"
export PGHOST="$work" PGUSER="$1" PGDATABASE=postgres
version=$(postgres --version)
case "$version" in *" 16."*) ;; *) exit 10 ;; esac
cat > dump.sql
head -n 6 dump.sql | grep -Fxq -- '-- PostgreSQL database dump' || exit 11
tail -n 10 dump.sql | grep -Fxq -- '-- PostgreSQL database dump complete' || exit 12
initdb -D db -U "$PGUSER" -A trust --locale=C --encoding=UTF8 --no-sync >/dev/null 2>&1 || exit 13
pg_ctl -D db -s -w -t 45 -l /dev/null -o "-F -c listen_addresses= -c unix_socket_directories=$work" start || exit 14
trap 'pg_ctl -D db -s -m immediate -w stop >/dev/null 2>&1 || :' EXIT
query() { psql -X -w -qAt -v ON_ERROR_STOP=1 "$@" 2>/dev/null; }
query -f dump.sql >/dev/null || exit 15
applied=$(query -c 'SELECT version FROM public.schema_migrations ORDER BY version COLLATE "C"') || exit 16
[ -n "$applied" ] || exit 16
count=$(printf '%s\n' "$applied" | wc -l | tr -d ' ')
[ -z "$2" ] || [ "$count" = "$2" ] || exit 17
if printf '%s\n' "$applied" | grep -Ev '^[0-9]{4}_[a-z0-9_]+
case "$3," in "$actual,"*) ;; *) exit 18 ;; esac
query -c 'SELECT 1 FROM public.users, public.api_keys, public.channels,
          public.ledger_accounts, public.ledger_holds, public.ledger_journal LIMIT 0' >/dev/null || exit 19
case "$count" in
  11|27) printf '%s\n' "$4" | query -v expected="$count" -f - >/dev/null || exit 20 ;;
esac
printf '%s\n' "$count"
RESTORE
)

# A failing decoder may still have produced a valid SQL prefix. Do not print
# success until every stage, including the producer, has exited successfully.
if count=$(unpack | docker run --rm -i --pull=never --network none --user postgres \
    --read-only --cap-drop ALL --security-opt no-new-privileges:true --log-driver none \
    --memory "$memory" --memory-swap "$memory" --cpus 1 --pids-limit 96 \
    --tmpfs "/var/lib/postgresql/data:rw,noexec,nosuid,nodev,size=$memory,mode=1777" \
    --entrypoint /bin/sh "$image" -ec "$restore" restore "$owner" "$expected" "$versions" "$layout"); then
  [[ $count =~ ^[1-9][0-9]{0,3}$ ]] || die 'unexpected restore output'
  printf 'PASS PostgreSQL 16 restore, migration prefix=%s\n' "$count"
else
  case $? in
    10) die 'expected a PostgreSQL 16 image' ;;
    11|12) die 'missing PostgreSQL dump header or completion marker' ;;
    13|14) die 'temporary PostgreSQL cluster did not start' ;;
    15) die 'SQL import failed' ;;
    16|17|18) die 'migration history missing or different from the expected version' ;;
    19|20) die 'restored database layout check failed' ;;
    *) die 'archive decoding or isolated restore failed' ;;
  esac
fi
 >/dev/null; then exit 18; fi
actual=$(printf '%s\n' "$applied" | paste -sd, -)
case "$3," in "$actual,"*) ;; *) exit 18 ;; esac
query -c 'SELECT 1 FROM public.users, public.api_keys, public.channels,
          public.ledger_accounts, public.ledger_holds, public.ledger_journal LIMIT 0' >/dev/null || exit 19
case "$count" in
  11|27) printf '%s\n' "$4" | query -v expected="$count" -f - >/dev/null || exit 20 ;;
esac
printf '%s\n' "$count"
RESTORE
)

# A failing decoder may still have produced a valid SQL prefix. Do not print
# success until every stage, including the producer, has exited successfully.
if count=$(unpack | docker run --rm -i --pull=never --network none --user postgres \
    --read-only --cap-drop ALL --security-opt no-new-privileges:true --log-driver none \
    --memory "$memory" --memory-swap "$memory" --cpus 1 --pids-limit 96 \
    --tmpfs "/var/lib/postgresql/data:rw,noexec,nosuid,nodev,size=$memory,mode=1777" \
    --entrypoint /bin/sh "$image" -ec "$restore" restore "$owner" "$expected" "$versions" "$layout"); then
  [[ $count =~ ^[1-9][0-9]{0,3}$ ]] || die 'unexpected restore output'
  printf 'PASS PostgreSQL 16 restore, migration prefix=%s\n' "$count"
else
  case $? in
    10) die 'expected a PostgreSQL 16 image' ;;
    11|12) die 'missing PostgreSQL dump header or completion marker' ;;
    13|14) die 'temporary PostgreSQL cluster did not start' ;;
    15) die 'SQL import failed' ;;
    16|17|18) die 'migration history missing or different from the expected version' ;;
    19|20) die 'restored database layout check failed' ;;
    *) die 'archive decoding or isolated restore failed' ;;
  esac
fi
