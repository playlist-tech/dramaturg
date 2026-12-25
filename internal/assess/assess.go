package assess

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/schemas"
)

const (
	CaseFileVariable   = "DRAMATURG_CASE_FILE"
	AdviceFileVariable = "DRAMATURG_ADVICE_FILE"

	caseFileName   = "case.json"
	adviceFileName = "advice.json"

	stopGrace = 2 * time.Second
)

var (
	ErrTimeout       = errors.New("runner timed out")
	ErrRunnerFailed  = errors.New("runner failed")
	ErrNoAdvice      = errors.New("runner produced no advice")
	ErrInvalidAdvice = errors.New("runner output is not valid advice")
)

var baseEnvironment = []string{"PATH", "HOME", "TMPDIR", "LANG", "LC_ALL", "LC_CTYPE", "USER", "LOGNAME", "SHELL"}

//go:embed prompt.txt
var instructions string

type Request struct {
	Case      format.Case
	Runner    string
	Timeout   time.Duration
	PassEnv   []string
	WorkDir   string
	Stderr    io.Writer
	LookupEnv func(string) (string, bool)
}

type Result struct {
	Advice format.Advice
	JSON   []byte
}

func Run(ctx context.Context, req Request) (Result, error) {
	if strings.TrimSpace(req.Runner) == "" {
		return Result{}, errors.New("a runner command is required")
	}
	if req.Timeout <= 0 {
		return Result{}, errors.New("the timeout must be greater than zero")
	}
	lookup := req.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}

	caseJSON, err := json.MarshalIndent(req.Case, "", "  ")
	if err != nil {
		return Result{}, err
	}
	workDir := req.WorkDir
	if workDir != "" {
		if workDir, err = filepath.Abs(workDir); err != nil {
			return Result{}, err
		}
		if err := prepareWorkDir(workDir, caseJSON); err != nil {
			return Result{}, err
		}
	}

	ctx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()

	stdout := &boundedBuffer{limit: format.MaxDocumentBytes}
	cmd := exec.CommandContext(ctx, "sh", "-c", req.Runner)
	cmd.Stdin = bytes.NewReader(Prompt(caseJSON))
	cmd.Stdout = stdout
	cmd.Stderr = req.Stderr
	cmd.Env = runnerEnv(lookup, req.PassEnv, workDir)
	cmd.WaitDelay = stopGrace
	stopWithChildren(cmd)

	runErr := cmd.Run()
	stopLeftovers(cmd)
	if errors.Is(runErr, exec.ErrWaitDelay) {
		runErr = nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Result{}, fmt.Errorf("%w after %s", ErrTimeout, req.Timeout)
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(runErr, &exit) {
		return Result{}, fmt.Errorf("%w with status %d", ErrRunnerFailed, exit.ExitCode())
	}
	if runErr != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrRunnerFailed, runErr)
	}

	output, err := runnerOutput(workDir, stdout)
	if err != nil {
		return Result{}, err
	}
	advice, err := format.ParseAdviceForCase(req.Case, output)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrInvalidAdvice, err)
	}
	if advice.ID == "" {
		advice.ID, err = adviceID(advice)
		if err != nil {
			return Result{}, err
		}
	}
	document, err := json.MarshalIndent(advice, "", "  ")
	if err != nil {
		return Result{}, err
	}
	return Result{Advice: advice, JSON: append(document, '\n')}, nil
}

func Prompt(caseJSON []byte) []byte {
	var b bytes.Buffer
	b.WriteString(instructions)
	b.WriteString("\n## Advice schema\n\n")
	b.Write(bytes.TrimSpace(schemas.AdviceSchemaJSON))
	b.WriteString("\n\n## Case\n\n")
	b.Write(caseJSON)
	b.WriteString("\n")
	return b.Bytes()
}

func prepareWorkDir(dir string, caseJSON []byte) error {
	if err := os.Remove(filepath.Join(dir, adviceFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.WriteFile(filepath.Join(dir, caseFileName), append(caseJSON, '\n'), 0o600)
}

func runnerEnv(lookup func(string) (string, bool), passEnv []string, workDir string) []string {
	var env []string
	seen := map[string]bool{}
	for _, name := range append(append([]string{}, baseEnvironment...), passEnv...) {
		if seen[name] {
			continue
		}
		seen[name] = true
		if value, ok := lookup(name); ok {
			env = append(env, name+"="+value)
		}
	}
	if workDir != "" {
		env = append(env,
			CaseFileVariable+"="+filepath.Join(workDir, caseFileName),
			AdviceFileVariable+"="+filepath.Join(workDir, adviceFileName),
		)
	}
	return env
}

func runnerOutput(workDir string, stdout *boundedBuffer) ([]byte, error) {
	if workDir != "" {
		data, err := readBounded(filepath.Join(workDir, adviceFileName))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if len(bytes.TrimSpace(data)) > 0 {
			return data, nil
		}
	}
	if stdout.overflowed {
		return nil, fmt.Errorf("%w: output exceeds the %d byte limit", ErrInvalidAdvice, format.MaxDocumentBytes)
	}
	if len(bytes.TrimSpace(stdout.Bytes())) == 0 {
		return nil, ErrNoAdvice
	}
	return stdout.Bytes(), nil
}

func readBounded(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, format.MaxDocumentBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > format.MaxDocumentBytes {
		return nil, fmt.Errorf("%w: %s exceeds the %d byte limit", ErrInvalidAdvice, path, format.MaxDocumentBytes)
	}
	return data, nil
}

func adviceID(advice format.Advice) (string, error) {
	canonical, err := json.Marshal(advice)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return "adv-" + hex.EncodeToString(sum[:8]), nil
}

type boundedBuffer struct {
	data       bytes.Buffer
	limit      int
	overflowed bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.data.Len(); len(p) > room {
		b.overflowed = true
		if room > 0 {
			b.data.Write(p[:room])
		}
		return len(p), nil
	}
	return b.data.Write(p)
}

func (b *boundedBuffer) Bytes() []byte {
	return b.data.Bytes()
}
