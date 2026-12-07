package managedworker

import (
	"context"
	"errors"
	"io"
	"net"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

const ExecutionBackend = "skid/native-1"

var ErrPassageProtocol = errors.New("different managed passage protocol")
var ErrSessionProtocol = errors.New("different managed session protocol")

func CheckSessionProtocol(ctx context.Context, socket string) error {
	_, err := sessionHandshake(ctx, socket)
	return err
}

// CheckEditorFileClear proves an older worker cannot silently apply the text
// half of a stash clear while leaving shared files behind.
func CheckEditorFileClear(ctx context.Context, socket string) error {
	version, err := sessionHandshake(ctx, socket)
	if err == nil && !version.EditorFileClear {
		return ErrSessionProtocol
	}
	return err
}

// SessionProtocolUnanswered distinguishes transport loss from a reply that
// identified an incompatible worker. Neither permits a provider effect.
func SessionProtocolUnanswered(err error) bool {
	_, transport := errors.AsType[net.Error](err)
	return transport || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func sessionHandshake(ctx context.Context, socket string) (ReviewComposition, error) {
	ctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	var version ReviewComposition
	// A 4096-byte workspace can expand sixfold when JSON escapes control characters.
	if err := call(ctx, socket, Request{Op: "session-protocol"}, &version, 32<<10); err != nil {
		if ctx.Err() != nil {
			return ReviewComposition{}, ctx.Err()
		}
		// Older workers may close an unknown operation without a reply.
		if errors.Is(err, io.EOF) {
			if state, statusErr := Call(ctx, socket, Request{Op: "status"}); statusErr == nil && state.State != "" {
				return ReviewComposition{}, ErrSessionProtocol
			}
		}
		return ReviewComposition{}, err
	}
	if version.Protocol != api.ManagedSessionProtocol || version.ExecutionBackend != ExecutionBackend {
		return ReviewComposition{}, ErrSessionProtocol
	}
	return version, nil
}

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
