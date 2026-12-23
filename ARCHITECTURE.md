# Architecture

How bivvy works inside. For how to use it, see the [README](README.md).

bivvy is one Go binary that prepares disks and configuration, then runs four existing
programs: `cloud-hypervisor` boots the VM, `passt` connects it to the network,
`virtiofsd` shares folders, and `ssh` reaches the guest. cloud-init, already present
in stock cloud images, sets the guest up on its first boot.

Four decisions shape the rest:

| Decision | Consequence |
|---|---|
| No daemon | Each running VM has its own supervisor process. All other state is files |
| No root on the host | User-mode networking and unprivileged file sharing |
| Stock images only | Firmware boots the image as published, and cloud-init configures it |
| No guest agent | Everything after boot happens over SSH |

**Contents:** [System](#system) · [Networking](#networking) · [Storage](#storage) ·
[Shared folders](#shared-folders) · [Code structure](#code-structure) ·
[Lifecycle](#lifecycle) · [Failure handling](#failure-handling) ·
[Security boundaries](#security-boundaries)

## System

A command such as `bivvy up` does its work and exits. What stays behind is one group of
processes per running VM, all running as the invoking user.

```mermaid
flowchart TB
    user([User])

    subgraph host["Linux host, all as the invoking user"]
        cli["bivvy command<br/>short-lived"]
        ssh["ssh / scp"]
        files[("VM directory<br/>~/.local/share/bivvy/vms/ID")]

        subgraph group["One group per running VM"]
            sup["bivvy __supervise ID"]
            vfs["virtiofsd<br/>one per mount"]
            passt["passt"]
            vmm["cloud-hypervisor"]
        end

        kvm[["/dev/kvm"]]
    end

    subgraph guest["Guest, a stock cloud image"]
        kernel["Linux kernel<br/>virtio drivers"]
        ci["cloud-init"]
        sshd["sshd"]
    end

    user --> cli
    cli -->|"creates, reads"| files
    cli -->|"starts, detached"| sup
    cli -->|"runs"| ssh
    cli -.->|"power button, shutdown<br/>API socket"| vmm
    sup -->|"1. starts"| vfs
    sup -->|"2. starts"| passt
    sup -->|"3. starts, polls state"| vmm
    vmm <-->|"vhost-user socket"| passt
    vmm <-->|"vhost-user socket"| vfs
    vmm --- kvm
    vmm ==>|"runs"| kernel
    ci -->|"sets up user, keys"| sshd
    ssh -->|"address:22xxx"| passt
    passt -.->|"forwards to port 22"| sshd
```

- **The supervisor** starts the helpers, waits for the VMM to exit and cleans up. The
  helpers go first because the VMM connects to their sockets when it starts.
- **vhost-user** lets passt and virtiofsd read and write guest memory directly. The VM's
  memory is therefore allocated as shared.
- **cloud-hypervisor and its firmware** are pinned by version and SHA-256 in
  `internal/tools`, and downloaded when first needed. The user can override either in
  `~/.local/share/bivvy/downloads.json`. passt, virtiofsd and ssh come from the host's
  packages.

## Networking

Each VM has its own passt process. passt speaks Ethernet to the guest on one side and
uses ordinary host sockets on the other, so it needs no bridge, TAP device, firewall
rule or privilege.

```mermaid
flowchart LR
    subgraph guest["Guest"]
        app["Service on :80"]
        sshd["sshd on :22"]
        nic["virtio-net<br/>PCI segment 1"]
    end

    subgraph host["Host"]
        passt["passt"]
        subgraph listen["Listening sockets"]
            sshport["address:22000-22999<br/>chosen per VM"]
            pub["address:8080<br/>published port"]
        end
        resolver["Host's DNS resolver"]
        lo["Other loopback services"]
    end

    net(("LAN and<br/>internet"))
    client["bivvy ssh"]
    browser["Browser"]

    app --- nic
    sshd --- nic
    nic <-->|"Ethernet frames<br/>vhost-user"| passt
    client --> sshport --> passt
    browser --> pub --> passt
    passt -->|"queries to 169.254.1.1"| resolver
    passt -->|"outbound TCP, UDP"| net
    passt -.-x|"blocked by --no-map-gw"| lo
```

| Traffic | Path |
|---|---|
| Guest to internet or LAN | passt opens a host socket for each connection, so it appears to come from the host |
| Guest DNS | passt tells the guest to use `169.254.1.1` and forwards queries to the host's resolver. This also works when that resolver listens only on loopback, as with systemd-resolved |
| Host to guest SSH | The first free port from 22000 on the VM's `address`, stored in `vm.json`. If it is taken at a later start, another is chosen |
| Host to published port | The VM's `address` unless the port gives its own bind address. Ports that need root are moved up by 8000. Checked for conflicts before launch |
| Guest to host loopback | Not possible. passt would normally map the gateway address to the host, and `--no-map-gw` turns that off |
| VM to VM | No shared network. Each guest sees only its own passt |

`address` is a setting of each VM and defaults to `127.0.0.1`. It must be an IPv4 loopback
address, so the SSH port is never open to other machines. passt listens on it directly.

### Domain names

A VM's `domains` become a line in the host's `/etc/hosts`, marked with the VM's ID. The
`hosts` package works out what the file should contain, and nothing happens if it already
does. Otherwise bivvy runs its hidden `__hosts` command through `sudo`, with the wanted
lines as arguments. That command validates them again, locks the file, saves a copy and
writes in place, which keeps the file's owner, mode and SELinux label.

With `manage_hosts: false`, commands that start or destroy the VM skip all of this. Only
`bivvy hosts` still edits the file, to remove a line from before the setting changed.

`/etc/hosts` was chosen because it works for every program and any loopback address,
without a server. The alternatives are weaker: Ubuntu's mDNS lookup rejects `.local` names
with more than two labels, `.localhost` always means `127.0.0.1`, and a DNS server needs
root to be put into use as well.

The guest gets its address by DHCP from passt, which hands out a copy of the host's own
address and routes.

### Why the network card is on a second PCI segment

The firmware drives only devices on the first PCI segment. passt releases from before
May 2026, including the one in Ubuntu 26.04, abort if a connection arrives while the
firmware's network driver is active. bivvy polls the SSH port from the moment the VM
starts, and users may connect to published ports, so that would happen on most boots.
On segment 1 only the guest's kernel sees the card.

### How SSH trust is set up

bivvy generates both the login key and the guest's host key before the first boot, and
passes them in through the seed disk. The host key is therefore known in advance, and
`StrictHostKeyChecking=yes` holds from the first connection.

## Storage

```mermaid
flowchart LR
    mirror(("Distribution's<br/>download server"))

    subgraph cache["~/.cache/bivvy, shared by all VMs"]
        base[("images/DIGEST.img<br/>never changes")]
        tools["tools/<br/>cloud-hypervisor, CLOUDHV.fd"]
    end

    subgraph vm["~/.local/share/bivvy/vms/ID"]
        overlay[("disk.qcow2<br/>overlay with the VM's writes")]
        seed[("seed.iso<br/>cloud-init data")]
        snap[("snapshots/NAME.qcow2")]
        meta["vm.json, SSH keys,<br/>known_hosts, logs"]
    end

    subgraph guest["Guest"]
        vda["Root disk"]
        vdb["cidata disk, read-only"]
    end

    mirror -->|"pull, verify checksum"| base
    overlay -->|"backing file"| base
    snap -->|"backing file"| base
    overlay <-->|"snapshot create, restore<br/>while stopped"| snap
    overlay --- vda
    seed --- vdb
```

- **Images** are stored under their SHA-256 digest and never modified. Pulling a newer
  version adds a file, and existing VMs keep the one they were created from.
  `image rm` refuses to remove an image that a VM uses.
- **Overlays** start empty and hold only what the guest writes. `internal/disk` writes
  the qcow2 header itself, so `qemu-img` is not needed. The guest grows its root
  filesystem to the configured size on first boot.
- **The seed** is a small ISO labelled `cidata`, which cloud-init's NoCloud source looks
  for. It holds the login user (with the host user's UID, so that file ownership
  matches), SSH keys and hostname. A `cloud_init` file from the project is added as a
  second part that appends to these settings.
- **Snapshots** are copies of the overlay, using shared blocks where the filesystem
  supports them. They hold the disk only, not memory.

Two more directories sit beside `vms/`. `locks/` holds lock files, and `run/HASH/` holds
the sockets and process list of a running VM. The hash keeps socket paths under the
107-byte limit. They are not in `$XDG_RUNTIME_DIR` because the AppArmor profile shipped
with passt allows sockets only below `$HOME` and `/tmp`.

## Shared folders

Each mount has its own virtiofsd, which runs in a user namespace that contains only the
shared directory. An unprivileged process cannot create files for other users, so
ownership is translated:

```mermaid
flowchart LR
    subgraph guest["Guest"]
        g0["Any guest user,<br/>including root"]
        g1["Files appear to belong<br/>to the login user"]
    end
    v["virtiofsd<br/>as root of its own<br/>user namespace"]
    h["Host files owned by<br/>the invoking user"]

    g0 -->|"writes"| v -->|"stored as"| h
    h -->|"read"| v -->|"shown as"| g1
```

Over SSH, bivvy keeps a marked block in the guest's `/etc/fstab`, rewritten at every
start. Mounts therefore return when the guest reboots by itself, and disappear when
they are removed from the project file. Services that start at boot may already be using
a mount by then, so one that stays is adjusted in place rather than unmounted.

## Code structure

### Packages

```mermaid
flowchart TB
    cli["<b>cli</b><br/>commands, target names, output"]
    vm["<b>vm</b><br/>state, lifecycle, supervisor, snapshots"]

    subgraph build["Files the VM boots from"]
        image["<b>image</b><br/>catalogue, download, cache"]
        seed["<b>seed</b><br/>cloud-init ISO"]
        disk["<b>disk</b><br/>qcow2 overlay, copying"]
    end

    subgraph wrap["Wrappers around programs"]
        hypervisor["<b>hypervisor</b><br/>VMM arguments, API client"]
        network["<b>network</b><br/>passt arguments, ports"]
        share["<b>share</b><br/>virtiofsd arguments, fstab"]
        sshx["<b>sshx</b><br/>keys, ssh, scp"]
    end

    hosts["<b>hosts</b><br/>names in /etc/hosts"]

    subgraph base["Used throughout"]
        config["<b>config</b><br/>bivvy.yaml, VM settings"]
        tools["<b>tools</b><br/>finds or downloads programs"]
        paths["<b>paths</b><br/>directories"]
    end

    cli --> vm
    cli --> hosts
    hosts --> base
    vm --> build
    vm --> wrap
    build --> base
    wrap --> base
```

Arrows show the direction of imports between layers. `cli` also uses lower layers
directly where no VM is involved, for example for `bivvy image pull`.

Only `vm` starts long-running processes. `hypervisor`, `network` and `share` turn
settings into argument lists, which makes them testable without a VM.

### Main types

```mermaid
classDiagram
    direction LR

    class Project {
        +string Name
        +string Dir
        +map~string, Spec~ VMs
    }
    class Spec {
        +string Image
        +int CPUs
        +uint64 Memory
        +uint64 Disk
        +string User
        +string Address
        +string CloudInit
    }
    class Port {
        +string Bind
        +int Host
        +int Guest
        +string Proto
    }
    class Mount {
        +string Host
        +string Guest
        +bool ReadOnly
    }
    class Provisioner {
        +string Inline
        +string Path
        +bool Privileged
    }
    class Definition {
        +string ID
        +string Name
        +string Project
    }
    class VM {
        +string ID
        +string Project
        +string MAC
        +int SSHPort
        +bool Provisioned
        +Running() bool
        +WaitReady() error
        +SSH() Target
        +Snapshots() Snapshot[]
    }
    class Image {
        +string Digest
        +string Ref
        +string Format
        +uint64 Size
        +Path() string
    }
    class Snapshot {
        +string Name
        +time Created
        +bool Provisioned
    }
    class Target {
        +string User
        +string Address
        +int Port
        +string KeyFile
        +string KnownHosts
        +Run() error
        +Copy() error
        +Wait() error
    }
    class session {
        -Cmd[] cmds
        -chan exits
        -run() rebooted
        -watch() rebooted
        -teardown()
    }
    class Client {
        +State() string
        +PowerButton() error
        +Shutdown() error
    }

    Project "1" *-- "1..*" Spec
    Spec "1" *-- "*" Port
    Spec "1" *-- "*" Mount
    Spec "1" *-- "*" Provisioner
    Definition *-- Spec
    Definition ..> VM : Create
    VM *-- Spec
    VM *-- Image
    VM "1" o-- "*" Snapshot
    VM ..> Target : SSH
    session --> VM
    session --> Client
```

`VM` is what `vm.json` stores. A `Definition` is what the project file or command line
asks for. At each start the changeable settings are copied from the definition to the
VM, and bivvy warns if a fixed one (image, disk size, user, cloud-init) differs.
`session` is one boot of a VM and exists only inside the supervisor.

## Lifecycle

### States

```mermaid
stateDiagram-v2
    direction LR
    state "not created" as none
    state "running" as running {
        direction LR
        state "booting" as boot
        state "ready" as ready
        [*] --> boot
        boot --> ready : SSH and cloud-init done, mounts set up
        ready --> boot : guest reboots
    }

    [*] --> none
    none --> stopped : create
    stopped --> running : start
    running --> stopped : stop, guest poweroff or crash
    stopped --> stopped : snapshot create or restore
    stopped --> none : destroy
    running --> none : destroy
```

`up` combines create, start and the first provisioning. bivvy reports only *not
created*, *stopped* and *running*. The inner states show what `start` waits for, and are
not stored.

### `bivvy up` for a new VM

```mermaid
sequenceDiagram
    actor User
    participant CLI as bivvy up
    participant Sup as Supervisor
    participant Help as virtiofsd, passt
    participant VMM as cloud-hypervisor
    participant Guest

    User->>CLI: bivvy up
    CLI->>CLI: read bivvy.yaml

    rect rgba(128, 128, 128, 0.12)
        Note over CLI: Create
        CLI->>CLI: get image from the cache, or pull it
        CLI->>CLI: choose MAC and SSH port, generate keys
        CLI->>CLI: write seed.iso, disk.qcow2 and vm.json
    end

    rect rgba(128, 128, 128, 0.12)
        Note over CLI: Start
        CLI->>CLI: check KVM, programs, mounts and ports
        CLI->>Sup: start detached, with a pipe for the result
        Sup->>Sup: lock run.lock
        Sup->>Help: start each, wait for its socket
        Sup->>VMM: start
        VMM->>Help: connect
        VMM->>Guest: firmware boots the image
        loop until Running
            Sup->>VMM: vm.info
        end
        Sup-->>CLI: ok
    end

    rect rgba(128, 128, 128, 0.12)
        Note over CLI: Wait until ready
        Guest->>Guest: cloud-init applies the seed
        loop until login works
            CLI->>Guest: ssh true
        end
        CLI->>Guest: cloud-init status --wait
        CLI->>Guest: update /etc/fstab and mount
    end

    opt not provisioned yet
        CLI->>Guest: run each provisioning step
        CLI->>CLI: record as provisioned
    end
    CLI-->>User: ready
```

The new VM is built in a temporary directory and renamed into place when complete, so
an interrupted create leaves no half-made VM.

### `bivvy stop`

```mermaid
sequenceDiagram
    participant CLI as bivvy stop
    participant VMM as cloud-hypervisor
    participant Guest
    participant Sup as Supervisor

    loop every 5 s, for up to 60 s
        CLI->>VMM: vm.power-button
        VMM->>Guest: ACPI power button
    end
    alt guest shuts down
        Guest->>VMM: power off
        VMM-->>Sup: exits
    else timeout, or --force
        CLI->>VMM: vmm.shutdown
        VMM-->>Sup: exits
        CLI->>CLI: kill whatever is left
    end
    Sup->>Sup: end helpers, remove sockets
    Sup-->>CLI: run.lock is released
```

The request is repeated because a guest that is still booting ignores it.

### Inside the supervisor

```mermaid
flowchart TB
    start([Start]) --> lock["Lock run.lock"]
    lock --> launch["Start virtiofsd, passt, VMM"]
    launch --> report["Report ok to the command"]
    report --> watch{"Wait for<br/>an event"}
    watch -->|"VMM exited:<br/>poweroff or crash"| down["Tear down"]
    watch -->|"helper died, VM still<br/>running 3 s later"| down
    watch -->|"VMM alive, but its VM<br/>is shut down: reboot"| again["Tear down"]
    again --> launch
    down --> done([Exit, lock released])
```

A guest reboot restarts the whole group. passt and virtiofsd exit when the VMM
disconnects, so the VMM cannot reset the VM by itself. Instead it is told to exit on
poweroff but only shut the VM down on reset (`--guest-reset-action shutdown-vm`). The
supervisor polls once a second and can therefore tell the two apart.

## Failure handling

| Situation | What happens |
|---|---|
| Is the VM running? | Commands ask whether `run.lock` is held. The kernel releases it however the supervisor ends, so it cannot go stale as a PID file can |
| Supervisor is killed | The kernel kills its children (`PR_SET_PDEATHSIG`). The next start or stop also kills leftovers from `processes.json`, matching PID and start time so that a reused PID is safe |
| VMM or helper dies | The supervisor ends the rest and records the reason in `supervisor.log` |
| Launch fails | The error returns through the pipe and is printed by the command |
| Two commands on one VM | A lock per VM makes the second fail with a clear message. Choosing SSH ports has its own lock |
| Damaged download | Checksums are verified before a file is moved into the cache. An image URL of your own without a checksum only gives a warning |

Logs are in the VM's directory: `console.log` (shown by `bivvy logs`),
`supervisor.log`, `cloud-hypervisor.log`, `passt.log` and `virtiofsd-N.log`.

## Security boundaries

- **The guest is untrusted; its operator is not.** The guest is isolated by KVM and the
  VMM. All host processes run without root.
- **Root on the host** is used for one thing: `sudo bivvy __hosts` edits `/etc/hosts` when
  a VM's `domains` change. It accepts only VM IDs, loopback addresses and valid names. Do
  not make it passwordless: the binary is writable by the user, so that would give root to
  anything running as them.
- **Network:** a guest can reach whatever the host can reach on the LAN and internet,
  but not the host's loopback services. That includes services listening on the host's
  other addresses, such as a container bridge.
- **Files:** a guest reaches only its mounts, with the invoking user's rights there. Use
  `:ro` where writing is not needed.
- **Terminal output:** `bivvy logs` strips control sequences, as a guest could otherwise
  drive the user's terminal.
- **Secrets:** each VM has its own SSH keys. Its directory is mode 0700 and keys are
  0600. The seed disk stays attached, so root in the guest can read it, including any
  secrets in a `cloud_init` file.
- **Images:** checksums come from the publisher's own server. They catch damage, but not
  a compromised publisher.
