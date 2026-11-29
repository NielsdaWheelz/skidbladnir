package claudeusage

import (
	"strconv"
	"time"
)

// StaleAge labels a measurement once it is an hour old.
func StaleAge(age time.Duration) string {
	const day = 24 * time.Hour
	switch {
	case age < time.Hour:
		return ""
	case age < day:
		return strconv.Itoa(int(age/time.Hour)) + "h"
	case age < 365*day:
		return strconv.Itoa(int(age/day)) + "d"
	default:
		return strconv.Itoa(int(age/(365*day))) + "y"
	}
}
