package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"

	"github.com/playlist-tech/dramaturg/internal/attachment"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/playbook"
	"github.com/playlist-tech/dramaturg/internal/record"
)

func bindFlag(fs *flag.FlagSet, recipient *string) {
	fs.Func("bind-to", "opaque recipient key", func(key string) error {
		if !attachment.ValidRecipient(key) || *recipient != "" {
			return errors.New("expected a single opaque recipient key")
		}
		*recipient = key
		return nil
	})
}

func validateAttachment(c format.Case, path, bookPath, recipient string) error {
	a, err := attachment.Read(path)
	if err != nil {
		return err
	}
	book, err := playbook.Load(bookPath)
	if err != nil {
		return err
	}
	return a.CheckCurrent(c, book, recipient)
}

func checkDestination(path, recordPath, workDir string) error {
	if _, err := os.Lstat(path); err == nil {
		return errors.New("attachment output already exists")
	} else if !os.IsNotExist(err) {
		return err
	}
	if workDir != "" {
		parent, err := os.Stat(filepath.Dir(path))
		if err != nil {
			return err
		}
		dir, err := os.Stat(workDir)
		if err != nil {
			return err
		}
		if os.SameFile(dir, parent) {
			switch strings.ToLower(filepath.Base(path)) {
			case "case.json", "advice.json", "usage.json":
				return errors.New("attachment output conflicts with a runner file")
			}
		}
	}
	if log, enabled, _ := record.Location(recordPath, os.LookupEnv); enabled {
		outPath, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		if target, err := filepath.Abs(log); err == nil && target == outPath {
			return errors.New("attachment and run records require separate files")
		}
	}
	return nil
}

func sameRecordFile(path, recordPath string) bool {
	log, enabled, _ := record.Location(recordPath, os.LookupEnv)
	if path == "" || !enabled {
		return false
	}
	out, err := os.Stat(path)
	if err != nil {
		return false
	}
	target, err := os.Stat(log)
	return err == nil && os.SameFile(out, target)
}

func writeAttachment(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".attachment-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Link(f.Name(), path)
}
