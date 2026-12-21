#!/bin/sh
set -eu
cd /home/rus/milla-enrich

hour=$(date -u +%H)
if [ "$hour" -lt 6 ] || [ "$hour" -ge 23 ]; then
	echo "outside daytime window 06:00-23:00 UTC"
	exit 0
fi

now=$(date -u +%s)
stop=$(date -u -d "today 23:00:00" +%s)
remain=$((stop - now))
if [ "$remain" -le 60 ]; then
	echo "less than a minute before 23:00 UTC"
	exit 0
fi

python3 - <<'PY'
import json
from pathlib import Path

root = Path("vault")
path = root / "entity-since.json"
since = "2025-04-25"
keep_from = "2026-12-09"
cur = {"since": since, "line": {}, "done": False}
if path.exists():
    cur = json.loads(path.read_text())
if cur.get("since") != since:
    line = {}
    for channel in ("chill", "naschat", "wdma"):
        for log in sorted((root / "logs" / channel).glob("*.md")):
            if log.stem >= keep_from:
                rel = f"logs/{channel}/{log.name}"
                line[rel] = len(log.read_text(errors="replace").splitlines())
    cur = {"since": since, "line": line, "done": False}
    path.write_text(json.dumps(cur, indent=2) + "\n")
    print(f"seeded entity-since from {since}, kept {len(line)} recent files")
elif cur.get("done"):
    print("relationship backfill already finished")
PY

if [ -f vault/entity-since.json ] && python3 -c 'import json; d=json.load(open("vault/entity-since.json")); raise SystemExit(0 if d.get("since")=="2025-04-25" and d.get("done") else 1)'; then
	exit 0
fi

exec 9>/var/lock/milla-vault.lock
if ! flock -n 9; then
	echo "vault enrich is already running"
	exit 0
fi

set -a
. ./env
set +a

echo "relationship backfill running for ${remain}s, stop 23:00 UTC"
set +e
timeout --signal=TERM --kill-after=120 "$remain" ./milla enrich-entities -vault vault -since 2025-04-25
status=$?
set -e
if [ "$status" -eq 124 ] || [ "$status" -eq 137 ]; then
	echo "relationship backfill stopped at 23:00 UTC"
	exit 0
fi
exit "$status"
