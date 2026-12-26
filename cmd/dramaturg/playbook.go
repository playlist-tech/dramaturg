package main

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/playlist-tech/dramaturg/internal/playbook"
	"github.com/playlist-tech/dramaturg/internal/record"
)

func loadPlaybook(path, recordPath, outPath, workDir string) (playbook.Book, error) {
	if path == "" {
		return playbook.Book{}, nil
	}
	input, err := os.Stat(path)
	if err != nil {
		return playbook.Book{}, err
	}
	log, _, _ := record.Location(recordPath, os.LookupEnv)
	paths := []string{log, outPath}
	if workDir != "" {
		for _, name := range []string{"case.json", "advice.json", "usage.json"} {
			paths = append(paths, filepath.Join(workDir, name))
		}
	}
	for _, output := range paths {
		if info, err := os.Stat(output); err == nil && os.SameFile(input, info) {
			return playbook.Book{}, errors.New("playbook file must be separate from run records, runner files and output")
		}
	}
	return playbook.Load(path)
}
