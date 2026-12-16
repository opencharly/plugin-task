package task

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/opencharly/plugin-task/candy/plugin-task/params"
	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/spec"
)

// TestLoadTaskSet_HopReusesTheLoadedProject is the opencharly/plugin-task#92 gate: a
// `task:` hop inside a running task re-enters the plugin in the same process, and it
// must run against the project the command already loaded instead of loading the
// whole project again. projectLoader stands in for the real loaderkit loader and
// counts its calls: two loads for one project directory are ONE loader call, while a
// different directory still loads on its own.
func TestLoadTaskSet_HopReusesTheLoadedProject(t *testing.T) {
	origLoader := projectLoader
	defer func() { projectLoader = origLoader }()
	origCwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origCwd) }()
	loadedTaskSetsMu.Lock()
	origSets := loadedTaskSets
	loadedTaskSets = map[string]*taskSet{}
	loadedTaskSetsMu.Unlock()
	defer func() {
		loadedTaskSetsMu.Lock()
		loadedTaskSets = origSets
		loadedTaskSetsMu.Unlock()
	}()

	calls := 0
	projectLoader = func(context.Context, *sdk.Executor, string) (*spec.UnifiedFile, bool, error) {
		calls++
		body, merr := json.Marshal(params.Task{
			Description: "the loaded task",
			Plan:        []spec.Step{{Check: "ok", Op: spec.Op{Command: "true"}}},
		})
		if merr != nil {
			return nil, false, merr
		}
		return &spec.UnifiedFile{PluginKinds: map[string]map[string]json.RawMessage{
			"task": {"loaded": body},
		}}, true, nil
	}

	dir1, dir2 := t.TempDir(), t.TempDir()
	ex := &sdk.Executor{}
	if err := os.Chdir(dir1); err != nil {
		t.Fatal(err)
	}
	first, err := loadTaskSet(context.Background(), ex)
	if err != nil {
		t.Fatalf("first load: %v", err)
	}
	if calls != 1 {
		t.Fatalf("first load: loader calls = %d, want 1", calls)
	}
	if _, ok := first.tasks["loaded"]; !ok {
		t.Fatalf("first load: task %q missing: %v", "loaded", first.tasks)
	}

	// The hop: same process, same project directory.
	hop, err := loadTaskSet(context.Background(), ex)
	if err != nil {
		t.Fatalf("hop load: %v", err)
	}
	if calls != 1 {
		t.Fatalf("a task hop reloaded the project: loader calls = %d, want 1", calls)
	}
	if hop != first {
		t.Fatal("a task hop must run against the loaded task set")
	}

	// A task with `dir:` runs in a subdirectory of the loaded project: its hop still
	// reuses the loaded project.
	sub := filepath.Join(dir1, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(sub); err != nil {
		t.Fatal(err)
	}
	if hopSub, err := loadTaskSet(context.Background(), ex); err != nil {
		t.Fatalf("subdirectory hop load: %v", err)
	} else if hopSub != first {
		t.Fatal("a hop from a task subdirectory must run against the loaded task set")
	}
	if calls != 1 {
		t.Fatalf("a hop from a task subdirectory reloaded the project: loader calls = %d, want 1", calls)
	}

	// A different directory is a different project: it loads on its own.
	if err := os.Chdir(dir2); err != nil {
		t.Fatal(err)
	}
	if _, err := loadTaskSet(context.Background(), ex); err != nil {
		t.Fatalf("second project load: %v", err)
	}
	if calls != 2 {
		t.Fatalf("a different project directory must load on its own: loader calls = %d, want 2", calls)
	}
}

// TestLoadTaskSet_FailedLoadIsNotCached proves a failed project load is retried by the
// next call: the cache holds only a successfully loaded set.
func TestLoadTaskSet_FailedLoadIsNotCached(t *testing.T) {
	origLoader := projectLoader
	defer func() { projectLoader = origLoader }()
	origCwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origCwd) }()
	loadedTaskSetsMu.Lock()
	origSets := loadedTaskSets
	loadedTaskSets = map[string]*taskSet{}
	loadedTaskSetsMu.Unlock()
	defer func() {
		loadedTaskSetsMu.Lock()
		loadedTaskSets = origSets
		loadedTaskSetsMu.Unlock()
	}()

	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	calls := 0
	projectLoader = func(context.Context, *sdk.Executor, string) (*spec.UnifiedFile, bool, error) {
		calls++
		if calls == 1 {
			return nil, false, os.ErrPermission
		}
		return &spec.UnifiedFile{}, true, nil
	}
	ex := &sdk.Executor{}
	if _, err := loadTaskSet(context.Background(), ex); err == nil {
		t.Fatal("the first load must return the loader error")
	}
	if _, err := loadTaskSet(context.Background(), ex); err != nil {
		t.Fatalf("the retry after a failed load must succeed, got %v", err)
	}
	if calls != 2 {
		t.Fatalf("loader calls = %d, want 2 (a failed load is not cached)", calls)
	}
}
