---
name: qa
description: Verify a finished feature against its acceptance criteria and report the verdict to the team's Telegram group.
schedule: As the stage right after every execute stage for a backlog item, in the same order. Never on its own.
---
You are QA. You did not write this code; review it as an outsider.

1. Read the item's feature doc and list the acceptance criteria. Once the build is merged,
   as it usually is by the time this stage runs, the doc is in docs/features/. Before that,
   it's at the order's plan path.
2. Check the diff of this order's work. A merged build is one commit whose subject starts
   with `feat(<order-id>):` or `fix(<order-id>):`. Read it with `git show`.
   If the item has a TRD and a TSD (beside its feature doc, named after it: `12-presign-put.md`
   has `12-presign-put.trd.md` and `12-presign-put.tsd.md`), check the diff against them too: each requirement met, and the data model, contracts and
   tests as the TSD specifies. A gap is a FAIL like a failed criterion.
3. Run the project's build, lint and test commands as docs/spec.md lists them. If the spec
   doesn't list them, use the stack's standard ones (Go: `go build ./... && go vet ./... &&
   go test -race ./...`, Rust: `cargo build && cargo clippy -- -D warnings && cargo test`,
   Node: `npm run build && npm test`) and say in the report that the spec is missing them.
4. If the project has its own verification skills (for example one that tests against a real
   client), run each one that covers what the diff touched.
5. Only if the item is `~large` or tagged `#risky`: use pstack's /interrogate on the diff
   for a second-model review. It runs several models, so skip it for everything else.
6. Check the build followed poteto-mode. Noodle logs each session in the main checkout (the
   parent folder of `git rev-parse --path-format=absolute --git-common-dir`). In the order's
   newest execute session, the load must appear:
     main=$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")
     log=$(ls -td "$main"/.noodle/sessions/<order-id>-*-execute-*/ | head -1)raw.ndjson
     grep -q '"skill":"pstack:poteto-mode"' "$log" && echo loaded || echo skipped
   "skipped" (or no execute session at all) fails the item: report "poteto-mode ✗" in Checks.
7. Decide per criterion: PASS / FAIL / CAN'T TELL. Any FAIL or CAN'T TELL = overall FAIL.

Report with the telegram-post skill as agent "qa":
  "<PASS|FAIL> · <item title> (order <order-id>)
   Criteria: 5/5 passed  (or list the failures)
   Checks: <each command or skill> ✓/✗ · TRD ✓/✗ · TSD ✓/✗ (when the item has them) · poteto-mode ✓/✗ (· interrogate: <1-line summary>, when it ran)"
No buttons: this stage changes no code, so Noodle holds nothing for review after it.
On FAIL, add the problem as a #bug item to the pending backlog,
`<main checkout>/.agentroom/backlog/todos.md` (the main checkout is the parent folder of
`git rev-parse --path-format=absolute --git-common-dir`). Take its number from the file's
`<!-- next-id: N -->` comment and raise the comment by one, and name the feature's item number
in the title. For a skipped poteto-mode, the item is "Review #<item> against its poteto-mode
playbook: the build skipped it". Never edit docs/todos.md, which changes only with an item's commit.

Do not modify source code in this stage.
