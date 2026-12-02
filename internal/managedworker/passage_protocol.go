package managedworker

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var ErrPassageProtocol = errors.New("different managed passage protocol")

func CheckPassageProtocol(ctx context.Context, socket string) error {
	ctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	var version struct {
		Protocol string `json:"protocol"`
	}
	err := call(ctx, socket, Request{Op: "passage-protocol"}, &version, 1024)
	if err == nil {
		if version.Protocol == api.PassageProtocol {
			return nil
		}
		return ErrPassageProtocol
	}
	if errors.Is(err, io.EOF) && ctx.Err() == nil {
		if state, statusErr := Call(ctx, socket, Request{Op: "status"}); statusErr == nil && state.State != "" {
			return ErrPassageProtocol
		}
	}
	return err
}
