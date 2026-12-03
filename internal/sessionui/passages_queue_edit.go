package sessionui

import (
	"encoding/json"
	"errors"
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
	c.form.values["model"] = row.Model
	for i, part := range row.Attachments {
		key := "keep" + strconv.Itoa(i)
		fields = append(fields, api.ReviewActionField{Key: key, Label: part.Name, Kind: "choice", Choices: []string{"Keep", "Remove"}})
		c.form.values[key] = "Keep"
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
	return p.work != nil && p.work.confirm == c && p.workCurrent && p.latest.Target != nil && *p.latest.Target == c.target && p.latest.Epoch == c.epoch &&
		slices.ContainsFunc(passageWorkOffers(p.latest, c.offer.Target), func(o api.ReviewAvailableAction) bool { return o.Operation == "queue.edit" && o.Reason == "" })
}

func (c *passageWorkConfirmation) queueFiles(added []passageAttachment) []passageAttachment {
	var files []passageAttachment
	for i, part := range c.queue.original.Attachments {
		if c.form.values["keep"+strconv.Itoa(i)] != "Remove" {
			files = append(files, passageAttachment{Descriptor: part, Source: api.ReviewAttachmentSource{Queue: true, Action: c.offer.Target, Index: i}})
		}
	}
	return append(files, added...)
}

func (p *passageView) saveQueueEdit(c *passageWorkConfirmation) tea.Cmd {
	if !p.queueFormCurrent(c) {
		c.form.problem = "queued message changed · reopen it"
		return nil
	}
	text := c.form.values["text"]
	files := c.queueFiles(c.queue.added)
	if problem := promptProblem(text); problem != "" {
		c.form.problem = problem
		return nil
	}
	if api.TrimPromptText(text) == "" && len(files) == 0 {
		c.form.problem = "enter a message or attach a file"
		return nil
	}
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
	if model := c.form.values["model"]; model != row.Model {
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
