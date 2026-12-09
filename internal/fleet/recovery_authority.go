package fleet

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// RecoveryAuthority is the installation's offline view of an existing lifecycle
// pair. An interrupted publication keeps both release generations fenced while
// a retry stages a fresh census from the unchanged original pair.
type RecoveryAuthority struct {
	PredecessorAuthority
	Upgrade, Fenced bool
	originalHandle  []byte
}

func ReadRecoveryAuthority(directory, handlePath string) (a RecoveryAuthority, err error) {
	a.fleetPath, a.handlePath = filepath.Join(directory, "fleet.json"), handlePath
	a.fleetBefore, err = privatefile.Read(a.fleetPath, maximumStateBytes)
	if err != nil {
		return a, err
	}
	if err := strictjson.Decode(a.fleetBefore, &a.fields); err != nil {
		return a, err
	}
	var d document
	if err := json.Unmarshal(a.fleetBefore, &d); err != nil {
		return a, err
	}
	a.Local = d.local()
	if _, err := machine.Parse(a.Local.Machine); err != nil || !api.ValidUUID(a.Local.LifecycleGeneration) ||
		!api.ValidEnrollment(a.Local.DeviceID) || a.Local.Computer(a.Local.Machine) != a.Local.DeviceID {
		return a, errors.New("invalid published lifecycle authority")
	}
	a.handleBefore, err = privatefile.Read(handlePath, 256)
	if err != nil {
		return a, err
	}
	var h handleEnvelope
	if err := strictjson.Decode(a.handleBefore, &h); err != nil || h.ID != a.Local.Machine ||
		h.Bootstrap != "" && (!api.ValidUUID(h.Bootstrap) || h.Bootstrap != a.Local.LifecycleGeneration || h.Conversion != "") ||
		h.Conversion != "" && !api.ValidUUID(h.Conversion) {
		return a, errors.New("invalid installation fence for the published lifecycle authority")
	}
	switch h.Minimum {
	case 2:
		if h.Conversion != "" && h.Conversion != a.Local.LifecycleGeneration {
			return a, errors.New("finish the previous lifecycle installation on its original release before upgrading")
		}
		a.Upgrade, a.originalHandle = true, a.handleBefore
	case LifecycleFormat:
		a.Fenced = h.Conversion != ""
		if !a.Fenced || h.Conversion == a.Local.LifecycleGeneration {
			return a, nil
		}
		// The new fence was durable before the fleet pointer. Only a sealed
		// original pair for that exact interrupted stage authorizes restaging.
		backup := filepath.Join(directory, "lifecycle-before-"+h.Conversion)
		oldFleet, e := privatefile.Read(filepath.Join(backup, "fleet.json"), maximumStateBytes)
		if e != nil || !bytes.Equal(oldFleet, a.fleetBefore) {
			return a, errors.Join(e, errors.New("interrupted recovery conversion has no matching original fleet"))
		}
		a.originalHandle, err = privatefile.Read(filepath.Join(backup, "machine-handle"), 256)
		var old handleEnvelope
		if err != nil || strictjson.Decode(a.originalHandle, &old) != nil || old.ID != h.ID || old.Minimum != 2 ||
			old.Conversion != "" && old.Conversion != a.Local.LifecycleGeneration ||
			old.Bootstrap != "" && (old.Bootstrap != a.Local.LifecycleGeneration || old.Conversion != "") {
			return a, errors.Join(err, errors.New("interrupted recovery conversion has no matching original installation fence"))
		}
		a.Upgrade = true
	default:
		return a, errors.New("unsupported installation fence; use the verified release for this authority")
	}
	return a, nil
}

func (a PredecessorAuthority) verifyPair(fleet, handle []byte) error {
	for _, f := range []struct {
		path string
		want []byte
	}{{a.fleetPath, fleet}, {a.handlePath, handle}} {
		actual, err := privatefile.ReadAll(f.path)
		if err != nil {
			return err
		}
		if !bytes.Equal(actual, f.want) {
			return errors.New("lifecycle authority changed during conversion")
		}
	}
	return nil
}

func (a RecoveryAuthority) BackupForRecovery(directory string) error {
	if !a.Upgrade {
		return errors.New("no format-3 conversion to stage")
	}
	return a.backupBytes(directory, a.originalHandle)
}

// CheckMissingFleet rejects dormant or damaged authority. A new-format first
// boot may have written its bootstrap fence before fleet.json.
func CheckMissingFleet(handlePath string) error {
	_, pending, _, err := loadHandle(handlePath, false)
	if errors.Is(err, os.ErrNotExist) || err == nil && pending != "" {
		return nil
	}
	return errors.Join(errors.New("missing published fleet: complete the original bootstrap or restore the verified authority pair offline"), err)
}
