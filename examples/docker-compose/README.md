# Docker Compose

Runs Docker Compose services in a VM: a small Flask page counter and Redis.
[cloud-init.yaml](cloud-init.yaml) installs Docker from
[its own repository](https://docs.docker.com/engine/install/ubuntu/), and
[Task](https://taskfile.dev);
[Taskfile.yml](Taskfile.yml) starts [compose.yaml](compose.yaml).

```sh
bivvy up
curl http://127.0.10.1:8080
```

A service is reachable from the host when its port is published twice: by Compose, from
the container to the VM, and by [bivvy.yaml](bivvy.yaml), from the VM to the host.

## Working on it

Edits to `web/app.py` take effect at once. After changing `compose.yaml`, the
`Dockerfile` or the requirements, run `bivvy provision`.

```sh
bivvy exec -- task --dir /workspace ps
bivvy exec -- task --dir /workspace logs     # Ctrl-C to stop
bivvy ssh                                    # then: cd /workspace
```

The containers start again with the VM. Redis keeps its data in a Docker volume on the
VM's disk, which `bivvy destroy` deletes.
