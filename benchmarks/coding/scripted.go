package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/neobinary997/reins"
)

func applyVariant(ctx context.Context, repo, work string, spec task, variant string) error {
	switch variant {
	case "original":
		return nil
	case "reference":
		for _, name := range spec.ReferenceFiles {
			path := spec.Package + "/" + name
			cmd := benchmarkCommand(ctx, repo, "git", "show", spec.Fix+":"+path)
			data, err := cmd.Output()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return fmt.Errorf("read reference file %s: %w", path, err)
			}
			if err := os.WriteFile(filepath.Join(work, filepath.FromSlash(path)), data, 0644); err != nil {
				return err
			}
		}
	case "regression":
		data, err := os.ReadFile(filepath.Join(repo, "benchmarks", "coding", "testdata", spec.fixtureID(), "regression.patch"))
		if err != nil {
			return err
		}
		return applyPatch(ctx, work, data)
	default:
		return fmt.Errorf("unknown variant %q", variant)
	}
	return ctx.Err()
}

func scriptedModel(ctx context.Context, repo string, spec task, w *workspace, variant string) (model reins.Model, err error) {
	if variant != "reference" && variant != "regression" {
		return reins.Model{}, fmt.Errorf("unknown scripted repair %q", variant)
	}
	work, err := w.materialize(ctx)
	if err != nil {
		return reins.Model{}, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	if err := applyVariant(ctx, repo, work, spec, variant); err != nil {
		return reins.Model{}, err
	}
	var edits []scriptedEdit
	for _, name := range spec.ReferenceFiles {
		if err := ctx.Err(); err != nil {
			return reins.Model{}, err
		}
		path := spec.Package + "/" + name
		before, ok := w.files[path]
		if !ok || !w.editable(path) {
			return reins.Model{}, fmt.Errorf("invalid scripted target %q", path)
		}
		data, err := os.ReadFile(filepath.Join(work, filepath.FromSlash(path)))
		if err != nil {
			return reins.Model{}, err
		}
		if after := string(data); after != before {
			edits = append(edits, scriptedEdit{path, before, after})
		}
	}
	if len(edits) == 0 {
		return reins.Model{}, fmt.Errorf("empty %s repair for %s", variant, spec.ID)
	}
	return repairModel(spec, edits), ctx.Err()
}

// Prepare known answers outside the agent workspace.
// Only the model's edit_file calls can change the actual candidate files.
type scriptedEdit struct {
	path, before, after string
}

func repairModel(spec task, edits []scriptedEdit) reins.Model {
	i := 0
	return reins.Model{Name: "scripted-repair", Generate: func(ctx context.Context, req reins.Request) (reins.Reply, error) {
		if err := ctx.Err(); err != nil {
			return reins.Reply{}, err
		}
		if len(req.Messages) == 0 {
			return reins.Reply{}, fmt.Errorf("missing task")
		}
		last := req.Messages[len(req.Messages)-1]
		if last.Result == nil {
			if last.Text != spec.Prompt || len(edits) == 0 {
				return reins.Reply{}, fmt.Errorf("unexpected task or empty repair")
			}
			if spec.ID == longLogCase {
				return toolCall("incident", "read_file", `{"path":"incident.log"}`), nil
			}
		} else {
			r := last.Result
			switch {
			case i == len(edits) && r.CallID == "tests":
				// The script is finished even if the edit fails public tests.
				// Sandbox faults cancel the run before this model call.
				return reins.Reply{FinishReason: reins.FinishStop, Text: r.Content}, nil
			case r.ErrorKind != "":
				return reins.Reply{}, fmt.Errorf("%s failed: %s", r.CallID, r.Content)
			case spec.ID == longLogCase && r.CallID == "incident":
				if !strings.Contains(r.Content, logFailure) {
					return reins.Reply{}, fmt.Errorf("missing incident diagnostic")
				}
			case i < len(edits) && r.CallID == fmt.Sprintf("read-%d", i):
				if spec.ID == longLogCase && !hasIncident(req.Messages) {
					return reins.Reply{}, fmt.Errorf("incident diagnostic lost before edit")
				}
				edit := edits[i]
				if r.Content != edit.before {
					return reins.Reply{}, fmt.Errorf("unexpected initial source for %s", edit.path)
				}
				args, err := json.Marshal(map[string]string{"path": edit.path, "old_text": r.Content, "new_text": edit.after})
				return toolCall(fmt.Sprintf("edit-%d", i), "edit_file", string(args)), err
			case i < len(edits) && r.CallID == fmt.Sprintf("edit-%d", i):
				i++
			default:
				return reins.Reply{}, fmt.Errorf("unexpected tool result %q", r.CallID)
			}
		}
		if i == len(edits) {
			return toolCall("tests", "run_tests", "{}"), nil
		}
		args, err := json.Marshal(map[string]string{"path": edits[i].path})
		return toolCall(fmt.Sprintf("read-%d", i), "read_file", string(args)), err
	}}
}

func toolCall(id, name, args string) reins.Reply {
	return reins.Reply{FinishReason: reins.FinishToolCalls, Calls: []reins.ToolCall{
		{ID: id, Name: name, Arguments: json.RawMessage(args)},
	}}
}

// Require the original diagnostic even after a later source read. This
// catches a window that keeps only the last tool result.
func hasIncident(messages []reins.Message) bool {
	for _, m := range messages {
		if r := m.Result; r != nil && r.CallID == "incident" && r.Source == "tool" && r.ErrorKind == "" && strings.Contains(r.Content, logFailure) {
			return true
		}
	}
	return false
}
