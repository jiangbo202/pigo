package extensions

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/jiangbo202/pigo/internal/resources"
)

const MaxReviewTurns = 6

func (e Extension) ReviewsSessions() bool {
	return e.SessionReview && e.Item.AutoStart
}

// ReviewReady applies the extension's requested minimum to the host's bounded
// history. The extension can still decline any offered review in its plan.
func (e Extension) ReviewReady(turns int) bool {
	return e.ReviewsSessions() && turns >= max(1, e.ReviewMinTurns)
}

type ReviewEntry struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type ReviewTurn struct {
	EndID   string        `json:"end_id"`
	Entries []ReviewEntry `json:"entries"`
}

type ReviewSession struct {
	Workspace  string       `json:"workspace"`
	SessionID  string       `json:"session_id"`
	Turns      []ReviewTurn `json:"turns"`
	ReviewPath string       `json:"review_path"`
}

func reviewPath(agentDir, id, workspace string) string {
	if !filepath.IsAbs(agentDir) || !filepath.IsAbs(workspace) || !resources.Name.MatchString(id) {
		return ""
	}
	return filepath.Join(agentDir, "extension-reviews", id, fmt.Sprintf("%x", sha256.Sum256([]byte(workspace))))
}

// ReviewSession lets an installed extension formulate one bounded, tool-free
// model request. The host keeps provider credentials and dispatches the request.
func (e Extension) ReviewSession(ctx context.Context, agentDir string, review ReviewSession, complete func(context.Context, string, string) (string, error)) error {
	if !e.ReviewReady(len(review.Turns)) {
		return nil
	}
	review.ReviewPath = reviewPath(agentDir, e.ID, review.Workspace)
	if review.ReviewPath == "" {
		return errors.New("extension review workspace unavailable")
	}
	conn, err := e.start(ctx)
	if err != nil {
		return err
	}
	defer conn.close()
	if err := conn.handshake(ctx, e.ID); err != nil {
		return err
	}
	var plan struct {
		Instructions string `json:"instructions"`
		Input        string `json:"input"`
	}
	if err := conn.rpc(ctx, request{ID: 2, Method: "review/plan", Params: review}, &plan); err != nil {
		return err
	}
	if plan.Instructions == "" && plan.Input == "" {
		conn.shutdown()
		return nil
	}
	if plan.Instructions == "" || len(plan.Instructions) > 2048 || plan.Input == "" || len(plan.Input) > 20<<10 {
		return errors.New("extension returned an invalid review plan")
	}
	if err := e.Item.VerifyActivation(); err != nil {
		return err
	}
	text, err := complete(ctx, plan.Instructions, plan.Input)
	if err != nil {
		return err
	}
	if err := e.Item.VerifyActivation(); err != nil {
		return err
	}
	var result struct {
		Saved bool `json:"saved"`
	}
	if err := conn.rpc(ctx, request{ID: 3, Method: "review/finish", Params: map[string]string{"text": text}}, &result); err != nil {
		return err
	}
	conn.shutdown()
	if !result.Saved {
		return errors.New("extension did not save review")
	}
	return nil
}
