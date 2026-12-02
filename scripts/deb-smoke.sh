#!/bin/sh
# Smoke test for the .deb package inside a Debian/Ubuntu container (spec AC-13).
# Usage: deb-smoke.sh path/to/ai-task-board_<ver>_amd64.deb
set -eu
DEB="$1"
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq curl "$DEB" >/dev/null

test -x /usr/bin/ai-task-board
test -f /usr/lib/systemd/user/ai-task-board.service
/usr/bin/ai-task-board version

useradd -m tester
su tester -c 'nohup /usr/bin/ai-task-board >/tmp/tb.log 2>&1 &'
for _ in 1 2 3 4 5 6 7 8 9 10; do
  curl -fs http://127.0.0.1:1940/healthz && break
  sleep 1
done
curl -fs http://127.0.0.1:1940/healthz | grep -q '"status":"ok"'
curl -fs -X POST http://127.0.0.1:1940/api/v1/tasks -d '{"title":"smoke"}' | grep -q '"key":"TB-1"'
test -f /home/tester/.local/share/ai-task-board/ai-task-board.db
echo "deb smoke test passed"
