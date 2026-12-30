# Keep offline evaluation consistent when a check reuses caller data

An application runs several checks with `eval.Evaluate`. The first check
reuses the caller's input buffers through a closure. A later check then
reads a different test report, and the token budget verdict can disagree
with the usage in the returned report. This happens in a single goroutine.

Make every check observe the same validated input, including case metadata,
the trace and external evidence. Each check must still be free to modify
its own input without affecting the caller or other checks. Preserve the
public API and existing behavior for invalid input, check errors and
cancellation.

Run the existing tests with `go test ./eval`.
