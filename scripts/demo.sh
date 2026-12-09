#!/bin/sh
# make demo: a throwaway Velo with a sample project, to look around in.
# The data, and the demo's API token, live in a temporary directory that is
# deleted when it stops (Ctrl-C); your own velo login config is not touched.
set -eu
cd "$(dirname "$0")/.."

addr=${VELO_DEMO_ADDR:-127.0.0.1:8080}
case $addr in
:*) url="http://127.0.0.1$addr" ;; # ":9090" listens on every interface
*) url="http://$addr" ;;
esac
email=demo@velo.local
password=demo-velo

if [ ! -x ./velo ]; then
	echo "make demo: ./velo is missing; build it with make build (make demo does)" >&2
	exit 1
fi

dir=
pid=
cleanup() {
	trap '' INT TERM # a second Ctrl-C must not skip the rm
	if [ -n "$pid" ]; then
		kill "$pid" 2>/dev/null || :
		wait "$pid" 2>/dev/null || :
	fi
	if [ -n "$dir" ]; then rm -rf "$dir"; fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM
dir=$(mktemp -d "${TMPDIR:-/tmp}/velo-demo.XXXXXX")

# The CLI saves its config under HOME / XDG_CONFIG_HOME: keep it in $dir.
export HOME="$dir" XDG_CONFIG_HOME="$dir/config"
unset VELO_URL VELO_TOKEN

# Refuse when something already answers there: setup could make the demo
# admin on that server (another Velo with no admin yet, say).
# A server that answers says the token is refused or is not Velo's answer.
if ./velo login --url "$url" --token velo_probe 2>&1 | grep -q "does not accept this token\|did not answer as velo serve does"; then
	echo "make demo: something already answers at $url; stop it or set VELO_DEMO_ADDR (make demo VELO_DEMO_ADDR=127.0.0.1:9090)" >&2
	exit 1
fi

./velo serve --addr "$addr" --data "$dir/data" &
pid=$!

# velo setup fails with "could not reach" until the server listens.
tries=0
until VELO_PASSWORD=$password ./velo setup --url "$url" --email "$email" --name "Demo User" >/dev/null 2>"$dir/setup.err"; do
	tries=$((tries + 1))
	if [ "$tries" -ge 50 ] || ! kill -0 "$pid" 2>/dev/null; then
		cat "$dir/setup.err" >&2
		echo "make demo: the server did not start (is $addr in use? set VELO_DEMO_ADDR)" >&2
		exit 1
	fi
	sleep 0.2
done
if ! kill -0 "$pid" 2>/dev/null; then
	echo "make demo: the demo server stopped; another server at $addr may have answered" >&2
	exit 1
fi
./velo project import demo/demo.json >/dev/null

cat <<MSG

  Velo demo: $url
  Sign in as $email with the password $password.
  The CLI works against it too, e.g.:
    env -u VELO_URL -u VELO_TOKEN HOME=$dir XDG_CONFIG_HOME=$dir/config ./velo issue list --project DEMO
  Ctrl-C stops it and deletes the demo data.

MSG
wait "$pid"
