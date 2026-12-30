# Batch evaluation can report a pass before a run finishes

A batch environment can return an intermediate trace while the agent is
waiting for approval or handing off a step. Batch collection and scoring
then run on unfinished work. The environment owns any resume operation.

Reject an intermediate trace at the run stage with eval.ErrInvalidInput.
Treat either the paused status or either pause reason as sufficient, even
when the run also reports an error. Keep the original error and a stable
trace for diagnosis. Do not collect evidence, issue a report or export
this batch. Close prepared environments exactly once, stop assigning new
samples and allow other in-flight work to finish.

Keep terminal runs and standalone offline evaluation of a paused snapshot
working. Preserve public APIs and existing tests. Run `go test ./batch`.
