package process

import (
	"os"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// SameMappedImage compares a file with the image actually executing at pid.
func SameMappedImage(pid PID, file os.FileInfo) bool {
	mapped, err := os.Stat(filepath.Join("/proc", strconv.Itoa(int(pid)), "exe"))
	return err == nil && os.SameFile(mapped, file)
}

func accountProcessStart(pid PID) (StartIdentity, error) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(int(pid)), "stat"))
	if err != nil {
		return "", classifyProcError(err, "read account process")
	}
	fields, err := statFields(data)
	if err != nil {
		return "", err
	}
	return StartIdentity(fields[19]), nil
}

// PublishedDuringBirth compares the registry mtime with /proc's start ticks
// since boot. Take the upper end of the tick; ambiguous early writes wait.
func PublishedDuringBirth(start StartIdentity, updated time.Time) bool {
	ticks, err := strconv.ParseInt(string(start), 10, 64)
	aux, auxErr := unix.Auxv()
	var uptime unix.Timespec
	if err != nil || ticks < 0 || auxErr != nil || unix.ClockGettime(unix.CLOCK_BOOTTIME, &uptime) != nil {
		return false
	}
	now := time.Now()
	for _, pair := range aux {
		const atClktck = 17 // ELF AT_CLKTCK, frequency used by /proc/pid/stat.
		if pair[0] == atClktck && pair[1] != 0 {
			hz := int64(pair[1])
			u := time.Duration(ticks/hz)*time.Second + time.Duration(ticks%hz+1)*time.Second/time.Duration(hz)
			return updated.After(now.Add(u-time.Duration(uptime.Nano()))) && !updated.After(now)
		}
	}
	return false
}
