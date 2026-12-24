#!/bin/sh

set -e

/bin/systemctl daemon-reload

if /bin/systemctl is-active --quiet ldddns.service; then
    /bin/systemctl restart ldddns.service
fi

# preremove.sh leaves this file on an upgrade. Then the user decides whether
# the service is enabled. Older versions of preremove.sh disable the service on
# an upgrade and leave no file, so the service must be enabled again.
if [ -e /run/ldddns-upgrade ]; then
    rm -f /run/ldddns-upgrade
    exit 0
fi

state="$(/bin/systemctl is-enabled ldddns.service 2> /dev/null || true)"

case "${state}" in
    # A masked service cannot be enabled.
    enabled | masked | masked-runtime) ;;
    *)
        /bin/systemctl enable --now ldddns.service
        ;;
esac
