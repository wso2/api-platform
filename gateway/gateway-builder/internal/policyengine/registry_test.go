package policyengine

import "testing"

func TestExternalRef(t *testing.T) {
	local := map[string]interface{}{"$ref": "#/$defs/p", "$defs": map[string]interface{}{"p": map[string]interface{}{}}}
	if got := externalRef(local, 0); got != "" {
		t.Errorf("local ref reported: %q", got)
	}
	nested := map[string]interface{}{"allOf": []interface{}{map[string]interface{}{"$ref": "common.yaml#/params"}}}
	if got := externalRef(nested, 0); got != "common.yaml#/params" {
		t.Errorf("got %q", got)
	}
	if got := externalRef(nil, 0); got != "" {
		t.Errorf("nil schema: %q", got)
	}
}
