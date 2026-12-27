package schemas

import _ "embed"

//go:embed case.schema.json
var CaseSchemaJSON []byte

//go:embed advice.schema.json
var AdviceSchemaJSON []byte

//go:embed attachment.schema.json
var AttachmentSchemaJSON []byte

//go:embed decisions.schema.json
var DecisionsSchemaJSON []byte

//go:embed playbook.schema.json
var PlaybookSchemaJSON []byte

//go:embed responses.schema.json
var ResponsesSchemaJSON []byte

//go:embed lessons.schema.json
var LessonsSchemaJSON []byte

//go:embed outcomes.schema.json
var OutcomesSchemaJSON []byte

//go:embed delegation.schema.json
var DelegationSchemaJSON []byte

//go:embed reasons.schema.json
var ReasonsSchemaJSON []byte
