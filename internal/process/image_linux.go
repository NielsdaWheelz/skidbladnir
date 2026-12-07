package process

import (
	"os"
	"path/filepath"
	"strconv"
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
