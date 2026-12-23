package vm

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
)

// The script is stored before it runs, rather than piped into a shell, so that
// commands in it cannot swallow the rest of it from standard input. %s is the
// command that runs it.
const runScript = `f=$(mktemp) && cat >"$f" && chmod 700 "$f" || exit 1
%s "$f" </dev/null
rc=$?
rm -f "$f"
exit $rc`

func (v *VM) runAs(ctx context.Context, root bool, script string, out io.Writer) error {
	prefix := ""
	if root {
		prefix = "sudo -H"
	}
	return v.SSH().Run(ctx, fmt.Sprintf(runScript, prefix), strings.NewReader(script), out, out)
}

func (v *VM) runRoot(ctx context.Context, script string, out io.Writer) error {
	return v.runAs(ctx, true, "#!/bin/sh\n"+script, out)
}

func Provision(ctx context.Context, id string, log io.Writer) error {
	unlock, err := lock(id)
	if err != nil {
		return err
	}
	defer unlock()
	v, err := Load(id)
	if err != nil {
		return err
	}
	for i, p := range v.Spec.Provision {
		fmt.Fprintf(log, "Provisioning %s (%d/%d): %s\n", id, i+1, len(v.Spec.Provision), p)
		script := "#!/bin/bash\nset -e\n" + p.Inline + "\n"
		if p.Path != "" {
			b, err := os.ReadFile(p.Path)
			if err != nil {
				return err
			}
			script = string(b)
			if !strings.HasPrefix(script, "#!") {
				script = "#!/bin/bash\n" + script
			}
		}
		if err := v.runAs(ctx, p.Privileged, script, log); err != nil {
			return fmt.Errorf("%s: provisioning step %d failed: %w", id, i+1, err)
		}
	}
	v.Provisioned = true
	return v.save()
}

func SetProvision(id string, from *Definition) error {
	unlock, err := lock(id)
	if err != nil {
		return err
	}
	defer unlock()
	v, err := Load(id)
	if err != nil {
		return err
	}
	v.Spec.Provision = from.Spec.Provision
	return v.save()
}
