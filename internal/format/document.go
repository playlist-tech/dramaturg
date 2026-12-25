package format

import (
	"encoding/json"
	"fmt"
)

func DecodeDocument(data, schemaJSON []byte, target any) error {
	if len(data) > MaxDocumentBytes {
		return fmt.Errorf("document exceeds %d byte limit", MaxDocumentBytes)
	}
	schema, err := compileSchema(schemaJSON)
	if err != nil {
		return err
	}
	value, err := parseStrictJSON(data)
	if err != nil {
		return err
	}
	var stack [MaxJSONDepth]pathSegment
	if issues := schema.validate(value, stack[:0]); len(issues) != 0 {
		return &ValidationError{Issues: issues}
	}
	return json.Unmarshal(data, target)
}
