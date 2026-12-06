# AGENTS.md — plugin-task

Standalone plugin repo for the generic declarative TASK runner (`kind:task`,
`command:task`, `verb:task`) plus six generic maintenance verbs
(`verb:git-submodules`, `verb:file-parity`, `verb:splice-region`,
`verb:module-pins`, `verb:pin-closure`, `verb:prune`). The Go module lives at `candy/plugin-task/` (module path
`github.com/opencharly/plugin-task/candy/plugin-task`); the root `charly.yml`
declares `discover: candy` so the repo is a project and its candy is scanned.

Canonical files:

- `candy/plugin-task/charly.yml` — the `plugin-task:` candy entity (`plugin:`
  block, `plan:` checks).
- `candy/plugin-task/plugin.go` — `NewProvider`/`NewMeta` and the nine
  capability declarations.
- `candy/plugin-task/grammar.go`, `closure.go`, `resolve.go`, `runner.go`,
  `incremental.go`, `verbs.go`, `cli.go` — the task engine, the depends_on closure
  and the param/env resolution (both typed on the task body, so both live with it),
  incremental semantics, the six maintenance verbs, and the CLI.
- `candy/plugin-task/schema/task.cue` + `params/cue_types_gen.go` — the
  self-contained schema and its generated types.
- `candy/plugin-task/cmd/serve/main.go` — the out-of-process serve shim.
- `scripts/gate-task.sh` — the repo's own gate helper: builds a real charly binary
  with this candy compiled in and drives `command:task` + the six maintenance
  verbs live.
- `scripts/check-coherence.sh` — the control that charly's own `sdk`/`spec` pins
  lead this module's requires. Called by `gate-task.sh` (before its build) and by
  the CI `coherence` job; `--self-test` proves it can fail.
- `.github/workflows/ci.yml` + `.github/workflows/tag-on-merge.yml`.
- `README.md` — user overview only; never agent guidance.

## Load these skills first (R0)

- `/charly-internals:plugin` — the plugin authoring reference: the `plugin:`
  block, the unified Provider model, the per-plugin CUE-schema contract,
  placement. Load before touching the provider or schema.
- `/charly-image:layer` — the candy authoring reference (`charly.yml` schema,
  `plan:` step verbs incl. `check:`). Load before editing any entity field or
  plan step.
- `/charly-internals:git-workflow` — before any git/PR action.

There is no dedicated `/charly-*:task` owning skill — this repo's candy carries
no `skill:` entity. The gap is recorded against `opencharly/opencharly#291`;
when one is authored, add it here.

## Build / validate / test

- `cd candy/plugin-task && go build ./...` — compile the plugin module.
- `cd candy/plugin-task && go test ./...` — the dependency closure, CLI parsing,
  validation, and incremental-semantics tests.
- `cd candy/plugin-task && gofmt -l .` — formatting (empty output passes).
- `cd candy/plugin-task && go vet ./...` — the vet pass.
- `cd candy/plugin-task && GOTOOLCHAIN=go$(go list -m -f '{{.GoVersion}}') golangci-lint run`
  — the linter, under the toolchain this module's `go.mod` declares: golangci-lint
  cannot read the export data of a newer GOROOT, so the toolchain must be the
  module's own, and the linter's version is the one the reusable lint workflow pins
  (opencharly/.github `.github/workflows/lint.yml`, the same for every adopting repo).
  The local gate runs what CI's `lint` and `go` jobs run, so a finding CI would raise
  is raised locally first.
- `charly box validate` at the repo root — the structural check (the candy +
  `plugin:` block, CUE schema).
- `scripts/gate-task.sh` at the repo root — the live gate: it clones charly at
  `CHARLY_REF` (default `main`), builds a binary with this candy compiled in, and
  drives `command:task` plus the six maintenance verbs against real git fixtures.
  It is the ONLY live execution of those verbs, so it must keep running.
- CI runs two jobs besides the Go gates: `coherence` on every PR (seconds — the
  same `scripts/check-coherence.sh` control the gate runs, so the vintage-coherence
  failure cannot reach merge), and `gate` on `main` and on demand (the full live
  proof, on the tree that ships). A change to the verbs is proven by running
  `scripts/gate-task.sh` locally; neither job is a substitute for that.
- The merge gate is the **org-wide** `charly/pr-validator` (required check
  `validate / validate`, defined in `opencharly/.github`); this repo has **no**
  per-repo candy gate.

## Modify this repo

- Edit the `plugin-task:` candy entity, the Go source, and `schema/task.cue`
  **together** — the schema is the single source for the `params/` struct, so a
  field change not mirrored in the schema desyncs the generated types.
- The task body is THIS repo's `schema/task.cue` (`#Task`, host-validated against
  `#TaskValue`), and the `kind` capability DECLARES that def as its `InputDef`;
  the body, its `params/` regeneration, and the `InputDef` are ONE change. The
  schema imports `github.com/opencharly/spec/schema` for the shared `#Step`/#Op
  grammar, `#StrVal`, `#Duration`, `#EntityRef` and `#TaskParamSpec` — those stay
  contract defs. Keep the engine reusing `kit.RunPlan` + `checkkit.VerbResolver`
  over `kit.ShellExecutor{}` — there is no second execution engine.
- The six maintenance verbs stay domain-neutral and parameterized by the repo's
  own data; never bake an org, repo, or distro name into the plugin.
- A verb input a task fills from a param (`slug: "${SLUG}"`) receives the EMPTY
  string when the param is unset, so an optional field that carries a pattern admits
  the empty string and gives it the same meaning as an absent field; otherwise the
  task's default run fails the schema at load. Prove it with a `gate-task.sh` arm:
  the in-process unit tests decode the input without the schema check.

## Landing

Every change lands through a pull request gated by the org-required
`charly/pr-validator`. The landing mechanics — the `feat/` branch, the PR-only
rule, `git log` history, and the tag-on-merge CalVer — are owned by
`/charly-internals:git-workflow` and the umbrella `AGENTS.md` /
`charly/AGENTS.md`; this signpost points at them and does not restate them.
