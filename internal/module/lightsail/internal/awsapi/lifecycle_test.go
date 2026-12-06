package awsapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/contract"
)

func TestManageInstanceRequests(t *testing.T) {
	for _, tc := range []struct {
		action contract.LifecycleAction
		api    string
	}{
		{contract.StartInstance, "StartInstance"},
		{contract.StopInstance, "StopInstance"},
		{contract.RebootInstance, "RebootInstance"},
		{contract.TerminateInstance, "DeleteInstance"},
	} {
		t.Run(tc.api, func(t *testing.T) {
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var input map[string]any
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input["instanceName"] != "Debian-1" || len(input) != 1 {
					t.Errorf("unexpected instance request: %v, %v", input, err)
				}
				if target := r.Header.Get("X-Amz-Target"); !strings.HasSuffix(target, "."+tc.api) {
					t.Errorf("unexpected AWS target %q, want %s", target, tc.api)
				}
				w.Header().Set("Content-Type", "application/x-amz-json-1.1")
				_ = json.NewEncoder(w).Encode(map[string]any{"operations": []map[string]string{{"id": "test-id", "operationType": tc.api, "resourceName": "Debian-1", "status": "Started"}}})
			}))
			defer endpoint.Close()
			result, err := (Cloud{}).Manage(t.Context(), lifecycleTestClient(endpoint), tc.action, "Debian-1")
			if err != nil || len(result.Operations) != 1 || result.Operations[0].Type != tc.api {
				t.Fatalf("unexpected AWS receipt: %+v, %v", result, err)
			}
		})
	}
}

func TestManageInstanceDoesNotRetryWrite(t *testing.T) {
	var requests atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer endpoint.Close()
	_, err := (Cloud{}).Manage(t.Context(), lifecycleTestClient(endpoint), contract.RebootInstance, "Debian-1")
	if err == nil || requests.Load() != 1 {
		t.Fatalf("expected ambiguous error and one write, got %v after %d requests", err, requests.Load())
	}
}

func lifecycleTestClient(endpoint *httptest.Server) aws.Config {
	return aws.Config{Region: "ap-northeast-1", BaseEndpoint: aws.String(endpoint.URL), HTTPClient: endpoint.Client(),
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "testing", SecretAccessKey: "testing"}, nil
		})}
}
