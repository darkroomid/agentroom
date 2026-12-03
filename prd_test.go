package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/go-telegram/bot/models"
)

// fakeConfluence serves GET /wiki/api/v2/pages/{id} from pages, the way Confluence Cloud
// does for body-format=atlas_doc_format, and records each request's auth and query.
type fakeConfluence struct {
	mu       sync.Mutex
	pages    map[string]fakePage
	requests []string
}

type fakePage struct {
	title   string
	version int
	adf     string
	status  int // when set, answer with this status and body instead of the page
	errBody string
}

func (f *fakeConfluence) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	user, token, _ := r.BasicAuth()
	f.requests = append(f.requests, user+":"+token+" "+r.URL.Path+"?"+r.URL.RawQuery)
	id, ok := strings.CutPrefix(r.URL.Path, "/wiki/api/v2/pages/")
	p, found := f.pages[id]
	if !ok || !found {
		http.NotFound(w, r)
		return
	}
	if p.status != 0 {
		w.WriteHeader(p.status)
		w.Write([]byte(p.errBody))
		return
	}
	json.NewEncoder(w).Encode(map[string]any{
		"id": id, "title": p.title, "version": map[string]any{"number": p.version},
		"body":   map[string]any{"atlas_doc_format": map[string]any{"value": p.adf, "representation": "atlas_doc_format"}},
		"_links": map[string]any{"base": "https://yourco.atlassian.net/wiki", "webui": "/spaces/PROD/pages/" + id},
	})
}

func (f *fakeConfluence) set(id string, p fakePage) { f.mu.Lock(); f.pages[id] = p; f.mu.Unlock() }

func adfDoc(paragraph string) string {
	return fmt.Sprintf(`{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":%q}]}]}`, paragraph)
}

func TestPRDCommandsMirrorConfluencePages(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	conf := &fakeConfluence{pages: map[string]fakePage{
		"111": {title: "Checkout v2", version: 3, adf: adfDoc("Pay in one click.")},
		"222": {title: "Refunds", version: 1, adf: adfDoc("Refund within 7 days.")},
	}}
	srv := httptest.NewServer(conf)
	t.Cleanup(srv.Close)
	say := func(text string) string {
		h.room.onMessage(context.Background(), &models.Message{ID: 1, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: text})
		msgs := h.tg.messages()
		return msgs[len(msgs)-1]
	}
	dir := filepath.Join(h.room.cfg.WorkspaceRoot, ".prds")
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return string(raw)
	}

	if got := say("/prd add 111"); !strings.Contains(got, "set CONFLUENCE_URL") {
		t.Errorf("without credentials: %q", got)
	}
	t.Setenv("CONFLUENCE_URL", srv.URL+"/wiki/")
	t.Setenv("CONFLUENCE_USERNAME", "me@yourco.com")
	t.Setenv("CONFLUENCE_API_TOKEN", "tok")

	if got := say("/prd"); !strings.Contains(got, "No PRDs yet") {
		t.Errorf("empty list: %q", got)
	}
	if got := say("/prd add https://yourco.atlassian.net/wiki/spaces/PROD/pages/111/Checkout+v2"); !strings.Contains(got, "Added Checkout v2 (v3)") {
		t.Errorf("add by url: %q", got)
	}
	file := read("111-checkout-v2.md")
	if !strings.HasPrefix(file, "---\nconfluence_id: 111\ntitle: \"Checkout v2\"\n"+
		"url: https://yourco.atlassian.net/wiki/spaces/PROD/pages/111\nversion: 3\nsynced: ") ||
		!strings.HasSuffix(file, "---\n\n# Checkout v2\n\nPay in one click.\n") {
		t.Errorf("file:\n%s", file)
	}
	if req := conf.requests[0]; req != "me@yourco.com:tok /wiki/api/v2/pages/111?body-format=atlas_doc_format" {
		t.Errorf("request: %q", req)
	}
	say("/prd add https://yourco.atlassian.net/wiki/pages/viewpage.action?pageId=222")
	if got := say("/prd"); !strings.Contains(got, "\n111 Checkout v2 (v3, synced ") || !strings.Contains(got, "\n222 Refunds (v1, synced ") {
		t.Errorf("list: %q", got)
	}

	// Sync rewrites only pages whose version moved; a renamed page moves to its new file name.
	os.WriteFile(filepath.Join(dir, "222-refunds.md"), []byte(strings.Replace(read("222-refunds.md"), "7 days", "LOCAL EDIT", 1)), 0o644)
	conf.set("111", fakePage{title: "Checkout v3", version: 5, adf: adfDoc("Pay with a wallet.")})
	if got := say("/prd sync"); got != "📄 1 updated · 1 unchanged · 0 failed\n✏️ Checkout v3 (v3→v5)" {
		t.Errorf("sync: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "111-checkout-v2.md")); !os.IsNotExist(err) {
		t.Errorf("the old file of a renamed page is still there")
	}
	if !strings.Contains(read("111-checkout-v3.md"), "Pay with a wallet.") {
		t.Errorf("renamed page not rewritten")
	}
	if !strings.Contains(read("222-refunds.md"), "LOCAL EDIT") {
		t.Errorf("an unchanged page was rewritten")
	}

	// A page that fails keeps its last good file and is named in the reply.
	conf.set("222", fakePage{})
	delete(conf.pages, "222")
	if got := say("/prd sync 222"); got != "📄 0 updated · 0 unchanged · 1 failed\n❌ 222 Refunds: not found (deleted, or no access)" {
		t.Errorf("sync of a deleted page: %q", got)
	}
	if !strings.Contains(read("222-refunds.md"), "LOCAL EDIT") {
		t.Errorf("a failed sync touched the file")
	}
	if got := say("/prd sync 999"); !strings.Contains(got, "Not tracked: 999") {
		t.Errorf("sync of an untracked page: %q", got)
	}

	if got := say("/prd rm 222"); got != "🗑 Stopped tracking Refunds" {
		t.Errorf("rm: %q", got)
	}
	if got := say("/prd add https://example.com/nothing"); !strings.HasPrefix(got, "Usage: /prd add") {
		t.Errorf("bad url: %q", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf(".prds holds %d entries, want only 111's file (no temp files left)", len(entries))
	}
	if h.prompts() != "" {
		t.Errorf("/prd called Claude:\n%s", h.prompts())
	}
}

func TestPRDErrorsSayWhyConfluenceRefused(t *testing.T) {
	h := newHarness(t)
	h.room.cfg.AllowedUsers = []int64{7}
	srv := httptest.NewServer(&fakeConfluence{pages: map[string]fakePage{
		"1": {status: 401, errBody: `{"code":401,"message":"Unauthorized; scope does not match"}`},
		"2": {status: 401, errBody: `<!doctype html><title>HTTP Status 401</title>`},
		"3": {status: 403, errBody: `{"message":"Page is restricted"}`},
	}})
	t.Cleanup(srv.Close)
	t.Setenv("CONFLUENCE_URL", srv.URL+"/wiki")
	t.Setenv("CONFLUENCE_USERNAME", "me@yourco.com")
	t.Setenv("CONFLUENCE_API_TOKEN", "tok")
	say := func(text string) string {
		h.room.onMessage(context.Background(), &models.Message{ID: 1, Chat: models.Chat{ID: 1},
			From: &models.User{ID: 7, Username: "me"}, Text: text})
		msgs := h.tg.messages()
		return msgs[len(msgs)-1]
	}
	for page, want := range map[string]string{
		"1": "❌ Page 1: Confluence refused the credentials (Unauthorized; scope does not match). CONFLUENCE_USERNAME must be",
		"2": "❌ Page 2: Confluence refused the credentials. CONFLUENCE_USERNAME must be",
		"3": "❌ Page 3: no permission to read this page (Page is restricted)",
	} {
		if got := say("/prd add " + page); !strings.HasPrefix(got, want) {
			t.Errorf("page %s: %q, want it to start with %q", page, got, want)
		}
	}
}

func TestADFBecomesMarkdown(t *testing.T) {
	doc := `{"type":"doc","version":1,"content":[
	 {"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"Goals"}]},
	 {"type":"paragraph","content":[
	   {"type":"text","text":"Ship "},{"type":"text","text":"fast","marks":[{"type":"strong"}]},
	   {"type":"text","text":" and "},{"type":"text","text":"safe","marks":[{"type":"em"},{"type":"underline"}]},
	   {"type":"text","text":", see "},{"type":"text","text":"spec","marks":[{"type":"link","attrs":{"href":"https://x.test/spec"}}]},
	   {"type":"text","text":" by "},{"type":"mention","attrs":{"id":"1","text":"@Ana"}},
	   {"type":"text","text":" on "},{"type":"date","attrs":{"timestamp":"1767225600000"}},
	   {"type":"text","text":" "},{"type":"status","attrs":{"text":"in progress","color":"blue"}},
	   {"type":"hardBreak"},{"type":"text","text":"run "},{"type":"text","text":"make","marks":[{"type":"code"}]}]},
	 {"type":"bulletList","content":[
	   {"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"one"}]},
	     {"type":"orderedList","attrs":{"order":3},"content":[
	       {"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"three"}]}]},
	       {"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"four"}]}]}]}]},
	   {"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"two"}]}]}]},
	 {"type":"taskList","attrs":{"localId":"t"},"content":[
	   {"type":"taskItem","attrs":{"state":"DONE"},"content":[{"type":"text","text":"done"}]},
	   {"type":"taskItem","attrs":{"state":"TODO"},"content":[{"type":"text","text":"todo"}]}]},
	 {"type":"codeBlock","attrs":{"language":"go"},"content":[{"type":"text","text":"x := 1\ny := 2"}]},
	 {"type":"panel","attrs":{"panelType":"warning"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Careful"}]}]},
	 {"type":"expand","attrs":{"title":"Details"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Hidden"}]}]},
	 {"type":"rule"},
	 {"type":"table","content":[
	   {"type":"tableRow","content":[
	     {"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"Case"}]}]},
	     {"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"Result"}]}]}]},
	   {"type":"tableRow","content":[
	     {"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"a|b"}]}]},
	     {"type":"tableCell","content":[{"type":"paragraph","content":[{"type":"text","text":"ok"}]},{"type":"paragraph","content":[{"type":"text","text":"twice"}]}]}]}]},
	 {"type":"mediaSingle","content":[{"type":"media","attrs":{"id":"abc","type":"file","alt":"flow.png"}}]},
	 {"type":"extension","attrs":{"extensionKey":"jira"}}
	]}`
	want := "## Goals\n\n" +
		"Ship **fast** and *safe*, see [spec](https://x.test/spec) by @Ana on 2026-01-01 `IN PROGRESS`  \nrun `make`\n\n" +
		"- one\n\n  3. three\n  4. four\n- two\n\n" +
		"- [x] done\n- [ ] todo\n\n" +
		"```go\nx := 1\ny := 2\n```\n\n" +
		"> **WARNING:** Careful\n\n" +
		"**Details**\n\nHidden\n\n" +
		"---\n\n" +
		"| Case | Result |\n| --- | --- |\n| a\\|b | ok twice |\n\n" +
		"[attachment: flow.png]\n\n" +
		"[Confluence macro: jira]\n"
	got, err := adfToMarkdown(doc)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestPageIDFromConfluenceURLs(t *testing.T) {
	for in, want := range map[string]string{
		"123": "123",
		"https://co.atlassian.net/wiki/spaces/PROD/pages/123/Title":          "123",
		"https://co.atlassian.net/wiki/spaces/PROD/pages/edit-v2/123":        "123",
		"https://co.atlassian.net/wiki/pages/viewpage.action?pageId=123&x=1": "123",
		"https://co.atlassian.net/wiki/x/AbCd":                               "",
		"12a":                                                                "",
	} {
		if got, _ := pageID(in); got != want {
			t.Errorf("pageID(%q) = %q, want %q", in, got, want)
		}
	}
}
