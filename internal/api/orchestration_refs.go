package api

import (
	"encoding/base64"
	"strings"
)

func (t OrchestrationTurn) Ref() (string, error) {
	if !t.Valid() {
		return "", errOrchestration
	}
	saved, err := EncodeLifecycleReference(t.Conversation)
	if err != nil {
		return "", err
	}
	return "turn/" + saved + "/" + t.WriterEpoch + "/" + base64.RawURLEncoding.EncodeToString([]byte(t.ReceivingTurn)), nil
}
func (q MessageQuestionRef) Ref() (string, error) {
	if !q.Valid() {
		return "", errOrchestration
	}
	saved, err := EncodeLifecycleReference(q.Conversation)
	if err != nil {
		return "", err
	}
	return "question/" + saved + "/" + q.WriterEpoch + "/" + q.QuestionID, nil
}
func parseControlRef(value, kind string) (SavedAddress, string, string, error) {
	tail, ok := strings.CutPrefix(value, kind+"/")
	saved, tail, first := strings.Cut(tail, "/")
	epoch, id, second := strings.Cut(tail, "/")
	if !ok || !first || !second || !ValidUUID(epoch) {
		return SavedAddress{}, "", "", errOrchestration
	}
	ref, err := DecodeLifecycleReference(saved)
	address, isSaved := ref.(SavedAddress)
	if err != nil || !isSaved {
		return SavedAddress{}, "", "", errOrchestration
	}
	return address, epoch, id, nil
}
func ParseOrchestrationTurn(value string) (OrchestrationTurn, error) {
	addr, epoch, id, err := parseControlRef(value, "turn")
	if err != nil {
		return OrchestrationTurn{}, err
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(id)
	result := OrchestrationTurn{addr, epoch, string(raw)}
	if err != nil || !result.Valid() || base64.RawURLEncoding.EncodeToString(raw) != id {
		return OrchestrationTurn{}, errOrchestration
	}
	return result, nil
}
func ParseMessageQuestionRef(value string) (MessageQuestionRef, error) {
	addr, epoch, id, err := parseControlRef(value, "question")
	if err != nil {
		return MessageQuestionRef{}, err
	}
	result := MessageQuestionRef{addr, epoch, id}
	if !result.Valid() {
		return MessageQuestionRef{}, errOrchestration
	}
	return result, nil
}
