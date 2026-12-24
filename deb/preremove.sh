#!/bin/sh

set -e

case "$1" in
    upgrade)
        # Tell postinstall.sh to keep the state of the service.
        touch /run/ldddns-upgrade
        ;;
    remove)
        if /bin/systemctl is-active --quiet ldddns.service; then
            /bin/systemctl stop ldddns.service
        fi

        if /bin/systemctl is-enabled --quiet ldddns.service; then
            /bin/systemctl disable --now ldddns.service
        fi
        ;;
    *) ;;
esac
