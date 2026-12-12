#!/bin/sh
# eight-collector preremove. The service is a per-user unit; a root prerm cannot
# address user sessions. Users stop it themselves first if they want a clean exit:
#   systemctl --user disable --now eight-collector
exit 0
