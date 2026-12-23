<h1 align="center"><img src="assets/wordmark.svg" alt="bivvy" width="360"></h1>

Lightweight Linux VMs from stock cloud images: Vagrant's workflow on modern
Linux parts.

- **Stock images.** Uses the cloud images that distributions publish, unmodified.
- **No root.** Networking and shared folders run as your user.
- **No daemon.** Each running VM has one small supervisor process.
- **Nothing in the guest.** Access is plain SSH.

It drives [Cloud Hypervisor](https://www.cloudhypervisor.org/),
[passt](https://passt.top/), [virtiofsd](https://gitlab.com/virtio-fs/virtiofsd)
and [cloud-init](https://cloud-init.io/).

## Install

You need an x86-64 Linux host with KVM, plus:

```sh
sudo apt install passt virtiofsd openssh-client   # Debian, Ubuntu
sudo dnf install passt virtiofsd openssh-clients  # Fedora
```

Then download a [release](https://github.com/virtualstaticvoid/bivvy/releases), and check
the host:

```sh
version=0.1.0     # the release you want
url=https://github.com/virtualstaticvoid/bivvy/releases/download/v$version
curl -fLO "$url/bivvy_${version}_linux_amd64.tar.gz" -fLO "$url/SHA256SUMS"
sha256sum -c SHA256SUMS && mkdir -p ~/.local/bin &&
  tar -xzf "bivvy_${version}_linux_amd64.tar.gz" -C ~/.local/bin bivvy
bivvy doctor
```

Or build it from source with [Task](https://taskfile.dev) and Docker (Go itself is not
needed):

```sh
task install      # to ~/.local/bin
```

bivvy downloads Cloud Hypervisor and its firmware when they are first needed, and
checks them against known digests. [You can change](#cloud-hypervisor-version) which
releases it uses.

## Quick start

```sh
bivvy init                  # writes bivvy.yaml
bivvy up                    # creates and boots the VM
bivvy ssh                   # your project is in /workspace
bivvy exec -- uname -a
bivvy stop
bivvy destroy
```

Or without a project:

```sh
bivvy up --name box --image debian:13 -p 8080:80 -v ./site:/srv/site
bivvy ssh box
```

[examples](examples) has complete projects: Docker Compose, Django with a worker, and a
Go web application.

## Project file

`bivvy.yaml` is found in the working directory or its parents.

```yaml
name: myapp                 # default: the directory's name
defaults:                   # inherited by every VM
  image: ubuntu:26.04
vms:
  web:
    cpus: 4
    memory: 4G
    disk: 40G
    user: bivvy
    address: 127.0.2.1      # host address for SSH and published ports
    domains:                # names for the address
      - myapp.local
    manage_hosts: true      # keep the domains in /etc/hosts
    ports:
      - 8080:80             # [bind:]host:guest[/udp]; binds address by default
      - 0.0.0.0:8443:443
    mounts:
      - .:/workspace        # host:guest[:ro]
    provision:
      - inline: apt-get update && apt-get install -y nginx
      - path: ./setup.sh
        privileged: false   # run as the user instead of root
    cloud_init: ./user-data.yaml
  db:
    image: debian:13
```

| Setting | Default | Can change later |
|---|---|---|
| `image` | `ubuntu:26.04` | no |
| `cpus`, `memory` | `2`, `2G` | at the next start |
| `disk` | `20G` | no |
| `user` | `bivvy` | no |
| `address` | `127.0.0.1` | at the next start |
| `domains` | none | at the next start |
| `manage_hosts` | `true` | at the next start |
| `ports`, `mounts` | none | at the next start |
| `provision` | none | yes, with `bivvy provision` |
| `cloud_init` | none | no |

- Lists in a VM replace those in `defaults`; they are not combined.
- Provisioning runs on the first `up`. Inline steps run in Bash with `set -e`.
- `cloud_init` runs once, before the mounts exist: use it to install software, and
  `provision` for steps that need your project's files.
- `cloud_init` is added to bivvy's own user-data and cannot remove its login user.
- Files that the guest creates in a mount belong to you on the host, whichever
  guest user wrote them.

## Commands

| | |
|---|---|
| `up`, `create`, `start`, `stop`, `restart`, `destroy` | Lifecycle. Without a name they act on every VM of the project |
| `list`, `status`, `logs [-f]` | State and console output; `list` and `status` take `--json`. `logs` removes terminal control codes unless given `--raw` |
| `ssh`, `exec`, `cp`, `ssh-config` | Use a VM |
| `provision` | Run the provisioning steps again |
| `snapshot create\|list\|restore\|delete` | Save and restore the disk of a stopped VM |
| `image list\|pull\|rm` | Manage downloaded images |
| `init`, `validate`, `doctor` | Set up |
| `hosts` | Bring the domains in `/etc/hosts` up to date |

Outside its project, a VM goes by its ID from `bivvy list`, such as `myapp-web`.

## Images

`bivvy image list` shows the built-in names. An image can also be an `https://` URL
(add `#sha256=<digest>` to verify it) or a file such as `./disk.qcow2`. It must be
an uncompressed qcow2 or raw disk that boots with UEFI and runs cloud-init.

Add names of your own in `~/.config/bivvy/images.yaml`:

```yaml
debian:sid:
  url: https://cloud.debian.org/images/cloud/sid/daily/latest/debian-sid-genericcloud-amd64-daily.qcow2
  checksums: https://cloud.debian.org/images/cloud/sid/daily/latest/SHA512SUMS
```

`arch:latest` takes about 45 seconds to boot rather than 15, because its SSH server
waits for the clock to be synchronised.

A downloaded image is reused until `bivvy image pull` fetches a newer one. Existing
VMs keep the image they were created from.

Checksum files come from the same server as the images, over HTTPS. They catch
damaged downloads, but not a compromised publisher.

## Networking and isolation

VMs reach the internet and your local network through the host. They cannot reach
services on the host's loopback address, or each other. Nothing reaches a VM except
through its published ports and an SSH port on a loopback address.

With an `address` of its own, a VM can use the same port numbers as other VMs. Any
address in `127.0.0.0/8` works without setting up the host. It cannot be an address that other machines can reach. To let them in,
give a port its own bind address, such as `0.0.0.0:8443:443`. Linux reserves
host ports below 1024 for root, so bivvy publishes them 8000 higher: 80 as 8080 and 443
as 8443. `up` and `status` show the port in use. To allow port 80 and above for every user
of the host, run the command that `bivvy doctor` shows.

A writable mount gives the guest your own rights in that directory. virtiofsd runs in
a namespace that contains nothing else of the host's files.

## Domain names

With `domains`, or `--domain` for a VM without a project, a VM's address gets names:

```yaml
vms:
  api:
    address: 127.0.2.1
    domains: [api.myapp.local]
    ports: ["80:8000"]      # http://api.myapp.local, or :8080 if port 80 needs root
```

bivvy keeps them in `/etc/hosts`, which only root can change. `up`, `start` and `restart`
therefore ask for your password through `sudo`, but only if the file has to change, which
is usually the first time. `destroy` removes the names again.

- bivvy adds one line per VM, marked `# bivvy: ID`, and leaves the others alone. The
  previous version is kept in `/etc/hosts.bivvy.bak`.
- Without `sudo` or a password, the VM still starts, and bivvy shows the lines to add.
  `bivvy hosts` tries again, and `bivvy hosts --print` only prints the lines.
- To resolve the names yourself, for example with your own DNS server, set
  `manage_hosts: false` on a VM or in `defaults`, or use `--no-hosts` with `--domain`.
  Starting and destroying the VM then leave the file alone and need no password. If the VM
  already has a line, `bivvy hosts` removes it.
- Wildcards are not possible, so list every name. Names ending in `.localhost` are not
  either: browsers always take those for `127.0.0.1`.
- The names work on the host only, not inside the VMs.

## Cloud Hypervisor version

`bivvy doctor` shows which releases of Cloud Hypervisor and its firmware are used. To use
another release or a mirror, create `~/.local/share/bivvy/downloads.json`:

```json
{
  "cloud-hypervisor": {
    "version": "v55.0",
    "url": "https://mirror.example.com/cloud-hypervisor-static",
    "sha256": "ce7133bf535ed5a4e2a63ea1f26025445a5b1241f73ddfb81ff2fbcb2e803a59"
  }
}
```

An entry needs all three fields; `firmware` takes the same ones. Whatever the file leaves
out follows bivvy's own choice, and changes when you update bivvy.

VMs use a change from their next start. Cloud Hypervisor must be v55.0 or later, as bivvy
uses options that older releases lack. bivvy is only tested with its own choices.

## Files

| | |
|---|---|
| `~/.local/share/bivvy/downloads.json` | Your own choice of Cloud Hypervisor and firmware |
| `~/.local/share/bivvy` | VMs, disks and snapshots |
| `~/.cache/bivvy` | Images and downloaded tools. VM disks build on these images, so do not delete the directory while you have VMs |
| `~/.config/bivvy/images.yaml` | Your own image names |

The `XDG_*_HOME` variables are respected.

## Development

[ARCHITECTURE.md](ARCHITECTURE.md) explains how bivvy works, with diagrams.

```sh
task build test lint
task e2e                                # real VMs; downloads several GB of images
task e2e -- -test.run 'Use|Snapshot'    # only some tests
```

The Go dependencies are in `vendor/`. After changing `go.mod`, run `task tidy` to update them.

To release, push a tag such as `v0.1.0`. [CI](.github/workflows/ci.yml) runs every test, then
publishes the binary. A tag with a hyphen, such as `v0.1.0-rc1`, becomes a pre-release.

## License

[MIT](LICENSE). Copyright (c) 2026 Chris Stefano <virtualstaticvoid@gmail.com>
