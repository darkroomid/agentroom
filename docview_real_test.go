package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// AGENTROOM_WORKSPACE=~/development go test -run RealDocs -v renders every feature doc in the
// workspace the way /plans detail sends it, and reports its sections and cited PRDs.
func TestRealDocsRenderForPlansDetail(t *testing.T) {
	root := os.Getenv("AGENTROOM_WORKSPACE")
	if root == "" {
		t.Skip("set AGENTROOM_WORKSPACE to a workspace to check its feature docs")
	}
	r := &Room{cfg: &Config{WorkspaceRoot: root}}
	var docs []string
	for _, p := range []string{"/*/docs/features/*.md", "/*/.agentroom/backlog/features/*.md"} {
		m, _ := filepath.Glob(root + p)
		docs = append(docs, m...)
	}
	for _, d := range docs {
		raw, _ := os.ReadFile(d)
		page, err := docFile("t", "m", string(raw))
		if err != nil || !strings.Contains(string(page), "</html>") {
			t.Errorf("%s: %v", d, err)
		}
		var labels []string
		for _, s := range docSections(string(raw)) {
			labels = append(labels, sectionLabel(s.Title))
		}
		var prds []string
		for _, l := range r.prdLinks(string(raw)) {
			prds = append(prds, l.Title)
		}
		rel, _ := filepath.Rel(root, d)
		t.Logf("%-70s %3d KB html · %d sections %v · PRDs %v", rel, len(page)/1024, len(labels), labels, prds)
	}
}
