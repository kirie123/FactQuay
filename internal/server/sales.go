package server

import (
	"regexp"
	"time"
)

var amountPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,14})(\.[0-9]{1,4})?$`)
var currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

// Data exposed outside the manager role must use the same field projection,
// including nested proposed values and snapshot reads.
func (q *request) visible(v record) record {
	if q.role != "manager" {
		for _, k := range []string{"amount", "currency", "payment_ref", "contact_detail"} {
			delete(v.Data, k)
			if fields, ok := v.Data["values"].(map[string]any); ok {
				delete(fields, k)
			}
		}
	}
	return v
}

func (q *request) salesProposal(kind string, v, data M) {
	require(v.Str("title") != "")
	for _, value := range v {
		_, ok := value.(string)
		require(ok)
	}
	if v.Str("amount") != "" || v.Str("currency") != "" {
		q.allow("sales", "manager")
		require(amountPattern.MatchString(v.Str("amount")) && currencyPattern.MatchString(v.Str("currency")))
	}
	if kind == "company.create" {
		require(validID(v.Str("registration")) && validID(v.Str("jurisdiction")))
		return
	}
	ref := object(q.input["target"])
	source := q.get(ref.Str("id"), false)
	equalRevision(ref["revision"], source.Revision)
	data["parent"] = source.ID
	data["baseline"] = source.Revision
	switch kind {
	case "contact.create":
		q.allow("sales", "manager")
		require(source.Collection == "companies" && v.Str("contact_detail") != "")
		for _, key := range []string{"from", "until"} {
			if v.Str(key) != "" {
				_, err := time.Parse(time.DateOnly, v.Str(key))
				require(err == nil)
			}
		}
		require(v.Str("until") == "" || v.Str("until") >= v.Str("from"))
	case "opportunity.advance":
		require(source.Collection == "opportunities" && source.State == "open")
		switch v.Str("stage") {
		case "qualified", "quoted", "negotiating":
		case "won", "lost":
			require(v.Str("reason") != "")
		default:
			fail(422, "INVALID_INPUT")
		}
	case "payment.record":
		q.allow("sales", "manager")
		require(source.Collection == "opportunities" && source.State == "won" && validID(v.Str("payment_ref")) && v.Str("amount") != "")
		_, err := time.Parse(time.DateOnly, v.Str("paid_on"))
		require(err == nil)
	default:
		fail(422, "INVALID_INPUT")
	}
}

func (q *request) applySales(kind string, values M, source *record, proposal *record) {
	if source.ID != "" {
		equalRevision(proposal.Data["baseline"], source.Revision)
	}
	target := record{Owner: proposal.Owner, Data: M{"title": values.Str("title")}}
	if source.ID != "" {
		target.Data["parent"] = source.ID
	}
	var keys []string
	switch kind {
	case "company.create":
		target.Collection = "companies"
		keys = []string{"registration", "jurisdiction"}
	case "contact.create":
		target.Collection = "contacts"
		keys = []string{"contact_detail", "from", "until"}
	case "payment.record":
		target.Collection = "payments"
		keys = []string{"amount", "currency", "payment_ref", "paid_on"}
	case "opportunity.advance":
		source.Data["stage"] = values.Str("stage")
		if values.Str("amount") != "" {
			source.Data["amount"] = values.Str("amount")
			source.Data["currency"] = values.Str("currency")
		}
		if values.Str("stage") == "won" || values.Str("stage") == "lost" {
			source.State = values.Str("stage")
			source.Data["reason"] = values.Str("reason")
		}
		q.save(*source, "opportunity.advanced")
		proposal.Data["result"] = source.ID
		return
	default:
		fail(422, "INVALID_INPUT")
	}
	for _, key := range keys {
		if val := values.Str(key); val != "" {
			target.Data[key] = val
		}
	}
	proposal.Data["result"] = q.save(target, target.Collection+".created").ID
}
