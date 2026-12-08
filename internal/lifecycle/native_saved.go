package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

// Release is recorded after the durable acceptance has been projected back to
// the original native birth. A receipt that is still being projected cannot
// authorize reopen.
const nativeSavedOrigins = `
	SELECT o.incarnation,o.id,o.owner,i.id,i.runtime_birth,f.id,f.saved_scope,f.thread,
		f.target,o.receipt,i.workspace,i.name,i.group_name,i.observed_at
	FROM native_first_input f
	JOIN instance i ON i.id=f.instance
	JOIN operation o ON o.instance=i.id AND o.owner=f.owner AND o.incarnation=f.incarnation
	WHERE f.state='accepted' AND f.released=1 AND o.kind='launch' AND o.phase IN ('opened','ended')
		AND json_extract(CAST(o.receipt AS TEXT),'$.effects.firstInputId')=f.id`

type nativeSavedOrigin struct {
	prior                      api.OperationKey
	instance                   api.InstanceID
	owner, birth, input        string
	account, thread            string
	encodedTarget, encodedOpen []byte
	cwd, name, group           string
	observedAt                 int64
}

func (o *nativeSavedOrigin) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&o.prior.Incarnation, &o.prior.ID, &o.owner, &o.instance, &o.birth, &o.input, &o.account, &o.thread,
		&o.encodedTarget, &o.encodedOpen, &o.cwd, &o.name, &o.group, &o.observedAt)
}

func (s *Store) nativeSavedAddress(o nativeSavedOrigin) (api.SavedAddress, error) {
	p := agentruntime.ProviderAntigravity.String()
	saved := api.SavedAddress{Host: s.host, Enrollment: s.enrollment, Conversation: api.AgentConversation{Provider: p, Account: o.account, Thread: o.thread}}
	var origin api.LiveTarget
	var open api.LifecycleLaunchReceipt
	if !o.prior.Valid() || !api.ValidEnrollment(o.owner) || !api.ValidUUID(o.input) ||
		!api.ValidSHA256(o.account) || !api.ValidUUID(o.thread) ||
		json.Unmarshal(o.encodedTarget, &origin) != nil || json.Unmarshal(o.encodedOpen, &open) != nil ||
		!origin.Valid() || origin.Address != (api.LiveAddress{Host: s.host, Enrollment: s.enrollment, Instance: o.instance}) ||
		open.Operation != o.prior || open.Target == nil || *open.Target != origin || open.Effects == nil {
		return api.SavedAddress{}, ErrBinding
	}
	owned, isOwned := origin.Binding.(api.OwnedBinding)
	target, isNative := origin.BindingTarget()
	effect := open.Effects
	if !isOwned || !isNative || owned.Generation != o.birth || effect.LaunchID != o.birth || effect.FirstInputID != o.input ||
		effect.Interface != api.LaunchNative || effect.State != "created" || effect.Target == nil || *effect.Target != target {
		return api.SavedAddress{}, ErrBinding
	}
	return saved, nil
}

func (s *Store) isExactNativeSaved(ctx context.Context, prior api.OperationKey, expected api.SavedAddress) (bool, error) {
	var origin nativeSavedOrigin
	err := origin.scan(s.db.QueryRowContext(ctx, nativeSavedOrigins+`
		AND o.incarnation=? AND o.id=? AND f.saved_scope=? AND f.thread=?`,
		prior.Incarnation, prior.ID, expected.Conversation.Account, expected.Conversation.Thread))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	saved, err := s.nativeSavedAddress(origin)
	return saved == expected, err
}

func (s *Store) NativeSavedConversations(ctx context.Context, q sessions.NativeSavedQuery) ([]api.AgentConversationRow, error) {
	after := q.After.UnixMilli()
	withinMillisecond := q.After.Nanosecond()%int(time.Millisecond) != 0
	rows, err := s.db.QueryContext(ctx, nativeSavedOrigins+`
		AND f.saved_scope=? AND json_extract(CAST(o.request AS TEXT),'$.value.options.selection.profile.value.profileKey')=?
		AND i.phase IN ('active','closing','ended') AND i.observed_at>0 AND i.workspace<>'' AND i.name<>''
		AND (?='' OR i.workspace=?)
		AND (? OR i.observed_at<? OR i.observed_at=? AND (? OR f.thread>?))
		AND (NOT ? OR i.phase='ended' AND NOT EXISTS (
			SELECT 1 FROM writer_claim w WHERE w.provider='antigravity' AND w.account=f.saved_scope AND w.native_thread=f.thread))
		ORDER BY i.observed_at DESC,f.thread,o.incarnation,o.id`,
		q.Account, q.Profile, q.CWD, q.CWD, q.After.IsZero(), after, after, withinMillisecond, q.AfterThread, q.ClosedOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []api.AgentConversationRow{}
	seen := make(map[string]bool)
	query := strings.ToLower(q.Query)
	for rows.Next() {
		var origin nativeSavedOrigin
		if err := origin.scan(rows); err != nil {
			return nil, err
		}
		if seen[origin.thread] || (query != "" && !strings.Contains(strings.ToLower(origin.name+" "+origin.cwd+" "+origin.thread), query)) {
			continue
		}
		saved, err := s.nativeSavedAddress(origin)
		if err != nil || !filepath.IsAbs(origin.cwd) || filepath.Clean(origin.cwd) != origin.cwd ||
			len(origin.name) > 480 || strings.ContainsFunc(origin.name, displaytext.IsControl) {
			return nil, ErrBinding
		}
		seen[origin.thread] = true
		result = append(result, api.AgentConversationRow{NativePrior: &origin.prior, Conversation: saved.Conversation,
			CWD: origin.cwd, Name: origin.name, Group: &origin.group, UpdatedAt: time.UnixMilli(origin.observedAt).UTC().Format(time.RFC3339Nano)})
		if len(result) == 61 {
			break
		}
	}
	return result, rows.Err()
}
