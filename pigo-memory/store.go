package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

const maxNoteBytes = 8 << 10

var noteFile = regexp.MustCompile(`^[0-9a-f]{64}\.json$`)
var sessionIDPattern = regexp.MustCompile(`^[A-Z2-7]{26}$`)

type memoryNote struct {
	Note      string    `json:"note"`
	Source    string    `json:"source"`
	SessionID string    `json:"session_id,omitempty"`
	Created   time.Time `json:"created_at"`
}

func noteID(note, source string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(note+"\x00"+source)))
}

func openMemory(workspace string, create bool) (*os.Root, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, name := range []string{".pigo", ".pigo/memory"} {
		if create {
			if err := root.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return nil, err
			}
		}
		info, err := root.Lstat(name)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || (name == ".pigo/memory" && info.Mode().Perm()&0077 != 0) {
			return nil, fmt.Errorf("%s must be a directory with private access for the memory store", name)
		}
	}
	return root.OpenRoot(".pigo/memory")
}

func remember(workspace, note, source, sessionID string) (string, error) {
	root, err := openMemory(workspace, true)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if !sessionIDPattern.MatchString(sessionID) {
		sessionID = ""
	}
	created := time.Now().UTC()
	data, err := json.Marshal(memoryNote{Note: note, Source: source, SessionID: sessionID, Created: created})
	if err != nil {
		return "", err
	}
	if err := writeFile(root, ".gitignore", []byte("*\n"), false); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	id := noteID(note, source)
	if err := writeFile(root, id+".json", data, false); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
		existing, err := readNote(root, id+".json")
		if err != nil || existing.Note != note || existing.Source != source {
			return "", fmt.Errorf("existing memory note %s could not be verified", id)
		}
		return "Project note already saved. ID: " + id, nil
	}
	return "Saved project note. ID: " + id, nil
}

// Publish complete files atomically. A duplicate note keeps its original source metadata.
func writeFile(root *os.Root, name string, data []byte, replace bool) error {
	temporary := ".write-" + rand.Text()
	file, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temporary)
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if replace {
		return root.Rename(temporary, name)
	}
	return root.Link(temporary, name)
}

func readPrivateJSON(root *os.Root, name string, value any) error {
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > maxNoteBytes {
		return fmt.Errorf("invalid memory file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxNoteBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxNoteBytes || json.Unmarshal(data, value) != nil {
		return fmt.Errorf("invalid memory file")
	}
	return nil
}

func readNote(root *os.Root, name string) (memoryNote, error) {
	var note memoryNote
	if err := readPrivateJSON(root, name, &note); err != nil {
		return memoryNote{}, err
	}
	if note.Created.IsZero() ||
		!normalize(&note.Note, 800) || !normalize(&note.Source, 200) ||
		noteID(note.Note, note.Source)+".json" != name ||
		(note.SessionID != "" && !sessionIDPattern.MatchString(note.SessionID)) {
		return memoryNote{}, fmt.Errorf("invalid memory note")
	}
	return note, nil
}

func memoryEntries(root *os.Root) ([]os.DirEntry, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.ReadDir(-1)
}

func recall(workspace, query string, limit int) (string, error) {
	root, err := openMemory(workspace, false)
	if errors.Is(err, os.ErrNotExist) {
		return "No project notes saved yet.", nil
	}
	if err != nil {
		return "", err
	}
	defer root.Close()
	entries, err := memoryEntries(root)
	if err != nil {
		return "", err
	}
	type match struct {
		id string
		memoryNote
	}
	terms := strings.Fields(strings.ToLower(query))
	var matches []match
	skipped := 0
	for _, entry := range entries {
		name := entry.Name()
		if !noteFile.MatchString(name) {
			continue
		}
		note, err := readNote(root, name)
		if err != nil {
			skipped++
			continue
		}
		text := strings.ToLower(name + " " + note.Note + " " + note.Source)
		if !slices.ContainsFunc(terms, func(term string) bool { return !strings.Contains(text, term) }) {
			matches = append(matches, match{strings.TrimSuffix(name, ".json"), note})
		}
	}
	slices.SortFunc(matches, func(a, b match) int {
		if order := b.Created.Compare(a.Created); order != 0 {
			return order
		}
		return strings.Compare(a.id, b.id)
	})
	var output strings.Builder
	if len(matches) == 0 {
		output.WriteString("No matching project notes.")
	}
	for _, note := range matches[:min(limit, len(matches))] {
		fmt.Fprintf(&output, "\nNote ID: %s\nNote: %s\nSource: %s\n", note.id, note.Note, note.Source)
		if note.SessionID != "" {
			fmt.Fprintf(&output, "Session: %s\n", note.SessionID)
		}
	}
	if skipped > 0 {
		fmt.Fprintf(&output, "\nUnreadable notes skipped: %d\n", skipped)
	}
	return strings.TrimSpace(output.String()), nil
}
