#!/bin/sh
set -e
cat <<'MSG'
task-board installed.
Start it for your user and enable autostart:
  systemctl --user daemon-reload
  systemctl --user enable --now task-board
Then open http://127.0.0.1:1940/
MSG
