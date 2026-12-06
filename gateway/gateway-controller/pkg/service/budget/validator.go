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
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"github.com/getkin/kin-openapi/openapi3"

	"github.com/wso2/api-platform/common/constants"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

var (
	schemaOnce sync.Once
	schema     *openapi3.Schema
	schemaErr  error
)

// requestSchema is the BudgetRequest schema from the embedded management API spec.
func requestSchema() (*openapi3.Schema, error) {
	schemaOnce.Do(func() {
		swagger, err := api.GetSwagger()
		if err != nil {
			schemaErr = fmt.Errorf("failed to load the management API spec: %w", err)
			return
		}
		ref, ok := swagger.Components.Schemas["BudgetRequest"]
		if !ok || ref.Value == nil {
			schemaErr = errors.New("the management API spec has no BudgetRequest schema")
			return
		}
		schema = ref.Value
	})
	return schema, schemaErr
}

// decode turns a JSON or YAML body into a BudgetRequest, read as its content type says
// (config.Parser.Parse's rule: JSON or YAML by type, either when the type is neither). The
// spec's BudgetRequest schema is the source of every field rule; defaults are filled in
// from it too. The one rule it cannot express is checked here.
func decode(body []byte, contentType string) (*api.BudgetRequest, error) {
	var doc any
	if err := new(config.Parser).Parse(body, contentType, &doc); err != nil {
		return nil, &ParseError{Cause: err}
	}
	// Round-trip through JSON so maps and numbers have the types the validator expects.
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, &ParseError{Cause: err}
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("failed to decode budget: %w", err)
	}

	dropControlPlaneFields(value)

	// Read before the schema's defaults fill blockAt in: only a Block budget takes one.
	blockAtGiven := hasLimitField(value, "blockAt")
	s, err := requestSchema()
	if err != nil {
		return nil, err
	}
	if err := s.VisitJSON(value, openapi3.MultiErrors(), openapi3.VisitAsRequest(), openapi3.DefaultsSet(func() {})); err != nil {
		return nil, &ValidationError{Errors: schemaErrors(err)}
	}

	if raw, err = json.Marshal(value); err != nil {
		return nil, fmt.Errorf("failed to encode budget: %w", err)
	}
	var budget api.BudgetRequest
	if err := json.Unmarshal(raw, &budget); err != nil {
		return nil, fmt.Errorf("failed to decode budget: %w", utils.DecodeFailure(err))
	}

	if budget.Spec.Limit.Action == api.Allow {
		if blockAtGiven {
			return nil, &ValidationError{Errors: []config.ValidationError{{
				Field: "spec.limit.blockAt", Message: MsgBlockPoint,
			}}}
		}
		budget.Spec.Limit.BlockAt = nil
	}
	if errs := labelKeyErrors(budget.Metadata.Labels); len(errs) > 0 {
		return nil, &ValidationError{Errors: errs}
	}
	if errs := budgetKeyErrors(budget.Metadata.Annotations); len(errs) > 0 {
		return nil, &ValidationError{Errors: errs}
	}
	if errs := selectionShapes(budget.Spec); len(errs) > 0 {
		return nil, &ValidationError{Errors: errs}
	}
	if errs := expressionErrors(budget.Spec); len(errs) > 0 {
		return nil, &ValidationError{Errors: errs}
	}
	return &budget, nil
}

// controlPlaneOnlyFields are the control plane's Budget fields the gateway has no use
// for: they are accepted, so the same Budget deploys on either side, and dropped before
// validation, so they are not checked, stored or returned.
var controlPlaneOnlyFields = []string{"displayName", "description", "warnings"}

// dropControlPlaneFields removes the control-plane-only fields from the body's spec.
func dropControlPlaneFields(value any) {
	doc, _ := value.(map[string]any)
	spec, _ := doc["spec"].(map[string]any)
	for _, field := range controlPlaneOnlyFields {
		delete(spec, field)
	}
}

// hasLimitField reports whether the body sets spec.limit.<name>.
func hasLimitField(value any, name string) bool {
	doc, _ := value.(map[string]any)
	spec, _ := doc["spec"].(map[string]any)
	limit, _ := spec["limit"].(map[string]any)
	_, ok := limit[name]
	return ok
}

// selectionShapes checks what the schema cannot say about each filter, the split and each
// exemption: an attribute takes only an expression; an llmProvider filter only its id; a
// project or API key filter only its id, or nothing for any one; an agent filter its id and
// project, or neither for any agent; a filter type but attribute may be listed several
// times (the entries are alternatives) when each names its value, but not twice the same
// and not beside an entry for any value of that type; a split takes an expression for an
// attribute and nothing else otherwise, and is not by a type that is also a filter,
// except attribute.
func selectionShapes(spec api.BudgetSpec) []config.ValidationError {
	var errs []config.ValidationError
	set := func(p *string) bool { return p != nil && *p != "" }
	add := func(field, message string) {
		errs = append(errs, config.ValidationError{Field: field, Message: message})
	}
	// listed counts the entries of each filter type, and anyValue marks the types with an entry
	// for any value; seen holds the entries already listed.
	listed := map[api.BudgetFilterType]int{}
	anyValue := map[api.BudgetFilterType]bool{}
	seen := map[string]bool{}
	// pinned marks the types a filter narrows to named values; such a type cannot be split.
	pinned := map[api.BudgetFilterType]bool{}
	if spec.Filters != nil {
		for i, f := range *spec.Filters {
			field := fmt.Sprintf("spec.filters[%d]", i)
			if f.Type != api.BudgetFilterTypeAttribute {
				key := string(f.Type) + "|" + deref(f.Project) + "|" + deref(f.Id)
				switch {
				case seen[key]:
					add(field, MsgFilter)
				case listed[f.Type] > 0 && (!set(f.Id) || anyValue[f.Type]):
					add(field, MsgFilter)
				}
				seen[key] = true
				listed[f.Type]++
				if set(f.Id) {
					pinned[f.Type] = true
				} else {
					anyValue[f.Type] = true
				}
			}
			switch f.Type {
			case api.BudgetFilterTypeAttribute:
				if !set(f.Expression) {
					add(field+".expression", MsgExpression)
				}
				if f.Id != nil || f.Project != nil {
					add(field, MsgFilter)
				}
			default:
				if f.Expression != nil {
					add(field+".expression", MsgFilter)
				}
				if f.Type == api.BudgetFilterTypeLlmProvider && !set(f.Id) {
					add(field+".id", MsgFilter)
				}
				if f.Type == api.BudgetFilterTypeEnvironment && !set(f.Id) {
					add(field+".id", MsgFilter)
				}
				if f.Type == api.BudgetFilterTypeAgent && set(f.Id) && !set(f.Project) {
					add(field+".project", MsgFilter)
				}
				if f.Type == api.BudgetFilterTypeAgent && !set(f.Id) && f.Project != nil {
					add(field+".id", MsgFilter)
				}
				if f.Type != api.BudgetFilterTypeAgent && f.Project != nil {
					add(field+".project", MsgFilter)
				}
			}
		}
	}
	if split := spec.Limit.SplitBy; split != nil {
		const field = "spec.limit.splitBy"
		if split.Type == api.BudgetSplitTypeAttribute {
			if !set(split.Expression) {
				add(field+".expression", MsgExpression)
			}
		} else {
			if split.Expression != nil {
				add(field+".expression", MsgSplit)
			}
			if pinned[api.BudgetFilterType(split.Type)] {
				add(field+".type", MsgSplit)
			}
		}
	}
	if spec.Exemptions != nil {
		for i, e := range *spec.Exemptions {
			field := fmt.Sprintf("spec.exemptions[%d]", i)
			switch e.Type {
			case api.BudgetExemptionTypeAttribute:
				if !set(e.Expression) || e.Id != nil || e.Project != nil {
					add(field, MsgExemption)
				}
			case api.BudgetExemptionTypeProject:
				if !set(e.Id) || e.Expression != nil || e.Project != nil {
					add(field, MsgExemption)
				}
			case api.BudgetExemptionTypeLlmProvider, api.BudgetExemptionTypeApiKey, api.BudgetExemptionTypeEnvironment:
				if !set(e.Id) || e.Expression != nil || e.Project != nil {
					add(field, MsgExemption)
				}
			case api.BudgetExemptionTypeAgent:
				if !set(e.Id) || !set(e.Project) || e.Expression != nil {
					add(field, MsgExemption)
				}
			}
		}
	}
	return errs
}

// schemaErrors flattens the validator's errors into field paths such as
// spec.filters[0].expression.
func schemaErrors(err error) []config.ValidationError {
	var out []config.ValidationError
	var walk func(error)
	walk = func(e error) {
		var multi openapi3.MultiError
		if errors.As(e, &multi) {
			for _, inner := range multi {
				walk(inner)
			}
			return
		}
		var se *openapi3.SchemaError
		if errors.As(e, &se) {
			field := fieldPath(se.JSONPointer())
			out = append(out, config.ValidationError{Field: field, Message: schemaMessage(field)})
			return
		}
		out = append(out, config.ValidationError{Message: MsgBudget})
	}
	walk(err)
	return out
}

// schemaMessage is the generic text for a schema refusal at field: the schema library's own
// wording (its reasons, regular expressions, allowed values) is not shown; the field says where.
func schemaMessage(field string) string {
	f := strings.TrimPrefix(field, "spec.")
	f = indexPattern.ReplaceAllString(f, "[]")
	switch {
	case f == "metadata.name":
		return MsgName
	case f == "metadata.labels":
		return MsgLabels
	case strings.HasPrefix(f, "metadata.labels"):
		return MsgLabel
	case strings.HasPrefix(f, "metadata.annotations"):
		return MsgAnnotation
	case f == "status":
		return MsgStatus
	case f == "limit.amount":
		return MsgAmount
	case f == "limit.period":
		return MsgPeriod
	case f == "limit.action":
		return MsgAction
	case f == "limit.blockAt":
		return MsgBlockPoint
	case strings.HasSuffix(f, ".expression"):
		return MsgExpression
	case strings.HasPrefix(f, "limit.splitBy"):
		return MsgSplit
	case f == "filters":
		return MsgFilters
	case strings.HasPrefix(f, "filters["):
		return MsgFilter
	case f == "exemptions":
		return MsgExemptions
	case strings.HasPrefix(f, "exemptions["):
		return MsgExemption
	}
	return MsgBudget
}

// indexPattern matches a list index in a field path: filters[0].
var indexPattern = regexp.MustCompile(`\[\d+\]`)

func fieldPath(pointer []string) string {
	var b strings.Builder
	for _, part := range pointer {
		if _, err := strconv.Atoi(part); err == nil {
			b.WriteString("[" + part + "]")
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(part)
	}
	return b.String()
}

// celEnv is the environment the budget system policy compiles expressions in
// (system-policies/budget newCELEnv): the policy engine's request, with Auth.
var celEnv = sync.OnceValues(func() (*cel.Env, error) {
	return cel.NewEnv(cel.Variable("request", cel.MapType(cel.StringType, cel.DynType)))
})

// expressionErrors compiles every attribute expression as the budget system policy does,
// so a budget the policy would skip is refused instead: it must compile, and return bool
// as a condition (a filter or an exemption) or a string or list as the value a split
// divides the limit by. Claims are dynamic, so most types are known only at run.
func expressionErrors(spec api.BudgetSpec) []config.ValidationError {
	env, err := celEnv()
	if err != nil {
		return []config.ValidationError{{Field: "spec", Message: MsgExpression}}
	}
	var errs []config.ValidationError
	check := func(field, expression string, split bool) {
		ast, issues := env.Compile(expression)
		if issues != nil && issues.Err() != nil {
			errs = append(errs, config.ValidationError{Field: field, Message: MsgExpression})
			return
		}
		out := ast.OutputType()
		if out == types.DynType {
			return
		}
		if split && out != types.StringType && out.Kind() != types.ListKind {
			errs = append(errs, config.ValidationError{Field: field, Message: MsgExpression})
		}
		if !split && out != types.BoolType {
			errs = append(errs, config.ValidationError{Field: field, Message: MsgExpression})
			return
		}
		if tooCostly(env, ast) {
			errs = append(errs, config.ValidationError{Field: field, Message: MsgExpression})
		}
	}
	if spec.Filters != nil {
		for i, f := range *spec.Filters {
			if f.Type == api.BudgetFilterTypeAttribute && f.Expression != nil {
				check(fmt.Sprintf("spec.filters[%d].expression", i), *f.Expression, false)
			}
		}
	}
	if split := spec.Limit.SplitBy; split != nil && split.Type == api.BudgetSplitTypeAttribute && split.Expression != nil {
		check("spec.limit.splitBy.expression", *split.Expression, true)
	}
	if spec.Exemptions != nil {
		for i, e := range *spec.Exemptions {
			if e.Type == api.BudgetExemptionTypeAttribute && e.Expression != nil {
				check(fmt.Sprintf("spec.exemptions[%d].expression", i), *e.Expression, false)
			}
		}
	}
	return errs
}

// maxExpressionCost is the budget system policy's cost limit for one expression per request
// (system-policies/budget maxExpressionCost): above it the policy stops the expression and
// the budget counts nothing.
const maxExpressionCost = 10000

// tooCostly runs the expression once on an empty request under the policy's cost limit.
// Claims are known only per request, so a static estimate cannot bound most expressions;
// one that exceeds the limit with no input (nested macros over big literal lists) always
// will. Other errors (a claim that is not there) are expected here and ignored.
func tooCostly(env *cel.Env, ast *cel.Ast) bool {
	prg, err := env.Program(ast, cel.CostLimit(maxExpressionCost))
	if err != nil {
		return false
	}
	_, _, err = prg.Eval(map[string]any{"request": map[string]any{}})
	return err != nil && strings.Contains(err.Error(), "cost limit exceeded")
}

// labelWord is one label's form, as the control plane's: 1-63 letters, digits, '.', '_'
// or '-', starting and ending with a letter or digit. The schema checks the count and the
// form; repeats are checked here.
var labelWord = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9._-]{0,61}[a-zA-Z0-9])?$`)

func labelKeyErrors(labels *[]string) []config.ValidationError {
	if labels == nil {
		return nil
	}
	var errs []config.ValidationError
	seen := map[string]bool{}
	for _, l := range *labels {
		switch {
		case !labelWord.MatchString(l), seen[l]:
			errs = append(errs, config.ValidationError{Field: "metadata.labels", Message: MsgLabel})
		}
		seen[l] = true
	}
	return errs
}

// keyField is where the budget-key annotation is, in a refusal.
const keyField = "metadata.annotations." + constants.AnnotationBudgetKey

// budgetKeyWord is a budget key's form: 1-64 letters, digits, '.', '_' or '-'.
var budgetKeyWord = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,64}$`)

// budgetKeyErrors checks the budget-key annotation, when given.
func budgetKeyErrors(annotations *map[string]string) []config.ValidationError {
	if annotations == nil {
		return nil
	}
	if key, given := (*annotations)[constants.AnnotationBudgetKey]; given && !budgetKeyWord.MatchString(key) {
		return []config.ValidationError{{Field: keyField, Message: MsgKey}}
	}
	return nil
}

// deref is the string a pointer holds, or empty.
func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
