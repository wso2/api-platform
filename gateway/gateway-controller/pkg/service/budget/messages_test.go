/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package budget

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
)

// genericMessages are the only texts the budget API gives for a refused budget: short and fixed
// per kind of problem. Where the problem is is the error's field; nothing else is said.
var genericMessages = map[string]bool{
	MsgBudget: true, MsgName: true, MsgID: true, MsgAnnotation: true, MsgStatus: true,
	MsgLabel: true, MsgLabels: true, MsgAmount: true, MsgPeriod: true, MsgAction: true,
	MsgBlockPoint: true, MsgSplit: true, MsgFilter: true, MsgFilters: true, MsgExemption: true,
	MsgExemptions: true, MsgExpression: true, MsgChange: true, MsgProvider: true, MsgKey: true,
}

// apiWording is what a message must not say: a field path ("spec.limit", "filters[0]"), a term of the
// API (splitBy, blockAt, llmProvider, apiKey, metadata), or "CEL" other than as "CEL expression".
var apiWording = regexp.MustCompile(
	`\b(?:spec|metadata|limit|filters|exemptions|warnings)(?:\.[a-z]|\[\d)` +
		`|\bspec\.|\bCEL\b(?:[^ ]| [^e]|$)|\bsplitBy\b|\bblockAt\b|\bllmProvider\b|\bapiKey\b|\bmetadata\b`)

// assertGeneric fails for a message that is not short and generic: one of the fixed texts, with no
// digits, quotes, parser or schema-library wording, or field paths.
func assertGeneric(t *testing.T, message string) {
	t.Helper()
	assert.True(t, genericMessages[message], "not one of the generic messages: %q", message)
	assert.LessOrEqual(t, len(message), 45, message)
	assert.NotRegexp(t, `\d`, message)
	assert.False(t, strings.ContainsAny(message, "\"'`"), message)
	assert.NotRegexp(t, apiWording, message)
}

// assertGenericErrors checks every message of a refusal.
func assertGenericErrors(t *testing.T, errs []config.ValidationError) {
	t.Helper()
	for _, fe := range errs {
		assertGeneric(t, fe.Message)
	}
}

// The guard catches the wording it exists to keep out: what the old messages said.
func TestAssertGeneric_CatchesTheOldWording(t *testing.T) {
	for _, bad := range []string{
		"spec.limit.amount must be a decimal",
		"filters[0].expression is not a valid CEL expression.",
		"is required for an llmProvider",
		"applies only to the block action for blockAt",
		"limit.splitBy cannot be environment",
	} {
		assert.Regexp(t, apiWording, bad)
	}
	for _, plain := range []string{MsgExpression, MsgFilter, MsgNotFound, MsgBlockPoint, MsgSplit} {
		assert.NotRegexp(t, apiWording, plain)
	}
	for _, free := range []string{
		"does not compile: ERROR: <input>:1:8: Syntax error",
		"value is not one of the allowed values",
		`label "x" is listed twice`,
		"cannot be changed after creation; create a new budget instead",
		"must return bool, not int",
	} {
		assert.False(t, genericMessages[free], free)
	}
}

// Every refusal the service gives beyond the field tables: fixed fields, an unknown provider, an
// artifact ID that is not a UUID, a name that is taken.
func TestMessages_OfServiceRefusalsAreGeneric(t *testing.T) {
	svc, _ := newTestService(t, false)
	_, err := svc.Create(CreateParams{Body: []byte(validBudget)})
	require.NoError(t, err)

	// A fixed field (period) cannot change: the change is refused at that field.
	changed := strings.Replace(validBudget, `"period": "month"`, `"period": "day"`, 1)
	_, err = svc.Update(UpdateParams{Name: "research-team-monthly", Body: []byte(changed)})
	var invalid *ValidationError
	require.True(t, errors.As(err, &invalid), "got %v", err)
	assertGenericErrors(t, invalid.Errors)
	assert.Equal(t, MsgChange, invalid.Errors[0].Message)
	assert.Equal(t, "spec.limit.period", invalid.Errors[0].Field)

	// An artifact ID that is not a UUID.
	body := strings.Replace(validBudget, `"metadata": {"name": "research-team-monthly"}`,
		`"metadata": {"name": "other", "annotations": {"gateway.api-platform.wso2.com/artifact-id": "nope"}}`, 1)
	_, err = svc.Create(CreateParams{Body: []byte(body)})
	require.True(t, errors.As(err, &invalid), "got %v", err)
	assertGenericErrors(t, invalid.Errors)

	// An unknown provider.
	_, err = svc.Create(CreateParams{Body: []byte(strings.Replace(
		strings.Replace(validBudget, `"research-team-monthly"`, `"third"`, 1), `"id": "openai"`, `"id": "mistral"`, 1))})
	require.True(t, errors.As(err, &invalid), "got %v", err)
	assertGenericErrors(t, invalid.Errors)

	// A taken name is a conflict over metadata.name; its Go text keeps the name for the log.
	_, err = svc.Create(CreateParams{Body: []byte(validBudget)})
	var conflict *ConflictError
	require.True(t, errors.As(err, &conflict), "got %v", err)
	assert.Equal(t, "metadata.name", conflict.Field)
}

// Whatever the schema library says, the text is the generic one for the field.
func TestSchemaMessage_IsGenericForEveryField(t *testing.T) {
	for _, field := range []string{
		"metadata.name", "metadata.labels", "metadata.labels[0]", "metadata.annotations.x", "spec.status",
		"spec.limit.amount", "spec.limit.period", "spec.limit.action", "spec.limit.blockAt",
		"spec.limit.splitBy.type", "spec.limit.splitBy.expression", "spec.filters", "spec.filters[2].type",
		"spec.filters[2].expression", "spec.exemptions", "spec.exemptions[1].id", "spec", "kind", "",
	} {
		assertGeneric(t, schemaMessage(field))
	}
}
