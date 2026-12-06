package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestTopicLinksAndPinnedReferencesKeepTheirSources(t *testing.T) {
	workspace := t.TempDir()
	text, source := "中文终端验收", "docs/验收.md"
	id := noteID(text, source)
	if _, err := remember(workspace, text, source, ""); err != nil {
		t.Fatal(err)
	}
	for _, topic := range []memoryTopic{
		{Name: "环境", Summary: "macOS", Notes: []string{id}},
		{Name: "终端", Summary: "用伪终端验证", Notes: []string{id}, Related: []string{"环境"}},
	} {
		if _, err := organize(workspace, topic); err != nil {
			t.Fatal(err)
		}
	}
	result, err := showTopics(workspace, "终端")
	if err != nil || !strings.Contains(result, id) || !strings.Contains(result, "Related topics: 环境") {
		t.Fatalf("missing topic links: %q (%v)", result, err)
	}
	if _, err := setPinned(workspace, []string{id}); err != nil {
		t.Fatal(err)
	}
	result, err = projectReference(workspace)
	if err != nil || !strings.Contains(result, source) || !strings.Contains(result, text) {
		t.Fatalf("missing startup reference and source: %q (%v)", result, err)
	}
	root, err := openMemory(workspace, false)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	note, err := readNote(root, id+".json")
	if err != nil {
		t.Fatal(err)
	}
	note.Note = "altered after selection"
	data, err := json.Marshal(note)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFile(root, id+".json", data, true); err != nil {
		t.Fatal(err)
	}
	if result, err := projectReference(workspace); err == nil || result != "" {
		t.Fatalf("startup accepted a changed source note: %q (%v)", result, err)
	}
}

func TestConcurrentRememberDoesNotOverwriteNotes(t *testing.T) {
	workspace := t.TempDir()
	source := "docs/测试 说明.md"
	notes := []string{"终端运行 go test", "终端运行 go vet", "终端运行 go test"}
	var writes sync.WaitGroup
	for _, note := range notes {
		writes.Go(func() {
			if _, err := remember(workspace, note, source, strings.Repeat("A", 26)); err != nil {
				t.Error(err)
			}
		})
	}
	writes.Wait()
	files, err := filepath.Glob(filepath.Join(workspace, ".pigo", "memory", "*.json"))
	if err != nil || len(files) != 2 {
		t.Fatalf("expected two stored notes, got %v (%v)", files, err)
	}
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("note was not stored privately: %v (%v)", info, err)
		}
	}
	result, err := recall(workspace, "终端 GO 测试", 3)
	if err != nil || !strings.Contains(result, "Source: "+source) ||
		!strings.Contains(result, "Session: "+strings.Repeat("A", 26)) || strings.Count(result, "Note ID:") != 2 {
		t.Fatalf("unexpected recall result: %q (%v)", result, err)
	}
	isolated := t.TempDir()
	if result, err := recall(isolated, "终端", 3); err != nil || result != "No project notes saved yet." {
		t.Fatalf("unexpected result for another workspace: %q (%v)", result, err)
	}
	if _, err := os.Stat(filepath.Join(isolated, ".pigo")); !os.IsNotExist(err) {
		t.Fatalf("recall should leave an empty workspace untouched, got %v", err)
	}
}

func TestRememberRejectsRedirectedMemoryDirectory(t *testing.T) {
	workspace, outside := t.TempDir(), t.TempDir()
	project := filepath.Join(workspace, ".pigo")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, "memory")); err != nil {
		t.Fatal(err)
	}
	if _, err := remember(workspace, "note", "source", ""); err == nil {
		t.Fatal("remember followed the memory directory symlink")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("redirected directory was modified: %v (%v)", entries, err)
	}
}
