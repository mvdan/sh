#!/bin/bash
# Nightly backup of databases and directories, run from cron:
#
#   30 2 * * * root /usr/local/sbin/backup.bash >>/var/log/backup.log 2>&1

set -o errexit -o nounset -o pipefail
umask 077

CONFIG=${BACKUP_CONFIG:-/etc/backup.conf}
BACKUP_ROOT=/srv/backups
REMOTE=""
KEEP_DAILY=7
KEEP_WEEKLY=4
KEEP_MONTHLY=6
DIRS=(/etc /home /var/www)
EXCLUDES=('*.tmp' '*/.cache/*' '*/node_modules/*')
DATABASES=()
DRY_RUN=0

# shellcheck source=/dev/null
[[ -r $CONFIG ]] && source "$CONFIG"

TODAY=$(date +%F)
STAMP=$(date +%Y%m%dT%H%M%S)
DEST="$BACKUP_ROOT/daily/$STAMP"
LOCK=/run/lock/backup.lock
HOST=${HOSTNAME%%.*}

say() { echo "$(date '+%F %T') [$$] $*"; }

run() {
	if ((DRY_RUN)); then
		say "dry run: $*"
	else
		"$@"
	fi
}

notify_failure() {
	local line=$1 cmd=$2
	say "FAILED at line $line: $cmd"
	if command -v mail >/dev/null; then
		mail -s "[backup] $HOST failed on $TODAY" root <<EOF
Backup on $HOST failed at line $line while running:

    $cmd

Last lines of the log:
$(tail -n 30 /var/log/backup.log 2>/dev/null)
EOF
	fi
}
trap 'notify_failure "$LINENO" "$BASH_COMMAND"' ERR

exec 9>"$LOCK"
if ! flock -n 9; then
	say "another backup is running; exiting"
	exit 0
fi

while getopts ':nr:' opt; do
	case $opt in
	n) DRY_RUN=1 ;;
	r) REMOTE=$OPTARG ;;
	:)
		echo "option -$OPTARG requires an argument" >&2
		exit 2
		;;
	\?)
		echo "invalid option: -$OPTARG" >&2
		exit 2
		;;
	esac
done
shift "$((OPTIND - 1))"

human_size() {
	local -i bytes=$1
	local units=(B KiB MiB GiB TiB) i=0
	while ((bytes >= 1024 && i < ${#units[@]} - 1)); do
		bytes=$((bytes / 1024))
		((++i))
	done
	echo "$bytes${units[i]}"
}

backup_dirs() {
	local dir name
	local -a excl=()
	for pattern in "${EXCLUDES[@]}"; do
		excl+=(--exclude="$pattern")
	done
	for dir in "${DIRS[@]}"; do
		if [[ ! -d $dir ]]; then
			say "skipping missing directory $dir"
			continue
		fi
		name=${dir#/}
		name=${name//\//_}
		say "archiving $dir"
		run tar --create --zstd --one-file-system --numeric-owner \
			"${excl[@]}" --file="$DEST/$name.tar.zst" -C / "${dir#/}"
	done
}

backup_databases() {
	local db
	((${#DATABASES[@]} > 0)) || return 0
	for db in "${DATABASES[@]}"; do
		case $db in
		postgres:*)
			say "dumping PostgreSQL database ${db#*:}"
			run runuser -u postgres -- pg_dump --format=custom "${db#*:}" \
				>"$DEST/pg-${db#*:}.dump"
			;;
		mysql:*)
			say "dumping MySQL database ${db#*:}"
			run mysqldump --single-transaction --routines "${db#*:}" |
				zstd -q >"$DEST/mysql-${db#*:}.sql.zst"
			;;
		*)
			say "unknown database spec: $db"
			return 1
			;;
		esac
	done
}

rotate() {
	local -A keep=()
	local dir day week month
	local -i daily=0 weekly=0 monthly=0
	# Walk the backups from newest to oldest, keeping the newest backup of
	# each recent day, week, and month.
	while IFS= read -r dir; do
		day=${dir##*/}
		day=${day:0:8}
		week=$(date -d "${day:0:4}-${day:4:2}-${day:6:2}" +%G%V)
		month=${day:0:6}
		if ((daily < KEEP_DAILY)) && [[ -z ${keep[d$day]:-} ]]; then
			keep[d$day]=$dir
			keep[$dir]=1
			((++daily))
		fi
		if ((weekly < KEEP_WEEKLY)) && [[ -z ${keep[w$week]:-} ]]; then
			keep[w$week]=$dir
			keep[$dir]=1
			((++weekly))
		fi
		if ((monthly < KEEP_MONTHLY)) && [[ -z ${keep[m$month]:-} ]]; then
			keep[m$month]=$dir
			keep[$dir]=1
			((++monthly))
		fi
	done < <(find "$BACKUP_ROOT/daily" -mindepth 1 -maxdepth 1 -type d | sort -r)

	for dir in "$BACKUP_ROOT"/daily/*/; do
		dir=${dir%/}
		if [[ -z ${keep[$dir]:-} ]]; then
			say "removing old backup ${dir##*/}"
			run rm -rf -- "$dir"
		fi
	done
}

sync_remote() {
	[[ -n $REMOTE ]] || return 0
	say "syncing to $REMOTE"
	local attempt
	for attempt in 1 2 3; do
		if run rsync -a --delete --partial --timeout=600 \
			"$BACKUP_ROOT/daily/" "$REMOTE/$HOST/"; then
			return 0
		fi
		say "rsync attempt $attempt failed; retrying in $((attempt * 60))s"
		sleep $((attempt * 60))
	done
	return 1
}

main() {
	local start=$SECONDS
	say "starting backup to $DEST"
	run mkdir -p "$DEST"

	backup_dirs
	backup_databases

	if ((! DRY_RUN)); then
		(cd "$DEST" && sha256sum -- * >SHA256SUMS)
		local total
		total=$(du -sb "$DEST" | cut -f1)
		say "backup size: $(human_size "$total")"
	fi

	rotate
	sync_remote

	local elapsed=$((SECONDS - start))
	printf -v elapsed '%dm%02ds' $((elapsed / 60)) $((elapsed % 60))
	say "done in $elapsed"
}

main "$@"
