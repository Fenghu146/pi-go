#!/bin/sh
# entrypoint.sh is the command the Android host runs inside proot. The host
# starts it as:  tini -- /opt/pigo/bin/entrypoint.sh
set -eu
/opt/pigo/bin/first-boot.sh
exec /opt/pigo/bin/pigo-control "$@"
