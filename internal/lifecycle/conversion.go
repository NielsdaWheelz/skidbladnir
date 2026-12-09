package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

type AdoptedInstance struct {
	Binding                         api.SessionBinding
	Name, Group, Workspace, Profile string
	Conversation                    *api.ReviewConversation
	NativeThread                    string
}

type Adoption struct {
	Instances     []AdoptedInstance
	Manifest      sessions.LegacyLaunchManifest
	Qualification sessions.LegacyLaunchQualification
}

// StageAdoption stores the verified runtime bindings and imports historical
// receipts under an incarnation that can only be observed.
func (s *Store) StageAdoption(ctx context.Context, adoption Adoption) (map[api.SessionBinding]api.LiveTarget, error) {
	targets := make(map[api.SessionBinding]api.LiveTarget, len(adoption.Instances))
	if len(adoption.Qualification.Blockers) != 0 {
		return nil, errors.New(strings.Join(adoption.Qualification.Blockers, ", "))
	}
	predecessor := api.StoreIncarnation(api.WorkflowID("predecessor lifecycle namespace", s.host))
	err := closeTx(ctx, s.db, func(tx *sql.Tx) error {
		var gated bool
		if err := tx.QueryRowContext(ctx, "SELECT gated FROM meta WHERE singleton=1").Scan(&gated); err != nil {
			return err
		}
		if !gated {
			return errors.New("stage adoption before enabling the host")
		}
		for _, live := range adoption.Instances {
			blob, err := api.EncodeSessionBinding(live.Binding)
			if err != nil {
				return err
			}
			if _, exists := targets[live.Binding]; exists {
				return errors.New("conversion repeated an exact runtime binding")
			}
			id := api.InstanceID(api.WorkflowID("adopted lifecycle instance", s.host+"\x00"+string(blob)))
			if _, err = tx.ExecContext(ctx, `INSERT INTO instance(id,phase,binding,name,group_name,workspace,profile,observed_at)
				VALUES(?,'active',?,?,?,?,?,unixepoch()*1000)`, id, blob, live.Name, live.Group, live.Workspace, live.Profile); err != nil {
				return err
			}
			if c := live.Conversation; c != nil {
				if _, err = tx.ExecContext(ctx, `INSERT INTO writer_claim(provider,account,conversation,native_thread,instance)
					VALUES(?,?,?,NULLIF(?,''),?)`, strings.ToLower(c.Provider), c.Account, c.Thread, live.NativeThread, id); err != nil {
					return err
				}
			}
			targets[live.Binding] = api.LiveTarget{Address: api.LiveAddress{Host: s.host, Enrollment: s.enrollment, Instance: id}, Binding: live.Binding}
		}
		for _, birth := range adoption.Manifest.Births {
			proof, ok := adoption.Qualification.Births[birth.ID]
			if !ok {
				return fmt.Errorf("birth %s has no disposition", birth.ID)
			}
			receipt := api.LifecycleLaunchReceipt{Operation: api.OperationKey{Incarnation: predecessor, ID: birth.ID}, Effects: &birth.Receipt}
			var instance any
			switch proof.Phase {
			case "active":
				target, ok := targets[proof.Binding]
				if !ok {
					return fmt.Errorf("birth %s has no adopted binding", birth.ID)
				}
				receipt.Phase, receipt.Target, instance = api.LaunchOpened, &target, target.Address.Instance
			case "ended":
				receipt.Phase, receipt.Reason = api.LaunchEnded, proof.Evidence
			case "historical", sessions.LegacyLaunchStopped:
				receipt.Phase, receipt.Reason = api.LaunchUnresolved, proof.Evidence
			case "partial":
				receipt.Phase, receipt.Reason = api.LaunchPartial, proof.Evidence
			case "refused":
				receipt.Phase, receipt.Reason = api.LaunchRefused, proof.Evidence
			case "unresolved":
				receipt.Phase, receipt.Reason, receipt.Custody = api.LaunchUnresolved, proof.Evidence, "held"
				// The proved pane survives, but an old effect cannot fence current work.
				if proof.Binding != nil {
					if _, ok := targets[proof.Binding]; !ok {
						return fmt.Errorf("unresolved birth %s has no adopted binding", birth.ID)
					}
				}
			default:
				return fmt.Errorf("birth %s has invalid disposition", birth.ID)
			}
			body, err := api.EncodeJSON(receipt)
			if err != nil {
				return err
			}
			source, err := api.EncodeJSON(birth.LegacyLaunchFile)
			if err != nil {
				return err
			}
			owner := birth.Owner
			if owner == "" || strings.HasPrefix(owner, "local-") {
				owner = s.enrollment
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO operation(incarnation,id,owner,kind,request,fingerprint,phase,instance,receipt)
				VALUES(?,?,?,'launch',?,?,?,?,?)`, predecessor, birth.ID, owner, source, []byte(birth.Fingerprint), receipt.Phase, instance, body); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.publishCurrent(ctx)
	return targets, nil
}

// VerifyStagedAdoption reopens a pending conversion after interrupted
// publication. Every staged binding and predecessor source identity must match
// a newly qualified offline sample.
func (s *Store) VerifyStagedAdoption(ctx context.Context, a Adoption) (map[api.SessionBinding]api.LiveTarget, error) {
	_, rows, err := s.ReadLiveRows(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) != len(a.Instances) {
		return nil, errors.New("the staged instance count changed")
	}
	targets := make(map[api.SessionBinding]api.LiveTarget, len(rows))
	for _, row := range rows {
		targets[row.Target.Binding] = row.Target
	}
	for _, live := range a.Instances {
		if _, ok := targets[live.Binding]; !ok {
			return nil, errors.New("an exact staged instance binding changed")
		}
	}
	legacy := api.StoreIncarnation(api.WorkflowID("predecessor lifecycle namespace", s.host))
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM operation WHERE incarnation=? AND kind='launch'", legacy).Scan(&count); err != nil {
		return nil, err
	}
	if count != len(a.Manifest.Births) {
		return nil, errors.New("the staged predecessor receipt count changed")
	}
	for _, birth := range a.Manifest.Births {
		var raw []byte
		if err := s.db.QueryRowContext(ctx, "SELECT request FROM operation WHERE incarnation=? AND id=? AND kind='launch'", legacy, birth.ID).Scan(&raw); err != nil {
			return nil, err
		}
		fingerprint, err := api.EncodeJSON(birth.LegacyLaunchFile)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(raw, fingerprint) {
			return nil, fmt.Errorf("predecessor receipt %s changed during publication", birth.ID)
		}
	}
	return targets, nil
}
