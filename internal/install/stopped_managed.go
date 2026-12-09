package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

const stoppedWorkArchive = "stopped-managed-work"

func qualifyPredecessor(ctx context.Context, manager *sessions.Manager, manifest sessions.LegacyLaunchManifest, cutover cutoverGeneration) (sessions.LegacyLaunchQualification, error) {
	qualify := manager.QualifyLegacyWriters
	if cutover == cutoverStoppedManagedThree {
		qualify = manager.QualifyStoppedPredecessorWriters
	}
	writers, err := qualify(ctx, manifest)
	if err == nil && len(writers.Blockers) != 0 {
		err = errors.New(strings.Join(writers.Blockers, "; "))
	}
	return writers, err
}

func stoppedJournalThreads(writers sessions.LegacyLaunchQualification) map[string]string {
	threads := map[string]string{}
	for _, w := range writers.Writers {
		if w.Phase == sessions.LegacyLaunchStopped {
			threads["managed-"+filepath.Base(w.Socket)+".json"] = w.Conversation.Thread
		}
	}
	return threads
}

type stoppedManagedArchive struct {
	Operations []string
	Files      []stoppedManagedFile
}

type stoppedManagedFile struct{ Path, SHA256 string }

// A retry after publishing the fleet pointer verifies the sealed archive rather
// than looking for an old fleet document that has already been replaced.
func verifyStoppedManagedArchive(state, backup string) error {
	archive := filepath.Join(backup, stoppedWorkArchive)
	data, err := privatefile.ReadAll(filepath.Join(archive, "manifest.json"))
	if err != nil {
		return err
	}
	var manifest stoppedManagedArchive
	if err := strictjson.Decode(data, &manifest); err != nil {
		return err
	}
	for _, entry := range manifest.Files {
		if !filepath.IsLocal(entry.Path) || filepath.Clean(entry.Path) != entry.Path {
			return errors.New("invalid stopped managed archive path")
		}
		hash, err := offlineFile(filepath.Join(archive, entry.Path), "")
		if err != nil || hash != entry.SHA256 {
			return errors.Join(err, fmt.Errorf("stopped managed archive changed: %s", entry.Path))
		}
	}
	return review.New(state, "", "").VerifyStoppedManagedThreeFence(manifest.Operations)
}

func (i *installer) archiveStoppedManagedWork(ctx context.Context, backup string, writers sessions.LegacyLaunchQualification) (work review.FrozenPredecessorWork, workerIDs []string, err error) {
	state := i.dirs.State
	threads := stoppedJournalThreads(writers)
	history, err := checkPredecessorWorkers(ctx, state, nil, cutoverStoppedManagedThree, threads)
	if err != nil {
		return work, nil, err
	}
	if err := checkPredecessorDelegations(state); err != nil {
		return work, nil, err
	}
	work, err = review.New(state, "", "").CheckStoppedManagedThreeWork()
	if err != nil {
		return work, nil, err
	}
	workerIDs = history.IDs
	ids, err := work.OperationIDs(workerIDs)
	if err != nil {
		return work, nil, err
	}
	files := append(slices.Clone(work.Files), history.Journals...)
	jobs := filepath.Base(managedworker.ResultDirectory(state))
	for name := range threads {
		files = append(files, filepath.Join(jobs, name), filepath.Join(jobs, strings.TrimSuffix(name, ".json")+".identity.json"))
	}
	slices.Sort(files)
	archive := filepath.Join(backup, stoppedWorkArchive)
	witness := filepath.Join(archive, "manifest.json")
	prior, err := privatefile.ReadAll(witness)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return work, nil, err
	}
	manifest := stoppedManagedArchive{Operations: ids}
	for _, name := range files {
		if !filepath.IsLocal(name) || filepath.Clean(name) != name {
			return work, nil, errors.New("invalid stopped managed archive path")
		}
		if err := ctx.Err(); err != nil {
			return work, nil, err
		}
		dest := filepath.Join(archive, name)
		copyTo := ""
		if prior == nil {
			copyTo = dest
		}
		sourceHash, err := offlineFile(filepath.Join(state, name), copyTo)
		if err != nil {
			return work, nil, err
		}
		storedHash, err := offlineFile(dest, "")
		if err != nil || storedHash != sourceHash {
			return work, nil, errors.Join(err, fmt.Errorf("stopped managed archive changed: %s", name))
		}
		manifest.Files = append(manifest.Files, stoppedManagedFile{Path: name, SHA256: sourceHash})
	}
	data, err := api.EncodeJSON(manifest)
	if err != nil {
		return work, nil, err
	}
	if prior == nil {
		return work, workerIDs, errors.Join(privatefile.WriteAuthority(witness, data), privatefile.SyncDirectory(backup))
	}
	var existing stoppedManagedArchive
	if err := strictjson.Decode(prior, &existing); err != nil || !slices.Equal(existing.Operations, manifest.Operations) || !slices.Equal(existing.Files, manifest.Files) {
		return work, nil, errors.Join(err, errors.New("stopped managed archive no longer matches the predecessor"))
	}
	return work, workerIDs, nil
}
