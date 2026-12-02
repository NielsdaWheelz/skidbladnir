package sessionui

import (
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// A claude window fades only once its reset has passed, never by age.
func claudeWindow(window api.ClaudeWindow, now time.Time) *quotaWindow {
	if window.Usage == nil && (window.Reset == nil || window.Reset.ResetsAt == nil) {
		return nil
	}
	projected := &quotaWindow{left: -1}
	if window.Usage != nil {
		projected.left = percentLeft(window.Usage.UsedPercent)
		projected.amountAge = now.Sub(window.Usage.FetchedAt)
	}
	if window.Reset != nil && window.Reset.ResetsAt != nil {
		projected.resetAge = now.Sub(window.Reset.FetchedAt)
		until := window.Reset.ResetsAt.Sub(now)
		projected.until, projected.faded = &until, until <= 0
	}
	return projected
}
