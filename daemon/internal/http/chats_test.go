package http

import (
	"encoding/json"
	nethttp "net/http"
	"net/http/httptest"
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestChatsRoute_ListsAndFilters(t *testing.T) {
	s := newServer(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	var got proto.ChatsListResponse
	getJSON(t, srv.URL+"/chats", &got)
	if got.Chats == nil || len(got.Chats) != 0 {
		t.Fatalf("want an empty, non-null list for a project with no chats, got %#v", got.Chats)
	}

	resp := mustGet(t, srv.URL+"/chats?state=bogus")
	if resp.StatusCode != nethttp.StatusBadRequest {
		t.Errorf("bad state: want 400, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = mustGet(t, srv.URL+"/chats?state=running,closed&awake=1&project_id=p1")
	if resp.StatusCode != nethttp.StatusOK {
		t.Errorf("valid filters: want 200, got %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Errorf("decode: %v", err)
	}
	resp.Body.Close()

	raw := httptest.NewServer(s.Router()) // no bearer-injecting wrapper
	defer raw.Close()
	bare := mustGet(t, raw.URL+"/chats")
	if bare.StatusCode != nethttp.StatusUnauthorized {
		t.Errorf("no bearer: want 401, got %d", bare.StatusCode)
	}
	bare.Body.Close()
}

func mustGet(t *testing.T, url string) *nethttp.Response {
	t.Helper()
	resp, err := nethttp.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}
