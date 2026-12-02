package agentcontrol

import (
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

var ErrInvalidInput = errors.New("invalid terminal input")

type Service struct {
	sessions *sessions.Manager
}

func New(manager *sessions.Manager) *Service {
	return &Service{sessions: manager}
}
