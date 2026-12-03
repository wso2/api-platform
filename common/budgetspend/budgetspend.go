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

// Package budgetspend names budget spend and AI cost in the shared counters, for the
// budget system policy that counts them and the gateway-controller that reports and clears
// them. A counter ID is readable and says whose it is: "<budget name>:<who>" for budget
// spend, "<who>" for AI cost. <who> is type=value parts sorted by type and joined by "|",
// or "all" when no value sets the counter apart; "%", ":" and "|" inside a name or a
// value are written %25, %3A and %7C.
package budgetspend

import (
	"context"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Counter namespaces: USD charged, and requests charged $0 because they had no price.
const (
	NamespaceSpend    = "budget"
	NamespaceUnpriced = "budget-unpriced"
)

// Counter namespaces of the AI cost stats ([ai_cost_management.tracking]): USD, and
// requests charged $0 by reason. The budget system policy counts them; the
// gateway-controller adds them to a pending accumulator in its process memory (never in
// the shared counter store or controller database) and sends the increments to the control
// plane until the control plane acknowledges them.
const (
	NamespaceCost                 = "cost"
	NamespaceCostMissingPrice     = "cost-missing-price"
	NamespaceCostUsageUnavailable = "cost-usage-unavailable"
)

// IsCostNamespace reports whether namespace holds AI cost counters.
func IsCostNamespace(namespace string) bool {
	switch namespace {
	case NamespaceCost, NamespaceCostMissingPrice, NamespaceCostUsageUnavailable:
		return true
	}
	return false
}

// spendNamespace and costNamespace root the IDs usages and costs have at the control
// plane. Never change them: every gateway must derive the same IDs, so the control plane
// puts what they report together.
var (
	spendNamespace = uuid.MustParse("8d740d5b-3b73-4e13-84a6-5336674f813f")
	costNamespace  = uuid.MustParse("4b8a2f61-9c3e-5d7a-b1f4-0e6c8a2d9f53")
)

// Value is one value that sets a counter apart: one a budget usage is separated by, or one
// known about a request's cost.
type Value struct {
	Type  string // e.g. "agent" or "llmProvider"
	Value string
}

// everyone is the <who> of a counter no value sets apart: a shared budget's.
const everyone = "all"

var (
	partEscaper   = strings.NewReplacer("%", "%25", ":", "%3A", "|", "%7C")
	partUnescaper = strings.NewReplacer("%25", "%", "%3A", ":", "%7C", "|")
)

// sortedByType returns values sorted by type; values of one type keep their order.
func sortedByType(values []Value) []Value {
	sorted := slices.Clone(values)
	slices.SortStableFunc(sorted, func(a, b Value) int { return strings.Compare(a.Type, b.Type) })
	return sorted
}

// Who writes values as the <who> of a counter ID.
func Who(values []Value) string {
	if len(values) == 0 {
		return everyone
	}
	sorted := sortedByType(values)
	parts := make([]string, len(sorted))
	for i, v := range sorted {
		parts[i] = v.Type + "=" + partEscaper.Replace(v.Value)
	}
	return strings.Join(parts, "|")
}

// ParseWho reads a <who> back, its values sorted by type. ok is false when who is not one.
func ParseWho(who string) (values []Value, ok bool) {
	if who == everyone {
		return nil, true
	}
	for _, part := range strings.Split(who, "|") {
		valueType, value, found := strings.Cut(part, "=")
		if !found || valueType == "" {
			return nil, false
		}
		values = append(values, Value{valueType, partUnescaper.Replace(value)})
	}
	return values, true
}

// CounterID is the ID of one usage's counters: the budget's name, then who, so every
// counter of a budget can be found (and cleared) by its prefix.
func CounterID(budget, who string) string {
	return CounterIDPrefix(budget) + who
}

// CounterIDPrefix is the prefix of every counter ID of the budget named budget.
func CounterIDPrefix(budget string) string {
	return partEscaper.Replace(budget) + ":"
}

// ParseCounterID reads a budget counter ID back: the budget's name and the usage's values.
func ParseCounterID(id string) (budget string, values []Value, ok bool) {
	name, who, found := strings.Cut(id, ":")
	if !found || name == "" {
		return "", nil, false
	}
	if values, ok = ParseWho(who); !ok {
		return "", nil, false
	}
	return partUnescaper.Replace(name), values, true
}

// Labels names values by type, as reports to the control plane carry them; a second value
// of a type gets a numbered name ("attribute.2").
func Labels(values []Value) map[string]string {
	out := make(map[string]string, len(values))
	for _, v := range values {
		name := v.Type
		for n := 2; out[name] != ""; n++ {
			name = v.Type + "." + strconv.Itoa(n)
		}
		out[name] = v.Value
	}
	return out
}

// UsageUUID is a usage's ID at the control plane: a UUIDv5, under one rooted in the
// budget's name, of its values sorted by type and written type=value, percent-encoded,
// joined by "|". A shared budget has the UUID of the empty text.
func UsageUUID(budget string, values []Value) string {
	sorted := sortedByType(values)
	parts := make([]string, len(sorted))
	for i, v := range sorted {
		parts[i] = v.Type + "=" + url.QueryEscape(v.Value)
	}
	root := uuid.NewSHA1(spendNamespace, []byte(budget))
	return uuid.NewSHA1(root, []byte(strings.Join(parts, "|"))).String()
}

// costIDTypes are the values every cost ID is made of, in order, known or not.
var costIDTypes = []string{"agent", "apiKey", "llmProvider", "model", "project", "user"}

// CostID is the ID one combination of cost values has at the control plane, which adds up
// the increments of every gateway under it.
func CostID(values map[string]string) string {
	parts := make([]string, 0, len(costIDTypes)+1)
	for _, t := range costIDTypes {
		parts = append(parts, t+"="+url.QueryEscape(values[t]))
	}
	// Only when set, so the ID of a cost without an environment is what it was.
	if env := values["environment"]; env != "" {
		parts = append(parts, "environment="+url.QueryEscape(env))
	}
	return uuid.NewSHA1(costNamespace, []byte(strings.Join(parts, "|"))).String()
}

// CounterDeleter deletes the counters of a namespace whose ID starts with a prefix.
type CounterDeleter interface {
	Delete(ctx context.Context, namespace, idPrefix string) error
}

// DeleteSpend deletes every counter of the budget named name: its spend and its unpriced
// requests. It stops at the first error.
func DeleteSpend(ctx context.Context, counters CounterDeleter, name string) error {
	prefix := CounterIDPrefix(name)
	for _, namespace := range []string{NamespaceSpend, NamespaceUnpriced} {
		if err := counters.Delete(ctx, namespace, prefix); err != nil {
			return err
		}
	}
	return nil
}

// Budget periods.
const (
	PeriodDay   = "day"
	PeriodWeek  = "week"
	PeriodMonth = "month"
)

// PeriodStart returns the start of the UTC calendar period that holds now: midnight,
// Monday midnight, or the 1st of the month.
func PeriodStart(period string, now time.Time) time.Time {
	now = now.UTC()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	switch period {
	case PeriodWeek:
		return midnight.AddDate(0, 0, -((int(midnight.Weekday()) + 6) % 7))
	case PeriodMonth:
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	default:
		return midnight
	}
}

// PeriodEnd returns when the period that starts at start resets.
func PeriodEnd(period string, start time.Time) time.Time {
	switch period {
	case PeriodWeek:
		return start.AddDate(0, 0, 7)
	case PeriodMonth:
		return start.AddDate(0, 1, 0)
	default:
		return start.AddDate(0, 0, 1)
	}
}

// FormatUSD writes an amount with at most six decimals, without float noise.
func FormatUSD(v float64) string {
	return strconv.FormatFloat(math.Round(v*1e6)/1e6, 'f', -1, 64)
}
