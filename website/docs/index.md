---
layout: default
title: Documentation
description: >-
  How to configure ldddns: hostnames, service discovery, container labels, logs,
  and debugging.
permalink: /docs/
---

`ldddns` is a systemd service. It monitors the Docker containers on your machine
and announces a hostname for each one with multicast DNS (also known as mDNS,
zeroconf, Bonjour, or Avahi). To install it, see the [front page](/#install).

* Contents
{:toc}

## Hostnames

By default, `ldddns` looks for hostnames in two places:

1. The `VIRTUAL_HOST` environment variable of the container. Separate
   several hostnames with spaces or commas.
2. The name of the container.

You can [change where it looks](#configuration).

Multicast DNS sets two limits. A hostname must end in `.local`, and it can only
have one level below `.local`. If a hostname does not follow these rules,
`ldddns` rewrites it. For example, `my.example.com` becomes `my-example.local`.

The hostnames point to the IPv4 addresses of the container. When the container
stops or pauses, `ldddns` withdraws its hostnames.

## Service discovery

`ldddns` can also announce the services of a container, so that other programs
can find them. This is called DNS-SD. For example, `ldddns` announces
`_https._tcp` for `https://my-example.local`.

If the container exposes a port, and `/etc/services` has a name for that port,
`ldddns` announces the service. For other ports, [set the services with a
label](#labels-on-a-container).

Each service of a container has only one hostname. `ldddns` uses the first
hostname that it finds.

## Configuration

You configure `ldddns` in the file `/etc/ldddns/config.yaml`. After you change
the file, restart the service:

```console
sudo systemctl restart ldddns.service
```

The defaults are the same as this file:

```yaml
hostname_lookup:
  - env:VIRTUAL_HOST
  - containerName
ignore_docker_compose_oneoff: true
gops: false
```

If the file does not exist, `ldddns` uses the defaults. If the file is not valid
or contains an unknown setting, `ldddns` logs an error and does not start.

### Hostname lookup

The `hostname_lookup` setting is a list of the places where `ldddns` looks for
hostnames. Each item has one of these forms:

* `env:<VAR_NAME>` is an environment variable of the container. Separate several
  hostnames with spaces or commas.
* `label:<label.name>` is a label on the container. Separate several hostnames
  with spaces or commas.
* `containerName` is the name of the container. This is never a valid hostname on
  its own, so `ldddns` always rewrites it.

For example:

```yaml
hostname_lookup:
  - env:VIRTUAL_HOST
  - label:org.example.my.hostname
  - env:OTHER_VAR
  - containerName
```

With this configuration, the container gets the hostnames from all four places:
the two variables, the label, and the container name. The order is important,
because `ldddns` uses the first hostname for [service
discovery](#service-discovery).

If the list contains a value that `ldddns` does not know, `ldddns` ignores the
value. It logs a warning about this at the start.

### Docker Compose one-off containers

By default, `ldddns` ignores the containers that you start with
`docker compose run`. To include them, set `ignore_docker_compose_oneoff` to
`false`.

### Environment variables

You can also configure `ldddns` with environment variables in a systemd override
file. An environment variable replaces the setting in `/etc/ldddns/config.yaml`:

| Setting                        | Environment variable                  |
| ------------------------------ | ------------------------------------- |
| `hostname_lookup`              | `LDDDNS_HOSTNAME_LOOKUP`              |
| `ignore_docker_compose_oneoff` | `LDDDNS_IGNORE_DOCKER_COMPOSE_ONEOFF` |
| `gops`                         | `LDDDNS_GOPS`                         |

To make the override file, run this command:

```console
sudo systemctl edit ldddns.service
```

Separate the items of a list with commas:

```ini
[Service]
Environment=LDDDNS_HOSTNAME_LOOKUP=env:VIRTUAL_HOST,containerName
```

### Labels on a container

You can change how `ldddns` handles one container with labels on that container:

* `dk.arnested.ldddns.services` sets the services that `ldddns` announces for
  service discovery. Each service has the form `<service>:<port>` or
  `<service>:<port>/<protocol>`. The protocol is `tcp` (the default) or `udp`.
  Separate several services with spaces or commas.
* `dk.arnested.ldddns.ignore` tells `ldddns` to skip the container. If the value
  is `true`, the container gets no hostname and no services.

For example, this Compose file announces a web service on port 3000 and skips the
database:

```yaml
services:
  web:
    image: my-web-app
    labels:
      dk.arnested.ldddns.services: "http:3000"
  database:
    image: mariadb
    labels:
      dk.arnested.ldddns.ignore: "true"
```

The services in the label replace the services that `ldddns` finds from the
exposed ports. If the label is empty, `ldddns` announces no services for the
container, but the container keeps its hostnames. If a service in the label is
not valid, `ldddns` logs a warning and skips that service.

## Updates

The package adds an APT source to your system. You get new versions of `ldddns`
together with your other system updates.

## Keeping an eye on things

To see the status of the service, run this command:

```console
sudo systemctl status ldddns.service
● ldddns.service - Local Docker Development DNS
     Loaded: loaded (/usr/lib/systemd/system/ldddns.service; enabled; preset: enabled)
     Active: active (running) since Sat 2026-12-26 10:45:40 CET; 54min ago
       Docs: https://ldddns.arnested.dk/docs/
   Main PID: 5414 (ldddns)
     Status: "version v1.2.5; {"Gops":false,"HostnameLookup":["env:VIRTUAL_HOST","containerName"],"IgnoreDockerComposeOneoff":true}"
      Tasks: 12 (limit: 61141)
     Memory: 5.6M (peak: 9.2M)
        CPU: 108ms
     CGroup: /system.slice/ldddns.service
             └─5414 /usr/libexec/ldddns start
```

The status line shows the version and the configuration that `ldddns` uses.

To follow the log, run this command:

```console
sudo journalctl --follow --unit ldddns.service
```

When a container starts, the log shows its hostnames and services:

```text
Rewrote hostname from "my.example.com" to "my-example.local"
added address for "my-example.local" pointing to "172.18.0.2"
added service "_https._tcp" pointing to "my-example.local"
```

## Debugging with gops

`ldddns` can run an agent for [gops](https://github.com/google/gops), a tool that
examines Go processes. The agent is off by default. It listens on a local TCP
port, and the systemd unit blocks TCP.

To turn the agent on, set `gops` to `true` in `/etc/ldddns/config.yaml`. Then
allow local TCP in a systemd override file:

```ini
[Service]
Environment=GOPS_CONFIG_DIR=/run/ldddns
RuntimeDirectory=ldddns
PrivateNetwork=no
IPAddressAllow=localhost
RestrictAddressFamilies=AF_INET
```

If the agent cannot start, `ldddns` logs an error and runs without it.

## Bugs, thoughts, and comments

Report a bug in [GitHub Issues](https://github.com/arnested/ldddns/issues). Ask
a question or share an idea in [GitHub
Discussions](https://github.com/arnested/ldddns/discussions).
