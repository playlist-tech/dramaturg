package main

import "os"

const maxTailBytes = 8192

type stderrTail []byte

func (t *stderrTail) Write(p []byte) (int, error) {
	n := len(p)
	if n >= maxTailBytes {
		*t = append((*t)[:0], p[n-maxTailBytes:]...)
		return n, nil
	}
	if drop := len(*t) + n - maxTailBytes; drop > 0 {
		kept := copy(*t, (*t)[drop:])
		*t = (*t)[:kept]
	}
	*t = append(*t, p...)
	return n, nil
}

func saveTail(dir, runID string, tail stderrTail) (string, error) {
	f, err := os.CreateTemp(dir, runID+"-*.stderr")
	if err != nil {
		return "", err
	}
	_, writeErr := f.Write(tail)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		os.Remove(f.Name())
		if writeErr != nil {
			return "", writeErr
		}
		return "", closeErr
	}
	return f.Name(), nil
}
