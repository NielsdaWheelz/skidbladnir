package tmux

import (
	"context"
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// RecoveryDestination identifies one deliberately empty physical pane birth.
// It grants neither a live terminal handle nor permission to launch a writer.
type RecoveryDestination struct {
	Server  ServerIdentity `json:"server"`
	Session string         `json:"session"`
	Window  string         `json:"window"`
	Pane    string         `json:"pane"`
	Nonce   string         `json:"nonce"`
	Serial  string         `json:"serial"`
}

const recoveryNonceOption = "@skid_recovery_nonce"

func (d RecoveryDestination) Valid() bool {
	_, err := ParseServerIdentity(d.Server.Epoch, d.Server.PID, d.Server.StartTime)
	serial, serialErr := strconv.ParseUint(d.Serial, 10, 64)
	return err == nil && d.Server.Epoch != "" && ValidID(d.Session, '$') && ValidID(d.Window, '@') &&
		ValidID(d.Pane, '%') && api.ValidUUID(d.Nonce) && serialErr == nil && serial > 0 && strconv.FormatUint(serial, 10) == d.Serial
}

func (d RecoveryDestination) target() string { return d.Session + ":" + d.Window + "." + d.Pane }

func (d RecoveryDestination) conditions(nonce string) []string {
	return append(serverLifetimeConditions(d.Server), sessionIDCondition(d.Session),
		"#{==:#{window_id},"+d.Window+"}", "#{==:#{pane_id},"+d.Pane+"}",
		"#{==:#{pane_empty_serial},"+d.Serial+"}", "#{==:#{"+recoveryNonceOption+"},"+nonce+"}")
}

func (client Client) RequireRecoveryDestination(ctx context.Context, d RecoveryDestination) error {
	if !d.Valid() {
		return WorkspaceProtocolInvalid
	}
	output, err := client.Output(ctx, "read-recovery-destination", "if-shell", "-F", "-t", d.target(), andFormatConditions(d.conditions(d.Nonce)),
		commandText("display-message", "-p", "-l", "matched"), commandText("display-message", "-p", "-l", identityMismatchMarker))
	if err == nil && output != "matched" {
		return WorkspaceSourceChanged
	}
	return err
}

// A server without the empty-pane serial format returns an empty value.
// The qualified server returns zero when no pane exists on the empty server.
func (client Client) RequireRecoveryReservations(ctx context.Context, server ServerIdentity) error {
	output, err := client.Output(ctx, "check-empty-pane-serial", "if-shell", "-F", andFormatConditions(serverLifetimeConditions(server)),
		commandText("display-message", "-p", "#{pane_empty_serial}"), commandText("display-message", "-p", "-l", identityMismatchMarker))
	switch {
	case err != nil:
		return err
	case output == identityMismatchMarker:
		return WorkspaceSourceChanged
	case output != "0":
		return ErrAttachmentCapabilityMissing
	}
	return nil
}
