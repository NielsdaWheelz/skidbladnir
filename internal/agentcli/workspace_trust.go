package agentcli

import (
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (cmd *command) workspaceTrustOptions(operands []string, values optionValues) error {
	invalid := errors.New("workspace-trust requires a verb and one machine selection")
	request := &cmd.request
	if len(operands) != 1 || len(cmd.attachments) != 0 ||
		(request.Machine == "") == (request.MachineID.String() == "") {
		return invalid
	}
	request.TrustVerb = operands[0]
	for name := range values {
		switch name {
		case "--config", "--json", "--machine", "--machine-id":
			continue
		case "--profile", "--cwd", "--scratch", "--launch-id":
			if request.TrustVerb == "inspect" {
				continue
			}
		case "--id":
			if request.TrustVerb != "inspect" {
				continue
			}
		case "--stdin":
			if request.TrustVerb == "grant" {
				continue
			}
		}
		return errors.New("option not supported by this workspace-trust verb")
	}
	switch request.TrustVerb {
	case "inspect":
		request.TrustLaunchID = values["--launch-id"]
		if request.Profile != "" && (request.CWD == "") == request.Scratch &&
			(!request.Scratch || api.ValidUUID(request.TrustLaunchID)) &&
			(request.TrustLaunchID == "" || api.ValidUUID(request.TrustLaunchID)) {
			return nil
		}
	case "grant", "observe":
		if api.ValidUUID(request.ID) && cmd.stdin == (request.TrustVerb == "grant") {
			return nil
		}
	}
	return errors.New("invalid workspace-trust arguments")
}
