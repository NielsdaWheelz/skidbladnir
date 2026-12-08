package fleet

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

const restoreSweepPath = "/v1/fleet/restore-sweep"

func (l Local) ComputerRoster() map[string]string {
	roster := map[string]string{}
	for _, m := range l.Members {
		if m.Kind == "computer" {
			roster[m.Machine] = m.DeviceID
		}
	}
	return roster
}

// Members includes phones and credential verifiers, even when the local cache
// predates an offline revocation. A computer roster alone cannot qualify a restore.
func (l Local) restoreMembership() string {
	raw, _ := json.Marshal(l.Members)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func FetchRestoreSurvey(ctx context.Context, l Local, host string, r api.RestoreSweep) (p api.RestoreSurvey, err error) {
	if l.Computer(host) == "" || host == l.Machine {
		return p, errors.New("invalid remote restore authority")
	}
	err = hubCall(ctx, l.Target(host), http.MethodPost, restoreSweepPath, r, &p)
	c := p.Capabilities
	if err == nil && (c.Protocol != api.LifecycleProtocol || c.Host != host || c.Enrollment != l.Computer(host) || !api.ValidUUID(string(c.StoreIncarnation))) {
		err = errors.New("restore peer changed authority")
	}
	if err == nil && p.Membership != l.restoreMembership() {
		return p, errors.New("restore peer has a different enrolled membership or credential revision")
	}
	return
}

// Keep the current membership and credentials. Restoring an older fleet
// document here would also restore revoked phones and computers.
func PublishRestore(directory, handlePath string, current Local, generation, backupDir, digest string) error {
	handle, pending, converting, err := loadHandle(handlePath, false)
	if err != nil {
		return err
	}
	if handle.String() != current.Machine || pending != "" || converting != "" || !api.ValidUUID(generation) {
		return errors.New("unsettled installation handle")
	}
	path := filepath.Join(directory, "fleet.json")
	from := directory
	l, err := ReadLocal(directory)
	if errors.Is(err, os.ErrNotExist) {
		witness, e := privatefile.Read(filepath.Join(filepath.Dir(handlePath), "fleet-backup-witness"), 128)
		if e != nil || string(witness) != digest {
			return errors.New("missing current fleet; backup lacks independent enrollment and revocation proof")
		}
		from = backupDir
		l, err = ReadLocal(backupDir)
	}
	if err != nil {
		return err
	}
	if l.FleetID != current.FleetID || l.Machine != current.Machine || l.DeviceID != current.DeviceID || l.LifecycleGeneration != current.LifecycleGeneration {
		return errors.New("fleet authority changed before restore publication")
	}
	data, err := privatefile.Read(filepath.Join(from, "fleet.json"), maximumStateBytes)
	if err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(data, &fields); err != nil {
		return err
	}
	fields["machine"], err = api.EncodeJSON(machineAuthority{ID: l.Machine, Generation: generation})
	if err != nil {
		return err
	}
	data, err = api.EncodeJSON(fields)
	if err != nil {
		return err
	}
	return privatefile.WriteAuthority(path, data)
}
