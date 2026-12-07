package agentcli

import (
	"errors"
	"path"
)

func (cmd *command) worktreeLayoutOptions(operands []string, values optionValues) error {
	invalid := errors.New("worktree-layout requires one machine and either inspect --cwd DIRECTORY or approve/revoke --stdin")
	if len(operands) != 1 || (cmd.request.Machine == "") == (cmd.request.MachineID.String() == "") || len(cmd.attachments) != 0 {
		return invalid
	}
	verb := operands[0]
	for name := range values {
		switch name {
		case "--config", "--json", "--machine", "--machine-id":
		case "--cwd":
			if verb != "inspect" {
				return invalid
			}
		case "--stdin":
			if verb == "inspect" {
				return invalid
			}
		default:
			return invalid
		}
	}
	switch verb {
	case "inspect":
		if !path.IsAbs(cmd.request.CWD) {
			return invalid
		}
	case "approve", "revoke":
		if !cmd.stdin {
			return invalid
		}
	default:
		return invalid
	}
	cmd.request.LayoutVerb = verb
	return nil
}
