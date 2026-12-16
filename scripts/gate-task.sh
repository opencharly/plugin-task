#!/usr/bin/env bash
# The in-repo fresh-rebuild gate that EXECUTES the changed code path.
#
# plugin-task's command:task + maintenance verbs are compiled-in: they need the
# host's loaded project over the reverse channel, so they cannot be exercised by
# an out-of-process `charly box validate`. This gate proves them the only honest
# way: build a real charly binary with candy/plugin-task compiled IN, then drive
# `charly task` and each maintenance verb end to end.
#
# The charly checkout is built from CHARLY_REF, defaulting to `main` — the ref
# that ADVANCES WITH this plugin's source. The LOCAL `-replace` below makes Go
# read THIS working tree's go.mod, whose sdk/spec requires are same-day, while a
# pinned TAG's OTHER compiled-in plugins are frozen at that tag's vintage. MVS
# takes the max, so the tree's sdk/spec win and the tag's sibling plugins — built
# against the older kit/deploykit APIs — stop compiling far from the cause.
# `main`'s own pins lead this tree's by construction, so the build resolves.
#
# Usage: scripts/gate-task.sh   (from the repo root; needs git, go, a network)
#        CHARLY_REF=<tag|sha> scripts/gate-task.sh   (reproduce a specific vintage)
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PLUGIN_DIR="$ROOT/candy/plugin-task"
CHARLY_REF="${CHARLY_REF:-main}"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/plugin-task-gate.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

echo "== fetching charly $CHARLY_REF (compiles candy/plugin-task in) =="
git clone --depth 1 --branch "$CHARLY_REF" https://github.com/opencharly/charly.git "$WORK/charly" 2>&1 | tail -1

# --- the coherence gate: charly's own pins must LEAD the working tree's ---------
# The `-replace` below puts the working tree's requires into the module graph, and MVS
# takes the max, so a charly ref that lags raises sdk/spec past the sibling plugins'
# APIs and the build dies in plugin-box/plugin-build/plugin-cmd, far from the cause.
# Assert the ordering here — BEFORE the build — so a lapse names itself in one line.
# ONE implementation, two callers: this is scripts/check-coherence.sh, shared with the
# CI `coherence` job, which runs the same control against charly `main` over HTTP (R3).
"$ROOT/scripts/check-coherence.sh" "$WORK/charly/charly/go.mod" "$PLUGIN_DIR/go.mod" "charly $CHARLY_REF"

# Under $WORK, so the EXIT trap removes it with everything else the gate made.
export GOTMPDIR="${GOTMPDIR:-$WORK/gotmp}"
mkdir -p "$GOTMPDIR"
export GOWORK=off
export GOFLAGS=-mod=mod
# WHY CHARLY_PLUGIN_ONLY=1: the binary built below lands in a temp dir, so charly
# classifies it a dev/worktree build and — on a host that HAS the charly package
# installed — prints one "NOT loading the installed package's plugins" warning PER
# PROCESS (~20 a run), which makes this gate's output HOST-DEPENDENT: the same
# tree yields different output on two machines, so "zero warnings" is unprovable.
# CHARLY_PLUGIN_ONLY resolves plugins AS-IF-UNPACKAGED — exactly this gate's
# contract, since the artifact under test IS the tree's compiled-in plugin — and
# returns before that warning site (charly/charly/plugin_loader.go: bakedPluginDirs
# returns early under CHARLY_PLUGIN_ONLY, ahead of warnSkippedFHSPlugins). Verified
# A/B against a dev build: warning count 1 -> 0, stdout identical, exit 0 both ways.
export CHARLY_PLUGIN_ONLY=1
(
  cd "$WORK/charly/charly"
  # Point the already-compiled-in plugin module at THIS working tree so the built
  # binary ships the changed source.
  go mod edit -replace="github.com/opencharly/plugin-task/candy/plugin-task=$PLUGIN_DIR"
  echo "== building charly with candy/plugin-task compiled in from the working tree =="
  go build -buildvcs=false -ldflags "-X main.BuildCalVer=plugin-task-gate" -o "$WORK/charly-bin" .
)

CH="$WORK/charly-bin"

# ---------------------------------------------------------------------------
# 1) command:task — list / run / fail / --json
# ---------------------------------------------------------------------------
PROJ="$WORK/proj"
mkdir -p "$PROJ"
cat > "$PROJ/charly.yml" <<'YML'
greet:
  task:
    description: greet the user
    plan:
      - run: emit the greeting
        command: "echo hello-from-task"
        context: [deploy]
failtask:
  task:
    description: a task that fails
    plan:
      - run: this fails
        command: "false"
        context: [deploy]
leafreason:
  task:
    description: a leaf task whose failing step carries a REASON on stderr
    plan:
      - run: the leaf step (its Message is the reason)
        command: |
          echo "leaf-reason: boom on stderr" >&2
          echo "leaf-reason: boom on stdout"
          exit 3
        context: [deploy]
composite:
  task:
    description: a composite task nesting leafreason behind one task hop
    plan:
      - run: the outer step (a nested task step)
        task:
          task: leafreason
        context: [deploy]
skipped-step:
  task:
    description: a task with a step that RAN NOTHING
    plan:
      - run: this step ran nothing
        skip: true
        command: "echo should-not-run"
silent-skip:
  task:
    description: a SILENT task with a step that ran nothing
    silent: true
    plan:
      - run: the silent step that ran nothing
        skip: true
        command: "echo should-not-run"
      - run: the silent step that ran
        command: "echo ran-quietly"
datachannel:
  task:
    description: a param reaches a step as DATA, never as shell source
    params:
      out:
        description: the value under test
    plan:
      - run: the param arrives in the step's process environment, verbatim
        command: 'printf "%s" "$out" > "$TASK_DIR/datachannel.out"'
stdinhold:
  task:
    description: the piped stdin capture is held while a step reads it
    plan:
      - run: record the capture's path and whether charly holds its lock while the step runs
        command: 'printf "%s" "${TASK_STDIN_FILE}" > "$TASK_DIR/stdinhold.path"; if flock -n "${TASK_STDIN_FILE}" true; then echo unheld; else echo held; fi > "$TASK_DIR/stdinhold.out"'
YML
cd "$PROJ"

echo "== charly task list =="
"$CH" task list | grep -q '^greet ' || { echo "FAIL: greet not listed" >&2; exit 1; }
greet_out="$("$CH" task greet)"; echo "$greet_out" | grep -q '0 failed' || { echo "FAIL: greet did not run" >&2; exit 1; }
if "$CH" task failtask; then echo "FAIL: a failing task must exit non-zero" >&2; exit 1; fi
json="$("$CH" task failtask --json 2>&1 || true)"
echo "$json" | grep -q '"failed": 1' || { echo "FAIL: --json report missing the tally" >&2; exit 1; }

# ---------------------------------------------------------------------------
# 1a) The THIRD BUCKET: a step that RAN NOTHING is counted and disclosed
# (opencharly/plugin-task#35). The summary used to count steps and failures only,
# so a skipped step was rounded into "step" and the line read "N step(s), 0 failed"
# over a run in which part of it never happened — a green that never ran. The bucket
# is proved LIVE here, on a real charly binary, because the unit tests cannot show
# the reporter's output as a reader sees it.
# ---------------------------------------------------------------------------
echo "== a step that ran nothing is counted in its own bucket =="
if ! skip_out="$("$CH" task skipped-step 2>&1)"; then
  echo "FAIL: a task whose only step ran nothing must exit 0 (a skip is not a failure)" >&2
  printf '%s\n' "$skip_out" >&2; exit 1
fi
echo "$skip_out" | grep -q 'task skipped-step: 1 step(s), 0 failed, 1 skipped' || {
  echo "FAIL: the summary must count the step that ran nothing in its own bucket (plugin-task#35)" >&2
  printf '%s\n' "$skip_out" >&2; exit 1; }
if echo "$skip_out" | grep -q 'should-not-run'; then
  echo "FAIL: a skipped step must not run its command" >&2
  printf '%s\n' "$skip_out" >&2; exit 1
fi
printf '%s\n' "$skip_out" | sed 's/^/   | /'
echo "   a step that ran nothing is counted, disclosed, and non-fatal"

# The SILENT path keeps its meaning (no per-step output) while a skipped step still
# leaves a trace: a silent task that hid the skip would report a count with no cause.
echo "== a SILENT task still discloses the step that ran nothing =="
if ! silent_out="$("$CH" task silent-skip 2>&1)"; then
  echo "FAIL: a silent task whose step ran nothing must exit 0" >&2
  printf '%s\n' "$silent_out" >&2; exit 1
fi
echo "$silent_out" | grep -q '0 failed, 1 skipped' || {
  echo "FAIL: the silent summary must still carry the skipped count (plugin-task#35)" >&2
  printf '%s\n' "$silent_out" >&2; exit 1; }
echo "$silent_out" | grep -q 'skip: true' || {
  echo "FAIL: the silent path must still disclose WHY the step did not run (plugin-task#35)" >&2
  printf '%s\n' "$silent_out" >&2; exit 1; }
if echo "$silent_out" | grep -q 'ran-quietly'; then
  echo "FAIL: the silent path must keep suppressing the steps that ran" >&2
  printf '%s\n' "$silent_out" >&2; exit 1
fi
printf '%s\n' "$silent_out" | sed 's/^/   | /'
echo "   the silent path keeps its meaning and still discloses the skip"

# ---------------------------------------------------------------------------
# 1b) The nested `task:` hop carries a failing step's OWN message (plugin-task#12).
# The leaf's reason is destroyed at the hop unless the hop renders it: only the
# task-level Message crosses (the single CheckResult has no field for nested steps),
# and the top level already prints every step line. So this arm asserts the reason
# reaches the COMPOSITE's verdict — the live proof the unit tests cannot give.
# ---------------------------------------------------------------------------
echo "== verb:task nested hop (a composite must carry the leaf step's own reason) =="
leaf_out="$("$CH" task leafreason 2>&1 || true)"
echo "$leaf_out" | grep -q 'leaf-reason: boom on stderr' || {
  echo "FAIL: the leaf, run directly, must show its own reason" >&2; printf '%s\n' "$leaf_out" >&2; exit 1; }
comp_out="$("$CH" task composite 2>&1 || true)"
if "$CH" task composite >/dev/null 2>&1; then
  echo "FAIL: the composite must exit non-zero" >&2; exit 1
fi
echo "$comp_out" | grep -q 'leaf-reason: boom on stderr' || {
  echo "FAIL: the composite dropped the leaf step's own reason across the task: hop (plugin-task#12)" >&2
  printf '%s\n' "$comp_out" >&2; exit 1; }
echo "$comp_out" | grep -q 'the leaf step (its Message is the reason)' || {
  echo "FAIL: the composite must name the failing step's PATH, not just its reason" >&2
  printf '%s\n' "$comp_out" >&2; exit 1; }
# Print the LIVE composite verdict so the post-fix proof is in this gate's own output,
# not only in a unit test.
printf '%s\n' "$comp_out" | sed 's/^/   | /'
echo "   the composite carried the leaf step's reason AND its path across the hop"

# ---------------------------------------------------------------------------
# 1c) The DATA channel: a param reaches a step as DATA, never as shell source
# (opencharly/plugin-task#34). The TEXT channel substitutes a value into a
# step's command TEXT and the shell then PARSES that text, so a value that is
# DATA becomes SOURCE. The environment is the other channel: a value delivered
# as an environment variable is DATA, because the shell never re-parses the
# result of an expansion.
#
# The step reads "$out" (the SHELL's own expansion), never "${out}" (the
# expander's text channel), so this arm measures the data channel ALONE. The
# param is named lowercase on purpose: the expander's grammar is uppercase-only,
# so a lowercase param is unreachable from a step's text — the environment is
# what makes it reachable BY NAME.
#
# The value carries a `$(…)`, so one outcome is loud and one is silent: the
# value arrives VERBATIM and the shell does NOT execute it, or the shell ran the
# caller's value and the marker file exists. The arm asserts both, because the
# silent one is the failure this channel exists to remove.
# ---------------------------------------------------------------------------
echo "== a param reaches a step as DATA (the shell must not parse it) =="
MARKER="$WORK/PWNED"
rm -f "$MARKER" "$PROJ/datachannel.out"
dc_out="$("$CH" task datachannel --param "out=\$(touch $MARKER)" 2>&1 || true)"
if [ ! -f "$PROJ/datachannel.out" ]; then
  echo "FAIL: the step did not write its output — the task must have run its plan" >&2
  printf '%s\n' "$dc_out" >&2; exit 1
fi
dc_value="$(cat "$PROJ/datachannel.out")"
if [ "$dc_value" != "\$(touch $MARKER)" ]; then
  echo "FAIL: the param must reach the step's process environment VERBATIM, got '$dc_value'" >&2
  printf '%s\n' "$dc_out" >&2; exit 1
fi
if [ -e "$MARKER" ]; then
  echo "FAIL: the shell EXECUTED the caller's value — it was delivered as SOURCE, not as data" >&2
  exit 1
fi
printf '%s\n' "$dc_out" | sed 's/^/   | /'
echo "   the param arrived as data: verbatim, and unexecuted"

# ---------------------------------------------------------------------------
# The piped-stdin capture is a charly-* temp a step reads by PATH. charly's stale-temp
# sweep reaps any charly-* entry that is neither held nor open, so the capture must be
# HELD (flock) for the whole walk, and removed when the task ends.
# ---------------------------------------------------------------------------
echo "== the stdin capture is held while a step reads it, and removed afterwards =="
rm -f "$PROJ/stdinhold.out" "$PROJ/stdinhold.path"
sh_out="$(printf 'piped' | "$CH" task stdinhold 2>&1)" || { echo "FAIL: stdinhold must run" >&2; printf '%s\n' "$sh_out" >&2; exit 1; }
if [ "$(cat "$PROJ/stdinhold.out")" != held ]; then
  echo "FAIL: the stdin capture must be held while the step runs, got '$(cat "$PROJ/stdinhold.out")'" >&2; exit 1
fi
sh_path="$(cat "$PROJ/stdinhold.path")"
if [ -z "$sh_path" ] || [ -e "$sh_path" ]; then
  echo "FAIL: the stdin capture '$sh_path' must exist during the walk and be removed after it" >&2; exit 1
fi
printf '%s\n' "$sh_out" | sed 's/^/   | /'
echo "   the capture $sh_path was held during the step and is gone after the task"

# ---------------------------------------------------------------------------
# 2) The generic maintenance verbs, each exercised LIVE on a real git fixture.
# ---------------------------------------------------------------------------
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null
FIX="$WORK/fixture"
mkdir -p "$FIX"
G() { git -c user.name=t -c user.email=t@t "$@"; }

# submodule source with two commits.
(
  cd "$FIX" && git init -q -b main subsrc && cd subsrc
  echo v1 > f && git add -A && G commit -qm v1
  C1="$(git rev-parse HEAD)"
  echo v2 > f && G commit -qam v2
  C2="$(git rev-parse HEAD)"
  printf 'C1=%s\nC2=%s\n' "$C1" "$C2" > "$FIX/shas"
)
# pinned repo `src` pins target -> v2; umbrella `umb` starts stale at v1.
for repo in src umb; do
  mkdir -p "$FIX/$repo"; cd "$FIX/$repo"; git init -q -b main
  echo "$repo" > r && git add -A && G commit -qm base
  printf '[submodule "target"]\n\tpath = target\n\turl = %s\n' "$FIX/subsrc" > .gitmodules
  git add .gitmodules
  . "$FIX/shas"
  if [ "$repo" = src ]; then SHA="$C2"; else SHA="$C1"; fi
  git update-index --add --cacheinfo "160000,$SHA,target"
  G commit -qm "pin target"
done
# Check out the umb submodule so `ff` can git-switch it.
(cd "$FIX/umb" && git -c protocol.file.allow=always submodule update --init -q target)

# --- ff-order fixture: `src` is ITSELF a rolling submodule of `umb2`, stale, and
# its `inner` gitlink advances during the ff. `target2` must be pinned from src's
# NEW gitlink. A wrong order would pin target2 from src's OLD gitlink and then
# advance src, violating the edge.
(
  cd "$FIX" && git init -q -b main leaf && cd leaf
  echo L1 > l && git add -A && G commit -qm L1; L1="$(git rev-parse HEAD)"
  echo L2 > l && G commit -qam L2; L2="$(git rev-parse HEAD)"
  printf 'L1=%s\nL2=%s\n' "$L1" "$L2" > "$FIX/leafshas"
  cd "$FIX" && git init -q -b main srcorigin && cd srcorigin
  echo seed > s && git add -A && G commit -qm seed
  printf '[submodule "inner"]\n\tpath = inner\n\turl = %s\n\tbranch = main\n' "$FIX/leaf" > .gitmodules
  git add .gitmodules && G commit -qm gm
  . "$FIX/leafshas"
  git update-index --add --cacheinfo "160000,$L1,inner" && G commit -qm "inner=L1"; A="$(git rev-parse HEAD)"
  git update-index --add --cacheinfo "160000,$L2,inner" && G commit -qm "inner=L2"; B="$(git rev-parse HEAD)"
  printf 'A=%s\nB=%s\n' "$A" "$B" > "$FIX/order"
  cd "$FIX" && git clone -q --bare srcorigin srcorigin.git
)
mkdir -p "$FIX/umb2"; cd "$FIX/umb2"; git init -q -b main
echo u2 > u && git add -A && G commit -qm u
git -c protocol.file.allow=always submodule add -q "$FIX/srcorigin.git" src
git -c protocol.file.allow=always submodule add -q "$FIX/leaf" target2
G commit -qm subs
. "$FIX/order"; . "$FIX/leafshas"
git update-index --add --cacheinfo "160000,$A,src"
git update-index --add --cacheinfo "160000,$L1,target2"
G commit -qm "stale pins"
git config -f .gitmodules submodule.src.branch main
git config -f .gitmodules submodule.target2.branch main
git add .gitmodules && G commit -qm branches
git -c protocol.file.allow=always submodule update --init -q src target2

cat > "$FIX/umb/charly.yml" <<'YML'
pins-verify:
  task:
    description: verify the edge holds
    dir: .
    plan:
      - check: the pin holds
        git-submodules: {mode: verify, pinned_from: ../src, pin_map: {target: target}}
        context: [runtime]
pins-ff:
  task:
    description: fast-forward the target pin from src
    dir: .
    plan:
      - run: fast-forward
        git-submodules: {mode: ff, pinned_from: ../src, pin_map: {target: target}}
        context: [deploy]
pins-ff-scope:
  task:
    description: fast-forward ONLY the pins named in SCOPE (empty => every pin, the local sync)
    dir: .
    params:
      SCOPE:
        description: comma-separated submodule paths to move; empty => every pin
        default: ""
    plan:
      - run: fast-forward the selected pins
        git-submodules: {mode: ff, scope: "${SCOPE}", pinned_from: ../src, pin_map: {target: target}}
        context: [deploy]
pins-verify-nested:
  task:
    description: a composite that composes pins-verify behind ONE task hop
    dir: .
    plan:
      - run: the outer step (a nested task step)
        task:
          task: pins-verify
        context: [deploy]
parity:
  task:
    description: file parity
    dir: .
    plan:
      - check: the pair is identical
        file-parity: {mode: check, pairs: [{left: r, right: r.copy}]}
        context: [runtime]
splice:
  task:
    description: splice a marked region
    dir: .
    plan:
      - run: splice
        splice-region: {target: TARGET, fragment: FRAG, begin: "BEGIN-X", end: "END-X"}
        context: [deploy]
splice-check:
  task:
    description: assert the marked region is current
    dir: .
    plan:
      - check: the region is current
        splice-region: {mode: check, target: TARGET, fragment: FRAG, begin: "BEGIN-X", end: "END-X"}
        context: [runtime]
mods:
  task:
    description: adopt the source pins under tools/*
    dir: .
    plan:
      - run: adopt and tidy
        module-pins: {source_go_mod: core/go.mod, glob: "tools/*", keys: [github.com/opencharly/sdk]}
        context: [deploy]
mods-check:
  task:
    description: assert the source pins hold under tools/*
    dir: .
    plan:
      - check: the pins hold
        module-pins: {mode: check, source_go_mod: core/go.mod, glob: "tools/*", keys: [github.com/opencharly/sdk]}
        context: [runtime]
missing-pin:
  task:
    description: verify against a pinned path with no gitlink (must fail loudly)
    dir: .
    plan:
      - check: the missing twin fails
        git-submodules: {mode: verify, pinned_from: ../src, pin_map: {target: nope/absent}}
        context: [runtime]
prune:
  task:
    description: reap merged-upstream worktrees and branches (local ancestry only)
    dir: .
    plan:
      - run: prune merged worktrees and branches
        prune: {mode: prune, base: main, local_only: true}
        context: [deploy]
YML

# A second project exercising the LOAD-BEARING ff order (pinned_from is itself a
# rolling stale submodule).
cat > "$FIX/umb2/charly.yml" <<'YML'
order-ff:
  task:
    description: fast-forward target2 from src (which itself rolls first)
    dir: .
    plan:
      - run: fast-forward
        git-submodules: {mode: ff, pinned_from: src, pin_map: {target2: inner}}
        context: [deploy]
currency:
  task:
    description: ask whether every pin is at the ref its intent names (needs no checkout)
    dir: .
    plan:
      - check: every pin is current
        git-submodules: {mode: currency, pinned_from: src, pin_map: {target2: inner}}
        context: [runtime]
currency-depth:
  task:
    description: an EDGE over an EDGE must be refused, not answered
    dir: .
    plan:
      - check: the graph is acyclic by construction
        git-submodules: {mode: currency, pinned_from: src, pin_map: {src: inner}}
        context: [runtime]
currency-depth-explicit:
  task:
    description: an EXPLICIT edge over an edge must be refused too, not answered
    dir: .
    plan:
      - check: the graph is acyclic by construction, for BOTH edge shapes
        git-submodules: {mode: currency, intent: {src: "derived-from:target2", target2: "derived-from:src"}}
        context: [runtime]
YML

cd "$FIX/umb"
cp r r.copy
printf 'head\nBEGIN-X\nold\nEND-X\ntail\n' > TARGET
printf 'x\nBEGIN-X\nnew\nEND-X\ny\n' > FRAG
mkdir -p core tools/m1 tools/stub
printf 'module core\n\ngo 1.26\n\nrequire github.com/opencharly/sdk v1.2.3\n' > core/go.mod
printf 'module github.com/opencharly/sdk\n\ngo 1.26\n' > tools/stub/go.mod
printf 'package sdk\n' > tools/stub/sdk.go
printf 'module m1\n\ngo 1.26\n\nrequire github.com/opencharly/sdk v1.0.0\n\nreplace github.com/opencharly/sdk => ../stub\n' > tools/m1/go.mod
printf 'package m1\n\nimport _ "github.com/opencharly/sdk"\n' > tools/m1/m1.go

echo "== verb:git-submodules verify (stale -> must FAIL) =="
if "$CH" task pins-verify; then echo "FAIL: stale pin must fail verify" >&2; exit 1; fi

echo "== verb:git-submodules ff SCOPED (only the named pin moves; an unknown name is refused) =="
src_before="$(git ls-files -s src | awk '{print $2}')"
scope_out="$("$CH" task pins-ff-scope --param SCOPE=target)"; echo "$scope_out" | grep -q '0 failed' || { echo "FAIL: scoped ff did not run" >&2; echo "$scope_out" >&2; exit 1; }
want_edge="$(git -C "$FIX/src" ls-tree HEAD target | awk '{print $3}')"
[ "$(git ls-files -s target | awk '{print $2}')" = "$want_edge" ] || { echo "FAIL: scoped ff did not adopt the named edge" >&2; exit 1; }
[ "$(git ls-files -s src | awk '{print $2}')" = "$src_before" ] || { echo "FAIL: a scoped pass moved src, which was NOT in SCOPE" >&2; exit 1; }
if "$CH" task pins-ff-scope --param SCOPE=not-a-submodule >/dev/null 2>&1; then
  echo "FAIL: a scope naming an undeclared path must FAIL" >&2; exit 1
fi
echo "   scoped: target moved, src untouched; an unknown name refused"

echo "== verb:git-submodules ff (must move the pin to src's twin) =="
ff_out="$("$CH" task pins-ff)"; echo "$ff_out" | grep -q '0 failed' || { echo "FAIL: ff did not run" >&2; exit 1; }
want="$(git -C "$FIX/src" ls-tree HEAD target | awk '{print $3}')"
got="$(git ls-files -s target | awk '{print $2}')"
[ "$want" = "$got" ] || { echo "FAIL: ff did not adopt src's pin ($got != $want)" >&2; exit 1; }

echo "== verb:git-submodules verify (now current -> must PASS) =="
verify_out="$("$CH" task pins-verify)"; echo "$verify_out" | grep -q '0 failed' || { echo "FAIL: verify must pass after ff" >&2; exit 1; }

# --- The nested `task:` hop carries a PASSING nested run's OWN report
# (opencharly/plugin-task#33). The hop used to answer with the bare aggregate
# "ran N task(s), M step(s) failed, K skipped", so a caller that composed a verb through
# `task:` could see that it PASSED but never WHAT it reported — the pin counts, the
# per-pin states, the producer-first leg order. The pass/fail survived; the coverage
# did not. This arm proves the report crosses the hop LIVE, on a real pin verb: the
# umbrella's own `verify` composes the pin verb through `task:` and can show a verdict
# but never a report.
echo "== verb:task nested hop (a composite must carry the nested run's OWN report) =="
nested_out="$("$CH" task pins-verify-nested 2>&1 || true)"
if ! echo "$nested_out" | grep -q 'policy pin(s) hold across'; then
  echo "FAIL: the composite dropped the nested run's own report across the task: hop (plugin-task#33)" >&2
  printf '%s\n' "$nested_out" >&2; exit 1
fi
if echo "$nested_out" | grep -q 'ran 1 task(s), 0 step(s) failed, 0 skipped'; then
  echo "FAIL: the bare aggregate must not be the hop's whole answer (plugin-task#33)" >&2
  printf '%s\n' "$nested_out" >&2; exit 1
fi
# Print the LIVE composite verdict so the proof is in this gate's own output.
printf '%s\n' "$nested_out" | sed 's/^/   | /'
echo "   the composite carried the nested pin report across the hop"

echo "== verb:git-submodules verify (missing twin -> must FAIL loudly, never vacuous) =="
if "$CH" task missing-pin; then echo "FAIL: a missing gitlink must fail verify" >&2; exit 1; fi

echo "== verb:git-submodules ff (unmaterialized submodule -> the pin advances IN THE INDEX, no checkout) =="
# opencharly/plugin-task#37: a declared path with NO CHECKOUT is not a broken pin. The
# ff advances its pin in the SUPERPROJECT's INDEX, to the tip the remote serves, and
# materializes NOTHING — so a pin wave never has to clone 400 repos to record where
# they are pinned. The fixture pins the STALE sha (C1) so the advance to C2 is
# observable, and charly#768's invariant is asserted too: no git operation runs inside
# the uninitialized directory, so git's walk-up to the superproject stays impossible.
UNI="$WORK/uninit"; mkdir -p "$UNI"
(
  cd "$UNI" && git init -q -b main
  echo u > u.txt && git add -A && G commit -qm u
  printf '[submodule "gap"]\n\tpath = gap\n\turl = %s\n\tbranch = main\n' "$FIX/subsrc" > .gitmodules
  git add .gitmodules && G commit -qm gm
  git update-index --add --cacheinfo "160000,$C1,gap" && G commit -qm pin
  mkdir -p gap   # present-but-UNINITIALIZED
)
cat > "$UNI/charly.yml" <<'YML'
ff-all:
  task:
    description: fast-forward over a set containing an unmaterialized submodule
    dir: .
    plan:
      - run: fast-forward
        git-submodules: {mode: ff}
        context: [deploy]
status-all:
  task:
    description: list the pins (an unmaterialized submodule must not walk up)
    dir: .
    plan:
      - check: the pin table reports the submodule
        git-submodules: {mode: status}
        context: [runtime]
YML
umb_head_before="$(git -C "$UNI" rev-parse HEAD)"
umb_branch_before="$(git -C "$UNI" rev-parse --abbrev-ref HEAD)"
ff_uni_out="$(cd "$UNI" && "$CH" task ff-all 2>&1)" || {
  echo "FAIL: an ff over an unmaterialized path must PASS, not fail the run" >&2
  printf '%s\n' "$ff_uni_out" >&2; exit 1; }
printf '%s\n' "$ff_uni_out" | sed 's/^/   | /'
gap_got="$(git -C "$UNI" ls-files -s gap | awk '{print $2}')"
[ "$gap_got" = "$C2" ] || { echo "FAIL: the unmaterialized pin was not advanced in the index ($gap_got != $C2)" >&2; exit 1; }
[ -e "$UNI/gap/.git" ] && { echo "FAIL: the ff materialized 'gap' — the pin belongs in the index" >&2; exit 1; }
umb_head_after="$(git -C "$UNI" rev-parse HEAD)"
umb_branch_after="$(git -C "$UNI" rev-parse --abbrev-ref HEAD)"
[ "$umb_head_before" = "$umb_head_after" ] || { echo "FAIL: the umbrella HEAD moved (walk-up detach): $umb_head_before -> $umb_head_after" >&2; exit 1; }
[ "$umb_branch_before" = "$umb_branch_after" ] || { echo "FAIL: the umbrella branch changed (walk-up detach): $umb_branch_before -> $umb_branch_after" >&2; exit 1; }
echo "   unmaterialized pin advanced in the index ($C1 -> ${C2:0:9}); no checkout created; umbrella untouched ($umb_branch_before @ ${umb_head_before:0:9})"

echo "== verb:git-submodules status (uninitialized submodule -> '- (uninitialized)', never the umbrella HEAD) =="
# charly#768: the status read must go through submoduleAt too. Pre-fix, `git -C
# <empty-dir> rev-parse --short HEAD` walked up and printed the UMBRELLA's HEAD as the
# submodule's pin. Assert the marker is present AND the umbrella's own short HEAD is
# NOT reported as the pin.
status_out="$(cd "$UNI" && "$CH" task status-all)"
echo "$status_out" | grep -q '0 failed' || { echo "FAIL: status did not run" >&2; echo "$status_out"; exit 1; }
echo "$status_out" | grep -q -- '- (uninitialized)' || { echo "FAIL: uninitialized submodule not marked in status" >&2; echo "$status_out"; exit 1; }
umb_short="$(git -C "$UNI" rev-parse --short HEAD)"
if echo "$status_out" | grep -q "$umb_short"; then
  echo "FAIL: status printed the umbrella HEAD ($umb_short) as a submodule pin (walk-up regression)" >&2; echo "$status_out"; exit 1
fi
echo "   status reported '- (uninitialized)'; umbrella HEAD ($umb_short) not leaked as a pin"

echo "== verb:git-submodules ff (pinned_from with NO CHECKOUT and no 'branch=' -> the refusal names the missing checkout) =="
# opencharly/plugin-task#39: the source's state is classified by the CHECKOUT, not by
# the ROLL. A source that has no checkout AND declares no `branch=` leaves phase 1
# before the roll, so the roll-based classification reported it as a STALE source and
# blamed gitlinks that were never there. The refusal must name the missing checkout
# and the ONE command that materializes it.
. "$FIX/shas"
NOSRC="$WORK/nosrc"; mkdir -p "$NOSRC"
(
  cd "$NOSRC" && git init -q -b main
  echo u > u.txt && git add -A && G commit -qm u
  printf '[submodule "src"]\n\tpath = src\n\turl = %s\n[submodule "target"]\n\tpath = target\n\turl = %s\n\tbranch = main\n' "$FIX/subsrc" "$FIX/subsrc" > .gitmodules
  git add .gitmodules && G commit -qm gm
  git update-index --add --cacheinfo "160000,$C1,src" && G commit -qm pin-src
  git update-index --add --cacheinfo "160000,$C1,target" && G commit -qm pin-target
  mkdir -p src target   # present-but-UNINITIALIZED, and `src` declares NO `branch=`
)
cat > "$NOSRC/charly.yml" <<'YML'
ff-from-source:
  task:
    description: fast-forward the pin_map entry from a source that has no checkout
    dir: .
    plan:
      - run: fast-forward
        git-submodules: {mode: ff, pinned_from: src, pin_map: {target: inner}}
        context: [deploy]
YML
if nosrc_out="$(cd "$NOSRC" && "$CH" task ff-from-source 2>&1)"; then
  echo "FAIL: an ff whose pinned_from has no checkout must FAIL" >&2
  printf '%s\n' "$nosrc_out" >&2; exit 1
fi
printf '%s\n' "$nosrc_out" | sed 's/^/   | /'
printf '%s\n' "$nosrc_out" | grep -q 'has no checkout' || {
  echo "FAIL: the refusal must name the missing checkout" >&2; printf '%s\n' "$nosrc_out" >&2; exit 1; }
printf '%s\n' "$nosrc_out" | grep -q 'git submodule update --init src' || {
  echo "FAIL: the refusal must name the command that materializes the source" >&2; printf '%s\n' "$nosrc_out" >&2; exit 1; }
if printf '%s\n' "$nosrc_out" | grep -q 'did not roll'; then
  echo "FAIL: the refusal must not blame stale gitlinks on a source with no tree" >&2; printf '%s\n' "$nosrc_out" >&2; exit 1
fi
echo "   the refusal named the missing checkout and the materialize command; the stale diagnosis is gone"

echo "== ff REFUSES a non-fast-forward (leaf) =="
# THE HAZARD THE GUARD CLOSES, driven live: a submodule checkout carrying a LOCAL commit
# that makes it diverge from its branch tip. `git switch --detach <tip>` would exit 0 and
# leave that commit in ZERO refs (the reflog alone), so `ff` must refuse instead — and
# leave the checkout AND the superproject's recorded gitlink exactly as they were.
. "$FIX/shas"
REFUSE="$FIX/refuse"; mkdir -p "$REFUSE"
(
  cd "$REFUSE" && git init -q -b main
  echo u > u.txt && git add -A && G commit -qm u
  printf '[submodule "leaf"]\n\tpath = leaf\n\turl = %s\n\tbranch = main\n' "$FIX/subsrc" > .gitmodules
  git add .gitmodules && G commit -qm gm
  git update-index --add --cacheinfo "160000,$C1,leaf" && G commit -qm "pin leaf stale"
  git -c protocol.file.allow=always submodule update --init -q leaf
)
# The checkout moves to the served tip C2 and commits a LOCAL change on top: HEAD now
# descends from C2, so a move to C2 is a rewind and NOT a fast-forward.
(
  cd "$REFUSE/leaf"
  git switch -q --detach "$C2"
  echo local > local-work && git add local-work && G commit -qm "local work"
)
REFUSE_HEAD="$(git -C "$REFUSE/leaf" rev-parse HEAD)"
REFUSE_PIN="$(git -C "$REFUSE" ls-files -s leaf | awk '{print $2}')"
cat > "$REFUSE/charly.yml" <<'YML'
ff-refuse:
  task:
    description: fast-forward a submodule whose checkout diverged from its branch tip
    dir: .
    plan:
      - run: fast-forward
        git-submodules: {mode: ff}
        context: [deploy]
YML
if refuse_out="$(cd "$REFUSE" && "$CH" task ff-refuse 2>&1)"; then
  echo "FAIL: an ff over a diverged checkout must FAIL, not pass the run" >&2
  printf '%s\n' "$refuse_out" >&2; exit 1
fi
printf '%s\n' "$refuse_out" | sed 's/^/   | /'
printf '%s\n' "$refuse_out" | grep -q 'refused to move leaf' || {
  echo "FAIL: the refusal must name the path; got: $refuse_out" >&2; exit 1; }
printf '%s\n' "$refuse_out" | grep -q 'a fast-forward only advances' || {
  echo "FAIL: the refusal must name the direction; got: $refuse_out" >&2; exit 1; }
[ "$(git -C "$REFUSE/leaf" rev-parse HEAD)" = "$REFUSE_HEAD" ] || {
  echo "FAIL: the refused checkout MOVED (was ${REFUSE_HEAD:0:9}) — a refusal must leave it as it was" >&2; exit 1; }
[ "$(git -C "$REFUSE" ls-files -s leaf | awk '{print $2}')" = "$REFUSE_PIN" ] || {
  echo "FAIL: the refused pin was STAGED (was ${REFUSE_PIN:0:9}) — no partial write is allowed" >&2; exit 1; }
echo "   refused; checkout at ${REFUSE_HEAD:0:9} unchanged, recorded gitlink at ${REFUSE_PIN:0:9} unchanged"

echo "== verb:git-submodules ff ORDER (pinned_from is itself rolled first) =="
. "$FIX/order"; . "$FIX/leafshas"
(cd "$FIX/umb2" && "$CH" task order-ff) | grep -q '0 failed' || { echo "FAIL: order-ff did not run" >&2; exit 1; }
src_got="$(git -C "$FIX/umb2" ls-files -s src | awk '{print $2}')"
tgt_got="$(git -C "$FIX/umb2" ls-files -s target2 | awk '{print $2}')"
[ "$src_got" = "$B" ] || { echo "FAIL: src did not roll to $B (got $src_got)" >&2; exit 1; }
[ "$tgt_got" = "$L2" ] || { echo "FAIL: target2 pinned to $tgt_got, want L2=$L2 (L1=$L1 means stale src read)" >&2; exit 1; }

echo "== verb:git-submodules currency (after the ordered ff every pin must be CURRENT) =="
# The walk reads the recorded gitlinks and the REMOTE only, so a green run here is a claim
# about what the upstreams serve — not about the local checkouts. opencharly/charly#936.
cur_out="$(cd "$FIX/umb2" && "$CH" task currency 2>&1)"
echo "$cur_out" | grep -q 'currency: 0 of ' || { echo "FAIL: currency must report zero pins off their ref; got: $cur_out" >&2; exit 1; }
echo "$cur_out" | grep -q 'producer-first legs: none' || { echo "FAIL: no leg must remain after the ordered ff; got: $cur_out" >&2; exit 1; }

echo "== verb:git-submodules currency (an edge over an edge must be REFUSED, never answered) =="
# The depth rule is the whole difference from the contract this replaces: that one was
# satisfiable at BOTH ends while both ends were stale. A refusal is the only honest answer.
if depth_out="$(cd "$FIX/umb2" && "$CH" task currency-depth 2>&1)"; then
  echo "FAIL: an edge over an edge must be refused" >&2; exit 1
fi
echo "$depth_out" | grep -q 'graph depth > 1' || { echo "FAIL: the refusal must name the depth; got: $depth_out" >&2; exit 1; }

echo "== verb:git-submodules currency (an EXPLICIT edge over an edge must be REFUSED too) =="
# The two shapes are ONE rule, so BOTH are driven live. The check used to read `pinned_from`
# only, so with `pinned_from` empty the EXPLICIT `derived-from:<path>` shape was never
# guarded — this arm FAILS on the pre-fix source (no `graph depth > 1` at all), which is the
# coverage the round-2 verdict found missing.
if exp_out="$(cd "$FIX/umb2" && "$CH" task currency-depth-explicit 2>&1)"; then
  echo "FAIL: an explicit edge over an edge must be refused" >&2; exit 1
fi
echo "$exp_out" | grep -q 'graph depth > 1' || { echo "FAIL: the refusal must name the depth; got: $exp_out" >&2; exit 1; }
echo "$exp_out" | grep -q 'which is ITSELF an edge' || { echo "FAIL: the refusal must name the source's shape; got: $exp_out" >&2; exit 1; }

echo "== verb:git-submodules currency (a pin BEHIND its branch tip must FAIL) =="
# STRICT currency: the recorded gitlink must EQUAL the tip of the branch .gitmodules
# declares, so `behind` is a FAILURE — not a reported pass — and the message names the
# remedy `charly task ff`. The ordered ff above left every pin current; rewinding `src`
# to A in the index makes exactly one pin behind, so the arm isolates the strictness.
. "$FIX/order"
(cd "$FIX/umb2" && git update-index --add --cacheinfo "160000,$A,src")
if behind_out="$(cd "$FIX/umb2" && "$CH" task currency 2>&1)"; then
  echo "FAIL: a pin behind its branch tip must FAIL" >&2
  printf '%s\n' "$behind_out" >&2; exit 1
fi
printf '%s\n' "$behind_out" | sed 's/^/   | /'
printf '%s\n' "$behind_out" | grep -q '1 behind' || {
  echo "FAIL: the failure must name the behind pin; got: $behind_out" >&2; exit 1; }
printf '%s\n' "$behind_out" | grep -q 'NOT current' || {
  echo "FAIL: the failure must lead with the not-current count; got: $behind_out" >&2; exit 1; }
printf '%s\n' "$behind_out" | grep -q 'charly task ff' || {
  echo "FAIL: the failure must name the remedy; got: $behind_out" >&2; exit 1; }
echo "   the behind pin failed, with the not-current count and the ff remedy named"
# Restore the fixture the later arms read: src back at the tip it fast-forwarded to.
(cd "$FIX/umb2" && git update-index --add --cacheinfo "160000,$B,src")

echo "== verb:file-parity (identical must PASS, drift must FAIL) =="
par_out="$("$CH" task parity)"; echo "$par_out" | grep -q '0 failed' || { echo "FAIL: identical pair must pass" >&2; exit 1; }
echo drifted >> r.copy
if "$CH" task parity; then echo "FAIL: drifted pair must fail" >&2; exit 1; fi
cp r r.copy

echo "== verb:splice-region (stale -> check must FAIL, sync -> current) =="
# A stale target: overwrite the region, then `check` must fail before sync fixes it.
printf 'head\nBEGIN-X\nstale\nEND-X\ntail\n' > TARGET
if "$CH" task splice-check; then echo "FAIL: a stale region must fail splice check" >&2; exit 1; fi
spl_out="$("$CH" task splice)"; echo "$spl_out" | grep -q '0 failed' || { echo "FAIL: splice did not run" >&2; exit 1; }
grep -q 'new' TARGET || { echo "FAIL: splice did not apply the fragment region" >&2; exit 1; }
if grep -q 'old' TARGET; then echo "FAIL: splice left the stale region" >&2; exit 1; fi
if grep -q 'stale' TARGET; then echo "FAIL: splice left the stale region" >&2; exit 1; fi
spl2_out="$("$CH" task splice-check)"; echo "$spl2_out" | grep -q '0 failed' || { echo "FAIL: splice check must pass after sync" >&2; exit 1; }

echo "== verb:module-pins (stale -> must FAIL, adopt -> must PASS) =="
if "$CH" task mods-check; then echo "FAIL: stale pins must fail module-pins check" >&2; exit 1; fi
mods_out="$("$CH" task mods)"; echo "$mods_out" | grep -q '0 failed' || { echo "FAIL: module-pins did not run" >&2; exit 1; }
grep -q 'github.com/opencharly/sdk v1.2.3' tools/m1/go.mod || { echo "FAIL: module-pins did not adopt the pin" >&2; exit 1; }
mods2_out="$("$CH" task mods-check)"; echo "$mods2_out" | grep -q '0 failed' || { echo "FAIL: module-pins check must pass after adopt" >&2; exit 1; }

# ---------------------------------------------------------------------------
# 2f) verb:pin-closure — the TRANSITIVE CLOSURE of a pin advance, LIVE.
# The verb compiles the composed set under a generated overlay workspace and
# classifies every failing module: a BUMP when a published version already carries
# the fix, an EDIT when none does (the module needs its own cutover). Two anchors
# prove both ends without a network: a COMPILING module must report an EMPTY
# closure and pass, and a module with an undefined symbol must be classified EDIT
# and the advance REFUSED — the shape that must never be silently "adopted".
# ---------------------------------------------------------------------------
CLS="$WORK/closure"
mkdir -p "$CLS/anchor" "$CLS/broken"
printf 'module example.com/anchor\n\ngo 1.24\n' > "$CLS/anchor/go.mod"
printf 'package main\n\nfunc main() { println("ok") }\n' > "$CLS/anchor/main.go"
printf 'module example.com/broken\n\ngo 1.24\n' > "$CLS/broken/go.mod"
printf 'package main\n\nfunc main() { undefinedSymbol() }\n' > "$CLS/broken/main.go"
cat > "$CLS/charly.yml" <<YML
closure-pass:
  task:
    description: the composed set compiles, so the closure is EMPTY
    dir: .
    plan:
      - run: resolve the closure of the compiling anchor
        pin-closure: {anchor: $CLS/anchor, module_prefix: "example.com"}
        context: [deploy]
closure-edit:
  task:
    description: a failing package no pin bump can fix
    dir: .
    plan:
      - run: classify the failing package
        pin-closure: {anchor: $CLS/broken, module_prefix: "example.com"}
        context: [deploy]
YML
echo "== verb:pin-closure (a compiling set PASSES; an EDIT is REFUSED) =="
cls_out="$(cd "$CLS" && "$CH" task closure-pass)" || { echo "FAIL: pin-closure must pass on a compiling set" >&2; printf '%s\n' "$cls_out" >&2; exit 1; }
printf '%s\n' "$cls_out" | grep -q 'closure: EMPTY' || { echo "FAIL: a compiling set must report an EMPTY closure" >&2; printf '%s\n' "$cls_out" >&2; exit 1; }
echo "   closure EMPTY — the composed set compiles"
if cls_edit="$(cd "$CLS" && "$CH" task closure-edit)"; then echo "FAIL: an unresolved EDIT must fail, never pass" >&2; printf '%s\n' "$cls_edit" >&2; exit 1; fi
printf '%s\n' "$cls_edit" | grep -q 'closure: EDIT' || { echo "FAIL: the failing package must be classified EDIT" >&2; printf '%s\n' "$cls_edit" >&2; exit 1; }
printf '%s\n' "$cls_edit" | grep -q 'REFUSED' || { echo "FAIL: the advance must be REFUSED" >&2; printf '%s\n' "$cls_edit" >&2; exit 1; }
echo "   the failing package classified EDIT; the advance REFUSED"

# ---------------------------------------------------------------------------
# 3) verb:prune — reap merged-upstream worktrees + branches LIVE.
# The fixture is a real repo whose `main` IS the merge base, with a merged
# worktree/branch and an unmerged one; prune must remove the former and keep the
# latter. `local_only: true` keeps the gate hermetic (no gh, no network).
# ---------------------------------------------------------------------------
PRUNE="$WORK/pruneproj"
mkdir -p "$PRUNE"
(
  cd "$PRUNE" && git init -q -b main
  echo base > f && git add -A && G commit -qm base
  # merged branch = fast-forward onto main (ancestor)
  git branch feat/merged main
  # unmerged branch = a commit NOT on main
  git switch -q -c feat/wip && echo wip > w && git add -A && G commit -qm wip && git switch -q main
  # a linked session worktree on each
  git worktree add -q .worktrees/aa-merged feat/merged
  git worktree add -q .worktrees/bb-wip feat/wip
)
cat > "$PRUNE/charly.yml" <<'YML'
prune:
  task:
    description: reap merged-upstream worktrees and branches
    dir: .
    plan:
      - run: prune merged worktrees and branches
        prune: {mode: prune, base: main, local_only: true}
        context: [deploy]
YML
echo "== verb:prune (removes merged worktree+branch, keeps unmerged) =="
prune_out="$(cd "$PRUNE" && "$CH" task prune)"; echo "$prune_out" | grep -q '0 failed' || { echo "FAIL: prune did not run" >&2; echo "$prune_out"; exit 1; }
(cd "$PRUNE" && git rev-parse -q --verify refs/heads/feat/merged >/dev/null) && { echo "FAIL: merged branch survived prune" >&2; exit 1; }
(cd "$PRUNE" && git rev-parse -q --verify refs/heads/feat/wip >/dev/null) || { echo "FAIL: unmerged branch was pruned" >&2; exit 1; }
[ -d "$PRUNE/.worktrees/aa-merged" ] && { echo "FAIL: merged worktree survived prune" >&2; exit 1; }
[ -f "$PRUNE/.worktrees/bb-wip/.git" ] || { echo "FAIL: unmerged worktree was removed" >&2; exit 1; }

# ---------------------------------------------------------------------------
# 3b) verb:prune scoped by `slug:` — ONE session's close-out. Two sessions' merged
# worktrees sit side by side; the scoped run reaps the named session's worktree and
# the branch it held, and leaves the other session's merged worktree and branch alone.
# ---------------------------------------------------------------------------
PRUNES="$WORK/prunescoped"
mkdir -p "$PRUNES"
(
  cd "$PRUNES" && git init -q -b main
  echo base > f && git add -A && G commit -qm base
  git branch feat/aa-mine main
  git branch feat/cc-theirs main
  git worktree add -q .worktrees/aa-mine feat/aa-mine
  git worktree add -q .worktrees/cc-theirs feat/cc-theirs
)
cat > "$PRUNES/charly.yml" <<'YML'
prune-mine:
  task:
    description: reap one session's merged work, scoped by its slug
    dir: .
    plan:
      - run: prune the aa-mine session's merged worktree and branch
        prune: {mode: prune, base: main, local_only: true, slug: aa-mine}
        context: [runtime]
YML
echo "== verb:prune slug=aa-mine (reaps that session's work, keeps another session's) =="
scoped_out="$(cd "$PRUNES" && "$CH" task prune-mine)"; echo "$scoped_out" | grep -q '0 failed' || { echo "FAIL: scoped prune did not run" >&2; echo "$scoped_out"; exit 1; }
[ -d "$PRUNES/.worktrees/aa-mine" ] && { echo "FAIL: the slug's merged worktree survived" >&2; exit 1; }
(cd "$PRUNES" && git rev-parse -q --verify refs/heads/feat/aa-mine >/dev/null) && { echo "FAIL: the slug's merged branch survived" >&2; exit 1; }
[ -f "$PRUNES/.worktrees/cc-theirs/.git" ] || { echo "FAIL: another session's worktree was removed" >&2; exit 1; }
(cd "$PRUNES" && git rev-parse -q --verify refs/heads/feat/cc-theirs >/dev/null) || { echo "FAIL: another session's branch was deleted" >&2; exit 1; }
echo "   slug=aa-mine reaped its own worktree and branch; cc-theirs untouched"

# An EMPTY slug is what a task passes for an unset SLUG param (`slug: "${SLUG}"`); it must
# pass the schema at load and sweep the whole clone, exactly as an unset slug does.
cat >> "$PRUNES/charly.yml" <<'YML'
prune-all:
  task:
    description: report the whole clone's prunable set, with the slug passed empty
    dir: .
    plan:
      - run: report the whole clone
        prune: {mode: report, base: main, local_only: true, slug: ""}
        context: [runtime]
YML
echo "== verb:prune slug=\"\" (an empty slug is the whole clone) =="
empty_out="$(cd "$PRUNES" && "$CH" task prune-all 2>&1)"; echo "$empty_out" | grep -q '0 failed' || { echo "FAIL: an empty slug did not pass the schema" >&2; echo "$empty_out"; exit 1; }
echo "$empty_out" | grep -q 'scope=the whole clone' || { echo "FAIL: an empty slug did not scope to the whole clone" >&2; echo "$empty_out"; exit 1; }
echo "   slug=\"\" passed the schema and swept the whole clone"

# ---------------------------------------------------------------------------
# 4) verb:prune + an UNINITIALIZED submodule (plugin-task#16 — the charly#768 class,
# missed in verb:prune). `git -C <path>` only CHANGES DIRECTORY: on a
# present-but-uninitialized submodule dir git WALKS UP to the superproject, so every
# `worktree list` / `for-each-ref` / `branch -D` the sweep made through that path read
# and MUTATED the PROJECT itself. Pre-fix pruneRepos accepted any existing directory,
# so the project's own worktrees and branches were reported prunable once per
# uninitialized submodule. The gate asserts (a) NO target is attributed to the
# uninitialized submodule, (b) the project's own targets are STILL swept (the guard
# must not disable the sweep), and (c) `mode=prune` completes cleanly.
# ---------------------------------------------------------------------------
PRUNE2="$WORK/pruneuninit"
mkdir -p "$PRUNE2"
(
  cd "$PRUNE2" && git init -q -b main
  echo base > f && git add -A && G commit -qm base
  # merged branch = fast-forward onto main (ancestor) -> legitimately prunable
  git branch feat/merged main
  # unmerged branch = a commit NOT on main
  git switch -q -c feat/wip && echo wip > w && git add -A && G commit -qm wip && git switch -q main
  git worktree add -q .worktrees/aa-merged feat/merged
  # `gap` is DECLARED (with a gitlink) but never `submodule update --init`-ed.
  printf '[submodule "gap"]\n\tpath = gap\n\turl = %s\n' "$FIX/subsrc" > .gitmodules
  git add .gitmodules && G commit -qm gm
  git update-index --add --cacheinfo "160000,$C1,gap" && G commit -qm pin
  mkdir -p gap   # present-but-UNINITIALIZED
)
cat > "$PRUNE2/charly.yml" <<'YML'
prune-report:
  task:
    description: report the prunable set over a fixture with an uninitialized submodule
    dir: .
    plan:
      - run: report the prunable set
        prune: {mode: report, base: main, local_only: true}
        context: [deploy]
prune-run:
  task:
    description: reap merged-upstream worktrees and branches over that fixture
    dir: .
    plan:
      - run: prune merged worktrees and branches
        prune: {mode: prune, base: main, local_only: true}
        context: [deploy]
YML

echo "== verb:prune (uninitialized submodule -> the SUPERPROJECT is never attributed to it) =="
preport="$(cd "$PRUNE2" && "$CH" task prune-report)" || { echo "FAIL: the prune report did not run" >&2; exit 1; }
if printf '%s\n' "$preport" | awk '($1=="worktree"||$1=="branch") && $2=="gap"{f=1} END{if(f) exit 0; exit 1}'; then
  echo "FAIL: the prune report attributed a SUPERPROJECT target to the uninitialized submodule 'gap'" >&2
  printf '%s\n' "$preport" >&2
  exit 1
fi
# The guard must not DISABLE the sweep: in report mode the merged WORKTREE is the reported
# target (the branch behind it is only freed in Pass 2, so it is not yet a target), and it
# must be attributed to the PROJECT root — never to the uninitialized submodule.
if ! printf '%s\n' "$preport" | awk '($1=="worktree"||$1=="branch") && $2=="."{f=1} END{exit !f}'; then
  echo "FAIL: the guard must not disable the sweep (no target attributed to the project root)" >&2
  printf '%s\n' "$preport" >&2
  exit 1
fi
echo "   uninitialized submodule contributed nothing; the project's own targets still reported"

echo "== verb:prune mode=prune with an uninitialized submodule present (must complete cleanly) =="
prune2_out="$(cd "$PRUNE2" && "$CH" task prune-run)" || { echo "FAIL: prune must not fail with an uninitialized submodule present" >&2; printf '%s\n' "$prune2_out" >&2; exit 1; }
(cd "$PRUNE2" && git rev-parse -q --verify refs/heads/feat/merged >/dev/null) && { echo "FAIL: merged branch survived prune" >&2; exit 1; }
(cd "$PRUNE2" && git rev-parse -q --verify refs/heads/feat/wip >/dev/null) || { echo "FAIL: unmerged branch was pruned" >&2; exit 1; }
[ -d "$PRUNE2/gap" ] || { echo "FAIL: the uninitialized submodule dir must remain" >&2; exit 1; }
echo "   mode=prune completed cleanly; unmerged kept, merged reaped, uninitialized dir intact"

# ---------------------------------------------------------------------------
# A `task:` hop runs the named task in the project the command already loaded:
# a step edits the project file before the hop, and the hop still resolves its
# task from the loaded set instead of loading the file again.
# ---------------------------------------------------------------------------
echo "== a task: hop keeps the project the command already loaded =="
HOPPROJ="$WORK/hopproj"
mkdir -p "$HOPPROJ"
cat > "$HOPPROJ/charly.yml" <<'YML'
mutable:
  task:
    description: edit the project file, then hop to a sibling task
    plan:
      - run: remove the sibling task from the project file
        command: "sed -i '/^afterload:/,$d' charly.yml"
        context: [deploy]
      - run: hop to the sibling task after the file changed
        task:
          task: afterload
        context: [deploy]
afterload:
  task:
    description: the sibling task reached from the loaded project
    plan:
      - run: mark that the sibling task ran
        command: "touch afterload-ran"
        context: [deploy]
YML
hop_out="$(cd "$HOPPROJ" && "$CH" task mutable 2>&1)" || {
  echo "FAIL: a task: hop must run the task from the project the command already loaded" >&2
  printf '%s\n' "$hop_out" >&2; exit 1; }
[ -f "$HOPPROJ/afterload-ran" ] || {
  echo "FAIL: the hop did not run the sibling task from the loaded project" >&2
  printf '%s\n' "$hop_out" >&2; exit 1; }
printf '%s\n' "$hop_out" | sed 's/^/   | /'
echo "   the hop ran against the loaded task set after the project file changed"

echo "gate-task: PASS — command:task + all six maintenance verbs executed live against charly $CHARLY_REF"
