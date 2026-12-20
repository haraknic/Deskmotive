package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/haraknic/Deskmotive/internal/update"
)

type fakeUpdater struct {
	checks atomic.Int32
	status update.Status
}

func (f *fakeUpdater) Status() update.Status { return f.status }
func (f *fakeUpdater) CheckNow()             { f.checks.Add(1) }

func localPost(h http.Handler, path string, csrf bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, nil)
	req.RemoteAddr = "127.0.0.1:1"
	req.Host = "127.0.0.1"
	if csrf {
		req.Header.Set(csrfHeader, "1")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestUpdateEndpoints(t *testing.T) {
	fu := &fakeUpdater{status: update.Status{State: update.StateReady, Current: "0.2.0", Latest: "0.2.1", CanApply: true}}
	var installs atomic.Int32
	installErr := error(nil)
	srv, _, _ := newTestServer(t, func(c *Config) {
		c.Updater = fu
		c.OnUpdate = func() error { installs.Add(1); return installErr }
	})
	h := srv.Handler()

	req := httptest.NewRequest("GET", "/api/host/state", nil)
	req.RemoteAddr, req.Host = "127.0.0.1:1", "127.0.0.1"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var state struct{ Update update.Status }
	json.Unmarshal(rec.Body.Bytes(), &state)
	if state.Update.Latest != "0.2.1" || !state.Update.CanApply {
		t.Fatalf("state.update = %+v", state.Update)
	}

	if rec := localPost(h, "/api/host/update/check", true); rec.Code != http.StatusAccepted || fu.checks.Load() != 1 {
		t.Fatalf("check: %d, checks=%d", rec.Code, fu.checks.Load())
	}
	if rec := localPost(h, "/api/host/update/install", false); rec.Code != http.StatusForbidden || installs.Load() != 0 {
		t.Fatalf("install without CSRF header: %d", rec.Code)
	}
	if rec := localPost(h, "/api/host/update/install", true); rec.Code != 200 || installs.Load() != 1 {
		t.Fatalf("install: %d", rec.Code)
	}
	installErr = errors.New("cancelled at the Windows prompt")
	if rec := localPost(h, "/api/host/update/install", true); rec.Code != http.StatusConflict {
		t.Fatalf("failed install: %d", rec.Code)
	}

	// Remote viewers can never trigger an update.
	req = httptest.NewRequest("POST", "/api/host/update/install", nil)
	req.RemoteAddr, req.Host = "192.168.1.50:1", "192.168.1.10:7777"
	req.Header.Set(csrfHeader, "1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("remote install: %d", rec.Code)
	}
}

func TestUpdatesDisabled(t *testing.T) {
	srv, _, _ := newTestServer(t, nil)
	if rec := localPost(srv.Handler(), "/api/host/update/install", true); rec.Code != http.StatusNotFound {
		t.Fatalf("install with updates disabled: %d", rec.Code)
	}
}
