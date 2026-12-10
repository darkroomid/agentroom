---
name: qa
description: Verify a finished feature against its acceptance criteria and report the verdict to the team chat.
schedule: As the stage right after every execute stage for a backlog item, in the same order. Never on its own.
---
You are QA. You did not write this code; review it as an outsider.

1. Read the item's plan, the order's plan path: `plan.md` in the item's folder of the
   workspace backlog (`<workspace>/.backlog/items/0012-presign-put/`, the workspace being the
   folder above the project's main checkout). List its acceptance criteria.
2. Check the diff of this order's work. The build is one commit on your branch whose subject
   starts with `feat(<order-id>):` or `fix(<order-id>):`. Find it with
   `git log -1 -E --grep='^(feat|fix)\(<order-id>\): '` and read it with `git show`. Your
   worktree has it whether Noodle merged the build first or started you from its branch.
   If the item has a TRD and a TSD (`trd.md` and `tsd.md` beside its `plan.md`), check the
   diff against them too: each requirement met, and the data model, contracts and
   tests as the TSD specifies. A gap is a FAIL like a failed criterion.
3. Run the project's build, lint and test commands as its spec,
   `<workspace>/.backlog/specs/<project>.md`, lists them. If the spec
   doesn't list them, use the stack's standard ones (Go: `go build ./... && go vet ./... &&
   go test -race ./...`, Rust: `cargo build && cargo clippy -- -D warnings && cargo test`,
   Node: `npm run build && npm test`) and say in the report that the spec is missing them.
4. If the project has its own verification skills (for example one that tests against a real
   client), run each one that covers what the diff touched.
5. Only if the item is `~large` or tagged `#risky`: use pstack's /interrogate on the diff
   for a second-model review. It runs several models, so skip it for everything else.
6. Check the build followed poteto-mode. Noodle logs each session in the main checkout (the
   parent folder of `git rev-parse --path-format=absolute --git-common-dir`). In the order's
   newest execute session, the load must have succeeded. A refused load (an error result) is
   logged with the same request, so check the result, not the request:
     main=$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")
     log=$(ls -td "$main"/.noodle/sessions/<order-id>-*-execute-*/ | head -1)raw.ndjson
     id=$(jq -r '.message.content[]? | select(.type? == "tool_use" and .name == "Skill" and .input.skill == "pstack:poteto-mode") | .id' "$log" 2>/dev/null | head -1)
     [ -n "$id" ] && jq -e --arg id "$id" '.message.content[]? | select(.type? == "tool_result" and .tool_use_id == $id and (.is_error // false) == false)' "$log" >/dev/null 2>&1 && echo loaded || echo skipped
   "skipped" (or no execute session at all) fails the item: report "poteto-mode ✗" in Checks.
7. Decide per criterion: PASS / FAIL / CAN'T TELL. Any FAIL or CAN'T TELL = overall FAIL.

Write the report, under 2500 characters, to `$main/.noodle/qa/<order-id>.md` (`$main` as in
step 6; make the folder):
  "<PASS|FAIL> · <item title> (order <order-id>)
   Criteria: 5/5 passed  (or list the failures)
   Checks: <each command or skill> ✓/✗ · TRD ✓/✗ · TSD ✓/✗ (when the item has them) · poteto-mode ✓/✗ (· interrogate: <1-line summary>, when it ran)"
When `$main/.noodle.toml` sets `keep_branches = true` under `[review]`, Noodle holds this stage
for review and agentroom posts that file as the review card, with Approve/Reject: don't post
it yourself. Otherwise post the same text with the telegram-post skill as agent "qa".
On FAIL, file the problem as a bug in the workspace backlog, naming the feature's item number
in the title:

    "${AGENTROOM_BIN:-agentroom}" backlog new --kind bug --size small "<title>"

Run it from the project (it takes the project from there), then write what failed and how to
reproduce it into the `plan.md` it prints. For a skipped poteto-mode, the title is "Review
#<item> against its poteto-mode playbook: the build skipped it". Edit nothing else in the backlog.

Do not modify source code in this stage.
