//go:build darwin && cgo

package process

/*
#cgo LDFLAGS: -lproc
#include <errno.h>
#include <libproc.h>
#include <stdint.h>
#include <string.h>
#include <sys/proc_info.h>
#include <sys/sysctl.h>
#include <unistd.h>

// Return stable errno values to Go. A live process can outlast its unlinked
// executable, in which case proc_pidpath returns ENOENT.
static int skid_proc_info(int pid, struct proc_bsdinfo *info, char *path, int path_len, int *session) {
  errno = 0;
  if (proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, info, sizeof(*info)) != sizeof(*info)) return errno != 0 ? errno : EINVAL;
  errno = 0;
  if (proc_pidpath(pid, path, path_len) <= 0) {
    if (errno == ENOENT) return EACCES;
    return errno != 0 ? errno : EINVAL;
  }
  errno = 0;
  *session = getsid(pid);
  if (*session <= 0) return errno != 0 ? errno : EINVAL;
  return 0;
}

static int skid_foreground_process_group(int pid, int *foreground) {
  int mib[4] = { CTL_KERN, KERN_PROC, KERN_PROC_PID, pid };
  struct kinfo_proc kp; size_t size = sizeof(kp);
  errno = 0;
  if (sysctl(mib, 4, &kp, &size, NULL, 0) != 0) return errno != 0 ? errno : EINVAL;
  if (size != sizeof(kp)) return ESRCH; // the kernel returns an empty record for an absent pid
  *foreground = kp.kp_eproc.e_tpgid;
  return 0;
}

static int skid_current_directory(int pid, char *path, int path_len) {
  struct proc_vnodepathinfo info;
  errno = 0;
  if (proc_pidinfo(pid, PROC_PIDVNODEPATHINFO, 0, &info, sizeof(info)) != sizeof(info)) return errno != 0 ? errno : EINVAL;
  size_t length = strnlen(info.pvi_cdir.vip_path, sizeof(info.pvi_cdir.vip_path));
  if (length == 0 || length >= sizeof(info.pvi_cdir.vip_path) || length >= (size_t)path_len) return EINVAL;
  memcpy(path, info.pvi_cdir.vip_path, length + 1);
  return 0;
}

static int skid_boot_identity(char *identity, size_t *length) {
  errno = 0;
  if (sysctlbyname("kern.bootsessionuuid", identity, length, NULL, 0) != 0) return errno != 0 ? errno : EINVAL;
  return 0;
}
*/
import "C"

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"syscall"
	"unsafe"
)

func BootIdentity() (string, error) {
	identity := make([]byte, 64)
	size := C.size_t(len(identity))
	if code := C.skid_boot_identity((*C.char)(unsafe.Pointer(&identity[0])), &size); code != 0 {
		return "", classifyDarwinError(syscall.Errno(code), "read Darwin boot identity")
	}
	if size < 36 || size > 37 || identity[36] != 0 {
		return "", errors.New("Darwin boot identity is invalid")
	}
	return string(identity[:36]), nil
}

func observeCurrentDirectory(pid PID) (string, error) {
	path := make([]byte, C.PROC_PIDPATHINFO_MAXSIZE)
	if code := C.skid_current_directory(C.int(pid), (*C.char)(unsafe.Pointer(&path[0])), C.int(len(path))); code != 0 {
		return "", classifyDarwinError(syscall.Errno(code), "read Darwin process cwd")
	}
	return C.GoString((*C.char)(unsafe.Pointer(&path[0]))), nil
}

func darwinProcessArguments(pid PID) ([]byte, []byte, error) {
	mib := []C.int{C.CTL_KERN, C.KERN_ARGMAX}
	var argmax C.int
	size := C.size_t(unsafe.Sizeof(argmax))
	if C.sysctl(&mib[0], 2, unsafe.Pointer(&argmax), &size, nil, 0) != 0 || argmax <= 0 {
		return nil, nil, errors.New("read Darwin argument limit")
	}
	buffer := make([]byte, int(argmax))
	mib = []C.int{C.CTL_KERN, C.KERN_PROCARGS2, C.int(pid)}
	size = C.size_t(len(buffer))
	if result, err := C.sysctl(&mib[0], 3, unsafe.Pointer(&buffer[0]), &size, nil, 0); result != 0 {
		return nil, nil, classifyProcargsError(err)
	}
	buffer = buffer[:int(size)]
	if len(buffer) < int(unsafe.Sizeof(C.int(0))) {
		return nil, nil, errors.New("Darwin process arguments are incomplete")
	}
	argc := *(*C.int)(unsafe.Pointer(&buffer[0]))
	if argc < 0 {
		return nil, nil, errors.New("Darwin process argument count is invalid")
	}
	boundary := int(unsafe.Sizeof(argc))
	for boundary < len(buffer) && buffer[boundary] != 0 {
		boundary++
	}
	for boundary < len(buffer) && buffer[boundary] == 0 {
		boundary++
	}
	start := boundary
	for argument := 0; argument < int(argc); argument++ {
		end := bytes.IndexByte(buffer[boundary:], 0)
		if end < 0 {
			return nil, nil, errors.New("Darwin process argument is incomplete")
		}
		boundary += end + 1
	}
	arguments := buffer[start:boundary]
	for boundary < len(buffer) && buffer[boundary] == 0 {
		boundary++
	}
	environment := buffer[boundary:]
	if end := bytes.Index(environment, []byte{0, 0}); end >= 0 {
		environment = environment[:end+1]
	}
	return arguments, environment, nil
}

func observeEnvironment(pid PID) (map[string]string, error) {
	_, environ, err := darwinProcessArguments(pid)
	if err != nil {
		return nil, err
	}
	return allowedEnvironment(environ)
}

func observeArguments(pid PID) ([]byte, error) {
	arguments, _, err := darwinProcessArguments(pid)
	return arguments, err
}

func observeOnce(pid PID) (Observation, error) {
	var info C.struct_proc_bsdinfo
	path := make([]byte, C.PROC_PIDPATHINFO_MAXSIZE)
	var session C.int
	if code := C.skid_proc_info(C.int(pid), &info, (*C.char)(unsafe.Pointer(&path[0])), C.int(len(path)), &session); code != 0 {
		return Observation{}, classifyDarwinError(syscall.Errno(code), "observe Darwin process identity")
	}
	device := C.dev_t(info.e_tdev)
	if device == -1 {
		device = 0 // no controlling terminal
	}
	start := uint64(info.pbi_start_tvsec)*1_000_000 + uint64(info.pbi_start_tvusec)
	if start == 0 {
		return Observation{}, errors.New("Darwin process start identity is zero")
	}
	return Observation{PID: pid, ParentPID: PID(info.pbi_ppid), ProcessGroup: PID(info.pbi_pgid), SessionID: PID(session), TerminalDevice: TerminalDevice(device), ForegroundProcessGroup: PID(C.pid_t(info.e_tpgid)), Executable: C.GoString((*C.char)(unsafe.Pointer(&path[0]))), StartIdentity: StartIdentity(strconv.FormatUint(start, 10))}, nil
}

func classifyDarwinError(cause syscall.Errno, action string) error {
	switch cause {
	case syscall.ESRCH:
		return ErrProcessAbsent
	case syscall.EPERM, syscall.EACCES:
		return ErrProcessNotPermitted
	default:
		return fmt.Errorf("%s: %w", action, cause)
	}
}

func foregroundProcessGroup(panePID PID) (PID, error) {
	var foreground C.int
	if code := C.skid_foreground_process_group(C.int(panePID), &foreground); code != 0 {
		return 0, classifyDarwinError(syscall.Errno(code), "observe Darwin pane process")
	}
	if foreground <= 0 {
		return 0, errors.New("pane has no foreground process group")
	}
	return PID(foreground), nil
}

func classifyProcargsError(err error) error {
	var cause syscall.Errno
	if !errors.As(err, &cause) {
		return fmt.Errorf("read Darwin process arguments: %w", err)
	}
	// KERN_PROCARGS2 reports EINVAL, not EPERM, for a process outside the
	// caller's observation domain. The environment read sits inside a bracket
	// whose closing sample proves the process present, so a surviving EINVAL is
	// the privilege boundary, not an absent pid.
	if cause == syscall.EINVAL {
		return ErrProcessNotPermitted
	}
	return classifyDarwinError(cause, "read Darwin process arguments")
}
