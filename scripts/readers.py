"""Generate a new, private, expiring reader file from a site-local plan."""
import argparse
import datetime as dt
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import uuid


def build(plan, rows, hours):
    if not (1 <= hours <= 720 and isinstance(plan, dict) and 1 <= len(plan) <= 32):
        raise ValueError("expected 1-32 clients and a lifetime of 1-720 hours")
    until = (dt.datetime.now(dt.UTC) + dt.timedelta(hours=hours)).isoformat(timespec="seconds")
    lines = []
    for client, grants in plan.items():
        if not re.fullmatch("[a-zA-Z][a-zA-Z0-9_-]{0,47}",client) or not isinstance(grants,list) or not grants:
            raise ValueError("invalid reader")
        seen = set()
        rules = []
        for grant in grants:
            if set(grant) != {"id","name","db","prefix","mode"} or grant["mode"] not in ("inspect","read","scan"):
                raise ValueError("expected exact pinned grant")
            ident = grant["id"]
            if not isinstance(ident, str):
                raise ValueError("invalid ID")
            uid = uuid.UUID(ident)
            if ident in seen or ident not in (str(uid), uid.hex):
                raise ValueError("invalid or duplicate ID")
            match = [row for row in rows if all(row[k] == grant[k] for k in ("name","id","db","prefix"))]
            if len(match)!=1 or match[0]["access"]!="read-only" or type(grant["db"])!=int:
                raise ValueError("registry differs from approved read-only plan")
            seen.add(ident)
            rules.append(ident+":"+grant["mode"])
        lines.append(" ".join([client,"reader",secrets.token_hex(32),until,",".join(rules)]))
    data = ("\n".join(lines)+"\n").encode()
    if len(data)>16384:
        raise ValueError("client file too large")
    return data


def unique(items):
    data=dict(items)
    if len(items)!=len(data):
        raise ValueError("duplicate field")
    return data


if __name__=="__main__":
    cli=argparse.ArgumentParser(description=__doc__)
    for name in ("binary","state","plan","out"):
        cli.add_argument("--"+name,required=True,type=Path)
    cli.add_argument("--hours",type=int,default=24)
    cli.add_argument("--apply",action="store_true")
    args=cli.parse_args()
    try:
        if not args.state.is_dir() or not (args.state/"redispilot.db").is_file():
            raise ValueError()
        rows=json.loads(subprocess.check_output([args.binary.resolve(),"-dir",args.state,"list"],stderr=subprocess.DEVNULL))["connections"]
        plan=json.loads(args.plan.read_text(),object_pairs_hook=unique)
        data=build(plan,rows,args.hours)
        if args.apply:
            parent=args.out.parent.stat()
            if parent.st_uid!=os.getuid() or parent.st_mode&0o077:
                raise ValueError()
            fd=os.open(args.out,os.O_WRONLY|os.O_CREAT|os.O_EXCL,0o600)
            with os.fdopen(fd,"wb") as stream:
                stream.write(data)
        print("Created" if args.apply else "Preview",len(plan),"reader(s), lifetime",args.hours,"hours")
    except (ValueError,TypeError,KeyError,AttributeError,OSError,subprocess.SubprocessError):
        raise SystemExit("Plan, registry, private destination or lifetime check failed")
