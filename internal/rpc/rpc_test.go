package rpc

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBackupTakesOver(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer down.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":"0x10"}`)
	}))
	defer up.Close()

	n, err := New(down.URL, up.URL).BlockNumber(context.Background())
	if err != nil || n != 16 {
		t.Fatalf("backup not used: %d, %v", n, err)
	}
	if _, err := New(down.URL).BlockNumber(context.Background()); err == nil {
		t.Fatal("a dead RPC with no backup should fail")
	}
}
