//go:build darwin && cgo

package process

/*
#include <errno.h>
#include <libproc.h>
#include <string.h>
#include <sys/proc_info.h>

static int skid_account_process_start(int pid, uint64_t *start) {
  struct proc_bsdinfo info;
  errno = 0;
  if (proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, &info, sizeof(info)) != sizeof(info))
    return errno != 0 ? errno : ESRCH;
  *start = info.pbi_start_tvsec * 1000000 + info.pbi_start_tvusec;
  return 0;
}

// The main executable is a mapped vnode. Its first executable mapping has the
// kernel's pidpath. A pathname may now point at a different installed inode.
static int skid_same_mapped_image(int pid, uint32_t device, uint64_t inode) {
  char executable[PROC_PIDPATHINFO_MAXSIZE];
  if (proc_pidpath(pid, executable, sizeof(executable)) <= 0) return 0;
  uint64_t address = 0;
  struct proc_regionwithpathinfo region;
  while (proc_pidinfo(pid, PROC_PIDREGIONPATHINFO, address, &region, sizeof(region)) == sizeof(region)) {
    if ((region.prp_prinfo.pri_protection & 4) && strcmp(region.prp_vip.vip_path, executable) == 0)
      return (uint32_t)region.prp_vip.vip_vi.vi_stat.vst_dev == device && region.prp_vip.vip_vi.vi_stat.vst_ino == inode;
    uint64_t end = region.prp_prinfo.pri_address + region.prp_prinfo.pri_size;
    if (end <= address) break;
    address = end;
  }
  return 0;
}
*/
import "C"
import (
	"os"
	"strconv"
	"syscall"
	"time"
)

func SameMappedImage(pid PID, file os.FileInfo) bool {
	st := file.Sys().(*syscall.Stat_t)
	return C.skid_same_mapped_image(C.int(pid), C.uint32_t(st.Dev), C.uint64_t(st.Ino)) != 0
}

func accountProcessStart(pid PID) (StartIdentity, error) {
	var start C.uint64_t
	if rc := C.skid_account_process_start(C.int(pid), &start); rc != 0 {
		return "", classifyDarwinError(syscall.Errno(rc), "observe account process")
	}
	return StartIdentity(strconv.FormatUint(uint64(start), 10)), nil
}

// PublishedDuringBirth rejects a PID registry entry left by an older process.
func PublishedDuringBirth(start StartIdentity, updated time.Time) bool {
	micros, err := strconv.ParseInt(string(start), 10, 64)
	return err == nil && micros > 0 && updated.After(time.UnixMicro(micros)) && !updated.After(time.Now())
}
