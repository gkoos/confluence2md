package confluence

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gkoos/confluence2md/internal/config"
)

func TestGetPageChildIDsTraversesPaginatedNestedContainers(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/wiki/api/v2/pages/1/direct-children", func(w http.ResponseWriter, r *http.Request) {
		if user, token, ok := r.BasicAuth(); !ok || user != "user" || token != "token" {
			t.Error("missing authentication")
		}
		if r.URL.Query().Get("cursor") == "next" {
			_, _ = w.Write([]byte(`{"results":[{"id":"3","type":"folder"},{"id":"9","type":"whiteboard"}],"_links":{}}`))
			return
		}
		_, _ = w.Write([]byte(`{"results":[{"id":"2","type":"page"}],"_links":{"next":"/wiki/api/v2/pages/1/direct-children?cursor=next"}}`))
	})
	mux.HandleFunc("/wiki/api/v2/folders/3/direct-children", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":"4","type":"folder"},{"id":"2","type":"page"}],"_links":{}}`))
	})
	mux.HandleFunc("/wiki/api/v2/folders/4/direct-children", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":"5","type":"page"},{"id":"3","type":"folder"}],"_links":{}}`))
	})
	mux.HandleFunc("/wiki/api/v2/whiteboards/9/direct-children", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":"10","type":"database"},{"id":"11","type":"unknown"}],"_links":{}}`))
	})
	mux.HandleFunc("/wiki/api/v2/databases/10/direct-children", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":"12","type":"embed"}],"_links":{}}`))
	})
	mux.HandleFunc("/wiki/api/v2/embeds/12/direct-children", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":"6","type":"page"}],"_links":{}}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	client, err := NewClient(server.URL+"/wiki", server.URL+"/wiki", "user", "token", config.RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatal(err)
	}

	got, err := client.GetPageChildIDs(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []int64{2, 5, 6}) {
		t.Fatalf("got child pages %v, want [2 5 6]", got)
	}
}

func TestGetPageChildIDsReturnsFolderErrors(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/wiki/api/v2/pages/1/direct-children", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":"3","type":"folder"}],"_links":{}}`))
	})
	mux.HandleFunc("/wiki/api/v2/folders/3/direct-children", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusForbidden)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	client, err := NewClient(server.URL+"/wiki", server.URL+"/wiki", "user", "token", config.RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1}, 60000, 1)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := client.GetPageChildIDs(context.Background(), 1); err == nil {
		t.Fatal("expected a folder fetch error")
	}
}
