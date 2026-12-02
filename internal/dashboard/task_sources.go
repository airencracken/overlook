// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type TaskSource struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Format string   `json:"format"`
	Path   string   `json:"path"`
	Users  []string `json:"users"`
}

const maxTaskFile = 512 << 10

func readPrivateTaskFile(path string, max int) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0027 != 0 || info.Size() > int64(max) {
		return nil, errors.New("task files must be regular and private")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) || opened.Mode().Perm()&0027 != 0 {
		return nil, errors.New("task file changed while opening")
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > max {
		return nil, errors.New("task file exceeds its size limit")
	}
	return raw, nil
}

func ReadTaskSources(path string) ([]TaskSource, error) {
	if path == "" {
		return nil, nil
	}
	data, err := readPrivateTaskFile(path, 32<<10)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var sources []TaskSource
	if err := dec.Decode(&sources); err != nil || sources == nil || len(sources) > 32 || dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("provide a list of up to 32 task sources")
	}
	ids := map[string]bool{}
	for i, source := range sources {
		if !idPattern.MatchString(source.ID) || ids[source.ID] || !textOK(source.Name, 64, false, false) ||
			!filepath.IsAbs(source.Path) || source.Format != "taskwarrior" && source.Format != "todo.txt" ||
			len(source.Users) == 0 || len(source.Users) > 128 || slices.ContainsFunc(source.Users, func(name string) bool { return !ValidUsername(name) }) {
			return nil, fmt.Errorf("invalid task source at position %d", i+1)
		}
		ids[source.ID] = true
	}
	return sources, nil
}

type externalTask struct {
	Text     string `json:"text"`
	Project  string `json:"project,omitempty"`
	Priority string `json:"priority,omitempty"`
	Due      string `json:"due,omitempty"`
}

func taskwarriorList(raw []byte, now time.Time) ([]externalTask, error) {
	var rows []struct{ Description, Status, Project, Priority, Due, Wait string }
	if err := json.Unmarshal(raw, &rows); err != nil || rows == nil {
		return nil, errors.New("expected a Taskwarrior JSON array")
	}
	out := make([]externalTask, 0)
	for _, row := range rows {
		if row.Status != "pending" {
			continue
		}
		const stamp = "20060102T150405Z"
		if wait, err := time.Parse(stamp, row.Wait); err == nil && wait.After(now) {
			continue
		}
		text := strings.TrimSpace(row.Description)
		if !textOK(text, 320, false, false) {
			continue
		}
		item := externalTask{Text: text}
		if textOK(row.Project, 80, false, false) {
			item.Project = row.Project
		}
		if slices.Contains([]string{"H", "M", "L"}, row.Priority) {
			item.Priority = row.Priority
		}
		if due, err := time.Parse(stamp, row.Due); err == nil {
			item.Due = due.Format(time.RFC3339)
		}
		out = append(out, item)
	}
	return out, nil
}

func todoTextList(raw []byte) []externalTask {
	out := make([]externalTask, 0)
	for line := range strings.SplitSeq(string(raw), "\n") {
		text := strings.TrimSpace(line)
		if !textOK(text, 320, false, false) || strings.HasPrefix(text, "x ") {
			continue
		}
		item := externalTask{}
		if len(text) >= 4 && text[0] == '(' && text[1] >= 'A' && text[1] <= 'Z' && text[2:4] == ") " {
			item.Priority, text = text[1:2], text[4:]
		}
		words := strings.Fields(text)
		kept := words[:0]
		for _, word := range words {
			if date, ok := strings.CutPrefix(word, "due:"); ok {
				if _, err := time.Parse(time.DateOnly, date); err == nil {
					item.Due = date
					continue
				}
			}
			kept = append(kept, word)
		}
		item.Text = strings.Join(kept, " ")
		if item.Text != "" {
			out = append(out, item)
		}
	}
	return out
}

func (source TaskSource) tasks() ([]externalTask, error) {
	raw, err := readPrivateTaskFile(source.Path, maxTaskFile)
	if err != nil {
		return nil, err
	}
	var tasks []externalTask
	switch source.Format {
	case "todo.txt":
		tasks = todoTextList(raw)
	case "taskwarrior":
		tasks, err = taskwarriorList(raw, time.Now())
		if err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("unknown task source format")
	}
	slices.SortStableFunc(tasks, func(a, b externalTask) int {
		if a.Due == "" && b.Due != "" {
			return 1
		}
		if b.Due == "" && a.Due != "" {
			return -1
		}
		return cmp.Compare(a.Due, b.Due)
	})
	return tasks[:min(len(tasks), 40)], nil
}

func (s *site) allowedTaskSources(r *http.Request) []TaskSource {
	user := currentViewer(r).Name
	if user == "" && s.protected {
		user = "owner"
	}
	var sources []TaskSource
	for _, source := range s.taskSources {
		if user != "" && slices.Contains(source.Users, user) {
			sources = append(sources, source)
		}
	}
	return sources
}

func (s *site) taskSourceChoices(w http.ResponseWriter, r *http.Request) {
	type choice struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	choices := make([]choice, 0)
	for _, source := range s.allowedTaskSources(r) {
		choices = append(choices, choice{source.ID, source.Name})
	}
	sendJSON(w, http.StatusOK, choices)
}

func (s *site) taskList(w http.ResponseWriter, r *http.Request) {
	widget, exists := findWidget(currentViewer(r).Store.Snapshot(), r.PathValue("id"), "task-list")
	if exists {
		for _, source := range s.allowedTaskSources(r) {
			if source.ID != widget.Provider {
				continue
			}
			tasks, err := source.tasks()
			if err != nil {
				sendJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "The task export is unavailable. Try refreshing after it updates."})
				return
			}
			sendJSON(w, http.StatusOK, tasks)
			return
		}
	}
	sendJSON(w, http.StatusNotFound, map[string]string{"error": "This task list’s source is unavailable."})
}
