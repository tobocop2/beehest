#!/bin/sh
echo $$ > "$1"
exec /bin/sleep "$2"
