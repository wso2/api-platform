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

package aicost

import (
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"github.com/wso2/api-platform/common/budgetspend"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// LazyResourceType is the lazy-resource type the gateway controller publishes budgets as.
const LazyResourceType = "Budget"

// Allocation and action values of the published budget. The gateway controller maps the
// Budget kind's filters and limit.splitBy to a provider resource and consumers: a filter is a
// shared consumer (an llmProvider filter the resource's id), the split a separate one (an
// llmProvider split the separate resource).
const (
	allocationShared   = "shared"
	allocationSeparate = "separate"
	actionBlock        = "block"
)

// Consumer and exemption types, as in the Budget kind's filters, split and exemptions; they
// also name allocated values in usage names.
const (
	valueTypeAttribute   = "attribute"
	valueTypeProject     = "project"
	valueTypeAgent       = "agent"
	valueTypeAPIKey      = "apiKey"
	valueTypeLLMProvider = "llmProvider"
	valueTypeEnvironment = "environment"
)

// caller is who sent a request, as far as budgets can name them: the project, agent and
// environment of the route (set by the control plane on an agent's hidden LLM proxy) and the
// name of the API key the request authenticated with. Each is empty when unknown.
type caller struct {
	project     string
	agent       string
	apiKey      string
	environment string
}

// value returns the caller's value for a consumer type. An agent is named within its
// project, as agent names are unique only per project.
func (c caller) value(valueType string) string {
	switch valueType {
	case valueTypeProject:
		return c.project
	case valueTypeAgent:
		if c.project == "" || c.agent == "" {
			return ""
		}
		return c.project + "/" + c.agent
	case valueTypeAPIKey:
		return c.apiKey
	case valueTypeEnvironment:
		return c.environment
	}
	return ""
}

// maxUsagesPerBudget caps the usages one request can charge for one budget. List
// claims allocated separately multiply; a request beyond the cap is charged to its first
// values (in sorted order) only.
const maxUsagesPerBudget = 64

// maxSplitValues caps the distinct values a budget keeps counters for, per period, in one
// engine, over its splits by an expression: an expression can read a value that differs on
// every request, so without a cap every request could create a counter. It is high enough for
// a split by a verified token's claim over a large organization. A value beyond it is charged to
// overflowValue, so its spend still counts and the budget is still enforced.
const maxSplitValues = 100000

// overflowValue is the value a split value beyond maxSplitValues is charged to.
const overflowValue = "(other)"

// valueCap remembers the expression values a budget has charged in the current period.
type valueCap struct {
	mu     sync.Mutex
	period time.Time
	seen   map[string]struct{}
	full   bool
	max    int // 0 is maxSplitValues; tests set a small one
}

// admit reports whether the value at position i of an usage may be charged as itself in the
// period starting at start: it was charged already, or there is room for it. The second result
// is true once per period, on the first value refused.
func (c *valueCap) admit(start time.Time, i int, value string) (admitted, first bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.period.Equal(start) {
		c.period, c.seen, c.full = start, map[string]struct{}{}, false
	}
	key := strconv.Itoa(i) + "/" + value
	if _, ok := c.seen[key]; ok {
		return true, false
	}
	limit := c.max
	if limit == 0 {
		limit = maxSplitValues
	}
	if len(c.seen) >= limit {
		first, c.full = !c.full, true
		return false, first
	}
	c.seen[key] = struct{}{}
	return true, false
}

// capped charges the expression values of an usage beyond maxSplitValues to overflowValue.
func (b *budget) capped(a usage, start time.Time) usage {
	var values []allocated
	for i, v := range a.values {
		if v.valueType != valueTypeAttribute {
			continue
		}
		admitted, first := b.valueCap.admit(start, i, v.value)
		if admitted {
			continue
		}
		if first {
			slog.Warn("Budget split reached its limit of distinct values: the others are charged together",
				slog.String("budget", b.name), slog.Int("limit", maxSplitValues))
		}
		if values == nil {
			values = slices.Clone(a.values)
		}
		values[i].value = overflowValue
	}
	if values == nil {
		return a
	}
	return usage{id: usageID(values), values: values}
}

// maxExpressionCost caps the work one expression may do per request, in CEL cost units: a
// claim or header check costs a few units; walking big lists in nested macros costs more.
const maxExpressionCost = 10000

// resourceSource is where budgets come from: the policy engine's lazy-resource store.
type resourceSource interface {
	Version() uint64
	GetResourcesByType(resourceType string) (map[string]*policy.LazyResource, error)
}

// budget is one active budget, ready to match requests.
type budget struct {
	name string
	// key keys the budget's counters (the published key, or else the name), so the same
	// budget on every gateway counts against one total.
	key     string
	amount  float64
	limit   string // the amount as written, for refusals
	period  string
	action  string
	blockAt int

	// providerIDs are the LLM providers covered (any one of them); empty for all of them.
	providerIDs []string
	// providerSeparate gives each provider its own usage.
	providerSeparate bool

	// conditions are the shared consumers, in groups the request must each satisfy: the
	// entries of one group are alternatives (several of one type: project a or project b),
	// every attribute is a group of its own, and different types are different groups.
	conditions [][]consumer
	// splits are the separate consumers: each value of one gets its own usage.
	splits     []consumer
	exemptions []consumer

	// valueCap bounds the values the splits by an expression may create counters for.
	valueCap valueCap
}

// consumer is one consumer or exemption. An attribute is a CEL expression: a condition
// when shared, the value to allocate by when separate. A project, agent or API key is
// compared with the caller: the named one when shared (id; an agent also names its
// project), any one when shared without an id (the request has a value of that type at
// all), each one its own usage when separate.
type consumer struct {
	valueType string
	separate  bool
	program   cel.Program // attribute only
	// id is the shared project, agent or API key; for an agent "<project>/<agent>". Empty
	// on a shared consumer means any one. An exemption always has one.
	id string
}

// is reports whether a shared consumer, or an exemption, covers the request.
func (c consumer) is(who caller, activation func() map[string]any) bool {
	if c.valueType == valueTypeAttribute {
		ok, _ := evalBool(c.program, activation())
		return ok
	}
	v := who.value(c.valueType)
	return v != "" && (c.id == "" || v == c.id)
}

// values returns a separate consumer's values for the request; false when it has none.
func (c consumer) values(who caller, activation func() map[string]any) ([]string, bool) {
	if c.valueType == valueTypeAttribute {
		return evalValues(c.program, activation())
	}
	v := who.value(c.valueType)
	return []string{v}, v != ""
}

// blockPoint is the spend at which a Block budget refuses: amount x blockAt %.
func (b *budget) blockPoint() float64 {
	return b.amount * float64(b.blockAt) / 100
}

// allocated is one value an usage is separated by.
type allocated struct {
	valueType string
	value     string
}

// usage is one usage a request is charged to: the part of its counters' IDs that says
// whose it is, and the values it is separated by (none for a shared budget).
type usage struct {
	id     string
	values []allocated
}

// matches reports whether the budget covers the request, and the usages it charges:
// one when nothing is separate, otherwise one per combination of separate values.
func (b *budget) matches(provider string, who caller, activation func() map[string]any) ([]usage, bool) {
	if len(b.providerIDs) > 0 && !slices.Contains(b.providerIDs, provider) {
		return nil, false
	}
	for _, exemption := range b.exemptions {
		if exemption.valueType == valueTypeLLMProvider {
			if exemption.id == provider {
				return nil, false
			}
			continue
		}
		if exemption.is(who, activation) {
			return nil, false
		}
	}
	for _, group := range b.conditions {
		if !slices.ContainsFunc(group, func(c consumer) bool { return c.is(who, activation) }) {
			return nil, false
		}
	}

	combinations := [][]allocated{nil}
	for _, c := range b.splits {
		values, ok := c.values(who, activation)
		if !ok {
			return nil, false
		}
		// room is at least 1: the combinations so far never exceed the cap.
		if room := maxUsagesPerBudget / len(combinations); len(values) > room {
			slog.Warn("Budget charged to the first values only: the request would charge too many usages",
				slog.String("budget", b.name), slog.Int("limit", maxUsagesPerBudget))
			values = slices.Clone(values)
			slices.Sort(values)
			values = values[:room]
		}
		next := make([][]allocated, 0, len(combinations)*len(values))
		for _, combination := range combinations {
			for _, value := range values {
				extended := append(append([]allocated{}, combination...), allocated{c.valueType, value})
				next = append(next, extended)
			}
		}
		combinations = next
	}
	if b.providerSeparate {
		for i := range combinations {
			combinations[i] = append(combinations[i], allocated{valueTypeLLMProvider, provider})
		}
	}

	usages := make([]usage, 0, len(combinations))
	for _, combination := range combinations {
		usages = append(usages, usage{id: usageID(combination), values: combination})
	}
	return usages, true
}

// usageID writes the allocated values as budgetspend names whose a counter is.
func usageID(values []allocated) string {
	list := make([]budgetspend.Value, len(values))
	for i, v := range values {
		list[i] = budgetspend.Value{Type: v.valueType, Value: v.value}
	}
	return budgetspend.Who(list)
}

// evalBool runs a condition. An error, such as a missing claim, or a non-bool is false.
func evalBool(program cel.Program, activation map[string]any) (bool, error) {
	out, _, err := program.Eval(activation)
	if err != nil {
		return false, err
	}
	value, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("expression returned %s, not bool", out.Type().TypeName())
	}
	return value, nil
}

// evalValues runs a separate consumer's expression: a string, or a list of strings. Empty
// strings are dropped; nothing left, an error or another type means no match.
func evalValues(program cel.Program, activation map[string]any) ([]string, bool) {
	out, _, err := program.Eval(activation)
	if err != nil {
		return nil, false
	}
	var values []string
	switch out.Type() {
	case types.StringType:
		values = []string{out.Value().(string)}
	case types.ListType:
		native, err := out.ConvertToNative(reflect.TypeOf([]string{}))
		if err != nil {
			return nil, false
		}
		values = native.([]string)
	default:
		return nil, false
	}
	seen := make(map[string]bool, len(values))
	kept := values[:0:0]
	for _, v := range values {
		if v != "" && !seen[v] {
			seen[v] = true
			kept = append(kept, v)
		}
	}
	return kept, len(kept) > 0
}

// catalog keeps the active budgets compiled, rebuilding them when the lazy-resource store
// changes.
type catalog struct {
	source resourceSource
	env    *cel.Env

	mu      sync.Mutex
	version uint64
	built   bool
	budgets []*budget
}

func newCatalog(source resourceSource) (*catalog, error) {
	env, err := newCELEnv()
	if err != nil {
		return nil, err
	}
	return &catalog{source: source, env: env}, nil
}

// newCELEnv declares the variables budget expressions use: the policy engine's request
// (Headers, Path, Method, Metadata) plus request.Auth (Claims, Subject, Type).
func newCELEnv() (*cel.Env, error) {
	return cel.NewEnv(cel.Variable("request", cel.MapType(cel.StringType, cel.DynType)))
}

// current returns the active budgets, sorted by name.
func (c *catalog) current() []*budget {
	c.mu.Lock()
	defer c.mu.Unlock()
	version := c.source.Version()
	if c.built && version == c.version {
		return c.budgets
	}
	resources, err := c.source.GetResourcesByType(LazyResourceType)
	if err != nil {
		slog.Error("Failed to read budgets; keeping the previous set", slog.Any("error", err))
		return c.budgets
	}
	budgets := make([]*budget, 0, len(resources))
	for id, resource := range resources {
		b, err := c.compile(resource.Resource)
		if err != nil {
			slog.Error("Budget skipped: it cannot be applied", slog.String("budget", id), slog.Any("error", err))
			continue
		}
		budgets = append(budgets, b)
	}
	sort.Slice(budgets, func(i, j int) bool { return budgets[i].name < budgets[j].name })
	c.budgets, c.version, c.built = budgets, version, true
	return budgets
}

// compile turns a published budget into a budget ready to match.
func (c *catalog) compile(body map[string]any) (*budget, error) {
	limit, _ := body["limit"].(map[string]any)
	resource, _ := body["resource"].(map[string]any)
	if limit == nil || resource == nil {
		return nil, fmt.Errorf("limit and resource are required")
	}
	amount, err := strconv.ParseFloat(str(limit["amount"]), 64)
	if err != nil || amount <= 0 {
		return nil, fmt.Errorf("limit.amount is not a positive amount")
	}
	b := &budget{
		name:    str(body["name"]),
		amount:  amount,
		limit:   str(limit["amount"]),
		period:  str(limit["period"]),
		action:  str(limit["action"]),
		blockAt: 100,
	}
	if b.name == "" {
		return nil, fmt.Errorf("name is required")
	}
	if b.key = str(body["key"]); b.key == "" {
		b.key = b.name
	}
	switch b.period {
	case periodDay, periodWeek, periodMonth:
	default:
		return nil, fmt.Errorf("limit.period is not day, week or month")
	}
	if blockAt, ok := limit["blockAt"].(float64); ok {
		b.blockAt = int(blockAt)
	}
	switch str(resource["allocation"]) {
	case allocationShared:
		// One provider is its id; several are ids (a request to any of them is covered).
		if id := str(resource["id"]); id != "" {
			b.providerIDs = append(b.providerIDs, id)
		}
		if ids, ok := resource["ids"].([]any); ok {
			for _, raw := range ids {
				if id := str(raw); id != "" && !slices.Contains(b.providerIDs, id) {
					b.providerIDs = append(b.providerIDs, id)
				}
			}
		}
	case allocationSeparate:
		b.providerSeparate = true
	default:
		return nil, fmt.Errorf("resource.allocation is not shared or separate")
	}

	consumers, _ := body["consumers"].([]any)
	for i, raw := range consumers {
		entry, _ := raw.(map[string]any)
		cons, err := c.consumer(entry, str(entry["allocation"]) == allocationSeparate, false)
		if err != nil {
			return nil, fmt.Errorf("consumers[%d]: %w", i, err)
		}
		b.addConsumer(cons)
	}
	exemptions, _ := body["exemptions"].([]any)
	for i, raw := range exemptions {
		entry, _ := raw.(map[string]any)
		cons, err := c.consumer(entry, false, true)
		if err != nil {
			return nil, fmt.Errorf("exemptions[%d]: %w", i, err)
		}
		b.exemptions = append(b.exemptions, cons)
	}
	return b, nil
}

// addConsumer files a compiled consumer: a separate one is a split; a shared one is a
// condition. Shared consumers of one type, other than attributes, are alternatives of one
// condition (project a or project b); each attribute is a condition of its own, so
// several are all required.
func (b *budget) addConsumer(c consumer) {
	if c.separate {
		b.splits = append(b.splits, c)
		return
	}
	if c.valueType != valueTypeAttribute {
		for i, group := range b.conditions {
			if group[0].valueType == c.valueType {
				b.conditions[i] = append(group, c)
				return
			}
		}
	}
	b.conditions = append(b.conditions, []consumer{c})
}

// consumer compiles one consumer or exemption. A type left out is an attribute, as budgets
// published before typed consumers were. A shared project, agent or API key consumer
// without an id is any one; an agent takes its id and project, or neither. An exemption
// names its project, agent, API key or environment.
func (c *catalog) consumer(entry map[string]any, separate, exemption bool) (consumer, error) {
	valueType := str(entry["type"])
	if valueType == "" {
		valueType = valueTypeAttribute
	}
	cons := consumer{valueType: valueType, separate: separate}
	switch valueType {
	case valueTypeAttribute:
		program, err := c.program(str(entry["expression"]), separate)
		if err != nil {
			return consumer{}, err
		}
		cons.program = program
	case valueTypeProject, valueTypeAPIKey:
		cons.id = str(entry["id"])
	case valueTypeLLMProvider:
		// Only an exemption names a provider here: a provider filter or split is read apart.
		if !exemption {
			return consumer{}, fmt.Errorf("type is not attribute, project, agent, apiKey or environment")
		}
		cons.id = str(entry["id"])
	case valueTypeEnvironment:
		// A filter or an exemption names its environment, never any one; a split takes no id
		// and gives each environment its own usage.
		cons.id = str(entry["id"])
		if !separate && cons.id == "" {
			return consumer{}, fmt.Errorf("an environment needs its id")
		}
	case valueTypeAgent:
		project, agent := str(entry["project"]), str(entry["id"])
		if !separate && (project == "") != (agent == "") {
			return consumer{}, fmt.Errorf("an agent needs its id and project, or neither for any agent")
		}
		if exemption && agent == "" {
			return consumer{}, fmt.Errorf("an agent exemption needs its id and project")
		}
		if agent != "" {
			cons.id = project + "/" + agent
		}
	default:
		return consumer{}, fmt.Errorf("type is not attribute, project, agent, apiKey or environment")
	}
	if exemption && valueType != valueTypeAttribute && cons.id == "" {
		return consumer{}, fmt.Errorf("a %s exemption needs its id", valueType)
	}
	return cons, nil
}

// program compiles an expression and checks its declared result type where CEL knows it:
// bool for a condition; string or list for a separate value. Claims are dynamic, so most
// results are only checked when they run.
func (c *catalog) program(expression string, separate bool) (cel.Program, error) {
	ast, issues := c.env.Compile(expression)
	if issues != nil && issues.Err() != nil {
		// CEL's own text quotes the expression, which is the operator's input: it is not repeated.
		return nil, fmt.Errorf("expression does not compile")
	}
	out := ast.OutputType()
	if out != types.DynType {
		if separate && out != types.StringType && out.Kind() != types.ListKind {
			return nil, fmt.Errorf("a separate consumer's expression must return a string or a list of strings, not %s", out)
		}
		if !separate && out != types.BoolType {
			return nil, fmt.Errorf("expression must return bool, not %s", out)
		}
	}
	// The cost limit stops an expression that does too much work: it then errors, which
	// counts as no match, so one costly expression never slows every request.
	return c.env.Program(ast, cel.CostLimit(maxExpressionCost))
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// activation builds the CEL variables for a request.
func activation(headers map[string][]string, path, method string, metadata map[string]any, auth *policy.AuthContext) map[string]any {
	claims := map[string]any{}
	authVars := map[string]any{"Claims": claims, "Subject": "", "Type": ""}
	if auth != nil && auth.Authenticated {
		for k, v := range auth.TypedProperties {
			claims[k] = v
		}
		if auth.Subject != "" {
			claims["sub"] = auth.Subject
		}
		if auth.Issuer != "" {
			claims["iss"] = auth.Issuer
		}
		if len(auth.Audience) > 0 {
			claims["aud"] = auth.Audience
		}
		authVars["Subject"] = auth.Subject
		authVars["Type"] = auth.AuthType
	}
	if headers == nil {
		headers = map[string][]string{}
	}
	if metadata == nil {
		metadata = map[string]any{}
	}
	return map[string]any{"request": map[string]any{
		"Headers":  headers,
		"Path":     path,
		"Method":   method,
		"Metadata": metadata,
		"Auth":     authVars,
	}}
}
