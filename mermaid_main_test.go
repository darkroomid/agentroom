package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

// TestMain lets the test binary stand in for agentroom when drawDiagram runs it as a child.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "mermaid" {
		os.Exit(mermaidCLI(os.Args[2:], os.Stdin, os.Stdout))
	}
	os.Exit(m.Run())
}

// A diagram that doesn't answer in time shows as its source, and the screen goes on.
func TestADiagramThatTakesTooLongShowsAsSource(t *testing.T) {
	prev := mermaidTimeout
	mermaidTimeout = time.Nanosecond
	t.Cleanup(func() { mermaidTimeout = prev })
	lines := strings.Join(diagramLines("graph LR\n  A --> B", 60), "\n")
	if !strings.Contains(lines, "mermaid: shown as source") || !strings.Contains(lines, "A --> B") {
		t.Errorf("a diagram past its time drew:\n%s", lines)
	}
}
