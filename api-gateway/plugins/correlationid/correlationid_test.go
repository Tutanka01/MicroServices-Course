package correlationid

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// serve sends a request with the given X-Correlation-ID values and returns the one value
// the service received.
func serve(t *testing.T, values ...string) string {
	t.Helper()
	var seen []string
	next := http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		seen = req.Header.Values("X-Correlation-ID")
	})
	handler, err := New(context.Background(), next, CreateConfig(), "correlation-id")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, value := range values {
		req.Header.Add("X-Correlation-ID", value)
	}
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if len(seen) != 1 {
		t.Fatalf("the service got %d values, want 1: %q", len(seen), seen)
	}
	return seen[0]
}

func TestANewUUIDWhenTheHeaderIsMissing(t *testing.T) {
	if id := serve(t); !uuidV4.MatchString(id) {
		t.Fatalf("got %q, want a UUID v4", id)
	}
}

func TestAValidIDIsKept(t *testing.T) {
	for _, good := range []string{"req-42_A", strings.Repeat("a", 64)} {
		if id := serve(t, good); id != good {
			t.Errorf("%q: got %q", good, id)
		}
	}
}

func TestAnInvalidIDIsReplaced(t *testing.T) {
	invalid := []string{"", "has space", "a;b", "a.b", "line\nbreak", strings.Repeat("a", 65)}
	for _, bad := range invalid {
		if id := serve(t, bad); id == bad || !uuidV4.MatchString(id) {
			t.Errorf("%q: got %q, want a new UUID v4", bad, id)
		}
	}
}

func TestOnlyTheFirstValueReachesTheService(t *testing.T) {
	if id := serve(t, "first", "second"); id != "first" {
		t.Fatalf("got %q, want the first value", id)
	}
}

func TestTheNewIDsAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := NewID()
		if seen[id] {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = true
	}
}

func TestAnEmptyHeaderNameIsRefused(t *testing.T) {
	if _, err := New(context.Background(), http.NotFoundHandler(), &Config{}, "x"); err == nil {
		t.Fatal("want an error")
	}
}
