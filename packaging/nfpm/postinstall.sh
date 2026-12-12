#!/bin/sh
# eight-collector postinstall: enable + start the witness where systemd is PID 1.
set -e
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl daemon-reload || true
  systemctl enable --now eight-collector.service || true
fi
