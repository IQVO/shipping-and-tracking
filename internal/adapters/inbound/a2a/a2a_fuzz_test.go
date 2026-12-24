package a2a

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// FuzzGetJourneyArguments: any bytes as the skill arguments are either answered with the journey of the (trimmed)
// tracking number they name, or refused with a client problem (400 invalid-argument or 404 not-found). Never a 5xx or a
// validation-failed class, never a journey for a number that is not stored, never a panic.
func FuzzGetJourneyArguments(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `{"trackingNumber":"` + seededTracking + `"}`, `{"trackingNumber":"  ` + seededTracking + ` "}`,
		`{"TRACKINGNUMBER":"` + seededTracking + `"}`, `{"trackingNumber":""}`, `{"trackingNumber":"a\u0000b"}`,
		`{"trackingNumber":"x","extra":1}`, `{"trackingNumber":"` + seededTracking + `","extra":1}`, `{"trackingNumber":7}`, `[]`, `null`, `{"trackingNumber":"RN0000000000000001"}{}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, args []byte) {
		deps := depsOver(seededJourneys(t))
		dto, p := deps.getJourney(t.Context(), json.RawMessage(args))
		named, onlyKnownKey := fuzzNamedTracking(args)
		if named == "\x00ambiguous" {
			t.Skip() // several keys that differ only by case: which one wins is encoding/json's rule, not ours
		}
		if p != nil {
			if (p.Type != "invalid-argument" || p.Status != 400) && (p.Type != "not-found" || p.Status != 404) {
				t.Fatalf("args %q answered problem %s (%d): %s", args, p.Type, p.Status, p.Detail)
			}
			if onlyKnownKey && (named == seededTracking || named == "RN0000000000000001") {
				t.Fatalf("args %q name a stored journey but were answered %s", args, p.Type)
			}
			return
		}
		if !onlyKnownKey || dto.TrackingNumber != named || !shared.TrackingNumber(named).Valid() {
			t.Fatalf("args %q (tracking %q, only known key %v) answered journey %q", args, named, onlyKnownKey, dto.TrackingNumber)
		}
	})
}

// fuzzNamedTracking restates the argument contract independently of decodeStrict: the arguments are one JSON object
// whose only keys are "trackingNumber" (any case) with a string value; the number is that value trimmed.
func fuzzNamedTracking(args []byte) (tracking string, ok bool) {
	trimmed := bytes.TrimSpace(args)
	if len(trimmed) == 0 {
		return "", true // absent arguments are the empty object
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return "", false
	}
	if len(obj) > 1 {
		for k := range obj {
			if !strings.EqualFold(k, "trackingNumber") {
				return "", false
			}
		}
		return "\x00ambiguous", true
	}
	for k, v := range obj {
		if !strings.EqualFold(k, "trackingNumber") {
			return "", false
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return "", false
		}
		tracking = strings.TrimSpace(s)
	}
	return tracking, true
}

// FuzzSkillRequestParsing: any text in the first part of a message either parses to a request that names a skill and
// came from one JSON object, or is answered as a malformed-skill-request 400; answer() always returns one agent
// message holding exactly one of data or problem, whatever the text.
func FuzzSkillRequestParsing(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `{"skill":"get_journey","arguments":{"trackingNumber":"` + seededTracking + `"}}`, `{"skill":"nope"}`,
		`{"skill":"get_journey"}`, `{"skill":"get_journey","arguments":null}`, `{"skill":1}`, `{"skill":"get_journey","x":1}`, `not json`, `{"skill":"a"}}`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		ec := &a2asrv.ExecutorContext{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))}
		req, p := parseSkillRequest(ec)
		switch {
		case p != nil && (p.Type != "malformed-skill-request" || p.Status != 400):
			t.Fatalf("text %q answered problem %s (%d)", text, p.Type, p.Status)
		case p == nil && (req.Skill == "" || !json.Valid([]byte(strings.TrimSpace(text)))):
			t.Fatalf("text %q parsed to %+v", text, req)
		}
		ev := answer(t.Context(), depsOver(seededJourneys(t)), ec)
		msg, ok := ev.(*a2a.Message)
		if !ok || len(msg.Parts) != 2 {
			t.Fatalf("text %q answered %T", text, ev)
		}
		data, ok := msg.Parts[0].Content.(a2a.Data)
		if !ok {
			t.Fatalf("text %q: the first part is %T, want the data part", text, msg.Parts[0].Content)
		}
		raw, err := json.Marshal(data.Value)
		if err != nil {
			t.Fatalf("text %q: the envelope does not marshal: %v", text, err)
		}
		var env struct {
			Data    map[string]any `json:"data"`
			Problem map[string]any `json:"problem"`
		}
		if err := json.Unmarshal(raw, &env); err != nil || (len(env.Data) > 0) == (env.Problem != nil) {
			t.Fatalf("text %q: envelope %s must hold exactly one of data or problem (%v)", text, raw, err)
		}
	})
}
