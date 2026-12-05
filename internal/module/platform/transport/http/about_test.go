package http

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type releaseTransport func(*http.Request) (*http.Response, error)

func (f releaseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCheckRelease(t *testing.T) {
	for _, tc := range []struct {
		name         string
		upstream     int
		json         string
		requestError error
		status       int
		message      string
		url          string
	}{
		{
			name: "newer minor version", upstream: 200, json: `{"tag_name":"v1.10.0","html_url":"https://example.invalid"}`,
			status: 200, message: "发现新版本 v1.10.0", url: releaseTagURL + "v1.10.0",
		},
		{
			name: "same version", upstream: 200, json: `{"tag_name":"v1.9.10"}`,
			status: 200, message: "当前已是最新版本。",
		},
		{
			name: "older patch version", upstream: 200, json: `{"tag_name":"v1.9.9"}`,
			status: 200, message: "当前版本高于最新正式版 v1.9.9",
		},
		{name: "no release", upstream: 404, status: 200, message: "暂无正式发布版本。"},
		{name: "invalid tag", upstream: 200, json: `{"tag_name":"v2.0.0-rc.1"}`, status: 503, message: "暂时无法检查更新，请稍后重试。"},
		{name: "rate limited", upstream: 429, status: 503, message: "暂时无法检查更新，请稍后重试。"},
		{name: "timeout", requestError: context.DeadlineExceeded, status: 503, message: "暂时无法检查更新，请稍后重试。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := AboutHandler{client: &http.Client{Transport: releaseTransport(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.String() != latestReleaseURL {
					t.Fatalf("unexpected GitHub request: %s %s", req.Method, req.URL)
				}
				if tc.requestError != nil {
					return nil, tc.requestError
				}
				return &http.Response{StatusCode: tc.upstream, Body: io.NopCloser(strings.NewReader(tc.json))}, nil
			})}}
			result, status := handler.checkRelease(t.Context(), "v1.9.10")
			if status != tc.status || result.Message != tc.message || result.URL != tc.url {
				t.Fatalf("unexpected result (%d): %+v", status, result)
			}
		})
	}
}
