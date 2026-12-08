package gateway

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func (g *Gateway) reviewedShell(w http.ResponseWriter, r *http.Request) {
	k, ok := api.ParseOperationKey(r.PathValue("op"))
	if !ok {
		writeError(w, errorInvalidRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	service := lifecycle.ReviewedShellService{Store: g.lifecycle, Birth: g.launches, Runtime: g}
	owner := g.lifecycleOwner(r)
	if r.Method == http.MethodGet {
		if r.ContentLength != 0 {
			writeError(w, errorInvalidRequest)
			return
		}
		receipt, err := service.Get(ctx, owner, k)
		replyLifecycle(w, receipt, err)
		return
	}
	q, ok := decodeJSON[api.ReviewedShell](w, r)
	if !ok {
		return
	}
	run := q.Run
	b := run.Block
	source, managed := q.Source.Binding.(api.ManagedBinding)
	if !q.Source.Valid() || !managed || source.Epoch != run.Epoch || source.Account.Scope() != run.Target.Account || source.Conversation != run.Target.Thread ||
		q.Source.Address.Host != run.Target.Session.Machine || !api.ValidSHA256(b.ID) || !api.ValidReviewWorkID(b.Turn) || !api.ValidReviewWorkID(b.Item) || !validDiffWorkspace(b.Checkout) || b.Command == "" {
		writeError(w, errorInvalidRequest)
		return
	}
	result, err := service.Put(ctx, owner, k, q)
	replyLifecycle(w, result, err)
}

// The exact store writer, live worker, actor and frozen command must agree
// before shell birth and again at the last guarded paste.
func (g *Gateway) CheckShellOffer(ctx context.Context, q api.ReviewedShell) error {
	b, ok := q.Source.Binding.(api.ManagedBinding)
	if !ok {
		return lifecycle.ErrShellOfferChanged
	}
	c, err := g.lifecycle.Writer(ctx, q.Source.Address.Instance)
	if errors.Is(err, sql.ErrNoRows) {
		return lifecycle.ErrShellOfferChanged
	}
	if err != nil {
		return err
	}
	if c.Thread != b.Conversation || c.Account != b.Account.Scope() || q.Run.Epoch != b.Epoch {
		return lifecycle.ErrShellOfferChanged
	}
	session, err := g.sessions.ResolveLifecycleManaged(ctx, c)
	if err != nil {
		return err
	}
	actor, err := g.agents.ReviewTarget(g.machine.String(), session)
	if err != nil {
		return err
	}
	if actor != q.Run.Target || session.Agent == nil || session.Agent.WorkerSocket == "" {
		return lifecycle.ErrShellOfferChanged
	}
	socket := session.Agent.WorkerSocket
	if err = managedworker.CheckSessionProtocol(ctx, socket); err != nil {
		return err
	}
	block := q.Run.Block
	offer, err := managedworker.CallWriter(ctx, socket, session.Agent.PID, session.Agent.StartIdentity, managedworker.Request{Op: "shell-block", Thread: actor.Thread, Epoch: b.Epoch, WorkID: block.Turn, TargetID: block.Item, Digest: block.ID})
	if err != nil {
		return err
	}
	if offer.State != "ready" || offer.ShellBlock == nil || *offer.ShellBlock != block {
		return lifecycle.ErrShellOfferChanged
	}
	return nil
}
func (g *Gateway) SendShellOffer(ctx context.Context, incarnation api.StoreIncarnation, b api.OwnedBinding, offer api.ReviewShellCommand, claim func() error) error {
	if claim == nil {
		return errors.New("reviewed command requires a first input claim")
	}
	err := g.sessions.RunReviewedShell(ctx, incarnation, b, offer.Checkout, offer.Command, claim)
	if errors.Is(err, sessions.ErrTerminalTargetChanged) || errors.Is(err, tmux.ErrTargetChanged) || errors.Is(err, tmux.ErrUnavailable) {
		return lifecycle.ErrReviewedInputRefused
	}
	return err
}
