package format

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/playlist-tech/dramaturg/schemas"
)

const (
	MaxDocumentBytes = 4 << 20
	MaxJSONDepth     = 64
	maxPathKeyRunes  = 256

	ecma262WhiteSpaceRanges = `\t\n\v\f\r \x{00a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`
)

type pathSegment struct {
	key     string
	index   int
	isIndex bool
}

func pushKey(segments []pathSegment, key string) []pathSegment {
	return append(segments, pathSegment{key: key})
}

func pushIndex(segments []pathSegment, index int) []pathSegment {
	return append(segments, pathSegment{index: index, isIndex: true})
}

func formatPath(segments []pathSegment) string {
	if len(segments) == 0 {
		return ""
	}
	var b strings.Builder
	for i, seg := range segments {
		if seg.isIndex {
			b.WriteByte('[')
			b.WriteString(strconv.Itoa(seg.index))
			b.WriteByte(']')
			continue
		}
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(sanitizeKeyForDisplay(seg.key, maxPathKeyRunes))
	}
	return b.String()
}

func sanitizeKeyForDisplay(s string, limit int) string {
	var b strings.Builder
	escaped := false
	count := 0
	for idx, r := range s {
		if count == limit {
			if !escaped {
				return s[:idx] + "…"
			}
			b.WriteString("…")
			return b.String()
		}
		if isTerminalControl(r) {
			if !escaped {
				b.WriteString(s[:idx])
				escaped = true
			}
			quoted := strconv.QuoteRuneToASCII(r)
			b.WriteString(quoted[1 : len(quoted)-1])
		} else if escaped {
			b.WriteRune(r)
		}
		count++
	}
	if !escaped {
		return s
	}
	return b.String()
}

func isTerminalControl(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
}

var (
	compiledOnce   sync.Once
	caseSchema     *compiledSchema
	adviceSchema   *compiledSchema
	compileFailure error
)

func loadSchemas() error {
	compiledOnce.Do(func() {
		caseSchema, compileFailure = compileSchema(schemas.CaseSchemaJSON)
		if compileFailure != nil {
			return
		}
		adviceSchema, compileFailure = compileSchema(schemas.AdviceSchemaJSON)
	})
	return compileFailure
}

func ReadCaseFile(path string) (Case, error) {
	data, err := ReadBoundedFile(path)
	if err != nil {
		return Case{}, err
	}
	return ParseCase(data)
}

func ReadAdviceFile(path string) (Advice, error) {
	data, err := ReadBoundedFile(path)
	if err != nil {
		return Advice{}, err
	}
	return ParseAdvice(data)
}

func ReadBoundedFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, MaxDocumentBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxDocumentBytes {
		return nil, fmt.Errorf("%s exceeds %d byte limit", path, MaxDocumentBytes)
	}
	return data, nil
}

func ParseCase(data []byte) (Case, error) {
	if err := loadSchemas(); err != nil {
		return Case{}, err
	}
	val, err := parseStrictJSON(data)
	if err != nil {
		return Case{}, err
	}
	var stack [MaxJSONDepth]pathSegment
	issues := caseSchema.validate(val, stack[:0])
	if len(issues) > 0 {
		return Case{}, &ValidationError{Issues: issues}
	}

	var c Case
	if err := json.Unmarshal(data, &c); err != nil {
		return Case{}, &ValidationError{Issues: []FieldError{{Message: err.Error()}}}
	}

	issues = append(issues, checkUniqueIDs("options", len(c.Options), func(i int) string { return c.Options[i].ID })...)
	issues = append(issues, checkUniqueIDs("evidence", len(c.Evidence), func(i int) string { return c.Evidence[i].ID })...)
	issues = append(issues, checkUniqueIDs("playbook", len(c.Playbook), func(i int) string { return c.Playbook[i].ID })...)
	for i, entry := range c.Playbook {
		if entry.Scope == "" || entry.Scope != c.Scope || strings.ContainsAny(entry.Scope, "*?") {
			issues = append(issues, FieldError{Field: fmt.Sprintf("playbook[%d].scope", i), Message: "must be explicit and match the case scope"})
		}
	}
	if len(issues) > 0 {
		return Case{}, &ValidationError{Issues: issues}
	}
	return c, nil
}

func ParseAdvice(data []byte) (Advice, error) {
	if err := loadSchemas(); err != nil {
		return Advice{}, err
	}
	val, err := parseStrictJSON(data)
	if err != nil {
		return Advice{}, err
	}
	var stack [MaxJSONDepth]pathSegment
	issues := adviceSchema.validate(val, stack[:0])
	if len(issues) > 0 {
		return Advice{}, &ValidationError{Issues: issues}
	}

	var a Advice
	if err := json.Unmarshal(data, &a); err != nil {
		return Advice{}, &ValidationError{Issues: []FieldError{{Message: err.Error()}}}
	}
	return a, nil
}

func ParseAdviceForCase(c Case, data []byte) (Advice, error) {
	a, err := ParseAdvice(data)
	if err != nil {
		return Advice{}, err
	}
	if err := ValidateAdviceForCase(c, a); err != nil {
		return Advice{}, err
	}
	return a, nil
}

func ValidateAdviceForCase(c Case, a Advice) error {
	var issues []FieldError
	if a.CaseID != c.ID {
		issues = append(issues, FieldError{
			Field:   "case_id",
			Message: fmt.Sprintf("got %q, want %q", a.CaseID, c.ID),
		})
	}
	if a.CaseRevision != c.Revision {
		issues = append(issues, FieldError{
			Field:   "case_revision",
			Message: fmt.Sprintf("got %q, want %q", a.CaseRevision, c.Revision),
		})
	}

	knownEvidence := make(map[string]bool, len(c.Evidence))
	for _, ev := range c.Evidence {
		knownEvidence[ev.ID] = true
	}
	for i, evID := range a.EvidenceIDs {
		if !knownEvidence[evID] {
			issues = append(issues, FieldError{
				Field:   fmt.Sprintf("evidence_ids[%d]", i),
				Message: fmt.Sprintf("unknown evidence id %q", evID),
			})
		}
	}

	switch a.Verdict {
	case VerdictAbstain:
		if a.RecommendedOption != "" {
			issues = append(issues, FieldError{
				Field:   "recommended_option",
				Message: "must not be set when verdict is abstain",
			})
		}
		if a.RecommendedAnswer != "" {
			issues = append(issues, FieldError{
				Field:   "recommended_answer",
				Message: "must not be set when verdict is abstain",
			})
		}
	case VerdictRecommend:
		if len(c.Options) > 0 {
			if a.RecommendedAnswer != "" {
				issues = append(issues, FieldError{
					Field:   "recommended_option",
					Message: "case has fixed options; set recommended_option instead of recommended_answer",
				})
			} else if a.RecommendedOption == "" {
				issues = append(issues, FieldError{
					Field:   "recommended_option",
					Message: "required when case has fixed options",
				})
			} else if !caseHasOption(c, a.RecommendedOption) {
				issues = append(issues, FieldError{
					Field:   "recommended_option",
					Message: fmt.Sprintf("option %q is not defined on case %q", a.RecommendedOption, c.ID),
				})
			}
		} else {
			if a.RecommendedOption != "" {
				issues = append(issues, FieldError{
					Field:   "recommended_option",
					Message: "case defines no fixed options; set recommended_answer instead",
				})
			} else if a.RecommendedAnswer == "" {
				issues = append(issues, FieldError{
					Field:   "recommended_answer",
					Message: "required when case has no fixed options",
				})
			}
		}
	default:
		issues = append(issues, FieldError{
			Field:   "verdict",
			Message: fmt.Sprintf("must be %q or %q", VerdictRecommend, VerdictAbstain),
		})
	}

	if len(issues) > 0 {
		return &ValidationError{Issues: issues}
	}
	return nil
}

func caseHasOption(c Case, id string) bool {
	for _, opt := range c.Options {
		if opt.ID == id {
			return true
		}
	}
	return false
}

func checkUniqueIDs(prefix string, n int, idAt func(int) string) []FieldError {
	seen := make(map[string]bool, n)
	var issues []FieldError
	for i := range n {
		id := idAt(i)
		if seen[id] {
			issues = append(issues, FieldError{
				Field:   fmt.Sprintf("%s[%d].id", prefix, i),
				Message: fmt.Sprintf("duplicate id %q", id),
			})
			continue
		}
		seen[id] = true
	}
	return issues
}

func parseStrictJSON(data []byte) (any, error) {
	if !utf8.Valid(data) {
		return nil, &ValidationError{Issues: []FieldError{{Message: "invalid UTF-8"}}}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var stack [MaxJSONDepth]pathSegment
	val, issues, err := readJSONValue(dec, stack[:0], 0)
	if err != nil {
		return nil, &ValidationError{Issues: []FieldError{{Message: err.Error()}}}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, &ValidationError{Issues: []FieldError{{Message: "unexpected trailing JSON data"}}}
	}
	if len(issues) > 0 {
		return nil, &ValidationError{Issues: issues}
	}
	return val, nil
}

func readJSONValue(dec *json.Decoder, segments []pathSegment, depth int) (any, []FieldError, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return tok, nil, nil
	}
	nextDepth := depth + 1
	if nextDepth > MaxJSONDepth {
		return nil, nil, fmt.Errorf("JSON nesting exceeds maximum depth of %d", MaxJSONDepth)
	}
	switch delim {
	case '{':
		obj := map[string]any{}
		var issues []FieldError
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return nil, nil, err
			}
			key, ok := keyTok.(string)
			if !ok {
				return nil, nil, fmt.Errorf("expected string key at %s", formatPath(segments))
			}
			childSegments := pushKey(segments, key)
			if _, exists := obj[key]; exists {
				issues = append(issues, FieldError{Field: formatPath(childSegments), Message: "duplicate field"})
			}
			childVal, childIssues, err := readJSONValue(dec, childSegments, nextDepth)
			if err != nil {
				return nil, nil, err
			}
			issues = append(issues, childIssues...)
			obj[key] = childVal
		}
		if _, err := dec.Token(); err != nil {
			return nil, nil, err
		}
		return obj, issues, nil
	case '[':
		var arr []any
		var issues []FieldError
		for i := 0; dec.More(); i++ {
			childSegments := pushIndex(segments, i)
			childVal, childIssues, err := readJSONValue(dec, childSegments, nextDepth)
			if err != nil {
				return nil, nil, err
			}
			issues = append(issues, childIssues...)
			arr = append(arr, childVal)
		}
		if _, err := dec.Token(); err != nil {
			return nil, nil, err
		}
		return arr, issues, nil
	default:
		return nil, nil, fmt.Errorf("unexpected delimiter %q", delim)
	}
}

var supportedSchemaKeywords = map[string]bool{
	"$schema":              true,
	"$id":                  true,
	"title":                true,
	"description":          true,
	"type":                 true,
	"const":                true,
	"enum":                 true,
	"pattern":              true,
	"format":               true,
	"minLength":            true,
	"maxLength":            true,
	"minimum":              true,
	"required":             true,
	"properties":           true,
	"additionalProperties": true,
	"items":                true,
	"minItems":             true,
	"uniqueItems":          true,
	"not":                  true,
	"allOf":                true,
	"oneOf":                true,
	"if":                   true,
	"then":                 true,
	"else":                 true,
}

type rawSchemaNode struct {
	Type                 string                     `json:"type"`
	Const                *string                    `json:"const"`
	Enum                 []string                   `json:"enum"`
	Pattern              *string                    `json:"pattern"`
	Format               *string                    `json:"format"`
	MinLength            *int                       `json:"minLength"`
	MaxLength            *int                       `json:"maxLength"`
	Minimum              *int64                     `json:"minimum"`
	Required             []string                   `json:"required"`
	Properties           map[string]json.RawMessage `json:"properties"`
	AdditionalProperties *bool                      `json:"additionalProperties"`
	Items                json.RawMessage            `json:"items"`
	MinItems             *int                       `json:"minItems"`
	UniqueItems          bool                       `json:"uniqueItems"`
	Not                  json.RawMessage            `json:"not"`
	AllOf                []json.RawMessage          `json:"allOf"`
	OneOf                []json.RawMessage          `json:"oneOf"`
	If                   json.RawMessage            `json:"if"`
	Then                 json.RawMessage            `json:"then"`
	Else                 json.RawMessage            `json:"else"`
}

type compiledSchema struct {
	typ                string
	constVal           *string
	enum               []string
	pattern            *regexp.Regexp
	format             string
	minLength          *int
	maxLength          *int
	minimum            *int64
	required           []string
	properties         map[string]*compiledSchema
	disallowAdditional bool
	items              *compiledSchema
	minItems           *int
	uniqueItems        bool
	not                *compiledSchema
	allOf              []*compiledSchema
	oneOf              []*compiledSchema
	ifSchema           *compiledSchema
	thenSchema         *compiledSchema
	elseSchema         *compiledSchema
}

func compileSchema(raw []byte) (*compiledSchema, error) {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		return nil, err
	}
	if len(rawMap) == 1 && string(rawMap["$ref"]) == `"advice.schema.json"` {
		return compileSchema(schemas.AdviceSchemaJSON)
	}
	for k := range rawMap {
		if !supportedSchemaKeywords[k] {
			return nil, fmt.Errorf("unsupported schema keyword %q", k)
		}
	}

	var node rawSchemaNode
	if err := json.Unmarshal(raw, &node); err != nil {
		return nil, err
	}
	cs := &compiledSchema{
		typ:         node.Type,
		constVal:    node.Const,
		enum:        node.Enum,
		minLength:   node.MinLength,
		maxLength:   node.MaxLength,
		minimum:     node.Minimum,
		required:    node.Required,
		minItems:    node.MinItems,
		uniqueItems: node.UniqueItems,
	}
	if node.AdditionalProperties != nil {
		if *node.AdditionalProperties {
			return nil, errors.New("additionalProperties: true is not supported")
		}
		cs.disallowAdditional = true
	}
	if node.Pattern != nil {
		re, err := compileECMA262Pattern(*node.Pattern)
		if err != nil {
			return nil, err
		}
		cs.pattern = re
	}
	if node.Format != nil {
		if *node.Format != "date-time" {
			return nil, fmt.Errorf("unsupported format %q", *node.Format)
		}
		cs.format = *node.Format
	}
	if len(node.Properties) > 0 {
		cs.properties = make(map[string]*compiledSchema, len(node.Properties))
		for name, childRaw := range node.Properties {
			child, err := compileSchema(childRaw)
			if err != nil {
				return nil, err
			}
			cs.properties[name] = child
		}
	}
	if len(node.Items) > 0 {
		child, err := compileSchema(node.Items)
		if err != nil {
			return nil, err
		}
		cs.items = child
	}
	if len(node.Not) > 0 {
		child, err := compileSchema(node.Not)
		if err != nil {
			return nil, err
		}
		cs.not = child
	}
	for _, elem := range node.AllOf {
		child, err := compileSchema(elem)
		if err != nil {
			return nil, err
		}
		cs.allOf = append(cs.allOf, child)
	}
	for _, elem := range node.OneOf {
		child, err := compileSchema(elem)
		if err != nil {
			return nil, err
		}
		cs.oneOf = append(cs.oneOf, child)
	}
	if len(node.If) > 0 {
		child, err := compileSchema(node.If)
		if err != nil {
			return nil, err
		}
		cs.ifSchema = child
	}
	if len(node.Then) > 0 {
		child, err := compileSchema(node.Then)
		if err != nil {
			return nil, err
		}
		cs.thenSchema = child
	}
	if len(node.Else) > 0 {
		child, err := compileSchema(node.Else)
		if err != nil {
			return nil, err
		}
		cs.elseSchema = child
	}
	return cs, nil
}

func (s *compiledSchema) validate(val any, segments []pathSegment) []FieldError {
	var issues []FieldError

	switch s.typ {
	case "":
	case "object":
		if _, ok := val.(map[string]any); !ok {
			return []FieldError{{Field: formatPath(segments), Message: "must be a JSON object"}}
		}
	case "array":
		if _, ok := val.([]any); !ok {
			return []FieldError{{Field: formatPath(segments), Message: "must be a JSON array"}}
		}
	case "string":
		if _, ok := val.(string); !ok {
			return []FieldError{{Field: formatPath(segments), Message: "must be a string"}}
		}
	case "boolean":
		if _, ok := val.(bool); !ok {
			return []FieldError{{Field: formatPath(segments), Message: "must be a boolean"}}
		}
	case "integer":
		number, ok := val.(json.Number)
		if !ok {
			return []FieldError{{Field: formatPath(segments), Message: "must be an integer"}}
		}
		parsed, err := strconv.ParseInt(number.String(), 10, 64)
		if err != nil {
			return []FieldError{{Field: formatPath(segments), Message: "must be an integer"}}
		}
		if s.minimum != nil && parsed < *s.minimum {
			issues = append(issues, FieldError{Field: formatPath(segments), Message: fmt.Sprintf("must be at least %d", *s.minimum)})
		}
	default:
		return []FieldError{{Field: formatPath(segments), Message: fmt.Sprintf("unsupported type %q", s.typ)}}
	}

	if str, ok := val.(string); ok {
		if s.constVal != nil && str != *s.constVal {
			issues = append(issues, FieldError{Field: formatPath(segments), Message: fmt.Sprintf("must equal %q", *s.constVal)})
		}
		if len(s.enum) > 0 && !slices.Contains(s.enum, str) {
			issues = append(issues, FieldError{Field: formatPath(segments), Message: fmt.Sprintf("must be one of %v", s.enum)})
		}
		runes := utf8.RuneCountInString(str)
		if s.minLength != nil && runes < *s.minLength {
			issues = append(issues, FieldError{Field: formatPath(segments), Message: fmt.Sprintf("must have length at least %d", *s.minLength)})
		}
		if s.maxLength != nil && runes > *s.maxLength {
			issues = append(issues, FieldError{Field: formatPath(segments), Message: fmt.Sprintf("must have length at most %d", *s.maxLength)})
		}
		if s.pattern != nil && !s.pattern.MatchString(str) {
			issues = append(issues, FieldError{Field: formatPath(segments), Message: "must not be blank"})
		}
		if s.format == "date-time" {
			if _, err := ParseRFC3339DateTime(str); err != nil {
				issues = append(issues, FieldError{Field: formatPath(segments), Message: "must be an RFC 3339 timestamp"})
			}
		}
	}

	if obj, ok := val.(map[string]any); ok {
		for _, req := range s.required {
			if _, present := obj[req]; !present {
				issues = append(issues, FieldError{Field: formatPath(pushKey(segments, req)), Message: "required field is missing"})
			}
		}
		if s.disallowAdditional {
			var extras []string
			for k := range obj {
				if _, allowed := s.properties[k]; !allowed {
					extras = append(extras, k)
				}
			}
			sort.Strings(extras)
			for _, k := range extras {
				issues = append(issues, FieldError{Field: formatPath(pushKey(segments, k)), Message: "unexpected field"})
			}
		}
		var keys []string
		for k := range s.properties {
			if _, present := obj[k]; present {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			issues = append(issues, s.properties[k].validate(obj[k], pushKey(segments, k))...)
		}
	}

	if arr, ok := val.([]any); ok {
		if s.minItems != nil && len(arr) < *s.minItems {
			issues = append(issues, FieldError{Field: formatPath(segments), Message: fmt.Sprintf("must contain at least %d item(s)", *s.minItems)})
		}
		if s.uniqueItems {
			seen := map[string]bool{}
			for i, elem := range arr {
				encoded, _ := json.Marshal(elem)
				key := string(encoded)
				if seen[key] {
					issues = append(issues, FieldError{Field: formatPath(pushIndex(segments, i)), Message: "duplicate array element"})
					continue
				}
				seen[key] = true
			}
		}
		if s.items != nil {
			for i, elem := range arr {
				issues = append(issues, s.items.validate(elem, pushIndex(segments, i))...)
			}
		}
	}

	if s.not != nil && len(s.not.validate(val, segments)) == 0 {
		notSegments := segments
		if len(s.not.required) == 1 {
			notSegments = pushKey(segments, s.not.required[0])
		}
		issues = append(issues, FieldError{Field: formatPath(notSegments), Message: "must not be set"})
	}

	for _, sub := range s.allOf {
		issues = append(issues, sub.validate(val, segments)...)
	}

	if len(s.oneOf) > 0 {
		matches := 0
		var branchErrors [][]FieldError
		for _, sub := range s.oneOf {
			subIssues := sub.validate(val, segments)
			if len(subIssues) == 0 {
				matches++
			} else {
				branchErrors = append(branchErrors, subIssues)
			}
		}
		if matches != 1 {
			issues = append(issues, summarizeOneOfFailure(val, segments, s.oneOf, branchErrors)...)
		}
	}

	if s.ifSchema != nil {
		if len(s.ifSchema.validate(val, segments)) == 0 {
			if s.thenSchema != nil {
				issues = append(issues, s.thenSchema.validate(val, segments)...)
			}
		} else if s.elseSchema != nil {
			issues = append(issues, s.elseSchema.validate(val, segments)...)
		}
	}

	return issues
}

func summarizeOneOfFailure(val any, segments []pathSegment, branches []*compiledSchema, branchErrors [][]FieldError) []FieldError {
	obj, isObj := val.(map[string]any)
	if isObj {
		var presentForbidden []string
		var candidateRequired []string
		for _, b := range branches {
			for _, r := range b.required {
				if !slices.Contains(candidateRequired, r) {
					candidateRequired = append(candidateRequired, r)
				}
			}
			if b.not != nil {
				for _, nr := range b.not.required {
					if _, ok := obj[nr]; ok && !slices.Contains(presentForbidden, nr) {
						presentForbidden = append(presentForbidden, nr)
					}
				}
			}
		}
		if len(presentForbidden) > 1 {
			sort.Strings(presentForbidden)
			out := make([]FieldError, len(presentForbidden))
			for i, f := range presentForbidden {
				out[i] = FieldError{
					Field:   formatPath(pushKey(segments, f)),
					Message: fmt.Sprintf("only one of %v may be set", presentForbidden),
				}
			}
			return out
		}
		if len(candidateRequired) > 0 {
			return []FieldError{{
				Field:   formatPath(pushKey(segments, candidateRequired[0])),
				Message: fmt.Sprintf("exactly one of %v is required", candidateRequired),
			}}
		}
	}
	if len(branchErrors) > 0 && len(branchErrors[0]) > 0 {
		return branchErrors[0]
	}
	return []FieldError{{Field: formatPath(segments), Message: "must match exactly one schema branch"}}
}

func compileECMA262Pattern(expr string) (*regexp.Regexp, error) {
	var translated bytes.Buffer
	inClass := false
	for i := 0; i < len(expr); {
		r, width := utf8.DecodeRuneInString(expr[i:])
		if r == '\\' {
			if i+width >= len(expr) {
				return nil, fmt.Errorf("trailing backslash in pattern %q", expr)
			}
			next, nextWidth := utf8.DecodeRuneInString(expr[i+width:])
			switch next {
			case 's':
				if inClass {
					translated.WriteString(ecma262WhiteSpaceRanges)
				} else {
					translated.WriteByte('[')
					translated.WriteString(ecma262WhiteSpaceRanges)
					translated.WriteByte(']')
				}
			case 'S':
				if inClass {
					return nil, fmt.Errorf("unsupported \\S inside character class in pattern %q", expr)
				}
				translated.WriteString("[^")
				translated.WriteString(ecma262WhiteSpaceRanges)
				translated.WriteByte(']')
			default:
				translated.WriteRune('\\')
				translated.WriteRune(next)
			}
			i += width + nextWidth
			continue
		}
		if r == '[' && !inClass {
			inClass = true
		} else if r == ']' && inClass {
			inClass = false
		}
		translated.WriteRune(r)
		i += width
	}
	return regexp.Compile(translated.String())
}
