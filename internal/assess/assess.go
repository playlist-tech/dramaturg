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
	"strconv"
	"strings"
	"time"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/schemas"
)

const (
	CaseFileVariable   = "DRAMATURG_CASE_FILE"
	AdviceFileVariable = "DRAMATURG_ADVICE_FILE"
	UsageFileVariable  = "DRAMATURG_USAGE_FILE"
	TimeoutVariable    = "DRAMATURG_TIMEOUT_SECONDS"

	caseFileName   = "case.json"
	adviceFileName = "advice.json"
	usageFileName  = "usage.json"

	stopGrace       = 2 * time.Second
	MaxShutdownWait = 2 * stopGrace
)

var (
	ErrTimeout       = errors.New("runner timed out")
	ErrRunnerFailed  = errors.New("runner failed")
	ErrNoAdvice      = errors.New("runner produced no advice")
	ErrInvalidAdvice = errors.New("runner output is not valid advice")
)

var baseEnvironment = []string{"PATH", "HOME", "LANG", "LC_ALL", "LC_CTYPE", "USER", "LOGNAME", "SHELL"}

//go:embed prompt.txt
var instructions string

type Request struct {
	Case           format.Case
	Runner         string
	Timeout        time.Duration
	ShutdownBudget time.Duration
	PassEnv        []string
	WorkDir        string
	Dir            string
	Stderr         io.Writer
	LookupEnv      func(string) (string, bool)
}

func (req Request) shutdownGrace() time.Duration {
	if req.ShutdownBudget <= 0 {
		return stopGrace
	}
	return min(stopGrace, max(time.Nanosecond, req.ShutdownBudget/2))
}

type Result struct {
	Advice        format.Advice
	JSON          []byte
	RunnerInvoked bool
	ExitStatus    *int
	Usage         *Usage
}

type Usage struct {
	InputTokens  *int64   `json:"input_tokens,omitempty"`
	OutputTokens *int64   `json:"output_tokens,omitempty"`
	CostUSD      *float64 `json:"cost_usd,omitempty"`
}

func Run(ctx context.Context, req Request) (Result, error) {
	var res Result
	if strings.TrimSpace(req.Runner) == "" {
		return res, errors.New("a runner command is required")
	}
	if req.Timeout <= 0 {
		return res, errors.New("the timeout must be greater than zero")
	}
	lookup := req.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}

	caseJSON, err := json.MarshalIndent(req.Case, "", "  ")
	if err != nil {
		return res, err
	}
	workDir := req.WorkDir
	if workDir != "" {
		if workDir, err = filepath.Abs(workDir); err != nil {
			return res, err
		}
		if err := prepareWorkDir(workDir, caseJSON); err != nil {
			return res, err
		}
	}

	tempRoot, err := filepath.Abs(os.TempDir())
	if err != nil {
		return res, err
	}
	tempDir, err := os.MkdirTemp(tempRoot, "dramaturg-")
	if err != nil {
		return res, fmt.Errorf("create runner temporary directory: %w", err)
	}

	limit := req.Timeout
	if deadline, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(deadline))
	}
	ctx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()

	stdout := &boundedBuffer{limit: format.MaxDocumentBytes}
	cmd := exec.CommandContext(ctx, "sh", "-c", req.Runner)
	cmd.Dir = req.Dir
	cmd.Stdin = bytes.NewReader(Prompt(caseJSON))
	cmd.Stdout = stdout
	cmd.Stderr = req.Stderr
	cmd.Env = runnerEnv(lookup, req.PassEnv, workDir, tempDir, limit)
	grace := req.shutdownGrace()
	cmd.WaitDelay = grace
	stopWithChildren(cmd)

	runErr := cmd.Run()
	stopLeftovers(cmd)
	cause := ctx.Err()
	cleanupErr := removeRunnerTemp(tempDir, grace)
	res.RunnerInvoked = cmd.Process != nil
	if workDir != "" && res.RunnerInvoked {
		res.Usage = readUsage(filepath.Join(workDir, usageFileName))
	}
	if errors.Is(runErr, exec.ErrWaitDelay) {
		runErr = nil
	}
	if errors.Is(cause, context.DeadlineExceeded) {
		cause = fmt.Errorf("%w after %s", ErrTimeout, req.Timeout)
	}
	if cleanupErr != nil {
		return res, errors.Join(cause, cleanupErr)
	}
	if cause != nil {
		return res, cause
	}
	var exit *exec.ExitError
	if errors.As(runErr, &exit) {
		status := exit.ExitCode()
		res.ExitStatus = &status
		return res, fmt.Errorf("%w with status %d", ErrRunnerFailed, status)
	}
	if runErr != nil {
		return res, fmt.Errorf("%w: %v", ErrRunnerFailed, runErr)
	}
	status := 0
	res.ExitStatus = &status

	output, err := runnerOutput(workDir, stdout)
	if err != nil {
		return res, err
	}
	advice, err := format.ParseAdviceForCase(req.Case, output)
	if err != nil {
		return res, fmt.Errorf("%w: %v", ErrInvalidAdvice, err)
	}
	if advice.ID == "" {
		advice.ID, err = adviceID(advice)
		if err != nil {
			return res, err
		}
	}
	document, err := json.MarshalIndent(advice, "", "  ")
	if err != nil {
		return res, err
	}
	res.Advice = advice
	res.JSON = append(document, '\n')
	return res, nil
}

func removeRunnerTemp(dir string, grace time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- os.RemoveAll(dir) }()
	select {
	case err := <-done:
		if err != nil {
			return errors.New("could not remove runner temporary directory")
		}
		return nil
	case <-time.After(grace):
		return errors.New("runner temporary directory cleanup timed out")
	}
}

func ContractDigest() string {
	sum := sha256.New()
	sum.Write([]byte(instructions))
	sum.Write(schemas.AdviceSchemaJSON)
	return "sha256:" + hex.EncodeToString(sum.Sum(nil))
}

func readUsage(path string) *Usage {
	data, err := readBounded(path)
	if err != nil {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var usage Usage
	if err := decoder.Decode(&usage); err != nil {
		return nil
	}
	if negative(usage.InputTokens) || negative(usage.OutputTokens) || (usage.CostUSD != nil && *usage.CostUSD < 0) {
		return nil
	}
	if usage.InputTokens == nil && usage.OutputTokens == nil && usage.CostUSD == nil {
		return nil
	}
	return &usage
}

func negative(value *int64) bool {
	return value != nil && *value < 0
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
	for _, name := range []string{adviceFileName, usageFileName} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, caseFileName), append(caseJSON, '\n'), 0o600)
}

func runnerEnv(lookup func(string) (string, bool), passEnv []string, workDir, tempDir string, limit time.Duration) []string {
	env := []string{"TMPDIR=" + tempDir, TimeoutVariable + "=" + wholeSeconds(limit)}
	seen := map[string]bool{"TMPDIR": true, TimeoutVariable: true}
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
			UsageFileVariable+"="+filepath.Join(workDir, usageFileName),
		)
	}
	return env
}

func wholeSeconds(limit time.Duration) string {
	return strconv.FormatInt(int64(max(limit, 0)/time.Second), 10)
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
	f, err := os.OpenFile(path, runnerReadFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular runner output file")
	}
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
