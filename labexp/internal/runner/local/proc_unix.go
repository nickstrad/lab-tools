//go:build unix

package local

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func signalProcessGroup(pgid int, sig syscall.Signal) error {
	if pgid <= 0 {
		return nil
	}
	err := syscall.Kill(-pgid, sig)
	if err == syscall.ESRCH {
		return nil
	}
	return err
}

func extractRusage(ps *os.ProcessState) (cpuUserMS, cpuSysMS, peakRSSBytes int64) {
	if ps == nil {
		return 0, 0, 0
	}
	ru, ok := ps.SysUsage().(*syscall.Rusage)
	if !ok || ru == nil {
		return 0, 0, 0
	}
	cpuUserMS = int64(ru.Utime.Sec)*1000 + int64(ru.Utime.Usec)/1000
	cpuSysMS = int64(ru.Stime.Sec)*1000 + int64(ru.Stime.Usec)/1000
	if cpuUserMS < 0 {
		cpuUserMS = 0
	}
	if cpuSysMS < 0 {
		cpuSysMS = 0
	}
	peakRSSBytes = normalizeMaxRSS(int64(ru.Maxrss))
	if peakRSSBytes < 0 {
		peakRSSBytes = 0
	}
	return cpuUserMS, cpuSysMS, peakRSSBytes
}

func extractExitInfo(ps *os.ProcessState) (exitCode *int, sigName string, killedBySIGKILL bool) {
	if ps == nil {
		return nil, "", false
	}
	ws, ok := ps.Sys().(syscall.WaitStatus)
	if !ok {
		code := ps.ExitCode()
		return &code, "", code == 137
	}
	if ws.Signaled() {
		sig := ws.Signal()
		code := 128 + int(sig)
		return &code, signalName(sig), sig == syscall.SIGKILL
	}
	code := ws.ExitStatus()
	return &code, "", code == 137
}

func signalName(sig syscall.Signal) string {
	switch sig {
	case syscall.SIGHUP:
		return "SIGHUP"
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGQUIT:
		return "SIGQUIT"
	case syscall.SIGILL:
		return "SIGILL"
	case syscall.SIGABRT:
		return "SIGABRT"
	case syscall.SIGKILL:
		return "SIGKILL"
	case syscall.SIGSEGV:
		return "SIGSEGV"
	case syscall.SIGPIPE:
		return "SIGPIPE"
	case syscall.SIGALRM:
		return "SIGALRM"
	case syscall.SIGTERM:
		return "SIGTERM"
	default:
		return fmt.Sprintf("SIG%d", sig)
	}
}
