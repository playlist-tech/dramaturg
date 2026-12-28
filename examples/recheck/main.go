package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/playlist-tech/dramaturg/internal/attachment"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/playbook"
)

type options struct{ held, current, casePath, archive, runner, playbook string }

func main() {
	var o options
	flag.StringVar(&o.held, "held", "", "earlier pending manifest")
	flag.StringVar(&o.current, "current", "", "latest pending manifest")
	flag.StringVar(&o.casePath, "case", "", "selected case beside the latest manifest")
	flag.StringVar(&o.archive, "archive", "", "private pilot directory")
	flag.StringVar(&o.runner, "runner", "", "trusted assessment command")
	flag.StringVar(&o.playbook, "playbook", "", "current playbook")
	flag.Parse()
	if flag.NArg() != 0 || o.held == "" || o.current == "" || o.casePath == "" || o.archive == "" || o.runner == "" {
		flag.Usage()
		os.Exit(2)
	}
	status, err := recheck(o)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(status)
}

type question struct {
	Scope    string `json:"scope"`
	ID       string `json:"case_id"`
	Revision string `json:"case_revision"`
	Kind     string `json:"decision_kind"`
	Asked    string `json:"asked_at"`
	Person   string `json:"asked_person_id"`
	File     string `json:"case_file"`
	Item     string `json:"item_id"`
	Flag     string `json:"flag_id"`
}

type holdWindow struct {
	Since   string `json:"since"`
	Revisit string `json:"revisit_at"`
}

type holdIdentity struct {
	question
	Hold *holdWindow `json:"hold"`
}

type entryState struct {
	question
	BlockerKey   string      `json:"blocker_key,omitempty"`
	BlockedItems *int        `json:"blocked_items,omitempty"`
	Hold         *holdWindow `json:"hold"`
	Holds        []struct {
		Since string `json:"since"`
		Until string `json:"until"`
	} `json:"holds,omitempty"`
}

type poll struct {
	AsOf    string       `json:"as_of"`
	Pending []entryState `json:"pending"`
}

//go:embed pending.schema.json
var manifestSchema []byte

func newer(a, b string) bool {
	cmp, err := format.CompareRFC3339(a, b)
	return err == nil && cmp > 0
}

func readInput(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular file")
	}
	return format.ReadBoundedFile(path)
}

func selectEntry(path, file string) (string, entryState, error) {
	data, err := readInput(path)
	if err != nil {
		return "", entryState{}, err
	}
	var p poll
	if err := format.DecodeDocument(data, manifestSchema, &p); err != nil {
		return "", entryState{}, err
	}
	var selected entryState
	seen := map[[3]string]bool{}
	names := map[string]bool{}
	for _, e := range p.Pending {
		key := [3]string{e.Scope, e.ID, e.Revision}
		if seen[key] || names[e.File] || newer(e.Asked, p.AsOf) || (e.BlockedItems != nil && *e.BlockedItems < 0) {
			return "", entryState{}, errors.New("ambiguous or future pending entry")
		}
		seen[key], names[e.File] = true, true
		if h := e.Hold; h != nil && (newer(h.Since, p.AsOf) || !newer(h.Revisit, p.AsOf)) {
			return "", entryState{}, errors.New("hold must be active at the snapshot time")
		}
		if e.File == file {
			selected = e
		}
	}
	return p.AsOf, selected, nil
}

func recheck(o options) (string, error) {
	if filepath.Dir(o.casePath) != filepath.Dir(o.current) {
		return "", errors.New("select a case beside the current manifest")
	}
	file := filepath.Base(o.casePath)
	before, old, err := selectEntry(o.held, file)
	if err != nil {
		return "", err
	}
	after, current, err := selectEntry(o.current, file)
	if err != nil {
		return "", err
	}
	if !newer(after, before) || newer(after, time.Now().UTC().Format(time.RFC3339Nano)) {
		return "", errors.New("expected a newer snapshot taken by now")
	}
	if old.Hold == nil || current.Hold != nil || old.Person == "" || old.question != current.question {
		return "skipped", nil
	}
	raw, err := readInput(o.casePath)
	if err != nil {
		return "", err
	}
	c, err := format.ParseCase(raw)
	if err != nil {
		return "", err
	}
	if c.Scope != current.Scope || c.ID != current.ID || c.Revision != current.Revision || c.DecisionKind != current.Kind || c.AskedAt != current.Asked {
		return "", errors.New("current case does not match the pending question")
	}
	key, err := json.Marshal(holdIdentity{question: old.question, Hold: old.Hold})
	if err != nil {
		return "", err
	}
	return o.assess(fmt.Sprintf("%x", sha256.Sum256(key)), current.Person, c, raw)
}

func (o options) assess(key, person string, c format.Case, raw []byte) (string, error) {
	dir := filepath.Join(o.archive, "refreshed")
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("expected a private refreshed directory")
	}
	stem := filepath.Join(dir, key)
	snapshot, advice := stem+".case.json", stem+".attachment.json"
	if _, err := os.Lstat(advice); err == nil {
		previous, err := attachment.Read(advice)
		if err != nil {
			return "", err
		}
		saved, err := format.ReadCaseFile(snapshot)
		if err != nil || previous.CheckCase(saved) != nil {
			return "", errors.New("invalid archived pair")
		}
		book, err := playbook.Load(o.playbook)
		if err != nil {
			return "", err
		}
		if err := previous.CheckCurrent(c, book, person); err != nil {
			return "", fmt.Errorf("saved recheck is stale: %w", err)
		}
		return "already recorded", nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	f, err := os.OpenFile(snapshot, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	_, writeErr := f.Write(raw)
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return "", errors.Join(err, os.Remove(snapshot))
	}
	args := []string{
		"assess", "--case", snapshot, "--bind-to", person, "--runner", o.runner,
		"--out", advice, "--record", filepath.Join(o.archive, "refresh-runs.jsonl"),
	}
	if o.playbook != "" {
		args = append(args, "--playbook", o.playbook)
	}
	cmd := exec.Command("dramaturg", args...)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if _, statErr := os.Lstat(advice); os.IsNotExist(statErr) {
			err = errors.Join(err, os.Remove(snapshot))
		}
		return "", err
	}
	return "reassessed", nil
}
