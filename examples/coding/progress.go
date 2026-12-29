package main

import (
	"context"
	"log"
	"time"

	"github.com/neobinary997/reins"
)

// One logger serializes complete lines across independent projects.
type progress struct {
	log        *log.Logger
	label      string
	step       int
	acceptance time.Duration
}

func (p *progress) report(format string, args ...any) {
	if p != nil {
		p.log.Printf("["+p.label+"] "+format, args...)
	}
}

// Never echo a name supplied by the model unless it is a known tool.
func displayTool(name string) string {
	switch name {
	case "search", "read_file", "write_file", "run_tests":
		return name
	default:
		return "unknown_tool"
	}
}

func (p *progress) observe(_ context.Context, e reins.Event) {
	if p == nil {
		return
	}
	switch e.Kind {
	case reins.StepStarted:
		p.step++
	case reins.ModelStarting:
		p.report("step %d preparing model request", p.step)
	case reins.ToolStarting:
		p.report("step %d preparing %s", p.step, displayTool(e.Name))
	case reins.ToolFinished:
		p.report("step %d %s %s", p.step, displayTool(e.Name), e.Status)
	}
}

func (p *progress) startAcceptance(id string) func() {
	p.report("run=%s running independent tests", id)
	start := time.Now()
	return func() {
		if p != nil {
			p.acceptance = time.Since(start)
			p.report("independent checks finished in %s", p.acceptance.Round(time.Millisecond))
		}
	}
}
