#!/bin/sh
# usage: tmp_run.sh PART BINARY ; publishes the log as an annotation
python3 -B .verify/tmp_e2e.py "$2" "$1" "$PWD/old/redispilot-1.2.4-linux-amd64" > "log-$1" 2>&1; rc=$?
msg=$(tail -n 40 "log-$1" | sed 's/%/%25/g' | awk '{printf "%s%%0A",$0}')
echo "::notice title=$1 exit $rc::$msg"
exit $rc
