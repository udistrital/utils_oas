package request

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type call func(ctx context.Context, url string, target any) (int, error)

var calls = map[string]call{
	"GET": GetWithContext,
	"GET with total count": func(ctx context.Context, url string, target any) (int, error) {
		status, _, err := GetWithTotalCount(ctx, url, target)
		return status, err
	},
	"POST": func(ctx context.Context, url string, target any) (int, error) {
		return PostWithContext(ctx, url, map[string]any{"a": 1}, target)
	},
	"PUT": func(ctx context.Context, url string, target any) (int, error) {
		return PutWithContext(ctx, url, map[string]any{"a": 1}, target)
	},
	"PATCH": func(ctx context.Context, url string, target any) (int, error) {
		return PatchWithContext(ctx, url, map[string]any{"a": 1}, target)
	},
	"DELETE": DeleteWithContext,
}

func newServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestResponseBody(t *testing.T) {
	for name, do := range calls {
		t.Run(name, func(t *testing.T) {
			var got map[string]any
			status, err := do(context.Background(), newServer(t, http.StatusOK, `{"Id":1}`).URL, &got)
			if status != http.StatusOK || err != nil || got["Id"] != float64(1) {
				t.Errorf("200: got %d, %v, %v", status, got, err)
			}

			got = nil
			status, err = do(context.Background(), newServer(t, http.StatusNoContent, "").URL, &got)
			if status != http.StatusNoContent || err != nil || got != nil {
				t.Errorf("204: got %d, %v, %v, want no error", status, got, err)
			}

			// Callers rely on io.EOF to detect a 200 without body.
			_, err = do(context.Background(), newServer(t, http.StatusOK, "").URL, &got)
			if !errors.Is(err, ErrResponseDecode) || !errors.Is(err, io.EOF) {
				t.Errorf("200 without body: got %v, want ErrResponseDecode and io.EOF", err)
			}

			status, err = do(context.Background(), newServer(t, http.StatusNotFound, "{}").URL, &got)
			if status != http.StatusNotFound || err == nil {
				t.Errorf("404: got %d, %v, want an error", status, err)
			}
		})
	}
}

func TestErrorsOmitURL(t *testing.T) {
	closed := newServer(t, http.StatusOK, "{}")
	closed.Close()

	for name, do := range calls {
		t.Run(name, func(t *testing.T) {
			for _, base := range []string{closed.URL, "http://bad host"} {
				var got any
				status, err := do(context.Background(), base+"/persona?query=Numero:1012345678", &got)
				if status != 0 || err == nil {
					t.Fatalf("got %d, %v, want an error without status", status, err)
				}
				if strings.Contains(err.Error(), "1012345678") || strings.Contains(err.Error(), "/persona") {
					t.Errorf("the error shows the URL: %v", err)
				}
			}
		})
	}
}

// Callers use these checks to answer 504 instead of 502.
func TestTimeoutIsStillDetected(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	check := func(t *testing.T, ctx context.Context) {
		t.Helper()
		var got any
		_, err := GetWithContext(ctx, srv.URL, &got)
		var netErr net.Error
		if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &netErr) || !netErr.Timeout() {
			t.Errorf("got %v, want a timeout", err)
		}
	}

	t.Run("context deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		check(t, ctx)
	})

	t.Run("client timeout", func(t *testing.T) {
		previous := defaultClient
		defaultClient = &http.Client{Timeout: 20 * time.Millisecond}
		defer func() { defaultClient = previous }()
		check(t, context.Background())
	})
}
