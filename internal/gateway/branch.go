package gateway

import (
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func branchFailure(err error) apiError {
	if errors.Is(err, sessions.ErrBranchWriteUnknown) {
		e := errorInternal
		e.Dispatch = "unknown"
		return e
	}
	return sessionFailure(err)
}
