package task

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// prune_test.go — the verb:prune unit suite. It replaces the ghPRSource seam with
// a fixture so no network/auth is needed, and builds real git repos + linked
// worktrees so the ancestry + containment logic runs against real objects.

// pruneGit runs git in dir with a hermetic env, failing the test on error.
func pruneGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// pruneGitMay runs git, returning output + ok (no fatal) — for expected-failure probes.
func pruneGitMay(dir string, args ...string) (string, bool) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err == nil
}

// newPruneProject builds a project repo with origin/main on branch `main`, plus
// three branches. The local `main` carries commits origin/main does not (the submodule
// wiring below), so a branch a test adds as MERGED is cut from `origin/main`, never
// from `main`:
//   - feat/merged: committed onto main (ancestor of origin/main) — prunable
//   - feat/squashed: its own commit NOT on main, but a MERGED PR head == its tip
//     (the squash-merge case git ancestry cannot see) — prunable via gh
//   - feat/abandoned: its own commit NOT on main, a CLOSED PR head == its tip
//   - feat/wip: its own commit, no PR, beyond main — NEVER prunable
//
// It also creates linked worktrees under .worktrees/ and a checked-out SUBMODULE
// (`sub`) whose own worktree + branch are prunable, so pruneRepos/Pass 1/Pass 2 all
// run across the project root AND the submodule. Returns the project dir.
func newPruneProject(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	pruneGit(t, base, "init", "-q", "-b", "main", "proj")
	writeFile(t, filepath.Join(proj, "f"), "base")
	pruneGit(t, proj, "add", "-A")
	pruneGit(t, proj, "commit", "-qm", "base")
	// A bare "origin" so origin/main resolves.
	origin := filepath.Join(base, "origin.git")
	pruneGit(t, base, "init", "-q", "--bare", "origin.git")
	pruneGit(t, proj, "remote", "add", "origin", origin)
	pruneGit(t, proj, "push", "-q", "origin", "main")
	pruneGit(t, proj, "fetch", "-q", "origin")
	// origin/HEAD -> origin/main
	pruneGit(t, proj, "remote", "set-head", "origin", "main")

	// feat/merged: branched and fast-forwarded onto main (tip == main, ancestor).
	pruneGit(t, proj, "branch", "feat/merged", "main")

	// feat/squashed: a commit NOT on main; its PR head == the branch tip.
	pruneGit(t, proj, "switch", "-q", "-c", "feat/squashed")
	writeFile(t, filepath.Join(proj, "s"), "squash work")
	pruneGit(t, proj, "add", "-A")
	pruneGit(t, proj, "commit", "-qm", "squashed work")
	squashedTip := pruneGit(t, proj, "rev-parse", "HEAD")
	pruneGit(t, proj, "switch", "-q", "main")

	// feat/abandoned: a commit NOT on main; its PR is CLOSED (abandoned) with a head
	// == the branch tip. Reaped ONLY under include_closed.
	pruneGit(t, proj, "switch", "-q", "-c", "feat/abandoned")
	writeFile(t, filepath.Join(proj, "a"), "abandoned work")
	pruneGit(t, proj, "add", "-A")
	pruneGit(t, proj, "commit", "-qm", "abandoned work")
	abandonedTip := pruneGit(t, proj, "rev-parse", "HEAD")
	pruneGit(t, proj, "switch", "-q", "main")

	// feat/wip: a commit NOT on main, no PR — must never be pruned.
	pruneGit(t, proj, "switch", "-q", "-c", "feat/wip")
	writeFile(t, filepath.Join(proj, "w"), "wip")
	pruneGit(t, proj, "add", "-A")
	pruneGit(t, proj, "commit", "-qm", "wip work")
	pruneGit(t, proj, "switch", "-q", "main")

	// Linked worktrees under .worktrees/<slug>/proj/.
	wtMerged := filepath.Join(proj, ".worktrees", "aa-merged", "proj")
	pruneGit(t, proj, "worktree", "add", "-q", wtMerged, "feat/merged")
	wtWip := filepath.Join(proj, ".worktrees", "bb-wip", "proj")
	pruneGit(t, proj, "worktree", "add", "-q", wtWip, "feat/wip")
	// A worktree on feat/abandoned, so the closed arm is exercised for BOTH kinds.
	wtAbandoned := filepath.Join(proj, ".worktrees", "cc-abandoned", "proj")
	pruneGit(t, proj, "worktree", "add", "-q", wtAbandoned, "feat/abandoned")

	// --- a checked-out SUBMODULE with its own merged worktree + branch, so
	// pruneRepos/Pass 1/Pass 2 exercise the submodule loop (not just the root). ---
	subsrc := filepath.Join(base, "subsrc")
	pruneGit(t, base, "init", "-q", "-b", "main", "subsrc")
	writeFile(t, filepath.Join(subsrc, "g"), "sub")
	pruneGit(t, subsrc, "add", "-A")
	pruneGit(t, subsrc, "commit", "-qm", "sub base")
	// A merged branch in the submodule (ancestor of its origin/main).
	suborigin := filepath.Join(base, "suborigin.git")
	pruneGit(t, base, "init", "-q", "--bare", "suborigin.git")
	pruneGit(t, subsrc, "remote", "add", "origin", suborigin)
	pruneGit(t, subsrc, "push", "-q", "origin", "main")
	pruneGit(t, subsrc, "fetch", "-q", "origin")
	pruneGit(t, subsrc, "remote", "set-head", "origin", "main")
	pruneGit(t, subsrc, "branch", "feat/sub-merged", "main")
	// Register `sub` as a submodule of proj and check it out.
	pruneGit(t, proj, "config", "-f", ".gitmodules",
		"submodule.sub.path", "sub")
	pruneGit(t, proj, "config", "-f", ".gitmodules",
		"submodule.sub.url", subsrc)
	pruneGit(t, proj, "add", ".gitmodules")
	pruneGit(t, proj, "commit", "-qm", "add submodule")
	pruneGit(t, proj, "-c", "protocol.file.allow=always",
		"submodule", "add", "-q", subsrc, "sub")
	pruneGit(t, proj, "-c", "protocol.file.allow=always",
		"submodule", "update", "--init", "sub")
	// A merged worktree of the SUBMODULE, in the umbrella layout
	// (<umbrella>/.worktrees/<slug>/<sub>) — listed by the submodule's `worktree
	// list` AND within the project's .worktrees/ root.
	subWtMerged := filepath.Join(proj, ".worktrees", "dd-sub", "sub")
	pruneGit(t, filepath.Join(proj, "sub"), "worktree", "add", "-q", subWtMerged, "feat/sub-merged")

	// Fixture PR state, keyed by head branch: a MERGED and a CLOSED PR.
	stubPRSource(t, func(_, branch string) ([]prInfo, error) {
		return map[string][]prInfo{
			"feat/squashed":  {prFixture(7, true, squashedTip)},
			"feat/abandoned": {prFixture(8, false, abandonedTip)},
		}[branch], nil
	})
	return proj
}

// TestPrune_ReportPrunesOnlyMerged proves the report lists exactly the ancestry-
// merged worktree/branch + the gh-squash-merged branch, and NEVER the wip set.
func TestPrune_ReportPrunesOnlyMerged(t *testing.T) {
	proj := newPruneProject(t)
	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "report"})
	if st != spec.StatusPass {
		t.Fatalf("report status: %s: %s", st, msg)
	}
	// feat/squashed must be pruned via the gh MERGED head.
	if !strings.Contains(msg, "feat/squashed") {
		t.Fatalf("squash-merged branch must be reported prunable:\n%s", msg)
	}
	// feat/wip must NOT appear as a prunable target.
	for _, line := range strings.Split(msg, "\n") {
		if strings.Contains(line, "feat/wip") && !strings.Contains(line, "skipped") {
			t.Fatalf("unmerged branch feat/wip must never be prunable:\n%s", line)
		}
	}
}

// TestPrune_PruneRemovesMergedKeepsWip proves the live mode removes the merged
// worktree + branches and leaves feat/wip (and its worktree) intact.
func TestPrune_PruneRemovesMergedKeepsWip(t *testing.T) {
	proj := newPruneProject(t)
	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune"})
	if st != spec.StatusPass {
		t.Fatalf("prune status: %s: %s", st, msg)
	}
	// feat/wip branch + its worktree must survive.
	if _, ok := pruneGitMay(proj, "rev-parse", "-q", "--verify", "refs/heads/feat/wip"); !ok {
		t.Fatalf("feat/wip was deleted — unmerged work lost:\n%s", msg)
	}
	if _, ok := pruneGitMay(proj, "rev-parse", "-q", "--verify", "refs/heads/feat/merged"); ok {
		t.Fatalf("feat/merged should have been deleted:\n%s", msg)
	}
	if _, ok := pruneGitMay(proj, "rev-parse", "-q", "--verify", "refs/heads/feat/squashed"); ok {
		t.Fatalf("feat/squashed should have been deleted:\n%s", msg)
	}
	// The merged worktree dir must be gone; the wip worktree must remain.
	if _, err := os.Stat(filepath.Join(proj, ".worktrees", "aa-merged", "proj")); err == nil {
		t.Fatalf("merged worktree not removed:\n%s", msg)
	}
	if _, err := os.Stat(filepath.Join(proj, ".worktrees", "bb-wip", "proj", ".git")); err != nil {
		t.Fatalf("wip worktree must remain: %v", err)
	}
}

// TestPrune_LocalOnlyMissesSquash proves local_only prunes strictly LESS: the
// squash-merged branch (no ancestry) is NOT pruned without the gh layer.
func TestPrune_LocalOnlyMissesSquash(t *testing.T) {
	proj := newPruneProject(t)
	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune", "local_only": true})
	if st != spec.StatusPass {
		t.Fatalf("status: %s: %s", st, msg)
	}
	if _, ok := pruneGitMay(proj, "rev-parse", "-q", "--verify", "refs/heads/feat/squashed"); !ok {
		t.Fatalf("local_only must NOT prune the squash-merged branch:\n%s", msg)
	}
	// The ancestry-merged branch is still pruned (no network needed).
	if _, ok := pruneGitMay(proj, "rev-parse", "-q", "--verify", "refs/heads/feat/merged"); ok {
		t.Fatalf("ancestry-merged branch should be pruned even local_only:\n%s", msg)
	}
}

// TestPrune_FailedLookupIsNamedAndFails proves that a GitHub that does not answer is
// neither a merge nor a clean sweep: the squash-merged branch survives, the report
// names the repository once with the reason, the step fails, and what ancestry proves
// is still pruned.
func TestPrune_FailedLookupIsNamedAndFails(t *testing.T) {
	proj := newPruneProject(t)
	asked := 0
	stubPRSource(t, func(string, string) ([]prInfo, error) {
		asked++
		return nil, errors.New("API rate limit already exceeded")
	})
	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune"})
	if st != spec.StatusFail {
		t.Fatalf("a sweep GitHub did not answer must fail: %s: %s", st, msg)
	}
	if n := strings.Count(msg, "API rate limit already exceeded"); n != 1 || !strings.Contains(msg, "did not answer in 1 repository") {
		t.Fatalf("the report must name the one repository and the reason once, got %d:\n%s", n, msg)
	}
	if asked != 1 {
		t.Fatalf("a repository that did not answer was asked %d times", asked)
	}
	if _, ok := pruneGitMay(proj, "rev-parse", "-q", "--verify", "refs/heads/feat/squashed"); !ok {
		t.Fatalf("an unanswered lookup must not prune the squash-merged branch:\n%s", msg)
	}
	if _, ok := pruneGitMay(proj, "rev-parse", "-q", "--verify", "refs/heads/feat/merged"); ok {
		t.Fatalf("the ancestry-merged branch should still be pruned:\n%s", msg)
	}
}

// TestPrune_AsksOnlyWhatItMustDecide proves that a slug's sweep asks GitHub about that
// session's branches alone, and about none that git ancestry already decides.
func TestPrune_AsksOnlyWhatItMustDecide(t *testing.T) {
	proj := newPruneProject(t)
	var asked []string
	stubPRSource(t, func(_, branch string) ([]prInfo, error) {
		asked = append(asked, branch)
		return nil, nil
	})
	for slug, want := range map[string]string{"bb-wip": "feat/wip", "aa-merged": "", "squashed": "feat/squashed"} {
		asked = nil
		if st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "report", "slug": slug}); st != spec.StatusPass {
			t.Fatalf("prune status: %s: %s", st, msg)
		}
		if got := strings.Join(asked, " "); got != want {
			t.Errorf("slug %s asked GitHub about %q, want %q", slug, got, want)
		}
	}
}

// TestPrune_BeyondMergedHeadKept proves a branch whose PR is MERGED but which
// carries commits BEYOND the merged head (unmerged local work) is NEVER pruned.
func TestPrune_BeyondMergedHeadKept(t *testing.T) {
	proj := newPruneProject(t)
	// feat/squashed now gains a NEW commit beyond the merged head recorded in the fixture.
	pruneGit(t, proj, "switch", "-q", "feat/squashed")
	writeFile(t, filepath.Join(proj, "s2"), "post-merge local work")
	pruneGit(t, proj, "add", "-A")
	pruneGit(t, proj, "commit", "-qm", "local-only work beyond the merged head")
	pruneGit(t, proj, "switch", "-q", "main")

	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune"})
	if st != spec.StatusPass {
		t.Fatalf("status: %s: %s", st, msg)
	}
	if _, ok := pruneGitMay(proj, "rev-parse", "-q", "--verify", "refs/heads/feat/squashed"); !ok {
		t.Fatalf("branch with commits BEYOND a merged head must never be pruned:\n%s", msg)
	}
}

// TestPrune_IncludeClosedReapsAbandoned proves the include_closed opt-in reaps a
// CLOSED-PR worktree/branch (tip contained in the closed head) — and that WITHOUT
// the flag the same branch/worktree survives.
func TestPrune_IncludeClosedReapsAbandoned(t *testing.T) {
	// Without the flag: the abandoned branch + worktree survive.
	proj := newPruneProject(t)
	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune"})
	if st != spec.StatusPass {
		t.Fatalf("status: %s: %s", st, msg)
	}
	if _, ok := pruneGitMay(proj, "rev-parse", "-q", "--verify", "refs/heads/feat/abandoned"); !ok {
		t.Fatalf("CLOSED-PR branch must survive WITHOUT include_closed:\n%s", msg)
	}
	if _, err := os.Stat(filepath.Join(proj, ".worktrees", "cc-abandoned", "proj", ".git")); err != nil {
		t.Fatalf("CLOSED-PR worktree must survive WITHOUT include_closed: %v", err)
	}

	// With the flag: the abandoned branch + worktree are reaped.
	proj2 := newPruneProject(t)
	st, msg = runMaintenanceVerbIn(proj2, "prune", map[string]any{"mode": "prune", "include_closed": true})
	if st != spec.StatusPass {
		t.Fatalf("status: %s: %s", st, msg)
	}
	if _, ok := pruneGitMay(proj2, "rev-parse", "-q", "--verify", "refs/heads/feat/abandoned"); ok {
		t.Fatalf("CLOSED-PR branch must be reaped WITH include_closed:\n%s", msg)
	}
	if _, err := os.Stat(filepath.Join(proj2, ".worktrees", "cc-abandoned", "proj")); err == nil {
		t.Fatalf("CLOSED-PR worktree must be reaped WITH include_closed:\n%s", msg)
	}
}

// TestPrune_UntrackedForceDiscardsDisclosed proves the force path: a merged
// worktree carrying an UNTRACKED file is reaped (git refuses without --force),
// the untracked file is discarded, and the report DISCLOSES the discard count.
func TestPrune_UntrackedForceDiscardsDisclosed(t *testing.T) {
	proj := newPruneProject(t)
	wtMerged := filepath.Join(proj, ".worktrees", "aa-merged", "proj")
	writeFile(t, filepath.Join(wtMerged, "junk.txt"), "untracked leftover")

	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune"})
	if st != spec.StatusPass {
		t.Fatalf("status: %s: %s", st, msg)
	}
	if _, err := os.Stat(wtMerged); err == nil {
		t.Fatalf("merged worktree with untracked files must still be reaped:\n%s", msg)
	}
	if !strings.Contains(msg, "discards 1 untracked entry") {
		t.Fatalf("report must DISCLOSE the untracked discard:\n%s", msg)
	}
}

// TestPrune_ModifiedTrackedSkipped proves a merged worktree with a MODIFIED tracked
// file is skipped (never destroyed). The skipped worktree still has its branch
// checked out, so Pass 2 sees the branch in-use and leaves it too — the branch is
// NOT reaped while its worktree survives.
func TestPrune_ModifiedTrackedSkipped(t *testing.T) {
	proj := newPruneProject(t)
	wtMerged := filepath.Join(proj, ".worktrees", "aa-merged", "proj")
	wtMergedDir := filepath.Join(proj, ".worktrees", "aa-merged", "proj", "f")
	writeFile(t, wtMergedDir, "locally modified tracked content")

	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune"})
	if st != spec.StatusPass {
		t.Fatalf("status: %s: %s", st, msg)
	}
	if _, err := os.Stat(wtMerged); err != nil {
		t.Fatalf("worktree with a modified tracked file must NOT be removed: %v", err)
	}
	if !strings.Contains(msg, "modified tracked files") {
		t.Fatalf("report must name the modified-tracked skip:\n%s", msg)
	}
}

// TestPrune_DetachedWorktreeSkipped proves a merged branch's worktree left in
// DETACHED HEAD is skipped (no branch to prove merged), never force-removed.
func TestPrune_DetachedWorktreeSkipped(t *testing.T) {
	proj := newPruneProject(t)
	wtMerged := filepath.Join(proj, ".worktrees", "aa-merged", "proj")
	// Detach the worktree.
	pruneGit(t, wtMerged, "checkout", "--quiet", "--detach", "HEAD")

	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune"})
	if st != spec.StatusPass {
		t.Fatalf("status: %s: %s", st, msg)
	}
	if _, err := os.Stat(wtMerged); err != nil {
		t.Fatalf("detached-HEAD worktree must be skipped: %v", err)
	}
	if !strings.Contains(msg, "detached HEAD") {
		t.Fatalf("report must name the detached-HEAD skip:\n%s", msg)
	}
}

// TestPrune_CwdWorktreeSkipped proves the "is cwd" guard: a merged worktree the
// process is STANDING INSIDE is skipped (never removed out from under the caller).
func TestPrune_CwdWorktreeSkipped(t *testing.T) {
	proj := newPruneProject(t)
	wtMerged := filepath.Join(proj, ".worktrees", "aa-merged", "proj")
	// Stand inside the merged worktree: the guard must skip it.
	t.Chdir(wtMerged)

	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune"})
	if st != spec.StatusPass {
		t.Fatalf("status: %s: %s", st, msg)
	}
	if _, err := os.Stat(wtMerged); err != nil {
		t.Fatalf("the cwd worktree must NOT be removed: %v", err)
	}
	if !strings.Contains(msg, "(is cwd)") {
		t.Fatalf("report must name the is-cwd skip:\n%s", msg)
	}
}

// TestPrune_UnknownModeFails proves an invalid mode is a loud failure.
func TestPrune_UnknownModeFails(t *testing.T) {
	proj := newPruneProject(t)
	st, _ := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "nope"})
	if st != spec.StatusFail {
		t.Fatalf("unknown mode must fail, got %s", st)
	}
}

// TestPrune_SubmoduleSwept proves the submodule loop in pruneRepos/Pass 1/Pass 2 is
// real: a merged worktree + branch of a CHECKED-OUT SUBMODULE is reaped, while the
// project-root merged set is reaped too. Deleting the submodule loop would leave
// this test red.
func TestPrune_SubmoduleSwept(t *testing.T) {
	proj := newPruneProject(t)
	subPath := filepath.Join(proj, "sub")
	subWt := filepath.Join(proj, ".worktrees", "dd-sub", "sub")

	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune"})
	if st != spec.StatusPass {
		t.Fatalf("status: %s: %s", st, msg)
	}
	// The submodule's merged worktree is gone.
	if _, err := os.Stat(subWt); err == nil {
		t.Fatalf("submodule merged worktree must be reaped:\n%s", msg)
	}
	// The submodule's merged branch is gone.
	if _, ok := pruneGitMay(subPath, "rev-parse", "-q", "--verify", "refs/heads/feat/sub-merged"); ok {
		t.Fatalf("submodule merged branch must be reaped:\n%s", msg)
	}
	// The submodule still exists and is intact.
	if _, err := os.Stat(filepath.Join(subPath, "g")); err != nil {
		t.Fatalf("submodule must remain intact: %v", err)
	}
}

// newPruneProjectWithPopulatedSubmodule builds a project whose MERGED session
// worktree contains an INITIALIZED submodule — the routine umbrella shape, since
// reading a skill by path populates `marketplace` and a build populates `charly`.
//
// This is the fixture plugin-task#18 needed and never had: `git worktree remove`
// refuses such a worktree even when it is CLEAN
// (`fatal: working trees containing submodules cannot be moved or removed`), so
// the pre-fix sweep — which forced only on untracked entries — failed the whole
// step and never ran the Pass-2 branch reap.
func newPruneProjectWithPopulatedSubmodule(t *testing.T) (proj, wt, subsrc string) {
	t.Helper()
	base := t.TempDir()
	proj = filepath.Join(base, "proj")
	pruneGit(t, base, "init", "-q", "-b", "main", "proj")
	writeFile(t, filepath.Join(proj, "f"), "base")

	// The submodule source, so `sub` has something real to check out.
	subsrc = filepath.Join(base, "subsrc")
	pruneGit(t, base, "init", "-q", "-b", "main", "subsrc")
	writeFile(t, filepath.Join(subsrc, "g"), "sub")
	pruneGit(t, subsrc, "add", "-A")
	pruneGit(t, subsrc, "commit", "-qm", "sub base")

	pruneGit(t, proj, "add", "-A")
	pruneGit(t, proj, "commit", "-qm", "base")
	origin := filepath.Join(base, "origin.git")
	pruneGit(t, base, "init", "-q", "--bare", "origin.git")
	pruneGit(t, proj, "remote", "add", "origin", origin)
	pruneGit(t, proj, "push", "-q", "origin", "main")
	pruneGit(t, proj, "fetch", "-q", "origin")
	pruneGit(t, proj, "remote", "set-head", "origin", "main")

	// Register + check out `sub`, then commit the gitlink so the worktree carries it.
	pruneGit(t, proj, "-c", "protocol.file.allow=always", "submodule", "add", "-q", subsrc, "sub")
	pruneGit(t, proj, "-c", "protocol.file.allow=always", "submodule", "update", "--init", "sub")
	pruneGit(t, proj, "add", "-A")
	pruneGit(t, proj, "commit", "-qm", "add submodule")
	pruneGit(t, proj, "push", "-q", "origin", "main")

	// feat/merged is an ancestor of origin/main, so it is prunable by ancestry.
	pruneGit(t, proj, "branch", "feat/merged", "main")
	wt = filepath.Join(proj, ".worktrees", "aa-merged", "proj")
	pruneGit(t, proj, "worktree", "add", "-q", wt, "feat/merged")
	// Populate the submodule INSIDE the worktree — this is what makes git refuse.
	pruneGit(t, wt, "-c", "protocol.file.allow=always", "submodule", "update", "--init", "sub")

	stubPRSource(t, func(string, string) ([]prInfo, error) { return nil, nil })
	return proj, wt, subsrc
}

// TestPrune_PopulatedSubmoduleWorktreeReaped is the plugin-task#18 regression: a
// MERGED, CLEAN session worktree carrying an INITIALIZED submodule must be reaped,
// and its branch freed by Pass 2. Pre-fix this failed the whole step (exit 128
// from `git worktree remove`) and the branch survived.
func TestPrune_PopulatedSubmoduleWorktreeReaped(t *testing.T) {
	proj, wt, _ := newPruneProjectWithPopulatedSubmodule(t)

	// Guard the premise: the worktree IS clean and DOES carry a populated submodule.
	if out, _ := pruneGitMay(wt, "status", "--porcelain"); strings.TrimSpace(out) != "" {
		t.Fatalf("premise broken: the worktree must be clean, got:\n%s", out)
	}
	if n := populatedSubmodules(wt); n != 1 {
		t.Fatalf("premise broken: want 1 populated submodule, got %d", n)
	}
	// And git really does refuse it without force — the whole reason for the fix.
	if out, ok := pruneGitMay(proj, "worktree", "remove", wt); ok {
		t.Fatalf("premise broken: git accepted a submodule-bearing worktree removal:\n%s", out)
	}

	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune"})
	if st != spec.StatusPass {
		t.Fatalf("a clean merged worktree with a populated submodule must NOT fail the step: %s: %s", st, msg)
	}
	if _, err := os.Stat(wt); err == nil {
		t.Fatalf("the submodule-bearing merged worktree must be reaped:\n%s", msg)
	}
	// Pass 2 must have run: the branch is freed.
	if _, ok := pruneGitMay(proj, "rev-parse", "-q", "--verify", "refs/heads/feat/merged"); ok {
		t.Fatalf("the branch must be reaped once its worktree is gone:\n%s", msg)
	}
	// The force is DISCLOSED, never silent.
	if !strings.Contains(msg, "populated submodule") {
		t.Fatalf("the report must DISCLOSE the populated-submodule force:\n%s", msg)
	}
}

// TestPrune_UninitializedSubmoduleWorktreeReaped proves the fix does not over-force:
// a worktree whose submodule is DECLARED but never initialized removes fine
// (MEASURED), so it must be reaped WITHOUT being reported as a populated-submodule
// force. Counting a '-' line would force a removal git never required.
// pruneReportLineFor returns the report line naming target, or "" when the target
// is absent from the report. The report is one line per target, so an assertion
// about ONE worktree must read its OWN line — a whole-message `strings.Contains`
// would match a sibling worktree's disclosure.
func pruneReportLineFor(report, target string) string {
	for _, line := range strings.Split(report, "\n") {
		if strings.Contains(line, target) {
			return line
		}
	}
	return ""
}

// TestPrune_NeverInitializedSubmoduleWorktreeReaped proves the fix does not
// over-force: a worktree whose submodule was NEVER initialized removes fine
// (MEASURED), so it must be reaped WITHOUT a populated-submodule force on ITS OWN
// report line. This is the arm the `modules/`-directory predicate exists to
// separate from the deinitialized case.
func TestPrune_NeverInitializedSubmoduleWorktreeReaped(t *testing.T) {
	proj, _, _ := newPruneProjectWithPopulatedSubmodule(t)
	// A second merged worktree on its own branch, with the submodule NOT checked out.
	pruneGit(t, proj, "branch", "feat/merged2", "main")
	wt2 := filepath.Join(proj, ".worktrees", "bb-merged2", "proj")
	pruneGit(t, proj, "worktree", "add", "-q", wt2, "feat/merged2")

	if n := populatedSubmodules(wt2); n != 0 {
		t.Fatalf("premise broken: a never-initialized submodule must not count, got %d", n)
	}
	// git agrees it needs no force — the discriminating half of the predicate.
	if out, ok := pruneGitMay(proj, "worktree", "remove", wt2); !ok {
		t.Fatalf("premise broken: git refused a never-initialized submodule worktree:\n%s", out)
	}
	// Put it back (the probe above removed it) so prune has something to reap.
	pruneGit(t, proj, "worktree", "add", "-q", wt2, "feat/merged2")

	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune"})
	if st != spec.StatusPass {
		t.Fatalf("status: %s: %s", st, msg)
	}
	if _, err := os.Stat(wt2); err == nil {
		t.Fatalf("the never-initialized worktree must be reaped:\n%s", msg)
	}
	line := pruneReportLineFor(msg, wt2)
	if line == "" {
		t.Fatalf("the report must carry a line for the reaped worktree:\n%s", msg)
	}
	if strings.Contains(line, "populated submodule") {
		t.Fatalf("a NEVER-initialized submodule must not force on its own line:\n%s", line)
	}
}

// TestPrune_DeinitializedSubmoduleWorktreeReaped pins the MEASURED subtlety that
// forced the `modules/`-directory predicate: a submodule that was initialized and
// then DEINITIALIZED still reports '-' from `git submodule status` (so it LOOKS
// uninitialized) yet git STILL refuses to remove its worktree, because the gitdir
// under `.git/worktrees/<name>/modules` survives `deinit`. A predicate built on
// `submodule status`'s leading character would mis-classify this case and leave
// plugin-task#18 live. The worktree must therefore still be reaped, and the force
// disclosed.
func TestPrune_DeinitializedSubmoduleWorktreeReaped(t *testing.T) {
	proj, wt, _ := newPruneProjectWithPopulatedSubmodule(t)
	pruneGit(t, wt, "submodule", "deinit", "-f", "sub")

	// Premise: `submodule status` now LOOKS uninitialized (leading '-')...
	if out, _ := pruneGitMay(wt, "submodule", "status"); !strings.HasPrefix(strings.TrimSpace(out), "-") {
		t.Fatalf("premise broken: deinit must leave a '-' status line, got:\n%s", out)
	}
	// ...yet the worktree still carries the submodule gitdir, and git still refuses.
	if n := populatedSubmodules(wt); n != 1 {
		t.Fatalf("premise broken: the deinitialized submodule's gitdir must still count, got %d", n)
	}
	if out, ok := pruneGitMay(proj, "worktree", "remove", wt); ok {
		t.Fatalf("premise broken: git accepted a deinitialized-submodule worktree removal:\n%s", out)
	}

	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune"})
	if st != spec.StatusPass {
		t.Fatalf("a deinitialized-submodule worktree must not fail the step: %s: %s", st, msg)
	}
	if _, err := os.Stat(wt); err == nil {
		t.Fatalf("the deinitialized-submodule worktree must still be reaped:\n%s", msg)
	}
	if !strings.Contains(msg, "populated submodule") {
		t.Fatalf("the force must be disclosed for the deinitialized case:\n%s", msg)
	}
}

// TestPrune_LockedWorktreeSkipped proves a LOCKED worktree is SKIPPED, never
// unlocked-and-reaped. `git worktree lock` is a deliberate operator protection,
// and prune's contract is to prune strictly LESS — a single `--force` does not
// even clear a lock (MEASURED: `-f -f` is required), so forcing would both
// violate the intent and still fail the step.
func TestPrune_LockedWorktreeSkipped(t *testing.T) {
	proj, wt, _ := newPruneProjectWithPopulatedSubmodule(t)
	pruneGit(t, proj, "worktree", "lock", "--reason", "operator protection", wt)

	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune"})
	if st != spec.StatusPass {
		t.Fatalf("a locked worktree must not fail the step: %s: %s", st, msg)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("a locked worktree must NOT be removed: %v", err)
	}
	if !strings.Contains(msg, "locked") {
		t.Fatalf("the report must name the locked skip:\n%s", msg)
	}
	// The lock must survive — prune never unlocks.
	if out, ok := pruneGitMay(proj, "worktree", "list", "--porcelain"); !ok || !strings.Contains(out, "locked") {
		t.Fatalf("the lock must survive prune:\n%s", out)
	}
}

// TestPrune_UninitializedSubmoduleIsNeverSwept is the regression for
// plugin-task#16 — the charly#768 class, missed in verb:prune. `git -C` only
// CHANGES DIRECTORY: on a present-but-UNINITIALIZED submodule directory (an empty
// dir, the normal state of a fresh `git worktree` before `submodule update
// --init`) git WALKS UP to the enclosing repository, so every `worktree list` /
// `for-each-ref` / `branch -D` the sweep makes through that path reads and
// MUTATES the PROJECT itself. Before the fix pruneRepos accepted any existing
// directory, so the project's own worktrees and branches — including another
// session's — were reported prunable once per uninitialized submodule, and
// `mode=prune` Pass 2 reached `git branch -D` on them. This test FAILS on that
// code.
func TestPrune_UninitializedSubmoduleIsNeverSwept(t *testing.T) {
	proj := newPruneProject(t)

	// Declare a SECOND submodule that is never `submodule update --init`-ed, then
	// materialize its path as an EMPTY directory — exactly the fresh-worktree state.
	const uninit = "subuninit"
	pruneGit(t, proj, "config", "-f", ".gitmodules", "submodule."+uninit+".path", uninit)
	pruneGit(t, proj, "config", "-f", ".gitmodules", "submodule."+uninit+".url",
		filepath.Join(filepath.Dir(proj), "nowhere.git"))
	if err := os.MkdirAll(filepath.Join(proj, uninit), 0o755); err != nil {
		t.Fatal(err)
	}

	// pruneRepos must never hand the sweep a path that walks up to the project.
	for _, r := range pruneRepos(proj) {
		if filepath.Base(r) == uninit {
			t.Fatalf("pruneRepos must EXCLUDE the uninitialized submodule %q "+
				"(git -C on it walks up to the superproject), got %q", uninit, r)
		}
	}

	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "report"})
	if st != spec.StatusPass {
		t.Fatalf("report status: %s: %s", st, msg)
	}
	// Nothing in the report may be attributed to the uninitialized submodule: every
	// target the walk-up would surface belongs to the PROJECT, not to it.
	for _, line := range strings.Split(msg, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && (f[0] == "worktree" || f[0] == "branch") && f[1] == uninit {
			t.Fatalf("the report attributed a SUPERPROJECT target to the "+
				"uninitialized submodule %q:\n%s", uninit, line)
		}
	}
}

// TestGHPRsForBranch_Live exercises the real lookup (origin URL to repository, the gh
// REST call, the JSON decode) against opencharly/plugin-task. It runs live, or skips
// visibly when `gh` is not authenticated — never a fake of the boundary.
func TestGHPRsForBranch_Live(t *testing.T) {
	if _, err := exec.LookPath("gh"); err != nil {
		t.Skip("gh not on PATH — skipping the live PR-state boundary test")
	}
	if err := exec.Command("gh", "auth", "status").Run(); err != nil {
		t.Skip("gh not authenticated — skipping the live PR-state boundary test")
	}
	// The module lives inside the plugin-task repo; resolve the repo root.
	root, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Skipf("not in a git checkout: %v", err)
	}
	repoRoot := strings.TrimSpace(string(root))
	url, err := exec.Command("git", "-C", repoRoot, "config", "--get", "remote.origin.url").Output()
	if err != nil || !strings.Contains(string(url), "github.com/opencharly/plugin-task") {
		t.Skipf("not the plugin-task checkout (origin=%q)", strings.TrimSpace(string(url)))
	}
	// PR #3 (feat/generic-maintenance-verbs) is merged in this repo: the real service
	// must return it for its head branch.
	got, err := ghPRsForBranch(repoRoot, "feat/generic-maintenance-verbs")
	if err != nil {
		t.Fatalf("ghPRsForBranch: %v", err)
	}
	if len(got) == 0 || got[0].Number != 3 || got[0].MergedAt == nil || got[0].Head.SHA == "" {
		t.Fatalf("unexpected pull requests: %+v", got)
	}
}

// prFixture is one closed pull request, merged or not.
func prFixture(number int, merged bool, headSHA string) prInfo {
	p := prInfo{Number: number, State: "closed"}
	p.Head.SHA = headSHA
	if merged {
		at := "2026-01-01T00:00:00Z"
		p.MergedAt = &at
	}
	return p
}

// stubPRSource replaces the GitHub lookup for one test.
func stubPRSource(t *testing.T, f func(repoDir, branch string) ([]prInfo, error)) {
	t.Helper()
	old := ghPRSource
	ghPRSource = f
	t.Cleanup(func() { ghPRSource = old })
}

// TestNormalizeGitHubSlug covers the remote-URL -> owner/repo translation.
func TestNormalizeGitHubSlug(t *testing.T) {
	cases := map[string]string{
		"https://github.com/opencharly/plugin-task.git": "opencharly/plugin-task",
		"https://github.com/opencharly/plugin-task":     "opencharly/plugin-task",
		"git@github.com:opencharly/plugin-task.git":     "opencharly/plugin-task",
		"https://example.invalid/foo/bar.git":           "",
		"":                                              "",
	}
	for in, want := range cases {
		if got := normalizeGitHubSlug(in); got != want {
			t.Errorf("normalizeGitHubSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestPrune_SlugScopesToOneSession proves a slug confines the sweep to that
// session's work: its worktree under .worktrees/<slug>/ and the branch it held are
// reaped, while every merged worktree and branch OUTSIDE the slug — another
// session's, here aa-merged's feat/merged in the root and dd-sub's feat/sub-merged
// in the submodule, and the orphan feat/squashed — is left exactly as it was.
func TestPrune_SlugScopesToOneSession(t *testing.T) {
	proj := newPruneProject(t)
	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune", "slug": "dd-sub"})
	if st != spec.StatusPass {
		t.Fatalf("prune status: %s: %s", st, msg)
	}
	if !strings.Contains(msg, "scope=slug dd-sub") {
		t.Fatalf("the report must name its scope:\n%s", msg)
	}
	if _, err := os.Stat(filepath.Join(proj, ".worktrees", "dd-sub", "sub", ".git")); err == nil {
		t.Fatalf("the slug's own merged worktree was not removed:\n%s", msg)
	}
	if _, ok := pruneGitMay(filepath.Join(proj, "sub"), "rev-parse", "-q", "--verify", "refs/heads/feat/sub-merged"); ok {
		t.Fatalf("the branch the slug's worktree held was not deleted:\n%s", msg)
	}
	if _, err := os.Stat(filepath.Join(proj, ".worktrees", "aa-merged", "proj", ".git")); err != nil {
		t.Fatalf("another session's merged worktree was removed: %v\n%s", err, msg)
	}
	for _, b := range []string{"feat/merged", "feat/squashed"} {
		if _, ok := pruneGitMay(proj, "rev-parse", "-q", "--verify", "refs/heads/"+b); !ok {
			t.Fatalf("branch %s is outside the slug and was deleted:\n%s", b, msg)
		}
	}
}

// TestPrune_SlugReapsItsOwnOrphanBranch proves a slug's own feat/<slug> branch is
// reaped when it is merged and no worktree holds it, while other merged orphans stay.
func TestPrune_SlugReapsItsOwnOrphanBranch(t *testing.T) {
	proj := newPruneProject(t)
	pruneGit(t, proj, "branch", "feat/ee-solo", "origin/main") // merged: on the merge target
	st, msg := runMaintenanceVerbIn(proj, "prune", map[string]any{"mode": "prune", "slug": "ee-solo"})
	if st != spec.StatusPass {
		t.Fatalf("prune status: %s: %s", st, msg)
	}
	if _, ok := pruneGitMay(proj, "rev-parse", "-q", "--verify", "refs/heads/feat/ee-solo"); ok {
		t.Fatalf("the slug's merged feat/ee-solo was not deleted:\n%s", msg)
	}
	if _, ok := pruneGitMay(proj, "rev-parse", "-q", "--verify", "refs/heads/feat/squashed"); !ok {
		t.Fatalf("feat/squashed is another slug's and was deleted:\n%s", msg)
	}
}

// TestPrune_EmptySlugIsTheWholeClone proves an empty slug — what a task passes for an unset
// SLUG param — sweeps exactly what an unset one does.
func TestPrune_EmptySlugIsTheWholeClone(t *testing.T) {
	unset := newPruneProject(t)
	_, want := runMaintenanceVerbIn(unset, "prune", map[string]any{"mode": "report"})
	empty := newPruneProject(t)
	st, got := runMaintenanceVerbIn(empty, "prune", map[string]any{"mode": "report", "slug": ""})
	if st != spec.StatusPass {
		t.Fatalf("an empty slug must be accepted: %s: %s", st, got)
	}
	if !strings.Contains(got, "scope=the whole clone") {
		t.Fatalf("an empty slug must scope to the whole clone:\n%s", got)
	}
	strip := func(s string) string { return strings.ReplaceAll(s, filepath.Dir(unset), filepath.Dir(empty)) }
	if strip(want) != got {
		t.Fatalf("an empty slug must report what an unset one does:\nunset:\n%s\nempty:\n%s", want, got)
	}
}
