# Examples

| | | |
|---|---|---|
| [docker-compose](docker-compose) | Docker Compose services: a web page and Redis | http://127.0.10.1:8080 |
| [django](django) | Django and a Celery worker, with uv, PostgreSQL and Redis | http://127.0.11.1:8000 |
| [go-files](go-files) | A Go file browser with embedded HTML, CSS and JavaScript | http://127.0.12.1:8080 |

Each is a complete project. To try one, or to start your own from a copy of it:

```sh
cd docker-compose
bivvy up          # the first time takes a minute or more
bivvy destroy     # when you are done
```

They have addresses of their own, so they can run at the same time. Uncomment `domains` in
an example's `bivvy.yaml` to give its address a name; `bivvy up` then asks for your
password, to add it to `/etc/hosts`.

## How they are set up

- **`cloud-init.yaml` installs the tools.** It runs once, when the VM is created, and
  before the shared folder exists. To apply a change to it, run `bivvy destroy` and
  `bivvy up`.
- **`provision` in `bivvy.yaml` starts the application** from the shared folder,
  `/workspace`. Run `bivvy provision` to do it again after a change.
- **`Taskfile.yml` holds the project's commands**, which run inside the VM. Each VM has
  [Task](https://taskfile.dev); run `task` in `/workspace` to list them.
- **systemd starts the application again** when the VM restarts, or Docker does.
  `RequiresMountsFor=/workspace` in a unit makes it wait for the shared folder.
