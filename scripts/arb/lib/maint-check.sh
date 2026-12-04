#!/bin/sh
# maint-check.sh: is the maintenance flag (~/.arbitron/maintenance) set?
#
#   maint-check.sh        (no arguments; stdin, the variable snapshot, is ignored)
#
# For a workflow's error route. A script that defers for maintenance exits 3,
# which fails its node; the error route runs this, and the workflow waits
# (timer_delay) and retries the step only while the flag is set. Any other
# failure, with the flag clear, ends the run. The flag counts as set when
# anything is at its path, a dangling symlink included, as for every ARB
# script.
#
# stdout: {"maintenance":true|false}. Exit 0; 2 for any argument (nothing
# printed).
set -eu
[ $# -eq 0 ] || { echo "maint-check: takes no arguments" >&2; exit 2; }
cat > /dev/null 2>&1 || :
_f="${HOME:-}/.arbitron/maintenance"
if [ -e "$_f" ] || [ -L "$_f" ]; then echo '{"maintenance":true}'; else echo '{"maintenance":false}'; fi
