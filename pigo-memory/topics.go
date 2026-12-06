package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

type memoryTopic struct {
	Name    string   `json:"name"`
	Summary string   `json:"summary"`
	Notes   []string `json:"notes"`
	Related []string `json:"related,omitempty"`
}

func topicPath(name string) string {
	return fmt.Sprintf("topic-%x.json", sha256.Sum256([]byte(strings.ToLower(name))))
}

func parseNoteIDs(text string, maxIDs int) ([]string, error) {
	ids := strings.Fields(text)
	return ids, validateNoteIDs(ids, maxIDs)
}

func validateNoteIDs(ids []string, maxIDs int) error {
	if len(ids) == 0 || len(ids) > maxIDs {
		return fmt.Errorf("provide between 1 and %d note IDs", maxIDs)
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !noteFile.MatchString(id+".json") || seen[id] {
			return errors.New("provide distinct, complete note IDs")
		}
		seen[id] = true
	}
	return nil
}

func readTopic(root *os.Root, path string) (memoryTopic, error) {
	var topic memoryTopic
	if err := readPrivateJSON(root, path, &topic); err != nil {
		return topic, err
	}
	if !normalize(&topic.Name, 60) || !normalize(&topic.Summary, 700) || topicPath(topic.Name) != path || len(topic.Related) > 6 {
		return topic, errors.New("invalid topic page")
	}
	if err := validateNoteIDs(topic.Notes, 8); err != nil {
		return topic, err
	}
	for i := range topic.Related {
		if !normalize(&topic.Related[i], 60) {
			return topic, errors.New("invalid related topic")
		}
	}
	return topic, nil
}

func organize(workspace string, topic memoryTopic) (string, error) {
	root, err := openMemory(workspace, false)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for _, id := range topic.Notes {
		if _, err := readNote(root, id+".json"); err != nil {
			return "", fmt.Errorf("cannot link note %s: %w", id, err)
		}
	}
	for _, related := range topic.Related {
		if strings.EqualFold(topic.Name, related) {
			return "", errors.New("a topic cannot link to itself")
		}
		if _, err := readTopic(root, topicPath(related)); err != nil {
			return "", fmt.Errorf("cannot link topic %q: %w", related, err)
		}
	}
	data, err := json.Marshal(topic)
	if err != nil {
		return "", err
	}
	if err := writeFile(root, topicPath(topic.Name), data, true); err != nil {
		return "", err
	}
	return "Saved topic: " + topic.Name, nil
}

func showTopics(workspace, name string) (string, error) {
	root, err := openMemory(workspace, false)
	if errors.Is(err, os.ErrNotExist) {
		return "No project topics yet.", nil
	}
	if err != nil {
		return "", err
	}
	defer root.Close()
	if name != "" {
		topic, err := readTopic(root, topicPath(name))
		if errors.Is(err, os.ErrNotExist) {
			return "No such topic: " + name, nil
		}
		if err != nil {
			return "", err
		}
		output := fmt.Sprintf("Topic: %s\nSummary: %s\nSource note IDs:\n%s", topic.Name, topic.Summary, strings.Join(topic.Notes, "\n"))
		if len(topic.Related) > 0 {
			output += "\nRelated topics: " + strings.Join(topic.Related, ", ")
		}
		return output, nil
	}
	entries, err := memoryEntries(root)
	if err != nil {
		return "", err
	}
	names := make([]string, 0, 20)
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "topic-") {
			continue
		}
		if topic, err := readTopic(root, entry.Name()); err == nil {
			names = append(names, topic.Name)
		}
	}
	if len(names) == 0 {
		return "No project topics yet.", nil
	}
	slices.Sort(names)
	return fmt.Sprintf("Project topics (%d total):\n%s", len(names), strings.Join(names[:min(20, len(names))], "\n")), nil
}
