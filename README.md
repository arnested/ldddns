# Local Docker Development DNS

`ldddns` is a systemd service that gives each Docker container on your machine a
`.local` hostname. It announces the hostnames with multicast DNS (also known as
mDNS, zeroconf, Bonjour, or Avahi).

To install and configure `ldddns`, go to
[ldddns.arnested.dk](https://ldddns.arnested.dk). This file is for people who
want to work on the code.

## Development

You need these tools:

* [Go](https://go.dev/), in the version from [`go.mod`](go.mod)
* Docker
* Avahi and systemd, to run the service

To build the program, run this command:

```console
go build
```

To run the tests, run this command. The tests use a fake Docker and a fake
Avahi, so they do not change your system:

```console
go test ./...
```

To try your own build, stop the installed service first. Then both programs do
not announce the same hostnames:

```console
sudo systemctl stop ldddns.service
./ldddns.arnested.dk start
```

Your user must have access to Docker. The program reads
`/etc/ldddns/config.yaml`, if the file exists.

When you finish, start the installed service again with
`sudo systemctl start ldddns.service`.

### Checks

The workflows on GitHub run these checks for each push:

* `golangci-lint run .` examines the Go code.
* `go tool nilaway ./...` looks for nil pointer errors.
* `go tool wwhrd check` examines the licenses of the dependencies. Run
  `go mod vendor` first.

The [pre-commit](https://pre-commit.com/) hooks also examine the shell scripts,
the YAML files, and the Markdown files. To run all the hooks, run this command:

```console
pre-commit run --all-files
```

### Where things are

| Path                 | Content                                              |
| -------------------- | ---------------------------------------------------- |
| `*.go`               | The service: Docker events, Avahi, and configuration |
| `internal/container` | The addresses, services, and labels of a container   |
| `internal/hostname`  | How `ldddns` finds and rewrites hostnames            |
| `internal/log`       | The log                                              |
| `systemd/`           | The systemd unit                                     |
| `deb/`               | The files and scripts of the Debian package          |
| `install.sh`         | The install script, which the website also serves    |
| `website/`           | The website and the user documentation               |

## Website

The website is a [Jekyll](https://jekyllrb.com/) site in `website/`. The user
documentation is in [`website/docs/index.md`](website/docs/index.md). If you
change how `ldddns` behaves, change the documentation in the same pull request.

To see the website on your machine, run this command and open
<http://localhost:4000>:

```console
docker run --rm --interactive --tty --publish 127.0.0.1:4000:4000 \
  --user "$(id -u):$(id -g)" --volume "$PWD:/work" --workdir /work \
  --env PAGES_REPO_NWO=arnested/ldddns --entrypoint jekyll \
  ghcr.io/actions/jekyll-build-pages:v1.0.13 \
  serve --host 0.0.0.0 --source website --destination _site
```

Jekyll asks GitHub for the latest version of `ldddns` and shows it on the front
page. If you change a file, Jekyll builds the website again.

## Releases

Each merge to `main` makes a new patch release, if the tests pass. The
[release workflow](.github/workflows/release.yml) does these steps:

1. It adds a tag with the new version.
2. It builds the binaries and the Debian packages, and publishes them on GitHub.
3. It deploys the website, together with the APT source, the changelog, and
   `install.sh`.

A change to the website also makes a new release, because GitHub Pages replaces
all the files in each deployment.

## Contribute

Read [CONTRIBUTING.md](CONTRIBUTING.md) for the requirements for a pull request,
and the [code of conduct](CODE_OF_CONDUCT.md). To report a security problem, read
the [security policy](.github/SECURITY.md).

Bugs, thoughts, and comments are welcome in [GitHub
Issues](https://github.com/arnested/ldddns/issues) and [GitHub
Discussions](https://github.com/arnested/ldddns/discussions).
