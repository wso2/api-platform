/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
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

package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/model"
)

// newPlanTestService has the plan gold.
func newPlanTestService() (*SubscriptionPlanService, *webhookPlanRepo) {
	repo := &webhookPlanRepo{plans: map[string]*model.SubscriptionPlan{
		"gold": {UUID: "u1", Handle: "gold", Name: "Gold", Conditions: []model.SubscriptionPlanCondition{*requestLimit(100, "MINUTE")},
			Status: model.SubscriptionPlanStatusActive},
	}}
	repo.plans["gold"].SetLegacyLimit()
	return NewSubscriptionPlanService(repo, nil, nil, nil, nil, nil), repo
}

// A plan that something offers or uses can't be deleted (409 SUBSCRIPTION_PLAN_IN_USE), but it can be
// deprecated: it stays, for its subscriptions, and a deprecated plan can't change. Deprecating it again
// changes nothing.
func TestDeprecatePlan_DeprecatesEvenWhileInUse(t *testing.T) {
	svc, repo := newPlanTestService()
	repo.usage = model.SubscriptionPlanUsage{RESTAPIs: 1, Publications: 1, Subscriptions: 2}

	if err := svc.DeletePlan("gold", "org-1", "actor"); !apperror.SubscriptionPlanInUse.Is(err) || repo.plans["gold"] == nil {
		t.Fatalf("delete in use: err = %v, plan = %+v, want 409 and the plan kept", err, repo.plans["gold"])
	}
	if p, err := svc.DeprecatePlan("gold", "org-1", "actor"); err != nil || repo.deprecations != 1 || p == nil || !p.Deprecated() {
		t.Fatalf("deprecate: plan = %+v, err = %v, deprecations = %d", p, err, repo.deprecations)
	}
	if p := repo.plans["gold"]; p == nil || !p.Deprecated() {
		t.Fatalf("plan = %+v, want it kept and deprecated", p)
	}
	if _, err := svc.DeprecatePlan("gold", "org-1", "actor"); err != nil || repo.deprecations != 1 {
		t.Fatalf("deprecating again: err = %v, deprecations = %d", err, repo.deprecations)
	}
	description := "Still here"
	_, err := svc.UpdatePlan("gold", "org-1", "actor", &model.SubscriptionPlanUpdate{Description: &description})
	var appErr *apperror.Error
	if !apperror.SubscriptionPlanDeprecated.Is(err) || !errors.As(err, &appErr) || appErr.HTTPStatus != http.StatusConflict {
		t.Fatalf("updating a deprecated plan: want 409 SUBSCRIPTION_PLAN_DEPRECATED, got %v", err)
	}
}

// What offers or uses a plan locks parts of it: the name while a draft or publication offers it or it
// has subscriptions; the conditions and expiry while a publication offers it or it has subscriptions.
// Attaching it to an API locks nothing, and the description can always change.
func TestUpdatePlan_LocksByUsage(t *testing.T) {
	expiry := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	changes := map[string]func() *model.SubscriptionPlanUpdate{
		"name": func() *model.SubscriptionPlanUpdate {
			name := "Gold Plus"
			return &model.SubscriptionPlanUpdate{Name: &name}
		},
		"conditions": func() *model.SubscriptionPlanUpdate {
			return &model.SubscriptionPlanUpdate{RequestLimit: requestLimit(5, "DAY")}
		},
		"expiry": func() *model.SubscriptionPlanUpdate {
			return &model.SubscriptionPlanUpdate{ExpiryTime: &expiry}
		},
		"description": func() *model.SubscriptionPlanUpdate {
			description := "100 requests a minute"
			return &model.SubscriptionPlanUpdate{Description: &description}
		},
	}
	tests := []struct {
		usage   model.SubscriptionPlanUsage
		refused []string
	}{
		{model.SubscriptionPlanUsage{}, nil},
		{model.SubscriptionPlanUsage{RESTAPIs: 2, MCPProxies: 1}, nil},
		{model.SubscriptionPlanUsage{Drafts: 1}, []string{"name"}},
		{model.SubscriptionPlanUsage{Publications: 1}, []string{"name", "conditions", "expiry"}},
		{model.SubscriptionPlanUsage{Subscriptions: 1}, []string{"name", "conditions", "expiry"}},
	}
	for _, tc := range tests {
		for change, update := range changes {
			svc, repo := newPlanTestService()
			repo.usage = tc.usage
			_, err := svc.UpdatePlan("gold", "org-1", "actor", update())
			refused := slices.Contains(tc.refused, change)
			switch {
			case refused && !apperror.SubscriptionPlanInUse.Is(err):
				t.Errorf("usage %+v, change %s: want 409 SUBSCRIPTION_PLAN_IN_USE, got %v", tc.usage, change, err)
			case !refused && err != nil:
				t.Errorf("usage %+v, change %s: want it saved, got %v", tc.usage, change, err)
			}
		}
	}
}

// Sending the stored expiry back, or the same name and conditions, isn't a change, so a locked plan can
// still be saved with them.
func TestUpdatePlan_UnchangedValuesPassTheLocks(t *testing.T) {
	svc, repo := newPlanTestService()
	stored := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	repo.plans["gold"].ExpiryTime = &stored
	repo.usage = model.SubscriptionPlanUsage{Subscriptions: 1}
	same := stored.Add(300 * time.Millisecond)
	name := "Gold"
	if _, err := svc.UpdatePlan("gold", "org-1", "actor", &model.SubscriptionPlanUpdate{
		Name: &name, ExpiryTime: &same, RequestLimit: requestLimit(100, "MINUTE")}); err != nil {
		t.Fatalf("unchanged values: %v", err)
	}
}

// newPricingTestService creates plans with the meters of newTestMeters.
func newPricingTestService() (*SubscriptionPlanService, *webhookPlanRepo) {
	repo := &webhookPlanRepo{plans: map[string]*model.SubscriptionPlan{}}
	svc := NewSubscriptionPlanService(repo, nil, nil, nil, nil, nil)
	svc.SetPricingRepositories(newTestMeters(), &fakePricingRepo{pricing: map[string]*model.SubscriptionPlanPricing{}})
	return svc, repo
}

// threeUsagePrices is a usage based pricing request, the example in the REST API contract:
//   - input tokens of LlmProvider APIs;
//   - input tokens of two other API types (a second price on the same meter);
//   - graduated prices for API calls, without filters.
const threeUsagePrices = `{"pricingType":"USAGE_BASED","currency":"USD","billingPeriod":"MONTH","prices":[
	{"meterId":"llm-input","filters":[{"field":" api type ","operator":"equals","values":[" LlmProvider "]}],
	 "pricingModel":"per_unit","unitAmount":"2.50","unitQuantity":1000000,"tiers":null},
	{"meterId":"llm-input","filters":[{"field":"API TYPE","operator":"IN","values":["Mcp","LlmProxy","Mcp"]}],
	 "pricingModel":"PER_UNIT","unitAmount":"0.15","unitQuantity":1000000,"tiers":null},
	{"meterId":"api-calls","filters":[],"pricingModel":"GRADUATED","unitAmount":null,
	 "tiers":[{"upTo":10000,"unitAmount":"0","flatAmount":null},{"upTo":null,"unitAmount":"0.001","flatAmount":null}]}]}`

// A plan's pricing is checked and stored with the plan, in the same create.
func TestCreatePlan_StoresThePricingWithThePlan(t *testing.T) {
	svc, repo := newPricingTestService()
	if _, err := svc.CreatePlan("org", "actor", &model.SubscriptionPlan{Handle: "gold", Name: "Gold"},
		[]byte(`{"pricingType":"flat_rate","currency":"usd","billingPeriod":"MONTH","flatAmount":"99.00"}`)); err != nil {
		t.Fatalf("CreatePlan: %v", err)
	}
	// Stored as checked: codes upper-cased, and dated now.
	if p := repo.pricing; p == nil || p.PricingType != "FLAT_RATE" || p.Currency != "USD" || *p.FlatAmount != "99.00" ||
		len(p.Prices) != 0 || p.CreatedAt.IsZero() {
		t.Fatalf("stored %+v", p)
	}

	if _, err := svc.CreatePlan("org", "actor", &model.SubscriptionPlan{Handle: "silver", Name: "Silver"}, []byte(threeUsagePrices)); err != nil {
		t.Fatalf("CreatePlan: %v", err)
	}
	usage := repo.pricing
	if usage.PricingType != "USAGE_BASED" || usage.FlatAmount != nil || len(usage.Prices) != 3 {
		t.Fatalf("usage pricing %+v", usage)
	}
	// One meter priced twice, for different API types; codes upper-cased, each filter naming its
	// property as the meter spells it, and filter values normalized.
	if provider := usage.Prices[0]; provider.MeterHandle != "llm-input" || provider.PricingModel != "PER_UNIT" || *provider.UnitQuantity != 1000000 ||
		!reflect.DeepEqual(provider.Filters, []model.PriceFilter{{Field: "API type", Operator: "EQUALS", Values: []string{"LlmProvider"}}}) {
		t.Errorf("first price = %+v", provider)
	}
	if mini := usage.Prices[1]; mini.MeterHandle != "llm-input" ||
		!reflect.DeepEqual(mini.Filters, []model.PriceFilter{{Field: "API type", Operator: "IN", Values: []string{"Mcp", "LlmProxy"}}}) {
		t.Errorf("second price = %+v", mini)
	}
	if calls := usage.Prices[2]; calls.MeterHandle != "api-calls" || calls.PricingModel != "GRADUATED" ||
		calls.Filters == nil || len(calls.Filters) != 0 || len(calls.Tiers) != 2 || calls.Tiers[1].UpTo != nil {
		t.Errorf("third price = %+v", calls)
	}

	// A free plan has no pricing.
	if _, err := svc.CreatePlan("org", "actor", &model.SubscriptionPlan{Handle: "free", Name: "Free"}, nil); err != nil || repo.pricing != nil {
		t.Fatalf("free plan: err = %v, pricing = %+v", err, repo.pricing)
	}
}

// A comparison names one of the meter's properties in any case, and its number may be a JSON number.
// It is stored with the meter's spelling of the name and the number in digits.
func TestCreatePlan_StoresComparisons(t *testing.T) {
	svc, repo := newPricingTestService()
	body := `{"pricingType":"USAGE_BASED","currency":"USD","billingPeriod":"MONTH","prices":[
		{"meterId":"llm-input","pricingModel":"PER_UNIT","unitAmount":"1","filters":[
			{"field":" prompt tokens ","operator":"greater_than","values":[333]}]},
		{"meterId":"llm-input","pricingModel":"PER_UNIT","unitAmount":"2","filters":[
			{"field":"Prompt tokens","operator":"LESS_THAN_OR_EQUAL","values":["0333"]}]}]}`
	if _, err := svc.CreatePlan("org", "actor", &model.SubscriptionPlan{Handle: "gold", Name: "Gold"}, []byte(body)); err != nil {
		t.Fatalf("CreatePlan: %v", err)
	}
	for i, want := range [][]model.PriceFilter{
		{{Field: "Prompt tokens", Operator: "GREATER_THAN", Values: []string{"333"}}},
		{{Field: "Prompt tokens", Operator: "LESS_THAN_OR_EQUAL", Values: []string{"333"}}},
	} {
		if got := repo.pricing.Prices[i].Filters; !reflect.DeepEqual(got, want) {
			t.Fatalf("filters of price %d = %+v, want %+v", i+1, got, want)
		}
	}

	// The API Portal gets the filter by the property's name, with no event key.
	sent, err := json.Marshal(portalPricing(repo.pricing).Prices[0].Filters)
	if err != nil || string(sent) != `[{"field":"Prompt tokens","operator":"GREATER_THAN","values":["333"]}]` {
		t.Fatalf("sent to the portal %s, %v", sent, err)
	}
}

func TestCreatePlan_PricingIsCheckedBeforeThePlanIsCreated(t *testing.T) {
	calls := `{"meterId":"api-calls","pricingModel":"PER_UNIT","unitAmount":"0.01"}`
	usage := func(prices ...string) string {
		return `{"pricingType":"USAGE_BASED","currency":"USD","billingPeriod":"MONTH","prices":[` + strings.Join(prices, ",") + `]}`
	}
	byAPIType := func(operator, values string) string {
		return `{"meterId":"llm-input","pricingModel":"PER_UNIT","unitAmount":"1","filters":[{"field":"API type","operator":"` + operator +
			`","values":` + values + `}]}`
	}
	twentyOne := make([]string, 21)
	for i := range twentyOne {
		twentyOne[i] = fmt.Sprintf(`{"meterId":"meter-%d","pricingModel":"PER_UNIT","unitAmount":"1"}`, i)
	}
	cases := []struct{ body, msg string }{
		// A field the pricing does not take is refused, and the message says where it is, in the
		// API Portal's words.
		{`{"pricingModel":"PER_UNIT","currency":"USD","billingPeriod":"MONTH","unitAmount":"1","meterId":"api-calls"}`,
			"pricingModel is not a known field"},
		{usage(`{"meterId":"api-calls","pricingModel":"PER_UNIT","unitAmount":"1","recurringFee":"9"}`),
			"recurringFee of price 1 is not a known field"},
		{usage(calls, `{"meterId":"llm-input","pricingModel":"PER_UNIT","unitAmount":"1","conditionValues":[{"field":"API type","values":["LlmProvider"]}]}`),
			"conditionValues of price 2 is not a known field"},
		{usage(`{"displayName":"API calls","meterId":"api-calls","pricingModel":"PER_UNIT","unitAmount":"1"}`),
			"displayName of price 1 is not a known field"},
		{usage(`{"meterId":"api-calls","pricingModel":"PER_UNIT","unitQuantitiy":1000,"unitAmount":"1"}`),
			"unitQuantitiy of price 1 is not a known field"},
		{usage(`{"meterId":"api-calls","pricingModel":"PER_UNIT","unitAmount":"1","filters":[{"field":"Status code","operator":"EQUALS","values":["200"]},{"field":"Status code","operator":"EQUALS","value":"404"}]}`),
			"value of filter 2 of price 1 is not a known field"},
		{usage(`{"meterId":"api-calls","pricingModel":"VOLUME","tiers":[{"upTo":10,"unitAmount":"1"},{"upto":null,"unitAmount":"0.5"}]}`),
			"upto of tier 2 of price 1 is not a known field"},
		// A part's own fields are checked before the parts it holds, as the portal's schema check does.
		{`{"pricingType":"USAGE_BASED","currency":"USD","prices":[{"colour":"red"}],"period":"MONTH"}`,
			"period is not a known field"},
		{`{"pricingType":"FLAT_RATE","currency":"USD","billingPeriod":"MONTH","flatAmount":"1","createdAt":"2026-10-22T00:00:00Z"}`,
			"createdAt is read-only"},
		{`{"currency":"USD","billingPeriod":"MONTH","flatAmount":"20.00"}`, "pricingType must be one of FLAT_RATE, USAGE_BASED"},
		{`{"pricingType":"FLAT_RATE","currency":"USD","billingPeriod":"MONTH","flatAmount":"20.00","prices":[` + calls + `]}`,
			"A flat rate plan has no usage prices"},
		{`{"pricingType":"FLAT_RATE","currency":"USD","billingPeriod":"MONTH"}`, "flatAmount is required"},
		{`{"pricingType":"FLAT_RATE","currency":"USD","billingPeriod":"MONTH","flatAmount":"0"}`,
			"flatAmount must be more than 0. Create a free plan instead."},
		{`{"pricingType":"USAGE_BASED","currency":"USD","billingPeriod":"MONTH","flatAmount":"20.00","prices":[` + calls + `]}`,
			"A usage based plan has no flat amount"},
		{usage(), "A usage based plan needs 1 to 20 prices"},
		{usage(twentyOne...), "A usage based plan needs 1 to 20 prices"},
		{usage(byAPIType("IN", `["LlmProvider","Mcp"]`), calls, byAPIType("NOT_EQUALS", `["LlmProxy"]`)),
			"Prices 1 and 3 both count the same requests of the meter llm-input; give them different filters."},
		{usage(calls, `{"meterId":"api-calls","pricingModel":"VOLUME","tiers":[{"upTo":null,"unitAmount":"1"}]}`),
			"Prices 1 and 2 both count the same requests of the meter api-calls; give them different filters."},
		{usage(`{"meterId":"api-calls","pricingModel":"VOLUME","tiers":[{"upTo":100,"unitAmount":"1"},{"upTo":100,"unitAmount":"1"},{"upTo":null,"unitAmount":"1"}]}`),
			"Each tier of price 1 needs an upTo greater than the tier before it"},
		{usage(calls, byAPIType("MATCHES", `["Llm"]`)),
			"The operator of filter 1 of price 2 must be one of EQUALS, NOT_EQUALS, IN, NOT_IN, STARTS_WITH, GREATER_THAN, GREATER_THAN_OR_EQUAL, LESS_THAN, LESS_THAN_OR_EQUAL"},
		{usage(byAPIType("EQUALS", `["LlmProvider","Agent"]`)), "price 1: Operator EQUALS takes exactly one value"},
		{usage(`{"meterId":"api-calls","pricingModel":"PER_UNIT","unitAmount":"1","filters":[{"field":"Status code","operator":"GREATER_THAN","values":["4xx"]}]}`),
			"price 1: A comparison on Status code takes a whole number from 0 to 1000000000000"},
		{usage(`{"meterId":"api-calls","pricingModel":"PER_UNIT","unitAmount":"1","filters":[{"field":"Status code","operator":"GREATER_THAN","values":["499"]},{"field":"status code","operator":"NOT_EQUALS","values":["503"]}]}`),
			"price 1 filters on Status code more than once"},
		{usage(`{"meterId":"api-calls","pricingModel":"PER_UNIT","unitAmount":"1","filters":[{"field":"` + strings.Repeat("n", 41) + `","operator":"EQUALS","values":["a"]}]}`),
			"field of filter 1 of price 1 must be 1 to 40 characters"},
		{usage(`{"meterId":"api-calls","pricingModel":"PER_UNIT","unitAmount":"1","filters":[{"field":"Status code","operator":"EQUALS","values":[true]}]}`),
			"The request body is not a valid plan pricing"},
		{usage(`{"meterId":"api-calls","pricingModel":"FLAT"}`), "pricingModel of price 1 must be one of PER_UNIT, VOLUME, GRADUATED"},
		{usage(`{"meterId":"api-calls","pricingModel":"VOLUME","tiers":[{"upTo":10,"unitAmount":"1"},{"upTo":null,"unitAmount":"0.5"}],"unitAmount":"1"}`),
			"A VOLUME price (price 1) does not take unitAmount"},
		{`{"pricingType":"FLAT_RATE","currency":"USD","billingPeriod":"WEEK","flatAmount":"1"}`, "billingPeriod must be one of MONTH, YEAR"},
		{usage(calls, `{"meterId":"no-such-meter","pricingModel":"PER_UNIT","unitAmount":"1"}`), "Unknown meter: no-such-meter"},
		// Each filter names one of its meter's properties: api-calls has Status code, llm-input API type
		// and Prompt tokens.
		{usage(calls, `{"meterId":"llm-input","pricingModel":"PER_UNIT","unitAmount":"1","filters":[{"field":"HTTP method","operator":"EQUALS","values":["POST"]}]}`),
			"price 2: the meter llm-input has no property HTTP method"},
		{usage(`{"meterId":"api-calls","pricingModel":"PER_UNIT","unitAmount":"1","filters":[{"field":"Status code","operator":"EQUALS","values":["200"]},{"field":"api type","operator":"EQUALS","values":["LlmProvider"]}]}`),
			"price 1: the meter api-calls has no property api type"},
		{usage(`{"meterId":"api-calls","pricingModel":"PER_UNIT","unitAmount":"1","filters":[{"field":"Prompt tokens","operator":"GREATER_THAN","values":["0"]}]}`),
			"price 1: the meter api-calls has no property Prompt tokens"},
		// A filter reads the key of the property it names, so it has no event key of its own.
		{usage(`{"meterId":"llm-input","pricingModel":"PER_UNIT","unitAmount":"1","filters":[{"field":"API type","eventKey":"metadata.apiType","operator":"EQUALS","values":["LlmProvider"]}]}`),
			"eventKey of filter 1 of price 1 is not a known field"},
		{`[1]`, "The request body is not a valid plan pricing"},
	}
	for _, c := range cases {
		svc, repo := newPricingTestService()
		_, err := svc.CreatePlan("org", "actor", &model.SubscriptionPlan{Handle: "gold", Name: "Gold"}, []byte(c.body))
		var appErr *apperror.Error
		if !apperror.ValidationFailed.Is(err) || !errors.As(err, &appErr) || appErr.Message != c.msg {
			t.Errorf("%s: want validation error %q, got %v", c.body, c.msg, err)
		}
		if repo.creates != 0 {
			t.Errorf("%s: no plan may be created with invalid pricing", c.body)
		}
	}
}

// A plan can't be created or renamed to the name of another plan of the organization, deprecated ones
// included: gateways keep plans by name. A plan the API Portal sends with such a name is still taken.
func TestPlanNames_AreUniqueInTheOrganization(t *testing.T) {
	svc, repo := newPlanTestService()
	deprecatedAt := time.Now()
	repo.plans["old"] = &model.SubscriptionPlan{UUID: "u-old", Handle: "old", Name: "Legacy", DeprecatedAt: &deprecatedAt}

	if _, err := svc.CreatePlan("org-1", "actor", &model.SubscriptionPlan{Handle: "gold-2", Name: "Gold"}, nil); !apperror.SubscriptionPlanNameExists.Is(err) {
		t.Fatalf("creating a second Gold: err = %v, want SUBSCRIPTION_PLAN_NAME_EXISTS", err)
	}
	if _, err := svc.CreatePlan("org-1", "actor", &model.SubscriptionPlan{Handle: "legacy-2", Name: "Legacy"}, nil); !apperror.SubscriptionPlanNameExists.Is(err) {
		t.Fatalf("reusing a deprecated plan's name: err = %v, want SUBSCRIPTION_PLAN_NAME_EXISTS", err)
	}
	legacy := "Legacy"
	if _, err := svc.UpdatePlan("gold", "org-1", "actor", &model.SubscriptionPlanUpdate{Name: &legacy}); !apperror.SubscriptionPlanNameExists.Is(err) {
		t.Fatalf("renaming to a taken name: err = %v, want SUBSCRIPTION_PLAN_NAME_EXISTS", err)
	}
	gold := "Gold"
	if _, err := svc.UpdatePlan("gold", "org-1", "actor", &model.SubscriptionPlanUpdate{Name: &gold}); err != nil {
		t.Fatalf("saving a plan with its own name: %v", err)
	}
	if _, err := svc.UpsertPlanFromWebhook("org-1", "portal-gold", "Gold", "", nil, nil, nil, time.Now()); err != nil {
		t.Fatalf("a portal plan named like another plan is still taken: %v", err)
	}
}
