package displaytext

import (
	"fmt"
	"strconv"
	"time"
)

// Countdown renders a duration relative to now at the precision used by the terminal.
func Countdown(until time.Duration, now time.Time) string {
	if until > 0 {
		switch minutes := int(until / time.Minute); {
		case minutes >= 24*60:
			return fmt.Sprintf("%dd %dh", minutes/(24*60), minutes/60%24)
		case minutes >= 60:
			return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
		case minutes > 0:
			return strconv.Itoa(minutes) + "m"
		default:
			return "<1m"
		}
	}
	switch {
	case until > -time.Minute:
		return "<1m ago"
	case until > -time.Hour:
		return fmt.Sprintf("%dm ago", -until/time.Minute)
	case until > -24*time.Hour:
		return fmt.Sprintf("%dh ago", -until/time.Hour)
	case until > -7*24*time.Hour:
		return fmt.Sprintf("%dd ago", -until/(24*time.Hour))
	case until > -365*24*time.Hour:
		return fmt.Sprintf("%dw ago", -until/(7*24*time.Hour))
	default:
		return now.Add(until).UTC().Format("2006-01") // in UTC, as resets are reported
	}
}
