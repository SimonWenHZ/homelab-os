//go:build linux

package sysx

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// Each job class has a single slot. Creation in the cgroup is atomic with
// clone3; a failure must not start an unbounded job in the parent's group.
func PrepareJob(cmd *exec.Cmd, class string, installed bool) (func(), error) {
	if !installed {
		return func() {}, nil
	}
	var ram, cpu, pids string
	groupOOM := "1"
	switch class {
	case "speed":
		ram, cpu, pids = "201326592", "22000 20000", "48"
	case "backup":
		// sysupgrade -b tars and gzips the whole config tree: ~14 s of one core
		// for a 37 MiB archive on this class of CPU, and gzip on a payload that
		// large does not fit in 64 MiB. At 0.4 core the job was still writing
		// when the handler gave up, so the download always failed with a bare
		// "备份失败或超出大小限制". One core, 256 MiB, and a longer deadline.
		ram, cpu, pids = "268435456", "100000 100000", "48"
	case "restore":
		// Service startup can parse an entire rule set. Keep it separate
		// from the watchdog and leave the global router budget untouched.
		ram, cpu, pids = "536870912", "20000 20000", "96"
		groupOOM = "0"
	default:
		return nil, errors.New("invalid job class")
	}
	dir := filepath.Join("/sys/fs/cgroup", "homelab-jobs-"+class)
	lock, err := os.OpenFile("/var/run/homelab-job-"+class+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		lock.Close()
		return nil, errors.New("job busy")
	}
	var fd *os.File
	cleanup := func() {
		if fd != nil {
			fd.Close()
		}
		// Never kill a process in an existing group not started by this slot.
		_ = os.Remove(dir)
		lock.Close()
	}
	if err = os.Mkdir(dir, 0755); err != nil && !os.IsExist(err) {
		cleanup()
		return nil, err
	}
	if list, err := os.ReadFile(dir + "/cgroup.procs"); err != nil || len(list) > 0 {
		cleanup()
		return nil, errors.New("job slot occupied")
	}
	for k, v := range map[string]string{"memory.max": ram, "memory.oom.group": groupOOM, "cpu.weight": "10", "cpu.max": cpu, "pids.max": pids} {
		if err = os.WriteFile(dir+"/"+k, []byte(v), 0644); err != nil {
			cleanup()
			return nil, fmt.Errorf("job %s: %w", k, err)
		}
	}
	if fd, err = os.Open(dir); err != nil {
		cleanup()
		return nil, err
	}
	cmd.SysProcAttr.UseCgroupFD = true
	cmd.SysProcAttr.CgroupFD = int(fd.Fd())
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
	return func() { _ = os.WriteFile(dir+"/cgroup.kill", []byte("1"), 0600); cleanup() }, nil
}
