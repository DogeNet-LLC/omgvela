// Build this supervisor with -H=windowsgui.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/DogeNet-LLC/omgvela/internal/control"
	"github.com/DogeNet-LLC/omgvela/internal/service"
	"github.com/DogeNet-LLC/omgvela/internal/upgrade"
)

// Assign only the daemon to the job before it can run. A successor
// supervisor must survive the old supervisor closing its job handle.
func runChild(job windows.Handle, path string) uint32 {
	const failed = 1
	exe, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return failed
	}
	args, e := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{path, "daemon", "--service"}))
	if e != nil {
		return failed
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if windows.CreateProcess(exe, args, nil, nil, false, windows.CREATE_NO_WINDOW|windows.CREATE_SUSPENDED, nil, nil, &si, &pi) != nil {
		return failed
	}
	defer windows.CloseHandle(pi.Process)
	defer windows.CloseHandle(pi.Thread)
	if windows.AssignProcessToJobObject(job, pi.Process) != nil {
		windows.TerminateProcess(pi.Process, failed)
		return failed
	}
	if _, e = windows.ResumeThread(pi.Thread); e != nil {
		windows.TerminateProcess(pi.Process, failed)
		return failed
	}
	if _, e = windows.WaitForSingleObject(pi.Process, windows.INFINITE); e != nil {
		return failed
	}
	var code uint32
	if windows.GetExitCodeProcess(pi.Process, &code) != nil {
		return failed
	}
	return code
}

func handoff(path string, original os.FileInfo) bool {
	current, e := os.Stat(path)
	if e != nil || original == nil || os.SameFile(original, current) {
		return false
	}
	next := exec.Command(path)
	next.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
	if next.Start() != nil {
		return false
	}
	next.Process.Release()
	return true
}

func main() {
	path, e := os.Executable()
	if e != nil {
		return
	}
	image, e := os.Open(path)
	if e != nil {
		return
	}
	original, e := image.Stat()
	image.Close()
	if e != nil {
		return
	}
	dir := filepath.Dir(path)
	os.Setenv("OMGVELA_HOME", filepath.Dir(dir))
	job, e := windows.CreateJobObject(nil, nil)
	if e != nil {
		return
	}
	defer windows.CloseHandle(job)
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, e = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); e != nil {
		return
	}
	delay := time.Second
	crashes := 0
	for {
		start := time.Now()
		switch runChild(job, filepath.Join(dir, service.Executables[0])) {
		case 0, control.ExitBusy:
			return
		case control.ExitUpgrade:
			if handoff(path, original) {
				return
			}
			crashes, delay = 0, time.Second
			continue
		}
		elapsed := time.Since(start)
		if elapsed < 10*time.Second {
			crashes++
		} else {
			crashes = 0
		}
		if crashes >= 3 && upgrade.RestoreFailed(dir) {
			if handoff(path, original) {
				return
			}
			crashes, delay = 0, time.Second
			continue
		}
		if elapsed > time.Minute {
			delay = time.Second
		}
		time.Sleep(delay)
		delay = min(time.Minute, delay*2)
	}
}
