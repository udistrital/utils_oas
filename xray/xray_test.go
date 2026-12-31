package xray

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-xray-sdk-go/v2/xray"
	beegoCtx "github.com/beego/beego/v2/server/web/context"
)

func TestBeginSubsegmentNilContext(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "http://example.com", nil)

	ctx, seg := BeginSubsegment(nil, req)
	if ctx != nil || seg != nil {
		t.Fatalf("expected nil ctx and segment, got %v, %v", ctx, seg)
	}
}

func TestBeginSubsegmentNoSegmentInContext(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "http://example.com", nil)

	_, seg := BeginSubsegment(context.Background(), req)
	if seg != nil {
		t.Fatalf("expected nil segment, got %v", seg)
	}
}

func TestBeginSegmentSecWithoutIncomingSegment(t *testing.T) {
	globalCtx = nil
	req, _ := http.NewRequest(http.MethodGet, "http://example.com", nil)

	if seg := BeginSegmentSec(req); seg != nil {
		t.Fatalf("expected nil segment, got %v", seg)
	}
	// CloseSubsegment must tolerate the nil segment returned above.
	CloseSubsegment(nil, nil, nil)
}

func TestIsLocalhost(t *testing.T) {
	cases := map[string]bool{
		"localhost":             true,
		"localhost:8080":        true,
		"LOCALHOST:8080":        true,
		"127.0.0.1":             true,
		"127.0.0.1:8080":        true,
		"127.1.2.3:80":          true,
		"[::1]:8080":            true,
		"::1":                   true,
		"pruebas.example.com":   false,
		"api.udistrital.edu.co": false,
		"10.0.0.5:8080":         false,
		"localhost.evil.com":    false,
		"":                      false,
	}
	for host, want := range cases {
		if got := isLocalhost(host); got != want {
			t.Errorf("isLocalhost(%q) = %v, want %v", host, got, want)
		}
	}
}

func newBeegoCtx(t *testing.T, host, traceHeader string) *beegoCtx.Context {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://"+host+"/v1/arbol/1", nil)
	req.Host = host
	if traceHeader != "" {
		req.Header.Set(traceIDKey, traceHeader)
	}
	ctx := beegoCtx.NewContext()
	ctx.Reset(httptest.NewRecorder(), req)
	return ctx
}

func TestBeginSegmentSkipsLocalhost(t *testing.T) {
	globalCtx = nil
	ctx := newBeegoCtx(t, "127.0.0.1:8080", "")

	beginSegment(ctx)

	if seg := xray.GetSegment(ctx.Request.Context()); seg != nil {
		t.Fatalf("expected no segment for loopback host, got %v", seg)
	}
	if globalCtx != nil {
		t.Fatal("expected globalCtx to stay nil for loopback host")
	}
}

func TestBeginSegmentContinuesIncomingTrace(t *testing.T) {
	const traceID = "1-5759e988-bd862e3fe1be46a994272793"
	const parentID = "53995c3f42cd8ad8"
	ctx := newBeegoCtx(t, "api.example.com", "Root="+traceID+";Parent="+parentID+";Sampled=1")

	beginSegment(ctx)

	seg := xray.GetSegment(ctx.Request.Context())
	if seg == nil {
		t.Fatal("expected a segment in the request context")
	}
	if seg.TraceID != traceID || seg.ParentID != parentID {
		t.Fatalf("got TraceID=%q ParentID=%q, want %q / %q", seg.TraceID, seg.ParentID, traceID, parentID)
	}
	if !seg.Sampled {
		t.Fatal("expected upstream Sampled=1 to be honored")
	}
	if req := seg.GetHTTP().GetRequest(); req.Method != http.MethodGet || req.URL != "http://api.example.com/v1/arbol/1" {
		t.Fatalf("got request data %q %q, want GET http://api.example.com/v1/arbol/1", req.Method, req.URL)
	}

	EndSegment(ctx)
	if seg.GetHTTP().GetResponse().Status != http.StatusOK {
		t.Fatalf("got response status %d, want 200", seg.GetHTTP().GetResponse().Status)
	}
	if seg.InProgress {
		t.Fatal("expected EndSegment to close the segment")
	}
}

func TestBeginSegmentKeepsTraceIDWhenHeaderHasNoRoot(t *testing.T) {
	ctx := newBeegoCtx(t, "api.example.com", "Sampled=1")

	beginSegment(ctx)

	seg := xray.GetSegment(ctx.Request.Context())
	if seg == nil {
		t.Fatal("expected a segment in the request context")
	}
	if seg.TraceID == "" {
		t.Fatal("trace ID was overwritten with an empty value")
	}
	EndSegment(ctx)
}

func TestBeginSegmentHonorsNotSampled(t *testing.T) {
	ctx := newBeegoCtx(t, "api.example.com", "Root=1-5759e988-bd862e3fe1be46a994272793;Sampled=0")

	beginSegment(ctx)

	seg := xray.GetSegment(ctx.Request.Context())
	if seg == nil {
		t.Fatal("expected a segment in the request context")
	}
	if seg.Sampled {
		t.Fatal("expected upstream Sampled=0 to be honored")
	}
	EndSegment(ctx)
}

func TestTracesOmitQuery(t *testing.T) {
	const secret = "1012345678"
	const query = "?query=Numero:" + secret

	ctx := newBeegoCtx(t, "api.example.com", "")
	ctx.Request.URL.RawQuery = strings.TrimPrefix(query, "?")
	beginSegment(ctx)
	seg := xray.GetSegment(ctx.Request.Context())

	if got, want := seg.GetHTTP().GetRequest().URL, "http://api.example.com/v1/arbol/1"; got != want {
		t.Errorf("incoming URL = %q, want %q", got, want)
	}

	// The connection is refused, so the client returns an error with the full URL.
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	req, _ := http.NewRequestWithContext(ctx.Request.Context(), http.MethodGet, srv.URL+"/v1/datos_identificacion"+query, nil)
	_, subseg := BeginSubsegment(req.Context(), req)

	if got, want := subseg.GetHTTP().GetRequest().URL, srv.URL+"/v1/datos_identificacion"; got != want {
		t.Errorf("outgoing URL = %q, want %q", got, want)
	}

	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("expected a connection error")
	}
	CloseSubsegment(subseg, resp, err)
	EndSegment(ctx)

	if req.URL.RawQuery == "" || !strings.Contains(err.Error(), secret) {
		t.Error("the request and the caller's error must keep the query")
	}
	if !subseg.Fault || !strings.Contains(subseg.GetCause().Exceptions[0].Message, "/v1/datos_identificacion") {
		t.Errorf("the failure must stay recorded with its cause: %+v", subseg.GetCause())
	}
	for _, s := range []*xray.Segment{seg, subseg} {
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), secret) {
			t.Errorf("trace contains the query: %s", data)
		}
	}
}

func TestErrorWithoutQuery(t *testing.T) {
	if errorWithoutQuery(nil) != nil {
		t.Error("nil must stay nil")
	}
	if err := errors.New("boom"); errorWithoutQuery(err) != err {
		t.Error("errors without a URL must not change")
	}
}
