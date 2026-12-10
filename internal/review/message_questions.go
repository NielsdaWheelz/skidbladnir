package review

import (
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// QuestionDecision records what the caller answered on the original offer.
// An answer's frozen outgoing note lives at Delivery(Handle, ActionID).
type QuestionDecision struct {
	Receipt      *api.ReviewReceipt `json:"-"` // Joined from the ordinary execution claim on projection.
	GroupID      string
	ActionID     string
	Handle       string
	Target       api.ReviewTarget
	Epoch        string
	Decision     api.MessageQuestionDecision
	Mode         api.MessageQuestionMode
	AnswerDigest string
	Offer        api.MessageQuestion
	Fields       []api.ReviewQuestionAnswer
}

// A pane lifetime or worker epoch can change when this conversation reopens.
func questionScope(t api.ReviewTarget) api.ReviewTarget {
	t.Session = api.SessionRef{Machine: t.Session.Machine}
	t.PaneID = ""
	t.Foreground = api.PeerForeground{Provider: t.Foreground.Provider}
	return t
}

func (s *Store) validQuestionCaller(group string, target api.ReviewTarget) bool {
	return api.ValidUUID(group) && validTarget(target) && target.Session.Machine == s.machine &&
		target.Foreground.Provider == "Codex" && api.ValidUUID(target.Thread) && api.ValidSHA256(target.Account)
}

func questionAnswerDigest(in api.MessageQuestionAnswer) string {
	in.Target = questionScope(in.Target)
	in.Epoch = ""
	in.Composer = false
	return digest(in)
}

// MessageQuestionReply validates the complete group and renders its ordinary note.
// Attachment staging and the choice of a live delivery target belong to the gateway.
func MessageQuestionReply(offer api.MessageQuestion, in api.MessageQuestionAnswer) (string, []api.ReviewAttachment, error) {
	if !in.Valid() {
		return "", nil, ErrInvalid
	}
	if in.Decision == api.MessageQuestionDismissDecision {
		return "", nil, nil
	}
	if len(in.Fields) != len(offer.Fields) {
		return "", nil, ErrInvalid
	}
	var parts []string
	var files []api.ReviewAttachment
	for i, field := range offer.Fields {
		cell := in.Fields[i]
		if field.Ordinal != i || len(cell.Values) > 1 ||
			!field.AllowsAttachments && len(cell.Attachments) != 0 {
			return "", nil, ErrInvalid
		}
		part := field.Question
		var text string
		if len(cell.Values) == 1 {
			text = strings.TrimSpace(cell.Values[0])
		}
		if text == "" && len(cell.Attachments) == 0 || !api.ValidPromptString(text) {
			return "", nil, ErrInvalid
		}
		if text != "" {
			part += "\n" + text
		}
		parts = append(parts, part)
		files = append(files, cell.Attachments...)
	}
	brief := strings.Join(parts, "\n\n")
	if !api.ValidPromptText(brief) || len(files) > api.QuestionAttachmentCount {
		return "", nil, ErrOversize
	}
	if err := ValidateAttachments(in.Target.Foreground.Provider, files); err != nil {
		return "", nil, err
	}
	return brief, files, nil
}

func (d *document) questionWinner(group, action string, target api.ReviewTarget) (QuestionDecision, error) {
	if q, ok := d.Questions[action]; ok {
		if questionScope(q.Target) != questionScope(target) || q.GroupID != group {
			return QuestionDecision{}, ErrStale
		}
		return q, nil
	}
	if _, workflow := d.WorkflowStarts[action]; workflow || d.reserved(action) {
		return QuestionDecision{}, ErrStale
	}
	for aside, child := range d.AsideLaunches {
		if aside == action || child.ContextAction == action {
			return QuestionDecision{}, ErrStale
		}
	}
	for _, q := range d.Questions {
		if q.GroupID == group {
			if questionScope(q.Target) != questionScope(target) {
				return QuestionDecision{}, ErrStale
			}
			return q, nil
		}
	}
	return QuestionDecision{}, nil
}

func (q QuestionDecision) checkAnswer(in api.MessageQuestionAnswer) error {
	if q.ActionID == "" {
		return nil
	}
	if q.ActionID == in.ActionID {
		if q.AnswerDigest != questionAnswerDigest(in) {
			return ErrStale
		}
		return nil
	}
	_, _, err := MessageQuestionReply(q.Offer, in)
	return err
}

func (s *Store) FindMessageQuestionAnswer(group string, in api.MessageQuestionAnswer) (QuestionDecision, error) {
	if !in.Valid() || !s.validQuestionCaller(group, in.Target) {
		return QuestionDecision{}, ErrInvalid
	}
	winner, err := s.readQuestionWinner(group, in.ActionID, in.Target)
	if err != nil {
		return QuestionDecision{}, err
	}
	return winner, winner.checkAnswer(in)
}

func (s *Store) ObserveMessageQuestion(group string, in api.MessageQuestionObserve) (QuestionDecision, error) {
	if !in.Valid() || !s.validQuestionCaller(group, in.Target) {
		return QuestionDecision{}, ErrInvalid
	}
	return s.readQuestionWinner(group, in.ActionID, in.Target)
}

func (s *Store) readQuestionWinner(group, action string, target api.ReviewTarget) (out QuestionDecision, err error) {
	err = s.read(func(d *document) error {
		out, err = d.questionWinner(group, action, target)
		return err
	})
	return
}

// MessageQuestionDecisions joins original cards and ordinary input receipts in one
// snapshot. A nil group list selects the entire conversation.
func (s *Store) MessageQuestionDecisions(target api.ReviewTarget, groups []string) (map[string]QuestionDecision, error) {
	if target.Session.Machine != s.machine || target.Foreground.Provider != "Codex" && target.Foreground.Provider != "Claude" ||
		!api.ValidSHA256(target.Account) || !api.ValidUUID(target.Thread) {
		return nil, ErrInvalid
	}
	want := make(map[string]bool, len(groups))
	for _, group := range groups {
		if !api.ValidUUID(group) {
			return nil, ErrInvalid
		}
		want[group] = true
	}
	out := make(map[string]QuestionDecision)
	err := s.read(func(d *document) error {
		for _, q := range d.Questions {
			// Cold history records carry the account and app thread, but no live profile.
			if (groups == nil || want[q.GroupID]) && q.Target.Session.Machine == target.Session.Machine &&
				q.Target.Foreground.Provider == target.Foreground.Provider && q.Target.Account == target.Account &&
				q.Target.Thread == target.Thread && (target.Profile == "" || target.Profile == q.Target.Profile) {
				if claim, ok := d.Inputs[q.ActionID]; ok {
					q.Receipt = &claim.Receipt
				}
				out[q.GroupID] = q
			}
		}
		return nil
	})
	return out, err
}

// UnstartedMessageQuestions returns first-dispatch candidates in reservation order
// within each home. ClaimInput still arbitrates with callers after this read.
func (s *Store) UnstartedMessageQuestions() (out []QuestionDecision, err error) {
	err = s.read(func(d *document) error {
		if len(d.Questions) == 0 {
			return nil
		}
		for handle, c := range d.Reviews {
			for _, r := range c.Deliveries {
				if q, ok := d.unstartedQuestion(s.machine, handle, r.Delivery); ok {
					out = append(out, q)
				}
			}
		}
		return nil
	})
	return
}

// UnstartedMessageQuestion rechecks the original action and caller epoch in one
// snapshot. The returned input retains the worker epoch fixed at reservation.
func (s *Store) UnstartedMessageQuestion(action, epoch string) (out api.ReviewDelivery, err error) {
	if !api.ValidUUID(action) || !api.ValidUUID(epoch) {
		return out, ErrInvalid
	}
	err = s.read(func(d *document) error {
		q, ok := d.Questions[action]
		if !ok {
			return ErrMissing
		}
		if q.Epoch != epoch {
			return ErrStale
		}
		c, err := d.collection(q.Handle)
		if err != nil {
			return err
		}
		r := c.reservation(action)
		if r == nil {
			return ErrMissing
		}
		if _, ok := d.unstartedQuestion(s.machine, q.Handle, r.Delivery); !ok {
			return ErrMissing
		}
		out = r.Delivery
		return nil
	})
	return
}

func (d *document) unstartedQuestion(machine, handle string, delivery api.ReviewDelivery) (QuestionDecision, bool) {
	q, winner := d.Questions[delivery.ID]
	_, started := d.Inputs[delivery.ID]
	_, retired := d.Retired[delivery.ID]
	input := delivery.Input
	ok := winner && !started && !retired && !d.frozen(delivery.ID) && delivery.Receipt == nil && q.Decision == api.MessageQuestionAnswerDecision &&
		api.ValidUUID(delivery.ID) && q.ActionID == delivery.ID && api.ValidUUID(q.Epoch) &&
		api.ValidUUID(q.GroupID) && input.MessageQuestionID == q.GroupID && input.Scope == "note" &&
		q.Handle == handle && input.Home == handle && input.Target.Session.Handle() == handle &&
		input.Target.Session.Machine == machine && questionScope(input.Target) == questionScope(q.Target) &&
		api.ValidUUID(input.Epoch) && delivery.Digest == digest(input)
	return q, ok
}

func (s *Store) ReserveMessageQuestion(handle, id string, in api.MessageQuestionAnswer, offer api.MessageQuestion, group string, req *api.ReviewDeliveryRequest) (QuestionDecision, error) {
	if !s.validQuestionCaller(group, in.Target) || id != in.ActionID || offer.ID != group || !offer.Valid() || offer.Status != "" {
		return QuestionDecision{}, ErrInvalid
	}
	brief, files, err := MessageQuestionReply(offer, in)
	if err != nil {
		return QuestionDecision{}, err
	}
	session := &in.Target.Session
	var pending reservation
	if in.Decision == api.MessageQuestionDismissDecision {
		if req != nil {
			return QuestionDecision{}, ErrInvalid
		}
	} else {
		if req == nil || req.MessageQuestionID != group || req.Scope != "note" || req.Session == nil ||
			questionScope(req.Target) != questionScope(in.Target) ||
			in.Mode == api.MessageQuestionQueue && req.Mode != "queue" || req.Automatic != "" || req.FreshContext || req.WantResult ||
			req.CompactBeforeSend != "" || req.CompactCommand || req.GoalCommand || len(req.OutputSchema) != 0 ||
			req.MCPAppSource != "" || req.WorkflowSource != (api.ReviewWorkflowSource{}) || len(req.ThreadReferences) != 0 ||
			!slices.Equal(req.Attachments, files) {
			return QuestionDecision{}, ErrInvalid
		}
		for _, segment := range req.Segments {
			if segment.Text == nil || segment.Citation != nil || segment.PullRequest != nil || segment.ReviewComment != nil {
				return QuestionDecision{}, ErrInvalid
			}
		}
		pending, err = prepareDelivery(handle, id, *req)
		if err != nil {
			return QuestionDecision{}, err
		}
		if pending.Delivery.Input.Payload != api.FitPromptText(brief) {
			return QuestionDecision{}, ErrInvalid
		}
		session = req.Session
	}
	var winner QuestionDecision
	err = s.editCollection(handle, session, func(d *document, c *collection) error {
		if d.frozen(id) {
			return ErrStale
		}
		var err error
		winner, err = d.questionWinner(group, in.ActionID, in.Target)
		if err != nil {
			return err
		}
		if winner.ActionID != "" {
			return winner.checkAnswer(in)
		}
		if req != nil {
			if _, err := d.reserveDelivery(c, pending); err != nil {
				return err
			}
		} else {
			d.changed(c)
		}
		fields := slices.Clone(in.Fields)
		for i, cell := range fields {
			if len(cell.Values) == 1 {
				text := strings.TrimSpace(cell.Values[0])
				fields[i].Values = []string{}
				if text != "" {
					fields[i].Values = []string{text}
				}
			}
		}
		winner = QuestionDecision{
			GroupID: group, ActionID: id, Handle: handle, Epoch: in.Epoch, Target: in.Target,
			Decision: in.Decision, Mode: in.Mode, Offer: offer, Fields: fields, AnswerDigest: questionAnswerDigest(in),
		}
		if d.Questions == nil {
			d.Questions = make(map[string]QuestionDecision)
		}
		d.Questions[id] = winner
		return nil
	})
	if err != nil {
		return QuestionDecision{}, err
	}
	return winner, nil
}
