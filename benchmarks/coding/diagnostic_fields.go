package coding

import "errors"

// A missing count cannot be distinguished from a measured zero after
// decoding. Require the counts whenever a sample has diagnostics.
func (d *sampleDiagnostics) UnmarshalJSON(data []byte) error {
	var decoded sampleDiagnostics
	fields := map[string]any{
		"round": &decoded.Round, "caseID": &decoded.CaseID,
		"workspaceVersion": &decoded.WorkspaceVersion, "repeatedTests": &decoded.RepeatedTests,
		"readBytes": &decoded.ReadBytes, "repeatedReadBytes": &decoded.RepeatedReadBytes,
		"warningStep": &decoded.WarningStep, "budgetEvent": &decoded.BudgetEvent,
		"firstPublicPassStep": &decoded.FirstPublicPassStep, "stepsAfterPublicPass": &decoded.StepsAfterPublicPass,
		"reads": &decoded.Reads, "requests": &decoded.Requests,
	}
	if err := arguments(data, fields); err != nil {
		return errors.New("invalid sample diagnostics")
	}
	for _, name := range []string{"warningStep", "budgetEvent", "firstPublicPassStep", "stepsAfterPublicPass", "reads", "requests"} {
		delete(fields, name)
	}
	if len(fields) != 0 {
		return errors.New("missing required sample diagnostics")
	}
	*d = decoded
	return nil
}
