package sessionui

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type passageQueueContents struct {
	original api.ReviewQueuedMessage
	form     api.ReviewAvailableAction
	added    []passageAttachment
	refs     []api.ReviewThreadReference
	staging  bool
}

type passageQueueStaged struct {
	view    *passageView
	confirm *passageWorkConfirmation
	args    api.ReviewArguments
	err     error
}

func (c *passageWorkConfirmation) openQueueEdit(row api.ReviewQueuedMessage) {
	fields := []api.ReviewActionField{{Key: "text", Label: "Message", Kind: "text"}}
	fields = append(fields, api.ReviewActionField{Key: "model", Label: "Model (blank follows thread)", Kind: "choice", Choices: row.Models})
	c.form.set("model", row.Model)
	for i, part := range row.Attachments {
		key := "keep" + strconv.Itoa(i)
		fields = append(fields, api.ReviewActionField{Key: key, Label: part.Name, Kind: "choice", Choices: []string{"Keep", "Remove"}})
		c.form.set(key, "Keep")
	}
	offer := c.offer
	offer.Forms = []api.ReviewActionForm{{Fields: fields}}
	c.queue = &passageQueueContents{original: row, form: offer, refs: row.ThreadReferences}
}

func (c *passageWorkConfirmation) inputOffer() api.ReviewAvailableAction {
	if c.queue != nil {
		return c.queue.form
	}
	return c.offer
}

func (p *passageView) queueFormCurrent(c *passageWorkConfirmation) bool {
	return p.work != nil && p.work.confirm == c && p.workScope(c.target, c.epoch) &&
		slices.ContainsFunc(p.workOffers(c.offer.Target), func(o api.ReviewAvailableAction) bool { return reflect.DeepEqual(o, c.offer) })
}

func (c *passageWorkConfirmation) queueFiles(added []passageAttachment) []passageAttachment {
	var files []passageAttachment
	for i, part := range c.queue.original.Attachments {
		if c.form.text("keep"+strconv.Itoa(i)) != "Remove" {
			files = append(files, passageAttachment{Descriptor: part, Source: api.ReviewAttachmentSource{Queue: true, Action: c.offer.Target, Index: i}})
		}
	}
	return append(files, added...)
}

func (p *passageView) askQueueEdit(c *passageWorkConfirmation) tea.Cmd {
	if !p.queueFormCurrent(c) {
		p.fail("queued message changed · reopen it")
		return nil
	}
	text := c.form.text("text")
	files := c.queueFiles(c.queue.added)
	refs := slices.Clone(c.queue.refs)
	selectedModel := c.form.text("model")
	p.askInBar(&question{verb: "save queued draft", check: func(*model) barFacts {
		if !p.queueFormCurrent(c) || c.form.text("text") != text || !slices.Equal(c.queueFiles(c.queue.added), files) ||
			!slices.Equal(c.queue.refs, refs) || c.form.text("model") != selectedModel {
			return barFacts{ended: statusFailure{"queued message changed · reopen it"}}
		}
		f := barFacts{subject: c.offer.Target, evidence: []string{fmt.Sprintf("%d bytes · %d files", len(text), len(files))}}
		if p.local.WorkReceipt != nil {
			f.why = "check the previous control result first"
		} else if c.queue.staging {
			f.why = "preparing queued files"
		} else if problem := promptProblem(text); problem != "" {
			f.why = problem
		} else if api.TrimPromptText(text) == "" && len(files) == 0 {
			f.why = "enter a message or attach a file"
		}
		return f
	}, perform: func(*model) tea.Cmd { return p.saveQueueEdit(c) }})
	return nil
}

func (p *passageView) saveQueueEdit(c *passageWorkConfirmation) tea.Cmd {
	text := c.form.text("text")
	files := c.queueFiles(c.queue.added)
	args := api.ReviewArguments{}
	args["text"], _ = json.Marshal(text)
	row := c.queue.original
	refs := matchingThreadReferences([]api.ReviewSegment{{Text: &text}}, c.queue.refs)
	if !slices.Equal(refs, row.ThreadReferences) {
		if refs == nil {
			refs = []api.ReviewThreadReference{}
		}
		args["threadReferences"], _ = json.Marshal(refs)
	}
	if model := c.form.text("model"); model != row.Model {
		args["model"], _ = json.Marshal(model)
	}
	c.queueID = newUUID()
	// Final positions may differ even when two originals have an identical descriptor.
	changed := len(c.queue.added) > 0 || len(files) != len(row.Attachments)
	if changed {
		if !p.attachmentsFit("queue", files) {
			c.form.problem = "these files do not fit this queued message"
			return nil
		}
		args["attachments"], _ = json.Marshal(attachmentDescriptors(files))
	}
	if !changed || len(files) == 0 {
		p.work.confirm = nil
		return p.confirmWork(*c, args)
	}
	c.queue.staging = true
	c.form.problem = "preparing queued files…"
	return func() tea.Msg {
		result := passageQueueStaged{view: p, confirm: c, args: args}
		for i, part := range files {
			if part.Source.Queue {
				result.err = p.client.StageRecalledAttachment(p.ctx, c.target, c.epoch, c.queueID, i, part.Descriptor, part.Source)
			} else {
				var file *fleetclient.ReviewAttachmentFile
				file, result.err = fleetclient.OpenReviewAttachment(p.attachmentPath(part), part.Descriptor.Kind)
				if result.err == nil {
					if !file.MatchDraft(part.Descriptor, part.CacheID != "") {
						result.err = errors.New("attachment changed; select it again")
					} else {
						result.err = p.client.UploadReviewAttachment(p.ctx, c.target, c.epoch, c.queueID, i, file)
					}
					file.Close()
				}
			}
			if result.err != nil {
				break
			}
		}
		return result
	}
}
