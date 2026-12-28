package metronome

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func checkOptionalOutput(kind, rawPath, casesDir, primary string, otherOutputs ...string) error {
	path := trimBlank(rawPath)
	if path == "" {
		return nil
	}
	clean := filepath.Clean(path)
	if err := checkOutputSeparation(kind, clean, casesDir, primary, otherOutputs...); err != nil {
		return err
	}
	if info, err := os.Lstat(clean); err == nil {
		if info.IsDir() {
			return fmt.Errorf("%s output path %s is an existing directory", kind, clean)
		}
		return fmt.Errorf("%s output file %s already exists", kind, clean)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s output path: %w", kind, err)
	}
	return nil
}

func checkOutputSeparation(kind, path, casesDir, primary string, otherOutputs ...string) error {
	resolved, err := resolveComparablePath(path)
	if err != nil {
		return fmt.Errorf("%s output path: %w", kind, err)
	}
	overlaps, err := pathsOverlap(resolved, casesDir)
	if err != nil {
		return err
	}
	if overlaps {
		return fmt.Errorf("%s output file must not be the cases directory, inside it or above it", kind)
	}
	files := []string{primary}
	for _, other := range otherOutputs {
		files = append(files, trimBlank(other))
	}
	for _, file := range files {
		if trimBlank(file) == "" {
			continue
		}
		overlaps, err := pathsOverlap(resolved, file)
		if err != nil {
			return err
		}
		if overlaps {
			return fmt.Errorf("%s output file and another file of this run must be distinct paths, neither inside the other", kind)
		}
	}
	return nil
}

func pathsOverlap(resolved, other string) (bool, error) {
	resolvedOther, err := resolveComparablePath(other)
	if err != nil {
		return false, err
	}
	a, b := strings.ToLower(resolved), strings.ToLower(resolvedOther)
	return a == b || isStrictlyWithinDir(a, b) || isStrictlyWithinDir(b, a), nil
}
