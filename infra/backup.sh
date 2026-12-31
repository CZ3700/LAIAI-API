#!/usr/bin/env bash
# PostgreSQL plain SQL backup. Keep production passphrases out of command lines.
set -euo pipefail
umask 077

container=${POSTGRES_CONTAINER:-laiai-postgres}
owner=${POSTGRES_USER:-laiai}
database=${POSTGRES_DB:-laiai}
dir=${BACKUP_DIR:-/var/backups/laiai}
retain=${RETAIN:-14}
[[ $retain =~ ^[1-9][0-9]{0,5}$ ]] || { echo 'invalid RETAIN' >&2; exit 2; }
mkdir -p -- "$dir"
chmod -- 700 "$dir"
out="$dir/laiai-$(date +%Y%m%d-%H%M%S).sql.gz"
tmp=$(mktemp "$dir/.laiai-backup.XXXXXXXX")
trap 'rm -f -- "$tmp"' EXIT
trap 'exit 1' HUP INT TERM

encode() {
  if [[ -n ${LAIAI_BACKUP_PASSPHRASE:-} ]]; then
    openssl enc -aes-256-cbc -pbkdf2 -salt -pass env:LAIAI_BACKUP_PASSPHRASE
  else
    cat
  fi
}

decode() {
  if [[ -n ${LAIAI_BACKUP_PASSPHRASE:-} ]]; then
    openssl enc -d -aes-256-cbc -pbkdf2 -pass env:LAIAI_BACKUP_PASSPHRASE -in "$tmp"
  else
    cat -- "$tmp"
  fi
}

# Check every producer status even when a downstream command received valid bytes.
docker exec -e PGOPTIONS=-cdefault_transaction_read_only=on "$container" pg_dump -w --lock-wait-timeout=3s -U "$owner" -d "$database" |
  gzip | encode > "$tmp"
if ! decode | gzip -dc | tail -n 10 | grep -Fx -- '-- PostgreSQL database dump complete' >/dev/null; then
  echo 'PostgreSQL dump incomplete or undecodable' >&2
  exit 1
fi
if [[ -n ${LAIAI_BACKUP_PASSPHRASE:-} ]]; then out+=.enc; fi
# Publish a complete file, without overwriting a same-second backup.
ln -- "$tmp" "$out"
rm -f -- "$tmp"
printf '[%s] backup ok: %s\n' "$(date -u +%FT%TZ)" "$out"

# Only rotate finalized archives in the original timestamped format.
export LC_ALL=C
shopt -s nullglob
archives=()
for f in "$dir"/laiai-????????-??????.sql.gz*; do
  [[ -f $f && ! -L $f && ${f##*/} =~ ^laiai-[0-9]{8}-[0-9]{6}\.sql\.gz(\.enc)?$ ]] || continue
  archives+=("$f")
done
for ((i=0; i<${#archives[@]}-retain; i++)); do
  [[ ${archives[i]} == "$out" ]] || rm -f -- "${archives[i]}"
done
