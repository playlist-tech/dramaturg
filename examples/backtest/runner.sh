#!/bin/sh
set -eu

case_file=${DRAMATURG_CASE_FILE:?}
if grep -q '"decision_kind": "answer_comparison"' "$case_file"; then
  echo '{"schema_version":"v1","case_id":"compare","case_revision":"v1","verdict":"recommend","recommended_option":"agree","reason":"Both specify the same retention period.","confidence":"high","evidence_ids":["candidate","reference"]}'
elif grep -q '"id": "export"' "$case_file"; then
  echo '{"schema_version":"v1","case_id":"export","case_revision":"r2","verdict":"recommend","recommended_option":"approve","reason":"The formatter can use local data.","confidence":"high","evidence_ids":["criteria"]}'
elif grep -q '"id": "rollout"' "$case_file"; then
  echo '{"schema_version":"v1","case_id":"rollout","case_revision":"r1","verdict":"recommend","recommended_option":"approve","reason":"The local test passed.","confidence":"low","evidence_ids":["gate"]}'
elif grep -q '"id": "retention"' "$case_file"; then
  echo '{"schema_version":"v1","case_id":"retention","case_revision":"r3","verdict":"recommend","recommended_answer":"Retain them for two weeks.","reason":"Cover the replay window.","confidence":"high","evidence_ids":["support"]}'
else
  exit 1
fi
