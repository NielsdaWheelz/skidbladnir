package checkout

import (
	"context"
	"strconv"
	"strings"
	"unicode/utf8"
)

const defaultBranchRef = "refs/remotes/origin/HEAD"

// readHistory resolves revisions once. Every range uses those full object IDs.
func (service *Service) readHistory(ctx context.Context, folder string, repository *Repository) error {
	if repository.baseOID == "" {
		if repository.Upstream != nil {
			_, status, err := service.output(ctx, folder, nil, "rev-parse", "--verify", repository.Branch+"@{upstream}^{commit}")
			repository.RemoteGone = status != 0
			return err
		}
		return nil
	}
	name, status, err := service.output(ctx, folder, nil, "symbolic-ref", "--quiet", defaultBranchRef)
	if err != nil {
		return err
	}
	defaultRef := ""
	if status == 0 {
		defaultRef = strings.TrimSuffix(name, "\n")
		if branch, ok := strings.CutPrefix(defaultRef, "refs/remotes/origin/"); !ok || branch == "" {
			return ErrGit
		}
	}

	revisions := []string{"rev-parse", "--revs-only"}
	hasUpstream := repository.Upstream != nil && !repository.RemoteGone
	if hasUpstream {
		revisions = append(revisions, repository.Branch+"@{upstream}^{commit}")
	}
	if defaultRef != "" {
		// rev-parse --revs-only ignores an unresolved revision and any
		// arguments after it. A dangling default must come last.
		revisions = append(revisions, defaultRef+"^{commit}")
	}
	if len(revisions) == 2 {
		return nil
	}
	result, status, err := service.output(ctx, folder, nil, revisions...)
	if err != nil {
		return err
	}
	if status != 0 {
		return ErrGit
	}
	if hasUpstream {
		var found bool
		repository.upstreamOID, result, found = strings.Cut(result, "\n")
		if !found || repository.upstreamOID == "" {
			return ErrGit
		}
	}
	if defaultRef != "" && result != "" {
		repository.defaultOID = strings.TrimSuffix(result, "\n")
		repository.Default = &Default{Name: strings.TrimPrefix(defaultRef, "refs/remotes/origin/")}
	}

	present, absent := repository.revisionRange("committed")
	repository.Committed, err = service.logCommits(ctx, folder, present, absent)
	if err != nil {
		return err
	}
	if hasUpstream && !repository.Shallow {
		bases, status, err := service.output(ctx, folder, nil, "merge-base", "--all", repository.baseOID, repository.upstreamOID)
		if err != nil {
			return err
		}
		switch status {
		case 0:
			repository.pushedBases = strings.Fields(bases)
			present, absent := repository.revisionRange("pushed")
			repository.Pushed, err = service.logCommits(ctx, folder, present, absent)
			if err != nil {
				return err
			}
		case 1: // unrelated histories
		default:
			return ErrGit
		}
	}
	if repository.Default != nil {
		// Reachability partitions default..HEAD into the two disjoint walks.
		// A shallow checkout skips the pushed walk, so count its full range.
		if hasUpstream && repository.Shallow {
			count, status, err := service.output(ctx, folder, nil, "rev-list", "--count", repository.defaultOID+".."+repository.baseOID)
			if err != nil {
				return err
			}
			ahead, err := strconv.Atoi(strings.TrimSuffix(count, "\n"))
			if status != 0 || err != nil {
				return ErrGit
			}
			repository.Default.Ahead = ahead
		} else {
			for _, section := range []*Commits{repository.Committed, repository.Pushed} {
				if section != nil {
					repository.Default.Ahead += section.Count
				}
			}
		}
	}
	if hasUpstream && repository.Upstream.Ahead > 0 && repository.Upstream.Behind > 0 {
		count, status, err := service.output(ctx, folder, nil, "rev-list", "--count", "--left-right", "--cherry-mark", repository.baseOID+"..."+repository.upstreamOID)
		if err != nil {
			return err
		}
		fields := strings.Fields(count)
		if status != 0 || len(fields) != 3 {
			return ErrGit
		}
		if fields[1] == "0" {
			repository.OldCopies = repository.Upstream.Behind
		}
	}
	return nil
}

// revisionRange uses the same walk for a displayed count and its reader.
func (repository *Repository) revisionRange(section string) (present, absent []string) {
	switch section {
	case "committed":
		if repository.baseOID != "" && (repository.upstreamOID != "" || repository.defaultOID != "") {
			return []string{repository.baseOID}, []string{repository.upstreamOID, repository.defaultOID, repository.mergedPRHead}
		}
	case "pushed":
		return repository.pushedBases, []string{repository.defaultOID, repository.mergedPRHead}
	case "behind":
		if repository.baseOID != "" && repository.upstreamOID != "" {
			return []string{repository.upstreamOID}, []string{repository.baseOID}
		}
	}
	return nil, nil
}

func (service *Service) logCommits(ctx context.Context, folder string, present, absent []string) (*Commits, error) {
	const maximumSubjects = 20
	// Forty subjects plus paths and JSON escapes fit the 64 KiB checkout response.
	const maximumSubjectBytes = 192
	report := &Commits{}
	err := service.walkCommits(ctx, folder, present, absent, func(oid, subject string) {
		report.Count++
		if len(report.Subjects) < maximumSubjects {
			if len(subject) > maximumSubjectBytes {
				end := maximumSubjectBytes
				for end > 0 && !utf8.RuneStart(subject[end]) {
					end--
				}
				subject = subject[:end] + "…"
			}
			report.Subjects = append(report.Subjects, subject)
			report.OIDs = append(report.OIDs, oid)
		}
	})
	if err != nil || report.Count == 0 {
		return nil, err
	}
	return report, nil
}

func (service *Service) walkCommits(ctx context.Context, folder string, present, absent []string, take func(oid, subject string)) error {
	if len(present) == 0 {
		return nil
	}
	args := []string{"log", "-z", "--encoding=UTF-8", "--no-show-signature", "--no-notes", "--no-patch", "--format=%H%x00%s"}
	args = append(args, present...)
	for _, oid := range absent {
		if oid != "" {
			args = append(args, "^"+oid)
		}
	}
	var oid string
	fields := gitFields{take: func(field string) bool {
		if oid == "" {
			oid = field
			return len(oid) == 40 || len(oid) == 64
		}
		take(oid, field)
		oid = ""
		return true
	}}
	status, err := service.git(ctx, folder, &fields, nil, append(args, "--")...)
	if err != nil {
		return err
	}
	if status != 0 || len(fields.pending) != 0 || oid != "" {
		return ErrGit
	}
	return nil
}
