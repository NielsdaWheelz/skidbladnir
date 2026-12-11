package agentcontrol

import (
	"errors"

	"golang.org/x/sync/singleflight"

	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

var ErrInvalidInput = errors.New("invalid terminal input")

type Service struct {
	sessions    *sessions.Manager
	claudeLists singleflight.Group
}

func New(manager *sessions.Manager) *Service {
	return &Service{sessions: manager}
}
