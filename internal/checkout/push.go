package checkout

import (
	"context"
	"regexp"
	"strconv"
	"strings"
)

// PushOffer is independent of the checkout's other action. Its destination is
// kept on the host and used only after rereading the checkout at admission.
type PushOffer struct {
	Ready  bool   `json:"ready"`
	Reason string `json:"reason,omitempty"`

	remote string
	ref    string
}

func (service *Service) readPush(ctx context.Context, folder string, repo *Repository) *PushOffer {
	if repo.Branch == "" || repo.baseOID == "" {
		return nil
	}
	unread := &PushOffer{Reason: "could not read push target"}
	ambiguous := &PushOffer{Reason: "push target is ambiguous"}
	outgoing := repo.Upstream != nil && (repo.Upstream.Ahead > 0 || repo.RemoteGone) || repo.Committed != nil
	src := "refs/heads/" + repo.Branch
	dest := src
	first := repo.Upstream == nil

	const format = "--format=%(upstream:remotename)%00%(upstream:remoteref)%00%(push:remotename)%00%(push:remoteref)%00%(push)"
	var args []string
	if first {
		// Ask Git which local ref tracks the same-name origin branch even
		// when the remote uses a custom fetch refspec.
		args = []string{"-c", "remote.pushDefault=origin", "-c", "branch." + repo.Branch + ".pushRemote=origin", "-c", "push.default=current"}
	}
	args = append(args, "for-each-ref", "--count=1", format, "--", src)
	out, exit, err := service.output(ctx, folder, nil, args...)
	fields := strings.Split(strings.TrimSuffix(out, "\n"), "\x00")
	if err != nil || exit != 0 || len(fields) != 5 {
		return unread
	}
	upstreamRemote, upstreamRef, remote, configured, tracking := fields[0], fields[1], fields[2], fields[3], fields[4]
	if first && remote != "origin" {
		return ambiguous
	}
	urls, exit, err := service.output(ctx, folder, nil, "remote", "get-url", "--push", "--all", "--", remote)
	switch {
	case err != nil:
		return unread
	case exit == 2:
		if outgoing {
			return &PushOffer{Reason: "no push remote"}
		}
		return nil
	case exit != 0 || urls == "":
		return unread
	case strings.Count(urls, "\n") != 1:
		return ambiguous
	}

	mirror, exit, err := service.output(ctx, folder, nil, "config", "--type=bool", "--get", "remote."+remote+".mirror")
	if err != nil || exit != 0 && exit != 1 {
		return unread
	}
	if mirror == "true\n" {
		return ambiguous
	}

	pushKey := "remote." + remote + ".push"
	mergeKey := "branch." + repo.Branch + ".merge"
	pattern := "^(push\\.default|" + regexp.QuoteMeta(pushKey) + "|" + regexp.QuoteMeta(mergeKey) + ")$"
	settings, exit, err := service.output(ctx, folder, nil, "config", "--null", "--get-regexp", pattern)
	if err != nil || exit != 0 && exit != 1 {
		return unread
	}
	var mode string
	specs, merges := 0, 0
	wildcard := false
	for entry := range strings.SplitSeq(settings, "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		switch key {
		case "push.default":
			mode = strings.ToLower(value)
		case pushKey:
			specs++
			wildcard = wildcard || strings.Contains(value, "*")
		case mergeKey:
			merges++
		}
	}
	if specs != 0 {
		if specs != 1 || wildcard || !strings.HasPrefix(configured, "refs/heads/") || first && configured != src {
			return ambiguous
		}
		dest = configured
	} else if !first {
		switch mode {
		case "", "simple":
			if remote == upstreamRemote {
				if merges != 1 {
					return ambiguous
				}
				if upstreamRef != src {
					return &PushOffer{Reason: "push branch name differs"}
				}
			} else if tracking == "" {
				// Simple in a triangular workflow pushes the current branch
				// to the push remote, but Git's push atom can be empty here.
				tracking, exit, err = service.output(ctx, folder, nil,
					"-c", "push.default=current", "for-each-ref", "--count=1", "--format=%(push)", "--", src)
				if err != nil || exit != 0 {
					return unread
				}
				tracking = strings.TrimSuffix(tracking, "\n")
			}
		case "current":
		case "upstream", "tracking":
			if remote != upstreamRemote || merges != 1 || !strings.HasPrefix(upstreamRef, "refs/heads/") {
				return ambiguous
			}
			dest = upstreamRef
		case "nothing":
			if outgoing {
				return &PushOffer{Reason: "push is disabled in git"}
			}
			return nil
		default:
			return ambiguous
		}
	}
	if tracking == "" {
		return &PushOffer{Reason: "push has no tracking ref"}
	}

	sameUpstream := repo.Upstream != nil && remote == upstreamRemote && dest == upstreamRef
	ahead, behind := true, false // a missing tracking ref is a branch publication
	if sameUpstream && !repo.RemoteGone {
		ahead, behind = repo.Upstream.Ahead > 0, repo.Upstream.Behind > 0
	} else {
		var stderr capped
		// A missing ref gives no row. An unreadable ref may give Git's warning
		// instead, even when its exit status is zero.
		ref, exit, err := service.output(ctx, folder, &stderr, "for-each-ref", "--count=1",
			"--format=%(refname)%00%(objectname)", "--", tracking)
		if err != nil || exit != 0 || stderr.buffer.Len() != 0 {
			return unread
		}
		if name, oid, _ := strings.Cut(strings.TrimSuffix(ref, "\n"), "\x00"); name == tracking {
			if !gitOID(oid) {
				return unread
			}
			ahead, behind = false, false
			if oid != repo.baseOID {
				count, exit, err := service.output(ctx, folder, nil, "rev-list", "--left-right", "--count", repo.baseOID+"..."+oid)
				parts := strings.Fields(count)
				if err != nil || exit != 0 || len(parts) != 2 {
					return unread
				}
				left, leftErr := strconv.Atoi(parts[0])
				right, rightErr := strconv.Atoi(parts[1])
				if leftErr != nil || rightErr != nil {
					return unread
				}
				ahead, behind = left > 0, right > 0
			}
		}
	}

	switch {
	case !ahead:
		return nil
	case repo.Conflicts != 0:
		return &PushOffer{Reason: "resolve conflicts to push"}
	case repo.Operation != "":
		return &PushOffer{Reason: "git operation in progress"}
	case behind && sameUpstream && repo.OldCopies > 0:
		return &PushOffer{Reason: "old copies on remote"}
	case behind:
		return &PushOffer{Reason: "branch has diverged"}
	default:
		return &PushOffer{Ready: true, remote: remote, ref: dest}
	}
}
