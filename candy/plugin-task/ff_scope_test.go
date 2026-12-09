package task

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// The `scope` field: an empty scope is the LOCAL SYNC (every declared pin moves); a
// non-empty scope is the ADOPTION pass a repinning PR carries (only the named pins
// move, and an unknown name is a FAILURE rather than a silent skip). These tests pin
// both directions, plus the pin_map edge rule: an edge in scope needs its pinned_from
// source in the same scope.

func mustGitIn(t *testing.T, dir string, args ...string) string {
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

func initAndCommit(t *testing.T, dir, name, content, msg string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGitIn(t, dir, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(dir, name), content)
	mustGitIn(t, dir, "add", name)
	mustGitIn(t, dir, "commit", "-qm", msg)
	return mustGitIn(t, dir, "rev-parse", "HEAD")
}

// twoLeafUmbrella builds a superproject with two real submodules (each at its
// origin/main tip). The tests then pin both one commit behind and land the
// checkouts, which is the state ff advances from.
func twoLeafUmbrella(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	mustGitIn(t, base, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(base, "seed"), "x")
	mustGitIn(t, base, "add", "seed")
	mustGitIn(t, base, "commit", "-qm", "base")

	mkLeaf := func(name string) string {
		repo := filepath.Join(base, name)
		initAndCommit(t, repo, "f.txt", "old", "old")
		writeFile(t, filepath.Join(repo, "f.txt"), "new")
		mustGitIn(t, repo, "add", "f.txt")
		mustGitIn(t, repo, "commit", "-qm", "new")
		return repo
	}
	leafA := mkLeaf("leafA")
	leafB := mkLeaf("leafB")

	umb := filepath.Join(base, "umb")
	initAndCommit(t, umb, "u.txt", "u", "u")
	mustGitIn(t, umb, "-c", "protocol.file.allow=always", "submodule", "add", "-q", leafA, "leafA")
	mustGitIn(t, umb, "-c", "protocol.file.allow=always", "submodule", "add", "-q", leafB, "leafB")
	mustGitIn(t, umb, "config", "-f", ".gitmodules", "submodule.leafA.branch", "main")
	mustGitIn(t, umb, "config", "-f", ".gitmodules", "submodule.leafB.branch", "main")
	mustGitIn(t, umb, "add", ".gitmodules")
	mustGitIn(t, umb, "commit", "-qm", "leaves")
	return umb
}

// pinBothBehind pins leafA and leafB one commit behind their origin tips and lands
// the checkouts at the old commits.
func pinBothBehind(t *testing.T, umb string) (leafA, leafB, oldA, oldB, newA, newB string) {
	t.Helper()
	leafA = filepath.Join(umb, "leafA")
	leafB = filepath.Join(umb, "leafB")
	oldA = mustGitIn(t, leafA, "rev-parse", "HEAD~1")
	oldB = mustGitIn(t, leafB, "rev-parse", "HEAD~1")
	mustGitIn(t, umb, "update-index", "--add", "--cacheinfo", "160000,"+oldA+",leafA")
	mustGitIn(t, umb, "update-index", "--add", "--cacheinfo", "160000,"+oldB+",leafB")
	mustGitIn(t, umb, "commit", "-qm", "behind")
	mustGitIn(t, umb, "-c", "protocol.file.allow=always", "submodule", "update", "--init", "leafA", "leafB")
	newA = mustGitIn(t, leafA, "rev-parse", "main")
	newB = mustGitIn(t, leafB, "rev-parse", "main")
	return
}

// TestGitSubmodules_FFScopeMovesOnlySelected proves the adoption pass: with
// scope="leafA", leafA advances and leafB is untouched (index and checkout).
func TestGitSubmodules_FFScopeMovesOnlySelected(t *testing.T) {
	umb := twoLeafUmbrella(t)
	leafA, leafB, _, oldB, newA, _ := pinBothBehind(t, umb)

	st, msg := runMaintenanceVerbIn(umb, "git-submodules", map[string]any{
		"mode": "ff", "scope": "leafA",
	})
	if st != spec.StatusPass {
		t.Fatalf("scoped ff: %s: %s", st, msg)
	}
	if got := gitlink(umb, "leafA"); got != newA {
		t.Fatalf("leafA pin = %s, want the scoped advance %s", got, newA)
	}
	if got := gitlink(umb, "leafB"); got != oldB {
		t.Fatalf("leafB pin MOVED to %s; a scoped pass must leave it at %s", got, oldB)
	}
	if got := mustGitIn(t, leafA, "rev-parse", "HEAD"); got != newA {
		t.Fatalf("leafA checkout = %s, want %s", got, newA)
	}
	if got := mustGitIn(t, leafB, "rev-parse", "HEAD"); got != oldB {
		t.Fatalf("leafB checkout = %s; a scoped pass must leave it at %s", got, oldB)
	}
}

// TestGitSubmodules_FFScopeEmptyMovesEveryPin is the complement: no scope is the
// LOCAL SYNC, and every declared pin advances.
func TestGitSubmodules_FFScopeEmptyMovesEveryPin(t *testing.T) {
	umb := twoLeafUmbrella(t)
	_, _, _, _, newA, newB := pinBothBehind(t, umb)

	st, msg := runMaintenanceVerbIn(umb, "git-submodules", map[string]any{"mode": "ff"})
	if st != spec.StatusPass {
		t.Fatalf("unscoped ff: %s: %s", st, msg)
	}
	if got := gitlink(umb, "leafA"); got != newA {
		t.Fatalf("leafA pin = %s, want %s", got, newA)
	}
	if got := gitlink(umb, "leafB"); got != newB {
		t.Fatalf("leafB pin = %s, want %s", got, newB)
	}
}

// TestGitSubmodules_FFScopeRefusesUnknownPath proves a name that is not a declared
// submodule is a FAILURE, never a silent skip, and that it moves nothing.
func TestGitSubmodules_FFScopeRefusesUnknownPath(t *testing.T) {
	umb := twoLeafUmbrella(t)
	pinBothBehind(t, umb)
	beforeA := gitlink(umb, "leafA")

	st, msg := runMaintenanceVerbIn(umb, "git-submodules", map[string]any{
		"mode": "ff", "scope": "leafA,not-a-submodule",
	})
	if st != spec.StatusFail {
		t.Fatalf("an unknown path must FAIL; got %s: %s", st, msg)
	}
	for _, want := range []string{"scope names", "not-a-submodule", ".gitmodules"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("the refusal must name %q: %s", want, msg)
		}
	}
	if got := gitlink(umb, "leafA"); got != beforeA {
		t.Fatalf("a refused scope must move nothing; leafA moved %s -> %s", beforeA, got)
	}
}

// scopeEdgeUmbrella reproduces the FFOrder fixture: a source repo `src` whose `inner`
// gitlink advances from A to B, and an umbrella with src + target (the edge
// target -> src:inner), pinned stale.
func scopeEdgeUmbrella(t *testing.T) (umb, B, L2 string) {
	t.Helper()
	base := t.TempDir()
	mustGitIn(t, base, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(base, "seed"), "x")
	mustGitIn(t, base, "add", "seed")
	mustGitIn(t, base, "commit", "-qm", "base")

	stageGitlink := func(dir, path, sha, msg string) {
		t.Helper()
		cmd := exec.Command("git", "-C", dir, "update-index", "--add", "--cacheinfo", "160000,"+sha+","+path)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("update-index in %s: %v\n%s", dir, err, out)
		}
		mustGitIn(t, dir, "commit", "-qm", msg)
	}

	leaf := filepath.Join(base, "leaf")
	L1 := initAndCommit(t, leaf, "leaf.txt", "L1", "L1")
	writeFile(t, filepath.Join(leaf, "leaf.txt"), "L2")
	mustGitIn(t, leaf, "add", "leaf.txt")
	mustGitIn(t, leaf, "commit", "-qm", "L2")
	L2 = mustGitIn(t, leaf, "rev-parse", "HEAD")

	srcOrigin := filepath.Join(base, "src-origin")
	initAndCommit(t, srcOrigin, "x", "x", "x")
	writeFile(t, filepath.Join(srcOrigin, ".gitmodules"),
		"[submodule \"inner\"]\n\tpath = inner\n\turl = "+leaf+"\n\tbranch = main\n")
	mustGitIn(t, srcOrigin, "add", ".gitmodules")
	mustGitIn(t, srcOrigin, "commit", "-qm", "gitmodules")
	stageGitlink(srcOrigin, "inner", L1, "inner=L1")
	A := mustGitIn(t, srcOrigin, "rev-parse", "HEAD")
	stageGitlink(srcOrigin, "inner", L2, "inner=L2")
	B = mustGitIn(t, srcOrigin, "rev-parse", "HEAD")
	srcBare := filepath.Join(base, "src.git")
	mustGitIn(t, base, "clone", "-q", "--bare", srcOrigin, srcBare)

	umb = filepath.Join(base, "umb")
	initAndCommit(t, umb, "u.txt", "u", "u")
	mustGitIn(t, umb, "-c", "protocol.file.allow=always", "submodule", "add", "-q", srcBare, "src")
	mustGitIn(t, umb, "-c", "protocol.file.allow=always", "submodule", "add", "-q", leaf, "target")
	mustGitIn(t, umb, "config", "-f", ".gitmodules", "submodule.src.branch", "main")
	mustGitIn(t, umb, "config", "-f", ".gitmodules", "submodule.target.branch", "main")
	mustGitIn(t, umb, "add", ".gitmodules")
	mustGitIn(t, umb, "commit", "-qm", "branch=main")
	mustGitIn(t, umb, "update-index", "--add", "--cacheinfo", "160000,"+A+",src")
	mustGitIn(t, umb, "update-index", "--add", "--cacheinfo", "160000,"+L1+",target")
	mustGitIn(t, umb, "commit", "-qm", "stale pins")
	mustGitIn(t, umb, "-c", "protocol.file.allow=always", "submodule", "update", "--init", "src", "target")
	return umb, B, L2
}

// TestGitSubmodules_FFScopeEdgeRequiresSource proves an edge named without its
// pinned_from source is refused by name, and that naming both advances both.
func TestGitSubmodules_FFScopeEdgeRequiresSource(t *testing.T) {
	umb, B, L2 := scopeEdgeUmbrella(t)
	in := map[string]any{
		"mode": "ff", "pinned_from": "src", "pin_map": map[string]any{"target": "inner"},
		"scope": "target",
	}

	st, msg := runMaintenanceVerbIn(umb, "git-submodules", in)
	if st != spec.StatusFail {
		t.Fatalf("an edge without its source must FAIL; got %s: %s", st, msg)
	}
	for _, want := range []string{"src", "include it in `scope`"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("the refusal must name %q: %s", want, msg)
		}
	}

	in["scope"] = "src,target"
	st, msg = runMaintenanceVerbIn(umb, "git-submodules", in)
	if st != spec.StatusPass {
		t.Fatalf("source+edge scope: %s: %s", st, msg)
	}
	if got := gitlink(umb, "src"); got != B {
		t.Fatalf("src pin = %s, want %s", got, B)
	}
	if got := gitlink(umb, "target"); got != L2 {
		t.Fatalf("target pin = %s, want %s", got, L2)
	}
}
