package coding

// Only these counts leave the sample. A zero pass step means no modified
// version passed the whole package. A pass on the final step has zero steps left.
type toolDiagnostics struct {
	WorkspaceVersion     int   `json:"workspaceVersion"`
	FirstPublicPassStep  int   `json:"firstPublicPassStep,omitempty"`
	StepsAfterPublicPass *int  `json:"stepsAfterPublicPass,omitempty"`
	RepeatedTests        int   `json:"repeatedTests"`
	ReadBytes            int64 `json:"readBytes"`
	RepeatedReadBytes    int64 `json:"repeatedReadBytes"`
}

// The loop runs tools in order. Each sample owns its own progress.
type sampleProgress struct {
	step         int
	counts       toolDiagnostics
	verification verificationState
	passed       map[string]bool
	seen         map[string]map[int]bool
}

func (p *sampleProgress) edited(name string) {
	p.counts.WorkspaceVersion++
	p.verification = unverified
	p.passed = nil
	delete(p.seen, name)
}

func (p *sampleProgress) tested(filter string, passed bool) {
	if p.passed[filter] {
		p.counts.RepeatedTests++
	}
	if !passed {
		p.verification = needsRetest
		return
	}
	// A focused success cannot restore a previous package pass after
	// a failure. Keep the historical counts independent of this state.
	if filter == "" {
		p.verification = packagePassed
	} else if p.verification == unverified {
		p.verification = focusedPassed
	}
	if p.passed == nil {
		p.passed = make(map[string]bool)
	}
	p.passed[filter] = true
	if filter == "" && p.counts.WorkspaceVersion > 0 && p.counts.FirstPublicPassStep == 0 {
		p.counts.FirstPublicPassStep = p.step
	}
}

// read_file returns whole lines, including their original line endings.
// Counting each previously seen line once per read handles overlapping ranges.
func (p *sampleProgress) read(name string, start int, lines []string) {
	if p.seen == nil {
		p.seen = make(map[string]map[int]bool)
	}
	seen := p.seen[name]
	if seen == nil {
		seen = make(map[int]bool)
		p.seen[name] = seen
	}
	for i, line := range lines {
		n := int64(len(line))
		p.counts.ReadBytes += n
		if seen[start+i] {
			p.counts.RepeatedReadBytes += n
		}
		seen[start+i] = true
	}
}

func (p *sampleProgress) snapshot() toolDiagnostics {
	d := p.counts
	if d.FirstPublicPassStep != 0 {
		remaining := p.step - d.FirstPublicPassStep
		d.StepsAfterPublicPass = &remaining
	}
	return d
}
