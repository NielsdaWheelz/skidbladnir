package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

func validDiffWorkspace(cwd string) bool {
	return len(cwd) <= 4096 && filepath.IsAbs(cwd) && filepath.Clean(cwd) == cwd && !strings.ContainsFunc(cwd, unicode.IsControl)
}

func validDiffRequest(in api.ReviewPageRequest) bool {
	conversation := in.Conversation
	if !api.ValidUUID(in.Epoch) || conversation == nil || conversation.Provider == "" ||
		conversation.Account == "" || conversation.Thread == "" || in.Seek != nil ||
		in.Since != "" || in.Delta || in.Checkout != nil {
		return false
	}
	if in.Kind == "workspace-file" {
		return validDiffWorkspace(in.WorkspaceCWD) && (in.Worktree == "" || validDiffWorkspace(in.Worktree)) && in.File != nil &&
			in.File.Code == "" && in.File.From == "" && fs.ValidPath(in.File.Path) && in.File.Path != "." &&
			in.WorkID == "" && in.Turn == "" && !in.Latest && len(in.Cursor) <= 108
	}
	if in.Worktree != "" || in.File != nil {
		return false
	}
	if in.Kind == "workspace-diff" {
		return validDiffWorkspace(in.WorkspaceCWD) && in.WorkID == "" && in.Turn == "" && !in.Latest && len(in.Cursor) <= 108
	}
	return in.WorkspaceCWD == "" && (in.WorkID == "" || api.ValidReviewWorkID(in.WorkID)) &&
		(in.Turn == "" || api.ValidReviewWorkID(in.Turn)) && len(in.Cursor) <= 512 && in.Latest != (in.Cursor != "")
}

func (g *Gateway) openWorkspaceDiff(w http.ResponseWriter, r *http.Request, in api.ReviewPageRequest, target sessions.TerminalTarget) {
	timeout := 5 * time.Second
	if in.Kind == "workspace-file" {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	session, actor, err := g.reviewActor(ctx, target)
	if err != nil || session.Agent == nil || !in.Conversation.MatchesAccount(actor.Foreground.Provider, actor.Account) {
		reviewError(w, review.ErrStale)
		return
	}
	actor.Thread = in.Conversation.Thread
	socket, err := g.managedActor(ctx, actor)
	if err != nil {
		reviewError(w, err)
		return
	}
	binding, err := managedworker.ReviewCompositionTarget(ctx, socket, actor.Thread, in.Epoch)
	if err != nil || binding.Workspace != in.WorkspaceCWD {
		reviewError(w, review.ErrStale)
		return
	}
	var blocks []api.ReviewBlock
	var clipped bool
	var diffBase string
	var diffRefs []string
	var selected *os.File
	var preview *api.WorkspaceFilePreview
	var markdown []byte
	var displayText *workdir.FileText
	var repository string
	if in.Kind == "workspace-file" {
		var path, content string
		path, err = g.selectedWorkspaceFile(ctx, socket, actor, in.Epoch, binding.Workspace, in.Worktree, in.File.Path)
		if err == nil {
			selected, err = workdir.OpenWorkspaceFile(binding.Workspace, path)
			if err == nil {
				defer selected.Close()
				var decodeText func([]byte, bool) (*workdir.FileText, error)
				if in.CompleteSource {
					decodeText = func(data []byte, partial bool) (*workdir.FileText, error) {
						return g.reviews.DecodeFileText(ctx, data, partial)
					}
				}
				content, clipped, preview, err = workdir.InspectFile(selected, in.File.Path, decodeText)
				if err == nil && preview != nil && preview.SourceText {
					folder := in.Worktree
					if folder == "" {
						folder = binding.Workspace
					}
					repository = g.checkout.RepositoryRoot(ctx, filepath.Dir(filepath.Join(folder, in.File.Path)))
				}
				if in.CompleteSource && preview != nil && (preview.Kind == "markdown" || preview.Kind == "table") {
					displayText = &workdir.FileText{Text: content, Clipped: clipped}
				}
				if err == nil && in.CompleteSource && in.FileRevision != "" && displayText == nil {
					writeError(w, errorInvalidRequest)
					return
				}
				rawText := in.FileRevision != "" && in.FileAssets == "" && r.Header.Get("Accept") == "application/octet-stream"
				if err == nil && !rawText && preview != nil && preview.Kind == "markdown" &&
					(displayText != nil || preview.Length <= api.WorkspaceRenderedLimit) && (strings.Contains(content, "!") || clipped && displayText == nil) {
					base := binding.Workspace
					if in.Worktree != "" {
						base = in.Worktree
					}
					markdown, err = g.reviews.MarkdownSnapshot(ctx, selected, *preview, binding.Workspace, filepath.Join(base, in.File.Path), displayText)
					if len(markdown) > 0 {
						h := sha256.Sum256(markdown)
						preview.Assets = hex.EncodeToString(h[:])
					}
				}
			}
		}
		if err != nil {
			if errors.Is(err, workdir.Unavailable) || errors.Is(err, fs.ErrNotExist) {
				err = review.ErrMissing
			}
			reviewError(w, err)
			return
		}
		blocks = []api.ReviewBlock{{Source: api.ReviewSource{Kind: "workspace-file", Worktree: in.Worktree, NewPath: in.File.Path}, VisibleText: content}}
	} else if in.DiffBase == "list" {
		diffRefs, err = g.checkout.DiffRefs(ctx, binding.Workspace)
	} else {
		blocks, clipped, diffBase, err = g.checkout.CurrentDiff(ctx, binding.Workspace, in.DiffBase)
	}
	if err != nil {
		if errors.Is(err, checkout.ErrNotRepository) {
			failure := errorCheckoutUnavailable
			failure.Message = err.Error()
			writeError(w, failure)
			return
		}
		writeError(w, checkoutFailure(err))
		return
	}
	var data io.Reader
	var size int64
	var mime, digest string
	if in.FileRevision != "" {
		if preview == nil || preview.Revision != in.FileRevision || preview.Assets != in.FileAssets {
			reviewError(w, review.ErrStale)
			return
		}
		original := preview.OriginalLimit() > 0 && r.Header.Get("Accept") == "application/octet-stream"
		if original && preview.Length > preview.OriginalLimit() {
			reviewError(w, review.ErrOversize)
			return
		}
		data = io.NewSectionReader(selected, 0, preview.Length)
		size, mime, digest = preview.Length, preview.MediaType, preview.Revision
		if in.FileDependency != "" {
			if preview.Kind != "html" {
				reviewError(w, review.ErrInvalid)
				return
			}
			base := binding.Workspace
			if in.Worktree != "" {
				base = in.Worktree
			}
			folder := filepath.Join(base, filepath.Dir(in.File.Path))
			file, contentType, err := workdir.OpenHTMLDependency(binding.Workspace, folder, in.FileDependency)
			if err != nil {
				reviewError(w, review.ErrMissing)
				return
			}
			defer file.Close()
			h := sha256.New()
			size, err = io.Copy(h, file)
			if err != nil {
				reviewError(w, review.ErrMissing)
				return
			}
			data, mime, digest = io.NewSectionReader(file, 0, size), contentType, hex.EncodeToString(h.Sum(nil))
		} else if preview.Rendered() && !original {
			rendered := markdown
			if rendered == nil {
				rendered, err = g.reviews.RenderWorkingFile(ctx, selected, *preview, in.File.Path, displayText)
				if err != nil {
					reviewError(w, err)
					return
				}
			}
			h := sha256.Sum256(rendered)
			digest = hex.EncodeToString(h[:])
			size = int64(len(rendered))
			mime = "text/html"
			data = bytes.NewReader(rendered)
		}
	}
	current, err := g.managedActor(ctx, actor)
	if err != nil || current != socket {
		reviewError(w, review.ErrStale)
		return
	}
	closing, err := managedworker.ReviewCompositionTarget(ctx, socket, actor.Thread, in.Epoch)
	if err != nil || closing.Workspace != binding.Workspace {
		reviewError(w, review.ErrStale)
		return
	}
	if data != nil {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Disposition", "attachment")
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.Header().Set("Skid-Preview-Source", preview.Revision)
		w.Header().Set("Skid-Preview-Digest", digest)
		_, _ = io.Copy(w, data)
		return
	}
	capabilities := []string{"copy", api.ReviewWorkspaceFileCapability}
	if in.Kind == "workspace-diff" {
		capabilities = append(capabilities, api.ReviewDiffBaseCapability)
	}
	if g.hostEditor() != "" {
		capabilities = append(capabilities, api.ReviewWorkspaceEditorCapability)
	}
	page, err := review.DiffPage(api.ReviewPage{
		CodeRepository: repository,
		Session:        actor.Session, TabLabel: session.TmuxName, WorkspaceLabel: session.Group.String(),
		Conversation: in.Conversation, Epoch: in.Epoch, WorkspaceCWD: binding.Workspace,
		Capabilities: capabilities, ClippedAfter: clipped, Blocks: blocks, FilePreview: preview, DiffBase: diffBase, DiffRefs: diffRefs,
	}, in)
	reviewResult(w, page, err)
}

// Keep the native item's identity and bytes, including its disposition.
// Cursors and omission markers still describe the underlying transcript scan.
func editReviewPage(page api.ReviewPage, turn string) api.ReviewPage {
	out := api.ReviewPage{
		CodeWorkspace: page.CodeWorkspace,
		Session:       page.Session, TabLabel: page.TabLabel, WorkspaceLabel: page.WorkspaceLabel,
		Conversation: page.Conversation, Epoch: page.Epoch, WorkID: page.WorkID, Turn: turn,
		OlderCursor: page.OlderCursor, NewerCursor: page.NewerCursor, Gaps: page.Gaps,
		ClippedBefore: page.ClippedBefore, ClippedAfter: page.ClippedAfter, OmittedBefore: page.OmittedBefore,
		Capabilities: []string{"copy"}, Blocks: []api.ReviewBlock{},
	}
	for _, block := range page.Blocks {
		if (turn == "" || block.Source.Turn == turn) &&
			(page.WorkID == "" || block.WorkID == page.WorkID) && block.IsNativeEdit() {
			out.Blocks = append(out.Blocks, block)
		}
	}
	return out
}
