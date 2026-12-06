package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const reviewInstructions = `Review these completed project turns together with earlier saved notes. Look for reusable facts or decisions, conflicts or stale notes, and recurring themes worth organizing. Prefer user confirmations and tool status over unverified assistant claims. Return only a JSON object with a findings array of up to three items. Each item contains kind (note, correction, or topic), text (one concise proposed change), evidence (one or two exact entry IDs from the input turns), and note_id only for a correction to an existing note. An existing note alone is not new evidence. If nothing warrants a change, return {"findings":[]}.`

const reviewInterval = 3

var reviewFilename = regexp.MustCompile(`^review-[A-Z2-7]{26}-[A-Z2-7]{26}\.json$`)
var scopeHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

type reviewEntry struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type reviewTurn struct {
	EndID   string        `json:"end_id"`
	Entries []reviewEntry `json:"entries"`
}

type reviewInput struct {
	Workspace  string       `json:"workspace"`
	SessionID  string       `json:"session_id"`
	Turns      []reviewTurn `json:"turns"`
	ReviewPath string       `json:"review_path"`
}

type reviewPlan struct {
	Instructions string `json:"instructions,omitempty"`
	Input        string `json:"input,omitempty"`
}

type reviewJob struct {
	path     string
	filename string
	session  string
	anchor   string
	entries  map[string]bool
	notes    map[string]bool
}

type reviewFinding struct {
	Kind     string   `json:"kind"`
	Text     string   `json:"text"`
	Evidence []string `json:"evidence"`
	NoteID   string   `json:"note_id,omitempty"`
}

type reviewDraft struct {
	Session  string          `json:"session_id"`
	Anchor   string          `json:"anchor"`
	Created  time.Time       `json:"created_at"`
	Findings []reviewFinding `json:"findings,omitempty"`
}

func openReviews(path string, create bool) (*os.Root, error) {
	base := filepath.Dir(path)
	parent := filepath.Dir(base)
	if !filepath.IsAbs(path) || !scopeHash.MatchString(filepath.Base(path)) || filepath.Base(base) != extensionID || filepath.Base(parent) != "extension-reviews" {
		return nil, errors.New("Pigo did not provide a review directory; install and enable the extension in a compatible Pigo")
	}
	root, err := os.OpenRoot(filepath.Dir(parent))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	relative := "extension-reviews"
	for _, name := range []string{relative, filepath.Join(relative, extensionID), filepath.Join(relative, extensionID, filepath.Base(path))} {
		if create {
			if err := root.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return nil, err
			}
		}
		info, err := root.Lstat(name)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("review directories must have private access")
		}
		relative = name
	}
	return root.OpenRoot(relative)
}

func planReview(input reviewInput) (*reviewJob, reviewPlan, error) {
	if !filepath.IsAbs(input.Workspace) || !sessionIDPattern.MatchString(input.SessionID) || len(input.Turns) > 6 {
		return nil, reviewPlan{}, errors.New("invalid review input")
	}
	if len(input.Turns) < reviewInterval {
		return nil, reviewPlan{}, nil
	}
	job := &reviewJob{path: input.ReviewPath, session: input.SessionID, entries: map[string]bool{}, notes: map[string]bool{}}
	for _, turn := range input.Turns {
		if !sessionIDPattern.MatchString(turn.EndID) || len(turn.Entries) == 0 || len(turn.Entries) > 4 {
			return nil, reviewPlan{}, errors.New("invalid reviewed turn")
		}
		for _, entry := range turn.Entries {
			if !sessionIDPattern.MatchString(entry.ID) || len(entry.Text) > 403 {
				return nil, reviewPlan{}, errors.New("invalid review entry")
			}
			job.entries[entry.ID] = true
		}
	}
	root, err := openReviews(job.path, false)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, reviewPlan{}, err
	}
	if root != nil {
		defer root.Close()
		for _, turn := range input.Turns[len(input.Turns)-reviewInterval:] {
			name := "review-" + input.SessionID + "-" + turn.EndID + ".json"
			if _, err := root.Lstat(name); err == nil {
				return nil, reviewPlan{}, nil
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, reviewPlan{}, err
			}
		}
	}
	job.anchor = input.Turns[len(input.Turns)-1].EndID
	job.filename = "review-" + job.session + "-" + job.anchor + ".json"
	notes := reviewNotes(input.Workspace, job.notes)
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(map[string]any{"completed_turns": input.Turns, "saved_notes": notes}); err != nil {
		return nil, reviewPlan{}, err
	}
	if body.Len() > 20<<10 {
		return nil, reviewPlan{}, errors.New("review evidence exceeds the model input limit")
	}
	return job, reviewPlan{reviewInstructions, body.String()}, nil
}

func reviewNotes(workspace string, allowed map[string]bool) []string {
	root, err := openMemory(workspace, false)
	if err != nil {
		return nil
	}
	defer root.Close()
	entries, err := memoryEntries(root)
	if err != nil {
		return nil
	}
	var notes []string
	remaining := 2600
	for _, entry := range entries {
		if !noteFile.MatchString(entry.Name()) {
			continue
		}
		if note, err := readNote(root, entry.Name()); err == nil {
			id := strings.TrimSuffix(entry.Name(), ".json")
			text := noteReference(id, note)
			if len(text) <= remaining {
				remaining -= len(text)
				allowed[id] = true
				notes = append(notes, text)
			}
		}
		if len(notes) == 4 {
			break
		}
	}
	return notes
}

func finishReview(job *reviewJob, text string) error {
	var result struct {
		Findings []reviewFinding `json:"findings"`
	}
	draft := reviewDraft{Session: job.session, Anchor: job.anchor, Created: time.Now().UTC()}
	text = strings.TrimSpace(text)
	if fenced, ok := strings.CutPrefix(text, "```json\n"); ok {
		text = strings.TrimSuffix(fenced, "```")
	}
	if err := json.Unmarshal([]byte(text), &result); err == nil {
		for _, finding := range result.Findings[:min(3, len(result.Findings))] {
			switch finding.Kind {
			case "note", "topic":
				if finding.NoteID != "" {
					continue
				}
			case "correction":
				if !job.notes[finding.NoteID] {
					continue
				}
			default:
				continue
			}
			if !normalize(&finding.Text, 300) || len(finding.Evidence) == 0 || len(finding.Evidence) > 2 ||
				slices.ContainsFunc(finding.Evidence, func(id string) bool { return !job.entries[id] }) {
				continue
			}
			draft.Findings = append(draft.Findings, finding)
		}
	}
	root, err := openReviews(job.path, true)
	if err != nil {
		return err
	}
	defer root.Close()
	data, err := json.Marshal(draft)
	if err != nil {
		return err
	}
	err = writeFile(root, job.filename, data, false)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}

func listReviews(path string, limit int) (string, error) {
	root, err := openReviews(path, false)
	if errors.Is(err, os.ErrNotExist) {
		return "No background review proposals yet.", nil
	}
	if err != nil {
		return "", err
	}
	defer root.Close()
	entries, err := memoryEntries(root)
	if err != nil {
		return "", err
	}
	var drafts []reviewDraft
	reviewed := 0
	for _, entry := range entries {
		if !reviewFilename.MatchString(entry.Name()) {
			continue
		}
		var draft reviewDraft
		if err := readPrivateJSON(root, entry.Name(), &draft); err == nil {
			reviewed++
			if len(draft.Findings) > 0 {
				drafts = append(drafts, draft)
			}
		}
	}
	slices.SortFunc(drafts, func(a, b reviewDraft) int { return b.Created.Compare(a.Created) })
	var output strings.Builder
	for _, draft := range drafts[:min(limit, len(drafts))] {
		for _, finding := range draft.Findings {
			fmt.Fprintf(&output, "\n%s: %s\nSession: %s\nEvidence IDs: %s\n", finding.Kind, finding.Text, draft.Session, strings.Join(finding.Evidence, ", "))
			if finding.NoteID != "" {
				fmt.Fprintf(&output, "Existing note ID: %s\n", finding.NoteID)
			}
		}
	}
	if output.Len() == 0 {
		return fmt.Sprintf("No background review proposals. Completed reviews: %d.", reviewed), nil
	}
	return strings.TrimSpace(output.String()), nil
}
