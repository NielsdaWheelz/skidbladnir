package fleet

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

var ErrPredecessorAuthority = errors.New("the predecessor authority must be converted with the gateway stopped")

// PredecessorAuthority is an offline snapshot of the exact files to convert.
// The owner holds the install, fleet authority and workspace locks through publication.
type PredecessorAuthority struct {
	Local             Local
	PendingGeneration string

	fleetPath, handlePath     string
	fleetBefore, handleBefore []byte
	fields                    map[string]json.RawMessage
}

func ReadPredecessorAuthority(directory, handlePath string) (PredecessorAuthority, error) {
	a := PredecessorAuthority{fleetPath: filepath.Join(directory, "fleet.json"), handlePath: handlePath}
	var err error
	a.fleetBefore, err = privatefile.Read(a.fleetPath, maximumStateBytes)
	if err != nil {
		return a, err
	}
	if err := strictjson.Decode(a.fleetBefore, &a.fields); err != nil {
		return a, err
	}
	var id string
	if err := strictjson.Decode(a.fields["machine"], &id); err != nil {
		return a, ErrPredecessorAuthority
	}
	if _, err := machine.Parse(id); err != nil {
		return a, err
	}
	a.handleBefore, err = privatefile.Read(handlePath, 256)
	if err != nil {
		return a, err
	}
	if strings.TrimSuffix(string(a.handleBefore), "\n") != id {
		var fence handleEnvelope
		if err := strictjson.Decode(a.handleBefore, &fence); err != nil || fence.ID != id || fence.Minimum != LifecycleFormat ||
			!api.ValidUUID(fence.Conversion) || fence.Bootstrap != "" {
			return a, errors.New("predecessor installation handle does not match a staged conversion")
		}
		a.PendingGeneration = fence.Conversion
	}
	var source struct {
		Name        string     `json:"name"`
		LocalBearer string     `json:"localBearer"`
		Fleet       membership `json:"fleet"`
		Applied     applied    `json:"applied"`
	}
	if err := json.Unmarshal(a.fleetBefore, &source); err != nil {
		return a, err
	}
	a.Local = document{Machine: machineAuthority{ID: id}, Name: source.Name, LocalBearer: source.LocalBearer, Fleet: source.Fleet, Applied: source.Applied}.local()
	if !api.ValidEnrollment(a.Local.DeviceID) || a.Local.Computer(id) != a.Local.DeviceID {
		return a, errors.New("predecessor fleet does not contain the host's exact enrollment")
	}
	return a, nil
}

// Publish changes only the machine field, after installing the separate
// downgrade fence. The caller must finish offline if any publication is uncertain.
func (a PredecessorAuthority) Publish(generation string) error {
	if !api.ValidUUID(generation) || a.PendingGeneration != "" && a.PendingGeneration != generation {
		return errors.New("invalid lifecycle generation")
	}
	for _, file := range []struct {
		path string
		want []byte
	}{{a.fleetPath, a.fleetBefore}, {a.handlePath, a.handleBefore}} {
		actual, err := privatefile.ReadAll(file.path)
		if err != nil {
			return err
		}
		if !bytes.Equal(actual, file.want) {
			return errors.New("predecessor authority changed during conversion")
		}
	}
	fence, err := api.EncodeJSON(handleEnvelope{ID: a.Local.Machine, Minimum: LifecycleFormat, Conversion: generation})
	if err != nil {
		return err
	}
	machineJSON, err := api.EncodeJSON(machineAuthority{ID: a.Local.Machine, Generation: generation})
	if err != nil {
		return err
	}
	a.fields["machine"] = machineJSON
	published, err := json.Marshal(a.fields)
	if err != nil {
		return err
	}
	if err := privatefile.WriteAuthority(a.handlePath, fence); err != nil {
		return err
	}
	if err := privatefile.WriteAuthority(a.fleetPath, published); err != nil {
		return err
	}
	confirmed, err := privatefile.ReadAll(a.fleetPath)
	if err != nil {
		return err
	}
	if !bytes.Equal(confirmed, published) {
		return errors.New("published fleet authority did not reopen unchanged")
	}
	return nil
}

// ActiveFormat checks the persistent installation fence without ever minting it.
func ActiveFormat(path string) (int, error) {
	data, err := privatefile.Read(path, 256)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if _, err := machine.Parse(strings.TrimSuffix(string(data), "\n")); err == nil {
		return 1, nil
	}
	var envelope handleEnvelope
	if err := strictjson.Decode(data, &envelope); err != nil {
		return 0, err
	}
	if _, err := machine.Parse(envelope.ID); err != nil {
		return 0, err
	}
	return envelope.Minimum, nil
}

// Backup seals the unchanged predecessor pair before publication.
func (a PredecessorAuthority) Backup(directory string) error {
	if a.PendingGeneration != "" {
		priorFleet, err := privatefile.ReadAll(filepath.Join(directory, "fleet.json"))
		if err != nil || !bytes.Equal(priorFleet, a.fleetBefore) {
			return errors.Join(err, errors.New("the staged predecessor backup does not match the held fleet"))
		}
		priorHandle, err := privatefile.Read(filepath.Join(directory, "machine-handle"), 64)
		if err != nil || strings.TrimSuffix(string(priorHandle), "\n") != a.Local.Machine {
			return errors.Join(err, errors.New("the staged predecessor backup has no original installation handle"))
		}
		return nil
	}
	if err := os.Mkdir(directory, 0700); err != nil {
		return err
	}
	for _, file := range []struct {
		name string
		data []byte
	}{{"fleet.json", a.fleetBefore}, {"machine-handle", a.handleBefore}} {
		path := filepath.Join(directory, file.name)
		if err := privatefile.WriteAuthority(path, file.data); err != nil {
			return err
		}
		actual, err := privatefile.ReadAll(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(actual, file.data) {
			return errors.New("predecessor backup did not reopen unchanged")
		}
	}
	return nil
}
