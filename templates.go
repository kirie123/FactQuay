package main

import "encoding/json"

// Templates may define additive collections but cannot install executable code.
type Template struct {
	Collection string   `json:"collection"`
	Fields     []string `json:"fields"`
	Key        []string `json:"key"`
}

var templates = map[string]Template{
	"exception.create":  {Collection: "exceptions", Fields: []string{"title", "supplier", "order_no", "line", "delivery", "next_action"}, Key: []string{"supplier", "order_no", "line", "delivery"}},
	"hypothesis.create": {Collection: "hypotheses", Fields: []string{"title", "next_action", "next_action_at", "reason", "audience", "alternative", "validation"}},
}

func (t Template) validate(values M) {
	allowed := map[string]bool{}
	for _, field := range t.Fields {
		allowed[field] = true
	}
	for key, value := range values {
		_, ok := value.(string)
		require(allowed[key] && ok)
	}
	for _, key := range t.Key {
		require(safeID.MatchString(values.str(key)))
	}
}
func (t Template) apply(target *record, proposal record) {
	t.validate(target.Data)
	target.Collection = t.Collection
	target.Data["inference"] = proposal.Data.str("inference")
	target.Data["counterevidence"] = proposal.Data.str("counterevidence")
	if len(t.Key) > 0 {
		parts := []string{}
		for _, key := range t.Key {
			parts = append(parts, target.Data.str(key))
		}
		raw, e := json.Marshal(parts)
		check(e)
		target.Data["business_key"] = string(raw)
	}
}
