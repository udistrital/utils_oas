package request

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/udistrital/utils_oas/v2/xray"
)

const (
	authorizationKey = "Authorization"
	contentTypeKey   = "Content-Type"
	acceptHeader     = "Accept"
	contentTypeJSON  = "application/json"

	totalCountHeader = "Total-Count"
)

var ErrResponseDecode = errors.New("response body could not be decoded into target")

var defaultClient = &http.Client{Timeout: 30 * time.Second}

// GetWithContext makes a GET request to the given URL using the provided context.
// Checks for non-2xx HTTP status codes, and decodes the response body into target.
func GetWithContext(ctx context.Context, urlp string, target any) (int, error) {
	status, _, err := getWithHeaders(ctx, urlp, target)
	return status, err
}

func GetWithTotalCount(ctx context.Context, urlp string, target any) (status, total int, err error) {
	status, header, err := getWithHeaders(ctx, urlp, target)
	if err != nil {
		return status, 0, err
	}

	total, _ = strconv.Atoi(header.Get(totalCountHeader))

	return status, total, nil
}

func getWithHeaders(ctx context.Context, urlp string, target any) (int, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlp, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("could not create request: %w", withoutURL(err))
	}

	resp, err := doRequest(defaultClient, req)
	if err != nil {
		return 0, nil, fmt.Errorf("request failed: %w", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode > http.StatusIMUsed {
		return resp.StatusCode, resp.Header, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	if err := decodeBody(resp, target); err != nil {
		return resp.StatusCode, resp.Header, fmt.Errorf("%w: %w", ErrResponseDecode, err)
	}

	return resp.StatusCode, resp.Header, nil
}

// PostWithContext makes a POST request to the given URL using the provided context.
// It encodes body as JSON, checks for non-2xx HTTP status codes, and decodes the
// JSON response body into target.
func PostWithContext(ctx context.Context, urlp string, body, target any) (int, error) {
	b := new(bytes.Buffer)
	if body != nil {
		if err := json.NewEncoder(b).Encode(body); err != nil {
			return 0, fmt.Errorf("could not encode request body: %w", err)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, urlp, b)
	if err != nil {
		return 0, fmt.Errorf("could not create request: %w", withoutURL(err))
	}

	req.Header.Set(contentTypeKey, contentTypeJSON)

	resp, err := doRequest(defaultClient, req)
	if err != nil {
		return 0, fmt.Errorf("request failed: %w", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode > http.StatusIMUsed {
		return resp.StatusCode, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	if err := decodeBody(resp, target); err != nil {
		return resp.StatusCode, fmt.Errorf("%w: %w", ErrResponseDecode, err)
	}

	return resp.StatusCode, nil
}

// PutWithContext makes a PUT request to the given URL using the provided context.
// It encodes body as JSON, checks for non-2xx HTTP status codes, and decodes the
// JSON response body into target.
func PutWithContext(ctx context.Context, urlp string, body, target any) (int, error) {
	b := new(bytes.Buffer)
	if body != nil {
		if err := json.NewEncoder(b).Encode(body); err != nil {
			return 0, fmt.Errorf("could not encode request body: %w", err)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, urlp, b)
	if err != nil {
		return 0, fmt.Errorf("could not create request: %w", withoutURL(err))
	}

	req.Header.Set(contentTypeKey, contentTypeJSON)

	resp, err := doRequest(defaultClient, req)
	if err != nil {
		return 0, fmt.Errorf("request failed: %w", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode > http.StatusIMUsed {
		return resp.StatusCode, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	if err := decodeBody(resp, target); err != nil {
		return resp.StatusCode, fmt.Errorf("%w: %w", ErrResponseDecode, err)
	}

	return resp.StatusCode, nil
}

// PatchWithContext makes a PATCH request to the given URL using the provided context.
// It encodes body as JSON, checks for non-2xx HTTP status codes, and decodes the
// JSON response body into target.
func PatchWithContext(ctx context.Context, urlp string, body, target any) (int, error) {
	b := new(bytes.Buffer)
	if body != nil {
		if err := json.NewEncoder(b).Encode(body); err != nil {
			return 0, fmt.Errorf("could not encode request body: %w", err)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, urlp, b)
	if err != nil {
		return 0, fmt.Errorf("could not create request: %w", withoutURL(err))
	}

	req.Header.Set(contentTypeKey, contentTypeJSON)

	resp, err := doRequest(defaultClient, req)
	if err != nil {
		return 0, fmt.Errorf("request failed: %w", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode > http.StatusIMUsed {
		return resp.StatusCode, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	if err := decodeBody(resp, target); err != nil {
		return resp.StatusCode, fmt.Errorf("%w: %w", ErrResponseDecode, err)
	}

	return resp.StatusCode, nil
}

// DeleteWithContext makes a DELETE request to the given URL using the provided context.
// Checks for non-2xx HTTP status codes, and decodes the JSON response body into target.
func DeleteWithContext(ctx context.Context, urlp string, target any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, urlp, nil)
	if err != nil {
		return 0, fmt.Errorf("could not create request: %w", withoutURL(err))
	}

	resp, err := doRequest(defaultClient, req)
	if err != nil {
		return 0, fmt.Errorf("request failed: %w", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode > http.StatusIMUsed {
		return resp.StatusCode, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	if err := decodeBody(resp, target); err != nil {
		return resp.StatusCode, fmt.Errorf("%w: %w", ErrResponseDecode, err)
	}

	return resp.StatusCode, nil
}

// doRequest executes req using the provided HTTP client, wrapping the call with
// an X-Ray subsegment scoped to the request's context. The caller is
// responsible for closing resp.Body.
// If the context carries an Authorization token, it is forwarded.
func doRequest(client *http.Client, req *http.Request) (*http.Response, error) {
	ctx := req.Context()

	req.Header.Set(acceptHeader, contentTypeJSON)
	if token, ok := ctx.Value(authorizationKey).(string); ok && token != "" {
		req.Header.Set(authorizationKey, token)
	}

	ctx, subseg := xray.BeginSubsegment(ctx, req)
	resp, err := client.Do(req.WithContext(ctx))
	xray.CloseSubsegment(subseg, resp, err)

	return resp, withoutURL(err)
}

// withoutURL returns the cause of err without the URL that net/http includes in
// its errors, whose path and query may carry personal data. The cause may still
// name the host.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

// decodeBody decodes the JSON body of resp into target. A 204 response has no
// body, so target is left untouched.
func decodeBody(resp *http.Response, target any) error {
	if resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(target)
}
