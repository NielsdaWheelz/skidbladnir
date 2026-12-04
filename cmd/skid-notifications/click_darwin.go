//go:build darwin && cgo

package main

import (
	"context"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

const uncertainWindow = "skid could not confirm whether the session opened. check your terminal windows. if needed, copy the command to open this exact session."

type clickResult struct {
	outcome, message, command string
}

func (app *app) enterCommand(ref string) string {
	if _, err := fleetclient.DecodeReference(ref); err != nil {
		return ""
	}
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }
	return quote(app.skidPath) + " --config " + quote(app.configPath) + " enter --ref " + quote(ref)
}

func (app *app) explain(ctx context.Context, message, command string) {
	_ = bridge.call(ctx, "error", map[string]string{"text": message, "command": command}, nil)
}

func (app *app) openSession(ctx context.Context, ref string) clickResult {
	result := clickResult{command: app.enterCommand(ref), message: "could not open this session. copy the command to open it in a terminal."}
	if result.command == "" {
		result.message = "this notification has no valid session reference. open the session from skid."
		return result
	}
	local, err := fleet.ReadLocal(app.configPath)
	if err != nil {
		return result
	}
	terminal := local.Settings.Terminal
	bundle, prepare, create, focus := "", "", "", ""
	switch terminal {
	case "ghostty":
		bundle = "com.mitchellh.ghostty"
		prepare = "set cfg to new surface configuration\nset command of cfg to sessionCommand\nset wait after command of cfg to true\n"
		create, focus = "set created to new window with configuration cfg", "activate window created"
	case "apple-terminal":
		bundle = "com.apple.Terminal"
		terminal = "terminal"
		create, focus = "set created to do script sessionCommand", "activate"
	default:
		return result
	}
	var permission string
	denied := "skid cannot control " + terminal + ". copy the command to open the session, or allow automation in system settings → privacy & security for future clicks."
	if err := bridge.call(ctx, "authorizeTerminal", bundle, &permission); err != nil || permission != "allowed" {
		if permission == "denied" {
			result.message = denied
		}
		return result
	}
	// Preparation has no window effect. Once creation starts, a lost reply
	// cannot establish failure. A focus error cannot undo a confirmed window.
	const deniedError = "on error number errorNumber\nif errorNumber is -1743 or errorNumber is -1744 then return \"denied\"\n"
	if prepare != "" {
		prepare = "try\n" + prepare + deniedError + "return \"unavailable\"\nend try\n"
	}
	script := "on run argv\nset sessionCommand to item 1 of argv\ntell application id \"" + bundle + "\"\n" + prepare +
		"try\n" + create + "\n" + deniedError + "return \"unknown\"\nend try\n" +
		"if created is missing value then return \"unknown\"\n" +
		"try\n" + focus + "\non error\nreturn \"unfocused\"\nend try\nend tell\nreturn \"opened\"\nend run"
	if err := bridge.call(ctx, "launch", map[string]string{"script": script, "command": result.command}, &result.outcome); err != nil {
		result.outcome = "unknown"
	}
	switch result.outcome {
	case "opened":
		result.message = ""
	case "unfocused":
		result.message, result.command = "the session opened in "+terminal+". select its window.", ""
	case "denied":
		result.message = denied
	case "unavailable": // compilation or setup failed before the create command
	default:
		result.outcome, result.message = "unknown", uncertainWindow
	}
	return result
}
