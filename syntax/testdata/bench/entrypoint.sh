#!/bin/sh
set -e

# Allow the container to be started with `--user`.
if [ "$1" = 'server' ] && [ "$(id -u)" = '0' ]; then
	find /data \! -user app -exec chown app '{}' +
	exec su-exec app "$0" "$@"
fi

# Read secrets from files, as in FOO_FILE=/run/secrets/foo.
file_env() {
	var="$1"
	fileVar="${var}_FILE"
	def="${2:-}"
	eval "val=\${$var:-}"
	eval "fileVal=\${$fileVar:-}"
	if [ -n "$val" ] && [ -n "$fileVal" ]; then
		echo >&2 "error: both $var and $fileVar are set (but are exclusive)"
		exit 1
	fi
	if [ -n "$val" ]; then
		:
	elif [ -n "$fileVal" ]; then
		val="$(cat "$fileVal")"
	else
		val="$def"
	fi
	export "$var"="$val"
	unset "$fileVar"
}

file_env DATABASE_PASSWORD
file_env SECRET_KEY "$(head -c 32 /dev/urandom | base64)"

: "${DATABASE_HOST:=db}"
: "${DATABASE_PORT:=5432}"
: "${LISTEN_ADDR:=0.0.0.0:8080}"
export DATABASE_HOST DATABASE_PORT LISTEN_ADDR

wait_for() {
	host="$1"
	port="$2"
	tries="${3:-30}"
	while ! nc -z "$host" "$port" >/dev/null 2>&1; do
		tries=$((tries - 1))
		if [ "$tries" -le 0 ]; then
			echo >&2 "timed out waiting for $host:$port"
			exit 1
		fi
		echo "waiting for $host:$port..."
		sleep 1
	done
}

if [ "${1#-}" != "$1" ]; then
	set -- server "$@"
fi

if [ "$1" = 'server' ]; then
	wait_for "$DATABASE_HOST" "$DATABASE_PORT"
	if [ ! -f /data/.initialized ]; then
		app migrate --yes
		touch /data/.initialized
	fi
	for f in /docker-entrypoint.d/*; do
		case "$f" in
		*.sh)
			if [ -x "$f" ]; then
				echo "$0: running $f"
				"$f"
			else
				echo "$0: sourcing $f"
				. "$f"
			fi
			;;
		*) echo "$0: ignoring $f" ;;
		esac
	done
	set -- app "$@" --listen "$LISTEN_ADDR"
fi

exec "$@"
