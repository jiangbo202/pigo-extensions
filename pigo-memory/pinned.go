package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

const pinnedFile = "pinned.json"
const maxPinnedBytes = 1850

func noteReference(id string, note memoryNote) string {
	return fmt.Sprintf("- %s\n  Source: %s\n  Note ID: %s\n", note.Note, note.Source, id)
}

func setPinned(workspace string, ids []string) (string, error) {
	root, err := openMemory(workspace, false)
	if errors.Is(err, os.ErrNotExist) && len(ids) == 0 {
		return "No startup notes selected.", nil
	}
	if err != nil {
		return "", err
	}
	defer root.Close()
	bytes := 0
	for _, id := range ids {
		note, err := readNote(root, id+".json")
		if err != nil {
			return "", fmt.Errorf("cannot select note %s: %w", id, err)
		}
		bytes += len(noteReference(id, note))
	}
	if bytes > maxPinnedBytes {
		return "", errors.New("startup notes exceed 1850 bytes; select fewer or shorter notes")
	}
	data, err := json.Marshal(ids)
	if err != nil {
		return "", err
	}
	if err := writeFile(root, pinnedFile, data, true); err != nil {
		return "", err
	}
	return fmt.Sprintf("Selected %d project note(s) for startup context in trusted workspaces.", len(ids)), nil
}

func projectReference(workspace string) (string, error) {
	root, err := openMemory(workspace, false)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer root.Close()
	var ids []string
	if err := readPrivateJSON(root, pinnedFile, &ids); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	if len(ids) == 0 {
		return "", nil
	}
	if err := validateNoteIDs(ids, 3); err != nil {
		return "", err
	}
	var output strings.Builder
	for _, id := range ids {
		note, err := readNote(root, id+".json")
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		text := noteReference(id, note)
		if output.Len()+len(text) <= maxPinnedBytes {
			output.WriteString(text)
		}
	}
	return output.String(), nil
}
