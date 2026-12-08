#!/bin/sh
### BEGIN INIT INFO
# Provides:          widgetd
# Required-Start:    $remote_fs $syslog $network
# Required-Stop:     $remote_fs $syslog $network
# Default-Start:     2 3 4 5
# Default-Stop:      0 1 6
# Short-Description: widget daemon
### END INIT INFO

PATH=/sbin:/usr/sbin:/bin:/usr/bin
DESC="widget daemon"
NAME=widgetd
DAEMON=/usr/sbin/$NAME
DAEMON_ARGS="--config /etc/widget/widget.conf"
PIDFILE=/var/run/$NAME.pid
SCRIPTNAME=/etc/init.d/$NAME
RUN_AS=widget
STOP_TIMEOUT=30

# Exit if the package is not installed
[ -x "$DAEMON" ] || exit 0

# Read configuration variable file if it is present
[ -r /etc/default/$NAME ] && . /etc/default/$NAME

# Load the VERBOSE setting and other rcS variables
if [ -f /lib/init/vars.sh ]; then
	. /lib/init/vars.sh
fi

log_daemon_msg() { printf '%s: %s' "$1" "$2"; }
log_end_msg() {
	if [ "$1" -eq 0 ]; then
		echo "."
	else
		echo " failed!"
	fi
	return "$1"
}
log_warning_msg() { echo "warning: $*" >&2; }

if [ -f /lib/lsb/init-functions ]; then
	. /lib/lsb/init-functions
fi

is_running() {
	[ -f "$PIDFILE" ] || return 1
	pid=$(cat "$PIDFILE" 2>/dev/null)
	[ -n "$pid" ] && kill -0 "$pid" 2>/dev/null
}

check_config() {
	if [ ! -r /etc/widget/widget.conf ]; then
		log_warning_msg "missing /etc/widget/widget.conf"
		return 1
	fi
	$DAEMON --check-config $DAEMON_ARGS >/dev/null 2>&1
}

do_start() {
	# Return
	#   0 if daemon has been started
	#   1 if daemon was already running
	#   2 if daemon could not be started
	if is_running; then
		return 1
	fi
	check_config || return 2
	mkdir -p /var/lib/widget /var/log/widget
	chown "$RUN_AS:$RUN_AS" /var/lib/widget /var/log/widget
	start-stop-daemon --start --quiet --background --make-pidfile \
		--pidfile "$PIDFILE" --chuid "$RUN_AS" --exec "$DAEMON" -- \
		$DAEMON_ARGS || return 2
	i=0
	while [ $i -lt 10 ]; do
		is_running && return 0
		sleep 1
		i=$((i + 1))
	done
	return 2
}

do_stop() {
	# Return
	#   0 if daemon has been stopped
	#   1 if daemon was already stopped
	#   2 if daemon could not be stopped
	start-stop-daemon --stop --quiet --retry=TERM/$STOP_TIMEOUT/KILL/5 \
		--pidfile "$PIDFILE" --name "$NAME"
	RETVAL="$?"
	[ "$RETVAL" = 2 ] && return 2
	rm -f "$PIDFILE"
	return "$RETVAL"
}

do_reload() {
	start-stop-daemon --stop --signal HUP --quiet --pidfile "$PIDFILE" --name "$NAME"
	return 0
}

case "$1" in
start)
	[ "$VERBOSE" != no ] && log_daemon_msg "Starting $DESC" "$NAME"
	do_start
	case "$?" in
	0 | 1) [ "$VERBOSE" != no ] && log_end_msg 0 ;;
	2) [ "$VERBOSE" != no ] && log_end_msg 1 ;;
	esac
	;;
stop)
	[ "$VERBOSE" != no ] && log_daemon_msg "Stopping $DESC" "$NAME"
	do_stop
	case "$?" in
	0 | 1) [ "$VERBOSE" != no ] && log_end_msg 0 ;;
	2) [ "$VERBOSE" != no ] && log_end_msg 1 ;;
	esac
	;;
status)
	if is_running; then
		echo "$NAME is running (pid $(cat "$PIDFILE"))"
		exit 0
	else
		echo "$NAME is not running"
		exit 3
	fi
	;;
reload | force-reload)
	log_daemon_msg "Reloading $DESC" "$NAME"
	check_config || {
		log_end_msg 1
		exit 1
	}
	do_reload
	log_end_msg $?
	;;
restart)
	log_daemon_msg "Restarting $DESC" "$NAME"
	do_stop
	case "$?" in
	0 | 1)
		do_start
		case "$?" in
		0) log_end_msg 0 ;;
		1) log_end_msg 1 ;; # Old process is still running
		*) log_end_msg 1 ;; # Failed to start
		esac
		;;
	*)
		# Failed to stop
		log_end_msg 1
		;;
	esac
	;;
*)
	echo "Usage: $SCRIPTNAME {start|stop|status|restart|reload|force-reload}" >&2
	exit 3
	;;
esac

:
