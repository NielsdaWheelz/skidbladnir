package managedworker

import "github.com/NielsdaWheelz/skidbladnir/internal/api"

// InteractionAnswer sends the same answer identity for submission and observation.
// The worker owns the original answer and compares its complete contents.
func InteractionAnswer(op, id string, in api.ReviewInteractionAnswer) Request {
	if in.ReceiptOnly && op == "interaction-answer-observe" {
		return Request{Op: "interaction-receipt", Thread: in.Target.Thread, Epoch: in.Epoch, InteractionID: id, ActionID: in.ActionID, SessionProtocol: in.SessionProtocol}
	}
	return Request{
		Op: op, Thread: in.Target.Thread, Epoch: in.Epoch, InteractionID: id,
		ActionID: in.ActionID, SessionProtocol: in.SessionProtocol, Answer: &in.Answer, Note: in.Note, Attachments: in.Attachments,
		Interactive: in.Interactive && in.Target.Foreground.Provider == "Antigravity" && op == "interaction-answer",
	}
}

func MatchesInteractionAnswer(id string, in api.ReviewInteractionAnswer, out Response) bool {
	return out.ActionID == in.ActionID && out.InteractionID == id &&
		out.Thread == in.Target.Thread && out.Epoch == in.Epoch
}
