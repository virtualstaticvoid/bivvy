# Go file browser

A web application that lists a directory and shows the files in it. It is one Go binary
using only the standard library, with its HTML, CSS and JavaScript [embedded](web).
[cloud-init.yaml](cloud-init.yaml) installs Go and [Task](https://taskfile.dev), and
[Taskfile.yml](Taskfile.yml) builds the program in the VM and runs it with systemd.

```sh
bivvy up
xdg-open http://127.0.12.1:8080
```

To browse something else, change `./sample` in [bivvy.yaml](bivvy.yaml), for example to
`~/Documents`, and run `bivvy restart`. The mount is read-only, so nothing in the VM can
change those files. Anything on your computer that can open the page can read them.

## Working on it

Run `bivvy provision` after an edit to rebuild and restart the program.

```sh
bivvy exec -- task --dir /workspace test
bivvy exec -- task --dir /workspace logs     # Ctrl-C to stop
bivvy ssh                                    # then: cd /workspace
```
