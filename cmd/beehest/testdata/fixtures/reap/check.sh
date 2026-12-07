#!/bin/sh
# check.sh <pidfile> <seconds> <label or kill>. A pid counts as the child only when its command line is exactly /bin/sleep <seconds>.
pid=$(cat "$1" 2>/dev/null)
if [ -z "$pid" ]; then
  [ "$3" = kill ] || echo "child=nopid"
  exit 0
fi
state=dead
if [ -r "/proc/$pid/cmdline" ]; then
  [ "$(tr '\0' ' ' < "/proc/$pid/cmdline")" = "/bin/sleep $2 " ] && state=alive
fi
if [ "$3" = kill ]; then
  [ "$state" = alive ] && kill -KILL "$pid"
  exit 0
fi
echo "child=$state"
