package playbook

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
	"github.com/playlist-tech/dramaturg/schemas"
)

type entry struct {
	format.PlaybookEntry
	Status        string   `json:"status"`
	DecisionKinds []string `json:"decision_kinds,omitempty"`
}

type Book struct {
	byScope map[string][]entry
}

type Mode int

const (
	Historical Mode = iota
	Live
	Counterfactual
)

func Load(path string) (Book, error) {
	if path == "" {
		return Book{}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return Book{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, format.MaxDocumentBytes+1))
	if err != nil {
		return Book{}, err
	}
	return Parse(data)
}

func Parse(data []byte) (Book, error) {
	var file struct {
		Entries []entry `json:"entries"`
	}
	if err := format.DecodeDocument(data, schemas.PlaybookSchemaJSON, &file); err != nil {
		return Book{}, fmt.Errorf("playbook: %w", err)
	}
	book := Book{byScope: make(map[string][]entry)}
	seen := make(map[string]bool)
	for i, e := range file.Entries {
		if seen[e.ID] {
			return Book{}, fmt.Errorf("playbook entries[%d].id: duplicate id", i)
		}
		seen[e.ID] = true
		if e.Status == "approved" {
			book.byScope[e.Scope] = append(book.byScope[e.Scope], e)
		}
	}
	return book, nil
}

func (b Book) Apply(c format.Case, mode Mode) (format.Case, error) {
	candidates := b.byScope[c.Scope]
	if len(c.Playbook) == 0 && len(candidates) == 0 {
		return c, nil
	}
	ids := make(map[string]bool)
	for i, e := range c.Playbook {
		if e.Scope == "" || e.Scope != c.Scope {
			return format.Case{}, fmt.Errorf("playbook[%d]: scope must match the case", i)
		}
		if (e.ApprovedAt != "" || mode != Live) && !eligible(e.ApprovedAt, c.AskedAt, mode) {
			return format.Case{}, fmt.Errorf("playbook[%d]: inline entry needs an eligible approval time", i)
		}
		ids[e.ID] = true
	}
	c.Playbook = slices.Clone(c.Playbook)
	for _, e := range candidates {
		if len(e.DecisionKinds) > 0 && !slices.Contains(e.DecisionKinds, c.DecisionKind) {
			continue
		}
		if !eligible(e.ApprovedAt, c.AskedAt, mode) {
			continue
		}
		if ids[e.ID] {
			return format.Case{}, errors.New("playbook id already present on case")
		}
		c.Playbook = append(c.Playbook, e.PlaybookEntry)
	}
	if len(c.Playbook) > 0 {
		data, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			return format.Case{}, err
		}
		if len(data) > format.MaxDocumentBytes {
			return format.Case{}, errors.New("case with playbook exceeds document size limit")
		}
	}
	return c, nil
}

func eligible(approved, asked string, mode Mode) bool {
	if approved == "" || asked == "" {
		return false
	}
	if mode == Counterfactual {
		return true
	}
	order, err := format.CompareRFC3339(approved, asked)
	return err == nil && order <= 0
}

func Identity(entries []format.PlaybookEntry) ([]string, string) {
	if len(entries) == 0 {
		return nil, ""
	}
	ids := make([]string, len(entries))
	for i, e := range entries {
		ids[i] = record.Token(e.ID)
	}
	data, _ := json.Marshal(entries)
	return ids, record.Digest(data)
}
