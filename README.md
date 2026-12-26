# Local Docker Development DNS

A systemd service that will monitor your Docker host and provide
DNS names for the containers.

The service broadcasts the domain names using multicast DNS
(a.k.a. mDNS, zeroconf, Bonjour, Avahi).

A limitation of this is that domains name can only be on the `.local`
TLD and only have one level below the TLD. A benefit is that you don't
have to change your DNS server or configure stuff in `/etc/resolv` or
similar.

If the containers also have exposed ports (and the ports can be looked
up in `/etc/services`, or you [set the services with a
label](#labels-on-a-container)) the service will also broadcast the
service/domain for service discovery. I.e., `_https._tcp.` for
<https://my-example.local> (a.k.a. DNS-SD). Only _one_ domain name can
be broadcast per service per container.

Per default domain names will be generated from the `VIRTUAL_HOST`
environment variable is present (several hostnames can be separated by
space or comma) and from the container name.

If the hostnames do not fulfill the rule of being on the `.local` TLD
and have only one level below the service will rewrite it.
I.e. `my.example.com` will be rewritten to `my-example.local`.

## Configuration

You can configure where the service should look for hostnames:

* Environment variables (configured with `env:<VAR_NAME>`) - several
  hostnames can be separated by spaces or commas.
* Container name (configured with `containerName`) - the container
  name will never be a valid hostname to begin with, but as mentioned
  the `ldddns` will rewrite it into one.
* Labels (configured with `label:<label.name>`) - several hostnames
  can be separated by spaces or commas.

You configure `ldddns` in the file `/etc/ldddns/config.yaml`. For
example:

```yaml
hostname_lookup:
  - env:VIRTUAL_HOST
  - label:org.example.my.hostname
  - env:OTHER_VAR
  - containerName
```

This will create a hostname for all hostnames in the `VIRTUAL_HOST`
environment variable, the `org.example.my.hostname` label, the
`OTHER_VAR` environment variable, and the container name.

The first hostname found will be broadcast as a DNS-SD service.

If `hostname_lookup` contains a value that `ldddns` does not know,
`ldddns` logs a warning when it starts and ignores the value.

Containers started with `docker compose run` are ignored by default. To
include them, set `ignore_docker_compose_oneoff` to `false`.

After you change the file, restart the service:

```console
sudo systemctl restart ldddns.service
```

The default configuration is the equivalent of this file:

```yaml
hostname_lookup:
  - env:VIRTUAL_HOST
  - containerName
ignore_docker_compose_oneoff: true
gops: false
```

If the file does not exist, `ldddns` uses the defaults. If the file is
not valid or contains an unknown setting, `ldddns` logs an error and does
not start.

### Environment variables

You can also set the configuration with environment variables in a
systemd unit override file. An environment variable replaces the setting
in `/etc/ldddns/config.yaml`:

| Setting                        | Environment variable                  |
| ------------------------------ | ------------------------------------- |
| `hostname_lookup`              | `LDDDNS_HOSTNAME_LOOKUP`              |
| `ignore_docker_compose_oneoff` | `LDDDNS_IGNORE_DOCKER_COMPOSE_ONEOFF` |
| `gops`                         | `LDDDNS_GOPS`                         |

To make the override file, run `sudo systemctl edit ldddns.service`.
Separate the items of a list with commas:

```ini
[Service]
Environment=LDDDNS_HOSTNAME_LOOKUP=env:VIRTUAL_HOST,containerName
```

### Labels on a container

You can change how `ldddns` handles one container with labels on that
container:

* `dk.arnested.ldddns.services` sets the services that `ldddns`
  announces for service discovery. Each service has the form
  `<service>:<port>` or `<service>:<port>/<protocol>`. The protocol is
  `tcp` (the default) or `udp`. Separate several services with spaces
  or commas.
* `dk.arnested.ldddns.ignore` tells `ldddns` to skip the container when
  the value is `true`. The container gets no hostname and no services.

For example, this Compose file announces a web service on port 3000 and
skips the database:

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

The services in the label replace the services that `ldddns` finds from
the exposed ports. If the label is empty, `ldddns` announces no services
for the container, but the container keeps its hostnames. If a service
in the label is not valid, `ldddns` logs a warning and skips that
service.

### Debugging with gops

`ldddns` can run an agent for [gops](https://github.com/google/gops), a
tool that examines Go processes. The agent is off by default. It listens
on a local TCP port, and the systemd unit blocks TCP. To turn the agent
on, set `gops` to `true` in `/etc/ldddns/config.yaml`. Then allow local
TCP in a systemd unit override file:

```ini
[Service]
Environment=GOPS_CONFIG_DIR=/run/ldddns
RuntimeDirectory=ldddns
PrivateNetwork=no
IPAddressAllow=localhost
RestrictAddressFamilies=AF_INET
```

If the agent cannot start, `ldddns` logs an error and runs without it.

## Install

For Pop!_OS, Ubuntu, Debian and the like, download the `.deb` package
file from the [latest
release](https://github.com/arnested/ldddns/releases/latest) and open
it or run:

```console
sudo dpkg -i ldddns_1.0.0_linux_amd64.deb
```

Or just run the following command which will download and install the
latest package for you:

```console
curl -fsSL https://ldddns.arnested.dk/install.sh | bash
```

For other distributions download the binary from the [latest
release](https://github.com/arnested/ldddns/releases/latest) and
create a systemd service unit file yourself based on
[`ldddns.service`](https://github.com/arnested/ldddns/blob/main/systemd/ldddns.service).

### Updates

When you install the package it will add an APT source list so, you
will receive future updates to `ldddns` along with your other system
updates.

## Keeping an eye on things

You can get the status of the service by running:

```console
sudo systemctl status ldddns.service
● ldddns.service - Local Docker Development DNS
     Loaded: loaded (/lib/systemd/system/ldddns.service; enabled; vendor preset: enabled)
     Active: active (running) since Mon 2022-01-03 09:13:14 CET; 5 days ago
       Docs: https://ldddns.arnested.dk
   Main PID: 5414 (ldddns)
     Status: "v1.0.13; {"HostnameLookup":["env:VIRTUAL_HOST","containerName"],"IgnoreDockerComposeOneoff":true}"
      Tasks: 14 (limit: 47870)
     Memory: 13.7M
        CPU: 6.243s
     CGroup: /system.slice/ldddns.service
             └─5414 /usr/libexec/ldddns start

jan 07 12:46:11 pop-os systemd[1]: Starting Local Docker Development DNS...
jan 07 12:46:11 pop-os ldddns[5414]: Starting ldddns v1.0.13...
jan 07 12:46:11 pop-os systemd[1]: Started Local Docker Development DNS.
jan 07 12:46:11 pop-os ldddns[5414]: Rewrote hostname from "my.example.com" to "my-example.local"
jan 07 12:46:11 pop-os ldddns[5414]: added address for "my-example.local" pointing to "172.18.0.2"
jan 07 12:46:11 pop-os ldddns[5414]: added service "_https._tcp" pointing to "my-example.local"
```

Or follow the log with:

```console
sudo journalctl --follow --unit ldddns.service
```

## Bugs, thoughts, and comments

Bugs, thoughts, and comments are welcome.

Feel free to get in touch at [GitHub
Issues](https://github.com/arnested/ldddns/issues) and [GitHub
Discussions](https://github.com/arnested/ldddns/discussions).
