# Django with a worker

A Django site and a [Celery](https://docs.celeryq.dev) worker in one VM, with PostgreSQL
as the database and Redis as both the job queue and the cache.
[cloud-init.yaml](cloud-init.yaml) installs PostgreSQL, Redis,
[uv](https://docs.astral.sh/uv/) and [Task](https://taskfile.dev). uv then installs
Python and the dependencies, and systemd runs the [two processes](systemd).

```sh
bivvy up
xdg-open http://127.0.11.1:8000
```

Submit some text: the web process saves it and queues a job, and the worker counts the
words two seconds later.

## Working on it

The web process reloads when you edit the code. The worker does not, so run
`task restart` after changing what it uses. After changing the dependencies or adding
a migration, run `bivvy provision`.

```sh
bivvy ssh
cd /workspace
task                              # lists the tasks
task test
task logs
task manage -- makemigrations
uv add httpx                      # updates pyproject.toml and uv.lock
psql app
```

This is a development setup: it uses Django's development server and debug mode, and
the secret key is in the settings. The database is on the VM's disk, which
`bivvy destroy` deletes.
