package gateway

import (
	"errors"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (gateway *Gateway) checkoutProfile(session sessions.Session) agentruntime.Profile {
	key := session.LaunchProfile
	if session.Agent != nil {
		key = session.Agent.Profile
	}
	profile, _ := gateway.sessions.Profile(key)
	return profile
}

func checkoutFailure(err error) apiError {
	switch {
	case errors.Is(err, checkout.ErrChanged):
		return apiError{api.Error{Code: "CheckoutChanged", Message: err.Error()}, http.StatusConflict}
	case errors.Is(err, checkout.ErrBusy):
		return apiError{api.Error{Code: "CheckoutBusy", Message: err.Error()}, http.StatusConflict}
	case errors.Is(err, checkout.ErrNoGit), errors.Is(err, checkout.ErrSlow), errors.Is(err, checkout.ErrFolder), errors.Is(err, checkout.ErrGit):
		failure := errorCheckoutUnavailable
		failure.Message = err.Error()
		return failure
	default:
		return terminalFailure(err)
	}
}
