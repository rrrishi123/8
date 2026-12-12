#!/bin/sh
# eight-collector preremove: stop + disable the witness before the binary goes.
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl disable --now eight-collector.service || true
fi
