package managedworker

import (
	"context"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

// RequestCall is a stamped answer or observation for one pinned writer.
type RequestCall interface {
	Valid() bool
}

// CallRequest reports whether any bytes reached the socket.
func CallRequest(ctx context.Context, path string, pid process.PID, start process.StartIdentity, request RequestCall) (reply api.RequestReply, written bool, err error) {
	if pid <= 0 || start == "" {
		return api.RequestReply{}, false, process.ErrForegroundMismatch
	}
	expected := process.Observation{PID: pid, StartIdentity: start}
	written, err = exchangeBounded(ctx, path, request, &reply, api.RequestCallLimit, api.ReceiptLimit, &expected)
	if err != nil {
		return api.RequestReply{}, written, err
	}
	return reply, written, nil
}
