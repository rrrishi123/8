#!/bin/sh
# eight-collector postinstall. The service is a USER unit (it must run as the user
# whose tmux panes it witnesses), so nothing is enabled system-wide; each user opts in.
cat <<'EOF'
eight-collector installed. To run the witness as a service for your user:
  systemctl --user daemon-reload
  systemctl --user enable --now eight-collector
It listens on 127.0.0.1:7070 by default; see the unit for how to serve a LAN.
EOF
exit 0
