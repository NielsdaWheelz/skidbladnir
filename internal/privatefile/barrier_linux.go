package privatefile

import "os"

func deviceBarrier(file *os.File) error { return file.Sync() }
