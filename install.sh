#!/usr/bin/env bash

# shellcheck disable=SC2292
if [ -z "${BASH}" ]; then
    echo >&2 Please run the install with bash.
    exit 1
fi

aptget="$(command -v apt-get || true)"
aptdcon="$(command -v aptdcon || true)"
pkexec="$(command -v pkexec || true)"

if [[ ! -x "${aptdcon}" && ! -x "${aptget}" ]]; then
    echo >&2 Install only runs on Debian based distributions.
    exit 2
fi

set -euo pipefail

ldddns_install() {
    tmpdir="$(mktemp --directory)"

    # Make a cleanup function
    cleanup() {
        rm --recursive --force -- "${tmpdir}"
    }
    trap cleanup EXIT
    # The _apt user must be able to read the package.
    chmod 755 "${tmpdir}"

    echo -n "Finding latest package name..."

    uname="$(uname -s)"
    arch="$(dpkg --print-architecture)"

    # The package names use the architecture names of Go.
    if [[ "${arch}" == "i386" ]]; then
        arch="386"
    fi

    checksums="$(curl --proto =https --fail --location --silent --show-error "https://github.com/arnested/ldddns/releases/latest/download/checksums.txt")"
    package="$(awk -v suffix="_${uname,,}_${arch}.deb" 'substr($2, length($2) - length(suffix) + 1) == suffix { print $2; exit }' <<< "${checksums}")"

    if [[ -z "${package}" ]]; then
        echo
        echo >&2 "Found no package for ${uname} on ${arch}."
        exit 3
    fi

    echo " ${package}"

    echo "Downloading ${package}..."
    curl --proto =https --fail --location --progress-bar --output "${tmpdir}/${package}" "https://github.com/arnested/ldddns/releases/latest/download/${package}"

    echo "Installing ${package}..."

    if [[ -x "${aptdcon}"  ]]; then
        # yes always fails when aptdcon closes the pipe.
        { yes || true; } | aptdcon --hide-terminal --install "${tmpdir}/${package}" > /dev/null
    elif [[ -x "${pkexec}"  ]]; then
        pkexec apt-get install --yes "${tmpdir}/${package}"
    else
        sudo apt-get install --yes "${tmpdir}/${package}"
    fi
}

ldddns_install
