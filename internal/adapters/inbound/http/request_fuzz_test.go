package http

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"pgregory.net/rapid"

	"github.com/claudioed/shipping-and-tracking/internal/adapters/outbound/memory"
	"github.com/claudioed/shipping-and-tracking/internal/application/shipto"
	"github.com/claudioed/shipping-and-tracking/internal/application/usecases"
	"github.com/claudioed/shipping-and-tracking/internal/domain/label"
	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// decodeBody is what every handler does first: decodeJSON into the request struct.
func decodeBody(body []byte, dst any) error {
	return decodeJSON(httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body)), dst)
}

func fuzzSeeds(f *testing.F, seeds ...string) {
	f.Helper()
	for _, s := range seeds {
		f.Add([]byte(s))
	}
}

// requireValidation: a body that decodes but whose command() is refused must be the 422 validation-failed problem.
func requireValidation(t *testing.T, body []byte, err error) {
	t.Helper()
	if err != nil && problemFor(err) != validationFailed {
		t.Fatalf("body %q: refused with %v, which is not the validation-failed problem", body, err)
	}
}

// FuzzIssueLabelRequestCommand: any body either fails to decode (a malformed request) or yields a command that is
// valid or refused as validation-failed; an accepted command has every bound of the REST contract.
func FuzzIssueLabelRequestCommand(f *testing.F) {
	fuzzSeeds(f, `{"poNumber":"PO-1","packageNo":1,"assignmentId":"a1","orderId":"o1","tier":"NEXT_DAY"}`,
		`{"poNumber":"","packageNo":0}`, `{"poNumber":"PO-1","packageNo":2147483648,"assignmentId":"a1","orderId":"o1","tier":"NEXT_DAY"}`, `{"tier":"FAST"}`, `{"poNumber":null}`, `{"packageNo":1.5}`)
	f.Fuzz(func(t *testing.T, body []byte) {
		var req issueLabelRequest
		if err := decodeBody(body, &req); err != nil {
			return
		}
		cmd, err := req.command()
		requireValidation(t, body, err)
		if err != nil {
			return
		}
		for _, v := range []string{cmd.PONumber, cmd.AssignmentID, cmd.OrderID} {
			if v == "" || len(v) > maxFieldLen {
				t.Fatalf("body %q accepted a field of %d bytes", body, len(v))
			}
		}
		if !cmd.Tier.Valid() || cmd.PackageNo < 1 || cmd.PackageNo > maxInt32 {
			t.Fatalf("body %q accepted tier %q packageNo %d", body, cmd.Tier, cmd.PackageNo)
		}
	})
}

// FuzzIssueReturnLabelRequestCommand: as above for the return label; an optional destination is either absent
// (empty) or within its bound, and an explicit null is refused.
func FuzzIssueReturnLabelRequestCommand(f *testing.F) {
	fuzzSeeds(f, `{"returnAuthorizationId":"ra-1","orderId":"o1","packageNo":1,"destinationNodeId":"node-1"}`,
		`{"returnAuthorizationId":"ra-1","orderId":"o1","packageNo":1,"destinationPostalPrefix":"01310"}`,
		`{"destinationNodeId":null}`, `{"destinationPostalPrefix":""}`, `{}`)
	f.Fuzz(func(t *testing.T, body []byte) {
		var req issueReturnLabelRequest
		if err := decodeBody(body, &req); err != nil {
			return
		}
		cmd, err := req.command()
		requireValidation(t, body, err)
		if err != nil {
			return
		}
		if cmd.ReturnAuthorizationID == "" || len(cmd.ReturnAuthorizationID) > maxFieldLen || cmd.OrderID == "" || len(cmd.OrderID) > maxFieldLen ||
			len(cmd.DestinationNodeID) > maxFieldLen || len(cmd.DestinationPostalPrefix) > label.MaxPostalPrefix ||
			cmd.PackageNo < 1 || cmd.PackageNo > maxInt32 {
			t.Fatalf("body %q accepted %+v", body, cmd)
		}
	})
}

// FuzzRecordScanRequestCommand: an accepted scan has a known type, an instant in UTC and ids within their bounds.
func FuzzRecordScanRequestCommand(f *testing.F) {
	fuzzSeeds(f, `{"scanId":"s1","nodeId":"n1","scanType":"DEPARTURE","at":"2026-11-14T10:00:00Z"}`,
		`{"scanId":"s1","nodeId":"n1","scanType":"departure","at":"2026-11-14T10:00:00+03:00"}`,
		`{"scanId":"s1","nodeId":"n1","scanType":"DELIVERED","at":"0001-01-01T00:00:00Z"}`,
		`{"scanId":"s1","nodeId":"`+strings.Repeat("n", maxFieldLen+1)+`","scanType":"DEPARTURE","at":"2026-11-14T10:00:00Z"}`, `{"at":null}`, `{"at":"yesterday"}`)
	f.Fuzz(func(t *testing.T, body []byte) {
		var req recordScanRequest
		if err := decodeBody(body, &req); err != nil {
			return
		}
		cmd, err := req.command("RN1")
		requireValidation(t, body, err)
		if err != nil {
			return
		}
		if !cmd.Type.Valid() || cmd.At.IsZero() || cmd.At.Location() != time.UTC || cmd.ScanID == "" || len(cmd.ScanID) > shared.MaxScanID ||
			cmd.NodeID == "" || len(cmd.NodeID) > maxFieldLen || cmd.TrackingNumber != "RN1" {
			t.Fatalf("body %q accepted %+v", body, cmd)
		}
	})
}

// FuzzCarrierEventRequestCommand: an accepted carrier event has every required field within its bound, an instant in
// UTC, and optional codes that are empty or within their bound.
func FuzzCarrierEventRequestCommand(f *testing.F) {
	fuzzSeeds(f, `{"carrierId":"crr-a","carrierEventId":"e1","trackingNumber":"RN1","status":"DELIVERED","at":"2026-11-14T10:00:00Z","proofCode":"p"}`,
		`{"carrierId":"crr-a","carrierEventId":"e1","trackingNumber":"RN1","status":"DELIVERED","at":"2026-11-14T10:00:00Z","locationCode":""}`,
		`{"carrierId":"crr-a","carrierEventId":"e1","trackingNumber":"RN1","status":"DELIVERED","at":"0001-01-01T00:00:00Z"}`,
		`{"proofCode":null}`, `{}`)
	f.Fuzz(func(t *testing.T, body []byte) {
		var req carrierEventRequest
		if err := decodeBody(body, &req); err != nil {
			return
		}
		cmd, err := req.command()
		requireValidation(t, body, err)
		if err != nil {
			return
		}
		for _, v := range []string{cmd.CarrierID, string(cmd.TrackingNumber), cmd.Status} {
			if v == "" || len(v) > maxFieldLen {
				t.Fatalf("body %q accepted a field of %d bytes", body, len(v))
			}
		}
		if cmd.CarrierEventID == "" || len(cmd.CarrierEventID) > shared.MaxScanID/2 || cmd.At.IsZero() || cmd.At.Location() != time.UTC ||
			len(cmd.ProofCode) > maxProofLen || len(cmd.LocationCode) > maxProofLen {
			t.Fatalf("body %q accepted %+v", body, cmd)
		}
	})
}

// TestIdempotencyKeyIsPrintableASCIIOfBoundedLengthProp: a key is accepted exactly when it is 1 to 128 bytes of
// printable ASCII (0x20..0x7e).
func TestIdempotencyKeyIsPrintableASCIIOfBoundedLengthProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		key := rapid.OneOf(rapid.StringMatching(`[ -~]{0,130}`), rapid.String(),
			rapid.Map(rapid.StringMatching(`[ -~]{1,127}`), func(s string) string { return s + "\x7f" })).Draw(rt, "key")
		want := len(key) >= 1 && len(key) <= MaxIdempotencyKeyLen
		for i := 0; want && i < len(key); i++ {
			want = key[i] >= 0x20 && key[i] <= 0x7e
		}
		if got := validIdempotencyKey(key); got != want {
			rt.Fatalf("validIdempotencyKey(%q) = %v, want %v", key, got, want)
		}
	})
}

// fuzzRouter is the real router over the real use cases and the in-memory store, with one label and journey issued.
func fuzzRouter(tb testing.TB) http.Handler {
	tb.Helper()
	s := memory.NewStore()
	gw := memory.NewShipToGateway()
	gw.Put("ord-1", shipto.Address{Name: "Ana Example", Line1: "10 Sample Street", City: "Sampletown", Region: "SP", PostalCode: "01310-100", CountryCode: "BR"})
	d := usecases.Deps{
		Labels: s.Labels(), Snapshots: s.Snapshots(), Journeys: s.Journeys(), Catalog: s.Catalog(), Inbox: s.Inbox(), Outbox: s.Outbox(),
		UoW: s.UnitOfWork(), Clock: memory.NewClock(time.Date(2026, 11, 14, 11, 0, 0, 0, time.UTC)), IDs: &memory.SequentialIDs{}, ShipTo: gw,
		Sealer: memory.MarkSealer{}, StopKeys: memory.HashKeyer{}, NodeDestinations: s.NodeDestinations(), PickupPoints: s.Points(),
	}
	if _, err := usecases.NewIssueLabel(d).Execute(context.Background(), usecases.IssueLabelCmd{
		PONumber: "PO-1", PackageNo: 1, AssignmentID: "asg-1", OrderID: "ord-1", Tier: shared.TierNextDay}); err != nil {
		tb.Fatalf("IssueLabel: %v", err)
	}
	return NewRouter(&Server{
		IssueLabel: usecases.NewIssueLabel(d), IssueReturnLabel: usecases.NewIssueReturnLabel(d), VoidLabel: usecases.NewVoidLabel(d),
		RecordScan: usecases.NewRecordScan(d), ReportCarrierEvent: usecases.NewReportCarrierEvent(d), GetJourney: usecases.NewGetJourney(d),
	}, nil, "")
}

// FuzzRouterNeverAnswersAServerError: any method, any path parameter and any body against the real router (in-memory
// store, never-failing fakes) is answered with a 2xx or a 4xx problem+json: never a 5xx, never a non-JSON error body,
// never a panic (the Recoverer would turn one into a 500, which this fuzz refuses).
func FuzzRouterNeverAnswersAServerError(f *testing.F) {
	f.Add(uint8(0), uint8(0), "RN000000000000001", []byte(`{"scanId":"s1","nodeId":"n1","scanType":"PICKUP_DEPARTURE","at":"2026-11-14T10:00:00Z"}`))
	f.Add(uint8(0), uint8(1), "lbl-1", []byte(`{"reason":"damaged"}`))
	f.Add(uint8(0), uint8(2), "", []byte(`{"poNumber":"PO-2","packageNo":1,"assignmentId":"a","orderId":"ord-1","tier":"STANDARD"}`))
	f.Add(uint8(0), uint8(3), "", []byte(`{"returnAuthorizationId":"ra-1","orderId":"ord-1","packageNo":1,"destinationPostalPrefix":"01310"}`))
	f.Add(uint8(0), uint8(4), "", []byte(`{"carrierId":"c","carrierEventId":"e","trackingNumber":"RN000000000000001","status":"DELIVERED","at":"2026-11-14T10:00:00Z"}`))
	f.Add(uint8(1), uint8(5), "RN000000000000001", []byte(nil))
	f.Add(uint8(1), uint8(5), "a\x00b", []byte(nil))
	f.Add(uint8(2), uint8(0), "%2e%2e", []byte(`{}`))
	methods := []string{http.MethodPost, http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodPatch}
	paths := []string{"/journeys/%s/scans", "/labels/%s/voids", "/labels", "/return-labels", "/carrier-events", "/journeys/%s", "/%s", "/healthz", "/readyz"}
	f.Fuzz(func(t *testing.T, m, p uint8, seg string, body []byte) {
		path := paths[int(p)%len(paths)]
		path = strings.Replace(path, "%s", seg, 1)
		if !utf8.ValidString(path) {
			t.Skip()
		}
		req := &http.Request{Method: methods[int(m)%len(methods)], URL: &url.URL{Path: path}, Header: http.Header{},
			Body: io.NopCloser(bytes.NewReader(body)), RemoteAddr: "192.0.2.1:1"}
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		fuzzRouter(t).ServeHTTP(rec, req.WithContext(t.Context()))
		if rec.Code >= 500 {
			t.Fatalf("%s %q body %q answered %d: %s", req.Method, path, body, rec.Code, rec.Body.String())
		}
		if rec.Code >= 400 {
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") || !json.Valid(rec.Body.Bytes()) {
				t.Fatalf("%s %q answered %d with content type %q and body %q", req.Method, path, rec.Code, ct, rec.Body.String())
			}
		}
	})
}
