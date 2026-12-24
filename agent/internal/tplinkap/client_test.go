package tplinkap

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const clientTableFixture = `{"error_code":0,"hosts_info":{"online_host":[
  {"02-00-00-00-00-01": {"mac": "02-00-00-00-00-01", "parent_mac": "02-00-00-00-0a-01",
    "hostname": "Tablet", "rssi": "-52", "type": "1", "wifi_mode": "1", "connect_time": "60"}}
]}}`

// fakeAP mimics the firmware: a login endpoint on "/" plus the stok-scoped data
// endpoint, with switches for session expiry and a rejected password.
type fakeAP struct {
	mu        sync.Mutex
	password  string
	logins    int
	probes    int
	tableHits int
	expireOne bool
	authFail  bool
}

func (f *fakeAP) handler(w http.ResponseWriter, r *http.Request) {
	body, err := readAllBody(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/":
		if bytes.Contains(body, []byte("get_encrypt_info")) {
			f.probes++
			writeFakeJSON(w, map[string]any{"error_code": codeInvalidMethod})
			return
		}
		f.logins++
		if f.authFail {
			writeFakeJSON(w, map[string]any{"error_code": codeAuthFailed})
			return
		}
		var req struct {
			Login struct {
				Password string `json:"password"`
			} `json:"login"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Login.Password != encodeLoginPassword(f.password) {
			writeFakeJSON(w, map[string]any{"error_code": codeAuthFailed})
			return
		}
		writeFakeJSON(w, map[string]any{"error_code": codeOK, "stok": "s%2Ftok"})
	case strings.HasPrefix(r.URL.Path, "/stok="):
		f.tableHits++
		if f.expireOne {
			f.expireOne = false
			writeFakeJSON(w, map[string]any{"error_code": codeInvalidStok})
			return
		}
		_, _ = w.Write([]byte(clientTableFixture))
	default:
		http.NotFound(w, r)
	}
}

func readAllBody(r *http.Request) ([]byte, error) {
	buf := new(bytes.Buffer)
	if _, err := buf.ReadFrom(r.Body); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeFakeJSON(w http.ResponseWriter, v any) {
	if err := json.NewEncoder(w).Encode(v); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func newFakeAPClient(t *testing.T, f *fakeAP) (*Client, *fakeAP) {
	t.Helper()
	f.password = "Test1234!"
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	return New(Options{Host: srv.URL, Password: f.password}), f
}

func TestFetchHostsLogsInOnceAndReusesSession(t *testing.T) {
	c, f := newFakeAPClient(t, &fakeAP{})
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		hosts, err := c.FetchHosts(ctx)
		if err != nil {
			t.Fatalf("FetchHosts #%d: %v", i+1, err)
		}
		if len(hosts) != 1 || hosts[0].MAC != "02:00:00:00:00:01" {
			t.Fatalf("FetchHosts #%d returned %+v", i+1, hosts)
		}
	}
	if f.logins != 1 {
		t.Errorf("server saw %d logins, want 1 (session must be reused)", f.logins)
	}
	if f.probes != 1 {
		t.Errorf("server saw %d encrypt probes, want 1", f.probes)
	}
}

func TestFetchHostsReloginsOnceOnExpiredSession(t *testing.T) {
	c, f := newFakeAPClient(t, &fakeAP{})
	ctx := context.Background()
	if _, err := c.FetchHosts(ctx); err != nil {
		t.Fatalf("first fetch: %v", err)
	}
	f.mu.Lock()
	f.expireOne = true
	f.mu.Unlock()
	hosts, err := c.FetchHosts(ctx)
	if err != nil {
		t.Fatalf("second fetch after expiry: %v", err)
	}
	if len(hosts) != 1 {
		t.Fatalf("second fetch returned %+v", hosts)
	}
	if f.logins != 2 {
		t.Errorf("server saw %d logins, want 2", f.logins)
	}
}

func TestFetchHostsBacksOffAfterRejectedPassword(t *testing.T) {
	c, f := newFakeAPClient(t, &fakeAP{authFail: true})
	ctx := context.Background()
	if _, err := c.FetchHosts(ctx); err != ErrAuthBackoff {
		t.Fatalf("first fetch error = %v, want ErrAuthBackoff", err)
	}
	if _, err := c.FetchHosts(ctx); err != ErrAuthBackoff {
		t.Fatalf("second fetch error = %v, want ErrAuthBackoff without another attempt", err)
	}
	if f.logins != 1 {
		t.Errorf("server saw %d login attempts, want 1 during the lockout", f.logins)
	}
}

func TestFetchHostsRequiresConfiguration(t *testing.T) {
	if _, err := New(Options{Host: "192.0.2.10"}).FetchHosts(context.Background()); err != ErrNotConfigured {
		t.Fatalf("error = %v, want ErrNotConfigured", err)
	}
}
