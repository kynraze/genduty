package node

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

const sample = `{
  "status": "degraded",
  "network": "clarke",
  "node_version": "v0.6.1",
  "protocol_version": "0.3.0",
  "genvm_version": "v0.6.0",
  "validator_address": "0x6d9e60f4851d0cE94F68aC2e3e5daB22b9c43b91",
  "validator_moniker": "kynraze",
  "conditions": {
    "chain.sync": {"state": "healthy", "occurrences": 0, "consecutive_failures": 0},
    "genvm.llm": {"state": "degraded", "occurrences": 4, "consecutive_failures": 4,
      "reason": "llm_request_failed", "impact": "cannot validate", "action": "check the LLM provider key"}
  }
}`

func TestFetchHealth(t *testing.T) {
	code := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(code)
		w.Write([]byte(sample))
	}))
	defer srv.Close()

	h, err := FetchHealth(context.Background(), srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	if h.NodeVersion != "v0.6.1" || h.Conditions["genvm.llm"].Reason != "llm_request_failed" || Alerting(h.Conditions["chain.sync"].State) {
		t.Fatalf("parsed %+v", h)
	}
	code = http.StatusServiceUnavailable // a deadlocked node still sends its body
	if _, err := FetchHealth(context.Background(), srv.URL); err != nil {
		t.Fatalf("503 body rejected: %v", err)
	}
	code = http.StatusInternalServerError
	if _, err := FetchHealth(context.Background(), srv.URL); err == nil {
		t.Fatal("500 accepted")
	}
}
