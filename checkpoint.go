package reins

import (
	"context"
	"errors"

	"github.com/neobinary997/reins/internal/loop"
)

// CheckpointStore persists private run state under an immutable ID.
// Save must publish atomically. Load is read-only. Claim must atomically
// retire the ID across all processes before returning success. A retired ID
// cannot be saved again. Missing or retired IDs return ErrCheckpointUnavailable.
type CheckpointStore interface {
	Save(ctx context.Context, id string, data []byte) error
	Load(ctx context.Context, id string) ([]byte, error)
	Claim(ctx context.Context, id string) error
}

// ErrApprovalRequired can be returned by CheckTool to pause before dispatch.
// Without a checkpoint store it fails the check instead.
var ErrApprovalRequired = loop.ErrApprovalRequired

// ErrCheckpointUnavailable indicates a missing or previously claimed checkpoint.
var ErrCheckpointUnavailable = errors.New("reins: checkpoint unavailable")

// ErrInvalidCheckpoint indicates inconsistent or incompatible saved state.
var ErrInvalidCheckpoint = errors.New("reins: invalid checkpoint")

// ErrSessionPaused indicates that a session must resume its pending run first.
var ErrSessionPaused = errors.New("reins: session has a paused run")

// Pause identifies a saved run. Call is an isolated copy of the request
// awaiting approval, or nil at a completed step boundary.
type Pause struct {
	ID     string
	RunID  string
	StepID string
	Call   *ToolCall
}

// Decision applies to exactly one checkpoint. The zero value is invalid.
type Decision string

const (
	Approve  Decision = "approve"
	Reject   Decision = "reject"
	Continue Decision = "continue"
	// Cancel ends either kind of pause without dispatching more work. A
	// successful cancellation returns a canceled trace and a nil error.
	Cancel Decision = "cancel"
)

// InspectCheckpoint reads a pending decision without claiming it. Applications
// must authorize access to the store and the returned raw tool arguments.
func InspectCheckpoint(ctx context.Context, store CheckpointStore, id string) (Pause, error) {
	run, err := loadRun(ctx, store, id)
	if err != nil {
		return Pause{}, err
	}
	return run.pause, nil
}

// Resume claims a direct run and continues it with fresh callbacks. Supply
// the original store, revision and tool policy. Leave History empty. Approve
// and Reject apply to the pending call only. Continue resumes a step boundary.
func (a *Agent) Resume(ctx context.Context, id string, decision Decision, opts RunOptions) (Result, error) {
	return a.resume(ctx, id, decision, opts, nil)
}
