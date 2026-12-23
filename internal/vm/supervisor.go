package vm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"go.virtualstaticvoid.com/bivvy/internal/hypervisor"
	"go.virtualstaticvoid.com/bivvy/internal/network"
	"go.virtualstaticvoid.com/bivvy/internal/share"
	"go.virtualstaticvoid.com/bivvy/internal/tools"
)

const (
	launchTimeout = 30 * time.Second
	// readyMessage is what the supervisor reports once the VM is booting.
	// Anything else is an error.
	readyMessage = "ok"
)

// Supervise runs a VM until it shuts down. It is the body of the hidden
// process behind each running VM and reports the outcome of the launch to
// report, which it closes.
func Supervise(id string, report io.WriteCloser) error {
	// Children are killed when the thread that started them ends, so start
	// them all from one that lasts as long as the process.
	runtime.LockOSThread()

	tell := func(msg string) {
		if report != nil {
			_, _ = io.WriteString(report, msg) // the parent may be gone
			report.Close()
			report = nil
		}
	}
	err := supervise(id, func() { tell(readyMessage) })
	if err != nil {
		log.Print(err)
		tell(err.Error())
	}
	return err
}

func supervise(id string, ready func()) error {
	v, err := Load(id)
	if err != nil {
		return err
	}
	runLock, err := holdRunLock(id)
	if err != nil {
		return err
	}
	defer runLock.Close()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	signal.Ignore(syscall.SIGHUP)

	// Not for each boot: the downloads file may name a version by then that has
	// not been downloaded.
	vmm, firmware, err := tools.Downloads()
	if err != nil {
		return err
	}
	for {
		s := &session{vm: v, vmm: vmm.Path(), firmware: firmware.Path(), client: hypervisor.NewClient(v.socket("api")), exits: make(chan exit, 64)}
		rebooted, err := s.run(ready, stop)
		s.teardown()
		if err != nil || !rebooted {
			return err
		}
		log.Print("the guest rebooted")
	}
}

type exit struct {
	name string
	err  error
}

// session is one boot of a VM.
type session struct {
	vm            *VM
	vmm, firmware string
	client        *hypervisor.Client
	cmds          []*exec.Cmd
	exits         chan exit
	exited        int
}

const vmmName = "cloud-hypervisor"

func (s *session) start(name, bin string, args []string) error {
	out, err := os.Create(s.vm.file(name + ".log"))
	if err != nil {
		return err
	}
	defer out.Close()
	cmd := exec.Command(bin, args...)
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", name, err)
	}
	s.cmds = append(s.cmds, cmd)
	go func() { s.exits <- exit{name, cmd.Wait()} }()

	pids := []int{os.Getpid()}
	for _, c := range s.cmds {
		pids = append(pids, c.Process.Pid)
	}
	return s.vm.recordProcesses(pids)
}

func (s *session) startHelper(name, bin, socket string, args []string) error {
	if err := s.start(name, bin, args); err != nil {
		return err
	}
	return s.await(name+" to start", func() bool {
		_, err := os.Stat(socket) // connecting would use up the daemon's only client
		return err == nil
	})
}

func (s *session) await(what string, done func() bool) error {
	deadline := time.After(launchTimeout)
	for !done() {
		select {
		case e := <-s.exits:
			s.exited++
			return s.failure(e)
		case <-deadline:
			return fmt.Errorf("timed out waiting for %s", what)
		case <-time.After(20 * time.Millisecond):
		}
	}
	return nil
}

func (s *session) failure(e exit) error {
	msg := "exited"
	if e.err != nil {
		msg = e.err.Error()
	}
	b, err := os.ReadFile(s.vm.file(e.name + ".log"))
	if err == nil && len(b) > 0 {
		msg += "\n" + string(b[max(0, len(b)-2000):])
	}
	return fmt.Errorf("%s stopped unexpectedly: %s", e.name, msg)
}

func (s *session) run(ready func(), stop <-chan os.Signal) (rebooted bool, err error) {
	v := s.vm
	if err := os.RemoveAll(v.runDir()); err != nil {
		return false, err
	}
	if err := os.MkdirAll(v.runDir(), 0o700); err != nil {
		return false, err
	}

	cfg := hypervisor.Config{
		APISocket: v.socket("api"), Firmware: s.firmware,
		CPUs: v.Spec.CPUs, Memory: v.Spec.Memory,
		Disk: v.diskPath(), Seed: v.file("seed.iso"),
		NetSocket: v.socket("net"), MAC: v.MAC, Console: v.ConsoleLog(),
	}
	if len(v.Spec.Mounts) > 0 {
		bin, err := tools.Virtiofsd.Find()
		if err != nil {
			return false, err
		}
		for i, m := range v.Spec.Mounts {
			name := fmt.Sprintf("virtiofsd-%d", i)
			sock := v.socket(fmt.Sprintf("fs%d", i))
			if err := s.startHelper(name, bin, sock, share.Args(sock, m, os.Getuid(), os.Getgid())); err != nil {
				return false, err
			}
			cfg.Shares = append(cfg.Shares, hypervisor.Share{Tag: share.Tag(m), Socket: sock})
		}
	}
	passt, err := tools.Passt.Find()
	if err != nil {
		return false, err
	}
	if err := s.startHelper("passt", passt, cfg.NetSocket, network.Args(cfg.NetSocket, v.Spec.Address, v.SSHPort, v.Ports())); err != nil {
		return false, err
	}
	if err := s.start(vmmName, s.vmm, cfg.Args()); err != nil {
		return false, err
	}
	if err := s.await("the VM to start", s.running); err != nil {
		return false, err
	}
	ready()
	return s.watch(stop)
}

func (s *session) running() bool {
	state, err := s.client.State(context.Background())
	return err == nil && state == "Running"
}

// parked reports whether the guest asked for a reset: the VMM is then still
// there, but its VM is not.
func (s *session) parked() bool {
	state, err := s.client.State(context.Background())
	return err == nil && state != "Running" && state != "Paused"
}

func (s *session) watch(stop <-chan os.Signal) (rebooted bool, err error) {
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	var (
		giveUp <-chan time.Time // set once the host asked us to stop
		failed *exit            // a helper that ended before the VMM did
		grace  <-chan time.Time
	)
	for {
		select {
		case e := <-s.exits:
			s.exited++
			if e.name == vmmName {
				if e.err != nil {
					return false, s.failure(e)
				}
				return false, nil
			}
			// Helpers end when the VMM disconnects, so this is only a problem
			// if the VM is still running a little later.
			if failed == nil {
				failed, grace = &e, time.After(3*time.Second)
			}
		case <-grace:
			if s.parked() {
				return giveUp == nil, nil
			}
			return false, s.failure(*failed)
		case <-poll.C:
			if s.parked() {
				return giveUp == nil, nil
			}
		case <-stop:
			if giveUp == nil {
				giveUp = time.After(DefaultStopTimeout)
			}
			if err := s.client.PowerButton(context.Background()); err != nil {
				log.Print(err)
			}
		case <-giveUp:
			return false, errors.New("the guest did not shut down in time")
		}
	}
}

// The VMM goes first: it was started last.
func (s *session) teardown() {
	for i := len(s.cmds) - 1; i >= 0; i-- {
		_ = s.cmds[i].Process.Kill() // already ended if this fails
	}
	for ; s.exited < len(s.cmds); s.exited++ {
		<-s.exits
	}
	os.RemoveAll(s.vm.runDir())
}
